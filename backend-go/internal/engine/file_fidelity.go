// ============ 本文件职责中文说明 ============
// 产物结构保真闸门（P1 整改：漏译与格式破坏静默通过）。
//
// 现状两条盲区（实测工单 T20260921075004EF8）：
//   - leakedLang 旧口径只在未译率 >50% 才判失败 ⇒ 漏译 20.8% 的工单状态仍是「已完成」，
//     用户拿到残缺成品毫无提示（本文件把「未译段清单」透出，见 file.go 的 UntranslatedSegments）；
//     ★ 2026-10-24 用户令已改为 5% 触发缺失段补译，补不回也不判失败而是显式标记；
//   - 全部既有闸门只检查「中文有没有变少」，**没有任何一道看「格式有没有丢」** ⇒
//     RC-5（381 处加粗消失）、表格竖线丢失、围栏被吞这类破坏能一路潜伏到交付物。
//
// 本文件的指纹比对是**纯函数**（两份文本进、差异列表出），生产侧调用点在 HandleFile 写回完成后：
// 文本类产物（.md/.txt/.csv）直接读原文与产物两份真实文本比对；二进制产物（docx/pptx/pdf/xlsx）
// 读不到可比文本，回落到「按提取顺序拼装的段级文本视图」——该视图只能暴露漏译与残留中文，
// 暴露不了写回层的格式丢失（那一层由 fileproc 的保真断言负责），故注释里标了口径差异，别误以为
// 二进制格式也有同等覆盖。
// ========================================
package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"translator/internal/gate"
)

// untranslatedSegmentsCap 未译段清单的透出上限（条）。
// 为什么设上限：清单会序列化进工单 payload 与 SSE 响应，长文档可能缺上千段
// （每条上百字节 ⇒ 单字段就可能几 MB），审批台也读不完；超限时另有计数说明「还有 N 条未列出」。
const untranslatedSegmentsCap = 200

// fidelityCJKMinLines / fidelityCJKMinRatio 残留中文告警的**双门槛**：
// 少于 3 行、或占比不超 2% 不告警——专有名词、品牌、代码标识符合法保留中文是常态
// （如 KB 规定不译的术语），单条命中就报警会让警告淹没在噪声里。
const (
	fidelityCJKMinLines = 3
	fidelityCJKMinRatio = 0.02
)

// fidelityMaxReadBytes 保真比对读原文件/产物的字节上限：超限视为不可比对（回落段级视图），
// 免得为一条警告把整份大文件（几十 MB 的 csv）读进内存。
const fidelityMaxReadBytes = 8 << 20 // 8 MiB

// structureFingerprint 一份文本的结构指纹（只统计与「格式有没有丢」相关的可数特征）。
type structureFingerprint struct {
	lines         int // 物理行数（含空行）：行对齐类写回必须 1:1
	nonEmptyLines int // 非空行数：残留中文占比的分母
	pipes         int // '|' 计数：表格列骨架是否被降级成散文（新发现③）
	fences        int // ``` 围栏标记计数：代码块有没有被吞掉（RC-3）
	bold          int // '**' 计数：加粗标记有没有丢（RC-5 的实测 381 处）
	inlineCode    int // 反引号计数（已扣围栏）：行内代码标记有没有丢
	strike        int // '~~' 计数：删除线标记有没有丢
	brTags        int // '<br' 计数（含 <br>/<br/>/<br />）：表格内换行标记有没有丢（P1/G5）
	htmlTags      int // 行内 HTML 标签总数（<b>/<i>/<span>/<br>…）：写回有没有吞标签（P1/G5）
	cjkLines      int // 含汉字行数：非 CJK 目标语下即「残留源语」
	// ★ 2026-11-29 S3 三档（交付结构观测）：只统计「译侧是否少于源侧」，不参与任何判死。
	headings  int // `#` 起首的标题行数（1–6 个 #）：标题被合并/降级成正文的信号
	enums     int // 枚举标记总数（①–⑳ / ⑴–⒇ / ⒈–⒛ 三族合计）：条目被合并的信号
	numTokens int // 数字 token 个数：编号/量级被整段吃掉的信号（如标题编号 5.1 消失）
}

// computeStructureFingerprint 统计一份文本的结构指纹（纯函数，测试可直接喂字符串）。
func computeStructureFingerprint(text string) structureFingerprint {
	var f structureFingerprint
	f.lines = strings.Count(text, "\n") + 1
	f.pipes = strings.Count(text, "|")
	f.fences = strings.Count(text, "```")
	f.bold = strings.Count(text, "**")
	f.strike = strings.Count(text, "~~")
	f.brTags = strings.Count(strings.ToLower(text), "<br")
	f.htmlTags = countHTMLTags(text)
	// 行内代码：先按围栏数量扣掉围栏自身的反引号（一个 ``` 含 3 个 `），
	// 否则「代码块变多」会被误计成「行内代码变多」，两类丢失就分不开了。
	f.inlineCode = strings.Count(text, "`") - f.fences*3
	if f.inlineCode < 0 {
		f.inlineCode = 0
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f.nonEmptyLines++
		if HasCJK(line) {
			f.cjkLines++
		}
		// ★ S3 三档（2026-11-29）：标题／枚举标记／数字 token。
		//   枚举标记直接走 gate.EnumerationMarkers —— 三族 rune 区间的唯一事实源在 gate 包，
		//   这里再抄一份区间就是第二把尺子（AGENTS §一·11）。
		t := strings.TrimSpace(line)
		if isMDHeadingLine(t) {
			f.headings++
		}
		for _, c := range gate.EnumerationMarkers(t) {
			f.enums += c
		}
		f.numTokens += len(fidelityNumRe.FindAllString(t, -1))
	}
	return f
}

// fidelityNumRe 数字 token 计数用（**只用于计数**，不参与任何通过/不通过判定——
// 数字守恒的唯一判据出口仍是 gate.NumbersPreserved 与 verifyDeliveredNumbers）。
var fidelityNumRe = regexp.MustCompile(`[0-9]+(?:[.,][0-9]+)*`)

// isMDHeadingLine 判断一行是否为 markdown 标题（`#` 起首、1–6 个 #、后接空白或行尾）。
func isMDHeadingLine(t string) bool {
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n == 0 || n > 6 {
		return false
	}
	return n == len(t) || t[n] == ' ' || t[n] == '\t'
}

// countHTMLTags 统计行内 HTML 标签个数（<b>/<i>/<span>/<br>/</span>…）。
// 纯扫描不引正则：只认 `<` 紧跟字母或 `/` 且随后有 `>` 的形态，避免把数学比较 `a < b` 计入。
func countHTMLTags(text string) int {
	n := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '<' || i+1 >= len(text) {
			continue
		}
		j := i + 1
		if text[j] == '/' {
			j++
		}
		if j >= len(text) || !((text[j] >= 'a' && text[j] <= 'z') || (text[j] >= 'A' && text[j] <= 'Z')) {
			continue
		}
		for j < len(text) && text[j] != '>' && text[j] != '\n' {
			j++
		}
		if j < len(text) && text[j] == '>' {
			n++
		}
	}
	return n
}

// structureFidelityWarnings 比对原文与产物的结构指纹，返回人类可读的差异警告（含具体差值）。
// 参数 lang: 目标语言码；src/out: 两份文本（原文 / 交付产物或其段级视图）。
// 判定口径：**差值不为 0 就告警**（不是失败）——本闸门只透出信号、不改工单状态，
// 因为「结构变了」既可能是真丢失（RC-5）也可能是合法重排（如 PDF 版式重建），
// 交由审批/QA 判断，比静默交付安全得多。
func structureFidelityWarnings(lang, src, out string) []string {
	return structureFidelityWarningsOpts(lang, src, out, true)
}

// structureObserveEnabled 交付结构观测（S3 三档）的 kill-switch。
// 档位＝env `FILE_STRUCTURE_OBSERVE`（`off`/`0`/`false` 关，其余一律保持开）。
// 只给 env 不给管理台档位：三档只产出 warning、零成本、零阻断，运营没有关它的动机；
// 留一个后台开关反而会变成「关掉之后屏幕上看不出少了什么」。
func structureObserveEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FILE_STRUCTURE_OBSERVE"))) {
	case "off", "0", "false":
		return false
	}
	return true
}

// structureFidelityWarningsOpts structureFidelityWarnings 的**带档位**形态（纯函数）。
// observe=false 时只跳过 S3 三档（标题／枚举／数字），既有七档照跑——
// kill-switch 的射程只覆盖本批新增的那三档，不许顺手把存量保真信号一起关掉。
func structureFidelityWarningsOpts(lang, src, out string, observe bool) []string {
	label := langLabel(lang)
	sf, of := computeStructureFingerprint(src), computeStructureFingerprint(out)
	var w []string
	if sf.lines != of.lines {
		// 行数差用「+/-」直显：多行=译文夹带换行或模型追加说明，少行=写回吞行（新发现④）
		w = append(w, fmt.Sprintf("%s 产物行数与原文不一致：原文 %d 行 / 产物 %d 行（差 %+d），"+
			"行对齐类写回可能吞行或多行", label, sf.lines, of.lines, of.lines-sf.lines))
	}
	for _, c := range []struct {
		name     string
		src, out int
	}{
		{"表格 '|' 数", sf.pipes, of.pipes},
		{"``` 围栏数", sf.fences, of.fences},
		{"** 加粗标记数", sf.bold, of.bold},
		{"行内反引号数", sf.inlineCode, of.inlineCode},
		{"~~ 删除线数", sf.strike, of.strike},
		{"<br> 换行标记数", sf.brTags, of.brTags},
		{"HTML 标签数", sf.htmlTags, of.htmlTags},
	} {
		if c.src != c.out {
			w = append(w, fmt.Sprintf("%s 产物%s与原文不一致：原文 %d / 产物 %d（差 %+d），"+
				"该格式标记在写回链上丢失", label, c.name, c.src, c.out, c.out-c.src))
		}
	}
	// ★ 2026-11-29 S3 交付结构观测（三档，**只报「译侧少于源侧」、永不判死**）。
	//   为什么只报「少于」：这三档多出来从不构成缺陷（补充说明、把散文改写成列表都是合法译法），
	//   而少掉才是「条目被合并/编号被吃掉」的形态——现网实证 tv13 希伯来语交付件标题编号
	//   `5.1` 整段消失、源 ①–⑥ 交付成 ①–⑤，行数与 `|` 数都没变，既有七档一条都看不见。
	//   判死权不在这里：缺号/重号由 gate 的「枚举标记守恒」检查硬拦、缺数字由
	//   verifyDeliveredNumbers 逐格兜底；本条只负责把「结构变少」从静默变成一条可读读数。
	if observe {
		for _, c := range []struct {
			name     string
			src, out int
		}{
			{"标题数", sf.headings, of.headings},
			{"枚举标记数", sf.enums, of.enums},
			{"数字个数", sf.numTokens, of.numTokens},
		} {
			if c.src == 0 {
				continue // 源侧本来没有这一维 ⇒ 无量可失（不产出噪音）
			}
			if c.out < c.src {
				w = append(w, fmt.Sprintf("%s 产物%s少于原文：原文 %d / 产物 %d（少 %d），"+
					"疑似条目被合并或编号被吃掉，请对照原文件核对", label, c.name, c.src, c.out, c.src-c.out))
			}
		}
	}
	// 残留源语（漏译）信号：仅对非 CJK 目标语判定——简/繁/日/韩的译文本就是汉字，无从区分。
	if !targetUsesCJKScript(lang) && of.nonEmptyLines > 0 {
		ratio := float64(of.cjkLines) / float64(of.nonEmptyLines)
		if of.cjkLines >= fidelityCJKMinLines && ratio > fidelityCJKMinRatio {
			w = append(w, fmt.Sprintf("%s 产物仍有 %d 行含中文（占产物非空行 %.1f%%，原文共 %d 行），"+
				"疑似漏译或 KB 脏行命中，请人工核对", label, of.cjkLines, ratio*100, sf.lines))
		}
	}
	return w
}

// limitUntranslatedSegments 把未译段清单裁到透出上限（纯函数，便于断言上限生效）。
func limitUntranslatedSegments(list []string) []string {
	if len(list) <= untranslatedSegmentsCap {
		return list
	}
	return list[:untranslatedSegmentsCap]
}

// segmentTextView 把「有序源文段 + 原文→译文映射」拼成可比对指纹的文本视图。
// 用途：二进制产物（docx/pptx/pdf/xlsx）无原文可比时退而求其次——段内换行折成空格，
// 保证「视图行数 == 段数」，否则模型返回的多行译文会让行数比对产生假阳性。
// 未译出的段按口径「保留原文」交付，故视图里填原文（会被残留中文检查抓到，正是我们要的信号）。
func segmentTextView(texts []string, tr map[string]string) (srcView, outView string) {
	flatten := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	srcLines := make([]string, 0, len(texts))
	outLines := make([]string, 0, len(texts))
	for _, t := range texts {
		srcLines = append(srcLines, flatten(t))
		v := t
		if x, ok := tr[t]; ok {
			v = x
		}
		outLines = append(outLines, flatten(v))
	}
	return strings.Join(srcLines, "\n"), strings.Join(outLines, "\n")
}

// collectFidelityWarnings 写回完成后对每个目标语言做结构保真比对，汇总警告条目。
// 参数：srcPath/srcExt=原始文件与其扩展名；texts=有序源文段；langTranslations=各语言译文；
// langArtifact=各语言主产物路径（xlsx 合并产物等无法按语言归属时留空，走段级视图回落）。
func collectFidelityWarnings(srcPath, srcExt string, texts []string,
	langTranslations map[string]map[string]string, langArtifact map[string]string, langs []string) []string {
	srcReal, srcOK := readPlainTextView(srcPath, srcExt)
	// ★ S3 kill-switch 只在这里读一次（env），纯函数保持无环境依赖，测试可直接喂两种档位。
	observe := structureObserveEnabled()
	var warnings []string
	for _, lc := range langs {
		tr := langTranslations[lc]
		if len(tr) == 0 {
			continue // 该语言一条译文都没有：上游漏译硬闸已处理，此处不重复告警
		}
		art := langArtifact[lc]
		if outReal, ok := readPlainTextView(art, ""); ok && srcOK {
			warnings = append(warnings, structureFidelityWarningsOpts(lc, srcReal, outReal, observe)...)
			continue
		}
		// 二进制产物或读取失败：回落段级视图（只能暴露漏译/残留中文，见本文件头口径说明）
		sv, ov := segmentTextView(texts, tr)
		warnings = append(warnings, structureFidelityWarningsOpts(lc, sv, ov, observe)...)
	}
	return capWarnings(warnings)
}

// plainTextExts 可直接读出文本做指纹比对的扩展名（其余格式的产物按二进制处理）。
var plainTextExts = map[string]bool{".md": true, ".markdown": true, ".txt": true, ".csv": true}

// readPlainTextView 读取一份可直读的文本产物；不可读（不存在/超限/二进制格式）返回 ok=false。
// 读失败绝不报错给上游：保真闸门是附加信号，没信号也不能挡住已完成的交付。
func readPlainTextView(path, ext string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	// 两道扩展名校验：调用方显式给的 ext（原始文件可能是无扩展名的临时名）与产物路径后缀，
	// 任一明确不是文本格式就不读——二进制文件按文本读会得到一堆乱码指纹，比没指纹更误导。
	if e := strings.ToLower(ext); e != "" && !plainTextExts[e] {
		return "", false
	}
	if e := strings.ToLower(filepath.Ext(path)); e != "" && !plainTextExts[e] {
		return "", false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() > fidelityMaxReadBytes {
		return "", false
	}
	b, rerr := os.ReadFile(path)
	if rerr != nil {
		return "", false
	}
	return string(b), true
}
