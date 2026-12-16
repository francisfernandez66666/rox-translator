// ============ 本文件职责中文说明 ============
// 文件翻译主链「译文可用性」的**唯一判定口径**（P0 整改 RC-2：回显/同文/指令残留四处口径不一致）。
//
// 背景：HandleFile 有 5 个译文写入点——① KB 直配命中、② KB 语言的模型批量补漏、
// ③ 其他语言批量直翻、④ 硬闸小批量重译、⑤ 硬闸逐段兜底。历史上这 5 处各自手写
// `!= "" && != "[翻译失败]" && != 源文`，唯独 ① 只判了非空。后果分两层：
//   - 脏行直接进成品：TM/TMX 导入与历史沉淀里存在「源文 == 译文」的行（真实双语文件
//     大量条目本就同文、术语自映射、缓存污染），中文会被当成「命中的译文」写进交付物；
//   - 更致命的是**永久锁死硬闸**：硬闸与 untranslated 统计都按「langTranslations 里
//     有没有这个键」判断是否译出（键存在即跳过）。坏命中把键写进去了 ⇒ 该段既不重试、
//     也不计入 untranslated、更不告警，工单显示「已完成」而用户拿到残缺成品。
//
// 因此本文件把判定收口成 IsTranslationUsable 一处定义，并配套 KB 结果汇总、缺失段计算
// 两个纯函数，让「写入门槛」和「未译统计」天然同一口径（纯函数也便于不打真模型做断言）。
// ========================================
package engine

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"translator/internal/fileproc"
	"translator/internal/gate"
	"translator/internal/numberclaim"
	"translator/internal/observability"
	"translator/internal/textscript"
)

// translationFailureMark BatchTranslate 在失败槽位写入的占位字面量（见 engine.go 批量链）。
// 集中成常量是为了让「失败占位」与「真译文」的区分只有一处定义，不再各调用点抄字符串。
const translationFailureMark = "[翻译失败]"

// IsFailurePlaceholder 判定一份候选是不是「上游压根没吐内容」那一档（空串／批量失败占位）。
// 为什么单独导出：调用方要把「上游断了」与「译出来了但形态不合格」分开记账——
// 前者重试一万次也不会好（文本工单逐行链据此早停），后者才值得再补译几轮。
// ★ 只认这两类，不认「回显／拒译」：那些是有内容的坏答案，判据在 IsTranslationUsable 那一侧。
func IsFailurePlaceholder(out string) bool {
	o := strings.TrimSpace(out)
	return o == "" || o == translationFailureMark
}

// RenderSafeTranslations 把「占位符值」从图片原位回填的映射里摘掉，让 fileproc 的空串分支把**原文**画上图。
//
// ★ 2026-10-28 图片版式回退批立：交付图上绝不允许出现占位符字面量。三态一律摘除——
//
//	空串／`[翻译失败]`（上游失败槽）／`[已拦截·REDACTED]`（敏感词拦截段）。
//	图上画原文＝"这一行保持原样"，客户看得见、也认得出；画占位符＝把内部记号交给客户
//	（AGENTS §19 族一：兜底形态一律「回落原文＋点名」，点名发生在 .md 与工单读数，不在图上）。
//	为什么收在 engine 而不是 fileproc 自判：两份名单（translationFailureMark／SensitivePlaceholderText）
//	都住在 engine，而 import 方向是 fileproc ← engine——在 fileproc 里再抄一遍字面量
//	就是 §一·14 那一族「清单长出第二份」，迟早打架。
//	摘除后该键**缺席**（不是写空串）：fileproc 侧 `tr[b.Text]` 取零值即走「保留原文」那一支，行为与空串同形。
func RenderSafeTranslations(tr map[string]string) map[string]string {
	out := make(map[string]string, len(tr))
	for src, v := range tr {
		// ★ 2026-10-29：单字符、且**不是汉字**的源文不覆盖（图上保留原样）。
		// 现网实证：开/关按钮被识别成 `0`，回填把绿色开关整个盖成一个 "0"——控件没了。
		// 这类行本来就无可译内容（数字/符号/单字母/单假名，AGENTS §19 族二「原样保留」），
		// 画上去的"译文"与原字形一致时不但没有任何收益，还会抹掉底下的图形。⇒ 一律缺席。
		// ⚠️ 光在这里缺席**不够**：回填层对"映射里没有这个键"的处理是「保留原文＝把识别出的
		//   `0` 画回去」，所以真正的不画发生在 fileproc.RenderTranslatedImage 的整框跳过那一支
		//   （同一把尺子 IsIdentityOnlyText）。两处必须同时在位。
		if renderIdentityOnly(src) {
			continue
		}
		s := strings.TrimSpace(v)
		if s == "" || IsFailurePlaceholder(s) || s == SensitivePlaceholderText {
			continue
		}
		out[src] = v
	}
	return out
}

// renderIdentityOnly 源文去空白后恰好一个字符、且该字符不是汉字。
//
// ★ 判据本体已下沉 fileproc.IsIdentityOnlyText（唯一实现）：回填阶段要按**同一把尺子**决定
// "这一框画不画"——engine 只决定"译不译"。两处各写一份的话，迟早出现「不译但照画」：
// 2026-10-29 现网实证正是这个形态（开关被读成 `0`，不翻译之后仍被当作"保留原文"画了回去）。
func renderIdentityOnly(src string) bool {
	return fileproc.IsIdentityOnlyText(src)
}

// 译文可用性判据的**子原因码**（★ 2026-12-04 A1，对外排障契约，逐字钉住不许改名）。
//
// 为什么要把布尔值拆成原因码：现网排障只能看到 `IsTranslationUsable` 这个黑箱名，
// 于是「为什么这一段没译出」永远要人肉复现一遍判据；而 A2 的 ticket_segment_failures
// 与 B 的救援账本都要按原因分类（同一个原因连打三次才值得收手）。
// ⚠️ 这些是**对外契约**：工单详情、日志、UAT 断言都读它们，改名等于让历史读数失去意义。
const (
	usabilityEmpty                 = "empty"                    // 空串/纯空白
	usabilityFailureMark           = "failure_mark"             // 批量失败占位 [翻译失败]
	usabilitySameAsSource          = "same_as_source"           // 原样回显（含中文泄露）
	usabilityCJKSkeleton           = "cjk_skeleton"             // 中文回显被洗成符号骨架
	usabilityInstructionEcho       = "instruction_echo"         // 提示词指令回显残留
	usabilityRefusal               = "refusal"                  // 模型拒译/答非所问
	usabilityLengthExplosion       = "length_explosion"         // 短格长度爆炸
	usabilityNonlinguistic         = "nonlinguistic_verbatim"   // 无需翻译的段被改写
	usabilityDegenerate            = "degenerate_function_word" // 实义词退化成孤立功能词
	usabilityQuotedSourceExplained = "quoted_source_explained"  // 逐字引用源文再解释
	// ★ 2026-12-16 工单162 B 条：带目标语维度的脚本污染原因码，只由
	// fileTranslationRejectReason 产出（不属于上面十档无 lang 的 translationUsabilityIssue）。
	// 与 IsSkeletonForLang 同族——交付正确性问题，不受 echo 应急档控制。
	usabilityForeignScriptInTarget = "foreignScriptInTarget" // 译文混入其它书写体系的字母簇（跨语串语）
)

// IsTranslationUsable 判定一份候选译文能否作为交付（文件主链 5 个写入点的唯一口径）。
// 参数 src: 送翻的源文段；out: 候选译文（KB 命中值或模型返回，未经判定前的原始候选）。
// ★ 2026-12-04 A1：薄委托到 translationUsabilityIssue（判据体只有一份），
// 布尔版与原因版**必须同体**——两处各写一份的话，诊断会说"骨架拒的"而实际是"回显拒的"。
func IsTranslationUsable(src, out string) bool {
	return translationUsabilityIssue(src, out) == ""
}

// translationUsabilityIssueWithClaims 带数字语义认领的可用性判据（文件链/即时链共用）：
// 纯数量表达豁免（isCorrectNumericDelivery）在认领回执放行时同样生效；
// resolver=nil 且无 lang 时与旧版 translationUsabilityIssue 逐字节一致。
func translationUsabilityIssueWithClaims(ctx context.Context, src, out, lang string, resolver numberclaim.Resolver) string {
	return translationUsabilityIssueCore(src, out, func() bool {
		return isCorrectNumericDeliveryWithClaims(ctx, src, out, lang, resolver)
	})
}

// translationUsabilityIssue 九类判据的**唯一实现体**，返回第一个命中的子原因（"" = 可用）。
//
// 参数 src: 送翻的源文段；out: 候选译文（KB 命中值或模型返回，未经判定前的原始候选）。
// 判不可用的九类，任一命中即返回对应子原因：
//  1. 空串 / 纯空白 —— 没有内容可言交付；
//  2. 批量失败占位 [翻译失败] —— 上游明确报错的槽位；
//  3. 与源文同文（去空白后逐字相等）—— 模型或 KB 原样回显 = 根本没翻（含 "#"/"1"/"•"
//     这类无上下文短串的回显，与既有模型路径口径一致，宁可走补漏也不静默交付）；
//     ★ 例外见判据 3′（2026-10-19 工单 107）：源段**没有任何非 ASCII 字母**时，
//     回吐即原文交付形态，判可用（这类段无中文字面可泄露，告警是假的）。
//  4. 指令回显残留 —— 见 hasInstructionEcho 的结构指纹；
//  5. 短格长度爆炸 —— 见 hasLengthExplosion（★ F-38，2026-09-25 批 D：6 字表格单元格被
//     翻成 2100 字符的整封英文邮件，前四判据全放行、直接进交付物）；
//  6. ★ 2026-10-17 第二批：**不需要翻译的段**（数字/货币/日期/时间/符号）被译成了别的字符串
//     —— 见 nonLinguisticMustStayVerbatim（工单 T20261017234421W7H：整排 "and"）；
//  7. ★ 同批：源段是实义词，译文却整体退化成一个孤立功能词 —— 见 degenerateToFunctionWord；
//  8. ★ 同批：译文把源段逐字引号引用再另起一句解释 —— 见 quotedVerbatimSourceExplained。
//  9. ★ 2026-10-21（UAT M1）：模型整段回绝/答非所问（"I am unable to provide the translation
//     you requested"）—— 见 refusalResidue。命中后该段回落原文交付并出声（GateWarnings）。
//
// ★ 不能只判非空：这是本文件存在的理由，任何新增写入点都必须先过本函数。
func translationUsabilityIssue(src, out string) string {
	return translationUsabilityIssueCore(src, out, func() bool { return isCorrectNumericDelivery(src, out) })
}

// translationUsabilityIssueCore 判据体：numericOK 是「纯数量表达正确交付」豁免的唯一注入点。
func translationUsabilityIssueCore(src, out string, numericOK func() bool) string {
	o := strings.TrimSpace(out)
	if o == "" {
		return usabilityEmpty
	}
	if o == translationFailureMark {
		return usabilityFailureMark
	}
	if normalizeForCompare(src) == normalizeForCompare(out) {
		// ★ 判据 3′（★ 2026-10-19 工单 107 收口；用户令「无中文源回吐即视为原文交付」）：
		//   **源段没有任何非 ASCII 字母**时，原样回吐就是它的正确交付形态，不记"未译出"。
		//   这类段（股票代码 002584.SZ / 标识符 N_shape·dragon_return·fac_1·manua / 纯数字符号）
		//   在主链本该由 identitySegments 预填、根本不进上游；只因 segmentNeedsTranslation 的
		//   「≥2 连排 ASCII 字母」把标识符也判成"要翻"，它们才落到写入判定这里。
		//   ⚠️ 交付字节与「判不可用⇒回落原文」**完全一致**——少掉的只是一条假告警
		//      （现网工单 107：12 条未译段里 9 条是这种无中文碎片，每份含编号的文档都会背一条）。
		//   ⚠️ 反之**有**非 ASCII 字母时仍按原样判不可用：那正是「模型把中文原封不动吐回来」
		//      的泄露形态（本工单 `金额`、`当前：全部允许·仓位留空/0 =使用全局单票金额` 即此档），
		//      绝不能在此放行——它是本函数存在的理由。
		// ★ 2026-10-28（主方案 §10.2）：交付形态就是原文本身的段（数字/符号/单假名/代码短标识），
		//   同文即正确交付。与 identitySegments 的预填同源（同一个 NeedsIdentityDelivery），不另立判据。
		//   不补这支会出现**两把尺子互相否决**：预填说"这段交付原文"，判据说"同文不可用"，
		//   于是图片链每一轮补译都被同一判据否掉，最终把「の」写成"未译出"（本单 T20261027214604CXY）。
		if !sourceHasTranslatableLetters(src) || NeedsIdentityDelivery(src) {
			return ""
		}
		return usabilitySameAsSource
	}
	// ★ 判据 3″（2026-10-27 工单 136 复盘）：**中文回显被后处理洗成符号骨架**。
	// 必须紧跟判据 3：它正是判据 3 被"后处理发生在判定之前"绕过之后留下的那个洞。
	if cjkEchoWashedToSkeletonWithNum(src, out, numericOK) {
		return usabilityCJKSkeleton
	}
	if hasInstructionEcho(src, out) {
		return usabilityInstructionEcho
	}
	// ★ 判据 9（2026-10-21 UAT 收口 M1）：模型「拒译/答非所问」——
	//   现网五件交付物全叫 "I am unable to provide the translation you requested"，
	//   旧八类判据逐条放行（详见本文件下方 refusalResidue 的注释）。
	if refusalResidue(src, out) {
		return usabilityRefusal
	}
	if hasLengthExplosion(src, out) {
		return usabilityLengthExplosion
	}
	if nonLinguisticMustStayVerbatim(src, out) {
		return usabilityNonlinguistic
	}
	if degenerateToFunctionWord(src, out) {
		return usabilityDegenerate
	}
	if quotedVerbatimSourceExplained(src, out) {
		return usabilityQuotedSourceExplained
	}
	return ""
}

// normalizeForCompare 折叠全部空白用于「同文」比较。
// 为什么去空白：模型常把表格单元格里的换行/多个空格压成单空格后原样回显（源文
// "产品  方案\n书" vs 译文 "产品 方案 书"），逐字比较会漏判成「已翻译」，
// 折叠空白后仍是同文 ⇒ 正确判为未译。
func normalizeForCompare(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// sourceHasTranslatableLetters 源段里是否存在「某种语言的文字」：任一**非 ASCII 字母**
// （汉字/假名/谚文/西里尔/阿拉伯/泰文/带重音的拉丁…）即视为有可译内容。
// 为什么用「非 ASCII 字母」而不是「汉字」：文件管线也吃非中文源（en→de 等），重音拉丁同样是文字；
// 而纯 ASCII 串（编号、代码、单字母）在任何语言里都是同一串字符。
// ★ 与 segmentNeedsTranslation 的同一半句**同一把尺子**（`r > unicode.MaxASCII && unicode.IsLetter(r)`），
//
//	别在这里另立一套字符分类（两套尺子迟早打架）。
func sourceHasTranslatableLetters(src string) bool {
	for _, r := range src {
		if r > unicode.MaxASCII && unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// cjkEchoWashedToSkeleton 判据 3″：**中文回显被 StripChineseInNonZh 洗成符号骨架**。
//
// 现网形态（工单 T20261027152356CMY 的邻座缺陷，本地实测复现）：
//
//	模型把源文原样吐回 —— `已实现=加权成本重放；浮动=市值-成本×数量；30s刷新`；
//	PostProcessTranslation 的 StripChineseInNonZh 把汉字全删掉，剩 `=；=-×；30s`。
//
// 此时判据 3（同文）**已经比过了**：它比的是洗之前那份原文，两边逐字相等；而写入点拿到的
// 是洗完的骨架，字面已不同文，判据 4~9 也一条都不命中 ⇒ **判可用**。
// 于是一段"压根没翻"的东西被当成译文写进交付物——客户看到 `=；=-×；30s`，
// 比看到中文更莫名其妙（至少中文他一眼知道没翻）。交付 md 第 39 行末尾那串
// `：；""0，。`（源文「当前：全部允许…；"0" 。」的标点骨架）就是这条通道的指纹。
//
// 判据：源文有可译文字，译文却**没有任何连续两个字母** ⇒ 这段没有承载任何词语，
// 只能是"中文被删干净后剩下的标点/数字骨架"。
// 为什么是「连续两个字母」而不是「字母个数」：单字母（`30s` 的 s、`A=1` 的 A）不构成一个词，
// 而任何语言的最小实义词都在两个字母以上；阈值 2 与 segmentNeedsTranslation 的
// 「≥2 连排 ASCII 字母」同一把尺子——那边判"要不要翻"，这边判"翻了没有"。
// 为什么对 CJK 目标语天然安全：out 是汉字/假名/谚文时它们本身就是 Letter，连续两个即放行；
// 而 `StripChineseInNonZh` 对 zh/zh_hant/ja/ko 根本不删，走不到这条。
// 反向保护：源文无中文（`0`／`¥1003.00`／`002584.SZ`／`manua`）时整条不适用——
// 那些段的正确交付就是它自己，由判据 3′ 与判据 6 负责，这里不许多管一段。
func cjkEchoWashedToSkeleton(src, out string) bool {
	return cjkEchoWashedToSkeletonWithNum(src, out, nil)
}

// cjkEchoWashedToSkeletonWithNum 同上，numericOK 为 nil 时回退规则层 isCorrectNumericDelivery。
func cjkEchoWashedToSkeletonWithNum(src, out string, numericOK func() bool) bool {
	if !sourceHasTranslatableLetters(src) {
		return false
	}
	// ★ 2026-11-21 真值验收（tv_job3/tv_job4）暴露的假警：**纯数量表达的正确译文就是纯数值**。
	//   源 `45–80 万` 被模型正确译成 `450,000–800,000` 时，本函数按「译文没有连续两个字母」
	//   判成"中文被洗成骨架"，于是这段被打回原文——客户在表格里看到中文数字，
	//   而模型其实翻对了（真值产物 tv_job4 L157/L159 两个 cell 就是这么留下的）。
	//
	//   豁免只对「数字占主导的源段」生效（isNumericDominantSource），且**数字必须一个没丢**：
	//   判据直接委托 gate.NumbersPreserved，不另立第二把尺子（丢了量级＝把 45 万写成 45，
	//   那是 10000 倍的错，绝不许放行）。放行分两档：
	//     ① 纯数值译文（isNumericOnlyText）：只在源段除量级/单位外**没有别的字**时放行。
	//        源段带实义修饰词（约/左右/以上）⇒ 那个词必须出现在译文里，`约 20%`→`20%` 是丢义。
	//     ② 译文至少有一个字母（hasAnyLetter）：覆盖「约」在希伯来语里写成单字母前缀
	//        （`כ-20%` 只有一个字母，够不到 hasLetterRun 的两个）那一档；数字同样必须没丢。
	//   ⚠️ 这两档都要求源段「数字占主导」：`已实现=加权成本重放…30s刷新` 那种长句源文
	//      letters 远多于数字，豁免完全不适用，原有骨架判据一字不动（E 腿钉住）。
	if numericOK == nil {
		numericOK = func() bool { return isCorrectNumericDelivery(src, out) }
	}
	if numericOK() {
		return false
	}
	return !hasLetterRun(out, 2)
}

// isCorrectNumericDelivery 「源段是纯数量表达、译文把数字按量级正确换算出来」的公共豁免。
//
// ★ 2026-11-22 tv12 诊断日志实证：三格纯数字金额格被复核模型正确译成
//
//	`650,000–1,200,000`／`450,000–800,000`／`250,000–500,000`，却分别被
//	`IsSkeletonForLang` 与 `isProseInstructionEcho` 当"骨架/回显"丢弃——
//	而 §15.4 早有的数量豁免只挂在 cjkEchoWashedToSkeleton 上，另外两条判据够不到。
//	现在把这套口径抽成公共出口，三个判据共用同一把尺子（AGENTS §一·11）：
//
//	- 源段必须"数字占主导"（isNumericDominantSource，字母 ≤6）——长句源文永不适用；
//	- 数字必须一个没丢且量级换算正确（gate.NumbersPreserved，与闸门同一口径）——
//	  把 45 万写成 45 是 10000 倍错，绝不许放行；
//	- 形态二选一：① 纯数值译文且源段除量级/单位外无实义修饰词（约/左右/以上必须由译文带出）；
//	  ② 译文含任一字母（覆盖希伯来语单字母前缀 כ- 那一档）。
//
// 只判"这段是正确数量交付"，不判语言/风格；任何一条不满足都交回各判据原逻辑，射程不变。
func isCorrectNumericDelivery(src, out string) bool {
	return isCorrectNumericDeliveryWithClaims(context.Background(), src, out, "", nil)
}

// isCorrectNumericDeliveryWithClaims 是纯数量表达豁免的认领层版本：
// 数字守恒判据改走 gate.NumbersPreservedWithClaims（写法等价由回执放行）；
// resolver=nil 时与 gate.NumbersPreserved 逐字节一致。
func isCorrectNumericDeliveryWithClaims(ctx context.Context, src, out, lang string, resolver numberclaim.Resolver) bool {
	if !isNumericDominantSource(src) || !gate.NumbersPreservedWithClaims(ctx, src, out, lang, resolver) {
		return false
	}
	if isNumericOnlyText(out) && !hasNonQuantityLetter(src) {
		return true
	}
	return hasAnyLetter(out)
}

// quantityWordRunes 纯数量表达里允许出现的「非数字文字」：量级词、货币、常见单位、区间连接词。
//
// 判据只服务 cjkEchoWashedToSkeleton 的那一条放行（见上方注释），不参与任何其它判定，
// 因此它不是一份"业务词表"——刻意收得很窄：只收**不改变数量含义**的字，
// 任何带实义的修饰词（约/左右/以上/不足/每/多）都不在这里。
const quantityWordRunes = "万萬千亿億兆百十元块塊角分币幣美元港欧日人民币泰铢卢布韩越印尼盾" +
	"个個台件套人名位天年月日小时分鐘分钟秒公里千米米厘米毫米千克公斤斤吨噸升毫升度倍折至到"

// numericDominantLetterMax 「数字占主导」的源段最多允许几个字母。
// 实测样本：`45–80 万`=1、`约 20%`=1、`20 万左右`=3、`25–50 万 元`=2、`2026 年 3 月`=2。
// 取 6 是给「单位＋量级」留余量；长句源文（十几个汉字）远在这之上，不会误入豁免。
const numericDominantLetterMax = 6

// isNumericDominantSource 源段是不是「数字占主导」：有数字，且字母数不超过上限。
func isNumericDominantSource(src string) bool {
	hasDigit := false
	letters := 0
	for _, r := range src {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if unicode.IsLetter(r) {
			letters++
			if letters > numericDominantLetterMax {
				return false
			}
		}
	}
	return hasDigit
}

// isNumericCellShortLetterGarbage 数字格静默垃圾：源段数字占主导，译文却只剩 1–3 个字母、
// 一个数字都没有且整格很短（tv13 终轮 L150 `65–120 万` → `ו` 就是这一形态）。
//
// ★ 为什么必须单列一条：这类产物既不是空串（IsTranslationUsable 放行）、也不是骨架
// （有字母）、更不是指令回显，旧判据全放行，于是客户拿到一个看不出漏译的短字母格。
// 与数量豁免相反的方向——豁免救正确纯数字，本条拦"数字被吞只剩残字"。
// 射程收窄为数字主导源 ≤6 字母，长句含数字不在此判；数字还在的译文（20%、
// 450,000–800,000、0.45 מיליון）一律放行。
func isNumericCellShortLetterGarbage(src, out string) bool {
	if !isNumericDominantSource(src) {
		return false
	}
	core := numericGarbageStripper.Replace(out)
	core = strings.TrimSpace(core)
	if core == "" {
		return false // 空串交给 IsTranslationUsable 报，不在这里抢归因
	}
	for _, r := range core {
		if r >= '0' && r <= '9' {
			return false // 数字仍在 ⇒ 不是"被吞成残字"
		}
	}
	letters := 0
	for _, r := range core {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters >= 1 && letters <= 3 && len([]rune(core)) <= 6
}

// numericGarbageStripper 只剥标记类字符，避免把一个合法的短词误判成垃圾；
// 不剥普通标点，短到 ≤6 字符的窗口里标点本身就是异常信号。
var numericGarbageStripper = strings.NewReplacer(
	"<br>", "", "<br/>", "", "<BR>", "", "**", "", "`", "", "|", "",
)

// hasNonQuantityLetter 源段里有没有「量级/单位之外的字」（约/左右/本季度…）。
// 有 ⇒ 纯数值译文属于丢义，必须由译文把那个词带出来。
func hasNonQuantityLetter(src string) bool {
	for _, r := range src {
		if unicode.IsLetter(r) && !strings.ContainsRune(quantityWordRunes, r) {
			return true
		}
	}
	return false
}

// hasAnyLetter 译文里有没有任何一个字母（任意书写体系）。
// 与 hasLetterRun(out,2) 的差别只在"一个字母也算"：服务希伯来语单字母前缀（כ-）那一档。
func hasAnyLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// numericOnlyKeep 纯数值文本里允许出现的非数字字符（数值分隔符/货币符号/百分号/空白/正负号）。
// 注意**不含任何字母**：带字母的译文会由 hasLetterRun / hasAnyLetter 那两条放行，不必也不许走这条。
const numericOnlyKeep = ".,-–—－~～%‰+− \t¥$€£₪₽₩฿₫₺₴₦₹₱"

// isNumericOnlyText 译文是不是纯数值文本（有数字，且除 numericOnlyKeep 外没有任何字符）。
func isNumericOnlyText(s string) bool {
	hasDigit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if !strings.ContainsRune(numericOnlyKeep, r) {
			return false
		}
	}
	return hasDigit
}

// IsSkeletonForLang 判据 3″ 的"带品牌英文骨架"补强（2026-11-20 P0）。
//
// 为什么需要它：cjkEchoWashedToSkeleton 用 !hasLetterRun(out,2)，任何语言连续 2 个字母即放行；
// 现网样本 `Facebook / Instagram / TikTok ，，、；，。 = ` 里品牌英文有连续字母 ⇒ 被误判"可用"。
//
// ★ 骨架的跨语言通用信号＝**中文全角标点残留**：源文中文字被 StripChineseInNonZh 洗掉后，
//
//	全角标点（，。、；：…）原样留下，正常目标语译文绝不会用源语的全角标点。
//	这比"目标脚本占比"更可靠——拉丁目标（de/en）里品牌英文与目标脚本同形，占比判据会失效。
//
// 判据（先过前置，再按目标语种分两档）：
//
//	前置：源文有可译文字（非 ASCII 字母）+ out 非空 + 目标语言已知；
//	拉丁目标：中文全角标点残留 ≥2 即判骨架（正常拉丁译文用半角标点）；
//	非拉丁目标：目标脚本字母占比 < 0.15 且（有全角标点残留 或 有数字）即判骨架。
//
// 语言无关：任意目标语同一套口径；未知语言（want=Other）fail-soft 放行。
const skeletonTargetMinShare = 0.15

// cjkFullWidthPunct 中文全角标点集合（源文洗掉汉字后残留的骨架指纹）。
// 不含半角 ,.;:!? —— 那些是正常目标语译文的合法标点，不能当骨架证据。
const cjkFullWidthPunct = "，。、；：？！（）《》「」『』【】—…·“”‘’"

// countCJKFullWidthPunct 统计 s 里中文全角标点的个数。
// 参数 s：待判文本（写回前的译文 out）；返回：落在 cjkFullWidthPunct 集合里的字符个数。
// 用途：骨架判据的跨语言信号——正常目标语译文不会用源语全角标点。
func countCJKFullWidthPunct(s string) int {
	n := 0
	for _, r := range s {
		if strings.ContainsRune(cjkFullWidthPunct, r) {
			n++
		}
	}
	return n
}

// IsSkeletonForLang 判"带品牌英文的骨架半截译文"是否不可用（P0，2026-11-20）。
// 参数：src=源文（中文为主）、out=后处理过的候选译文、lang=目标语言码。
// 返回：true=判骨架不可用（走补译/救援），false=正常译文放行。
// 口径分两档：拉丁目标靠中文全角标点残留≥2；非拉丁目标靠"目标脚本占比不足+骨架证据"。
// 上方长注释含完整推导与误杀边界，本函数由 fileTranslationUsable 调用。
func IsSkeletonForLang(src, out, lang string) bool {
	return isSkeletonForLangCore(src, out, lang, func() bool { return isCorrectNumericDelivery(src, out) })
}

// isSkeletonForLangWithClaims 带认领回执的骨架判据（引擎采纳链用）。
func isSkeletonForLangWithClaims(ctx context.Context, src, out, lang string, resolver numberclaim.Resolver) bool {
	return isSkeletonForLangCore(src, out, lang, func() bool {
		return isCorrectNumericDeliveryWithClaims(ctx, src, out, lang, resolver)
	})
}

// isSkeletonForLangCore 判据体：numericOK 是纯数量表达豁免的唯一注入点。
func isSkeletonForLangCore(src, out, lang string, numericOK func() bool) bool {
	if !sourceHasTranslatableLetters(src) {
		return false
	}
	// ★ 2026-11-22 tv12：纯数量表达的正确换算译文（如 `65–120 万`→`650,000–1,200,000`）
	//   没有目标语字母、却有数字 ⇒ 旧逻辑按"中文被洗成数字骨架"拒收，把正确译文丢了。
	//   与 §15.4 的 cjkEchoWashedToSkeleton 共用同一把尺子（数字守恒＋源段数字占主导），
	//   不对长句/丢量级/丢数字放行——反向对照见 quantity_delivery_gate_test.go。
	if numericOK != nil && numericOK() {
		return false
	}
	want := textscript.LangToScript(lang)
	if want == textscript.Other {
		return false // 未知语言不判（fail-soft）
	}
	o := strings.TrimSpace(out)
	if o == "" {
		return false // 空串由判据 1 管
	}
	fullPunct := countCJKFullWidthPunct(o)
	// 拉丁目标：品牌英文与目标同脚本，占比判据失效，靠全角标点残留判定。
	if want == textscript.Latin {
		return fullPunct >= 2
	}
	// 非拉丁目标：目标脚本字母占比不足 + 骨架证据（全角标点或数字）。
	// maxForeignShare 传 1.0：外来脚本拦截交给 P2 的 gate，本判据只管"目标占比不足"。
	if textscript.TargetConsistency(o, want, skeletonTargetMinShare, 1.0) {
		return false // 目标占比达标 ⇒ 不是骨架
	}
	hasDigit := false
	for _, r := range o {
		if unicode.IsDigit(r) {
			hasDigit = true
			break
		}
	}
	return fullPunct >= 2 || hasDigit
}

// hasLetterRun 译文里是否存在至少 n 个**连续字母**（任何书写系统：拉丁/西里尔/假名/谚文/阿拉伯…）。
// 用 unicode.IsLetter 而不是 [A-Za-z]：西里尔/泰文/阿拉伯等目标语的正常译文同样要能放行。
func hasLetterRun(s string, n int) bool {
	if n <= 0 {
		return true
	}
	run := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			run++
			if run >= n {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}

// hasInstructionEcho 「内部指令泄漏进交付物」的结构指纹：源文本身不含 '<'，
// 候选译文却凭空出现 '<'（实测形态：`<Only output the final translated text,
// enclosed entirely within  and nothing else>`）。
//
// 成因：翻译 prompt 用 <t>…</t> 作输出契约标签，模型违约时把「剥掉标签的指令正文」
// 一起吐回来。postprocess.stripPseudoTags 会拆掉伪标签，但拆完剩下的正是这种
// 「尖括号里包着一整句英文指令」的文本，且这类串不会被后续任何中文清洗链拦住。
//
// ★ 为什么用结构规则而**不是**指令短语黑名单（已实测踩过，别再改回去）：
//   - 本工单文档正文第 259 行本来就是一行讲「只输出译文」的表格说明，
//     按 "only output"/"只输出" 之类短语匹配会把**正常正文**误杀成未译出；
//   - 短语黑名单随目标语言数量线性膨胀（12 语种 × 多模型措辞），永远补不全；
//   - 结构不变量与措辞无关：合法译文不会凭空引入源文里不存在的尖括号。
//     代价是「源文无 < 而译文写成了 a < b」这类极少见译法会被判不可用而走补漏重试，
//     这是可接受的偏保守方向（宁可重试也不交付可疑串）。
func hasInstructionEcho(src, out string) bool {
	return !strings.Contains(src, "<") && strings.Contains(out, "<")
}

// hasLengthExplosion ★ F-38 第 5 判据「短格长度爆炸」的结构指纹（2026-09-25 批 D）。
//
// 实测形态：xlsx 表格 6 字单元格「产品方案书」被上游吐回 2100 字符的整封英文邮件
// （疑似供应商侧缓存/解码串扰，账本已留字节级复现样本）。前四判据对此全放行：
// 非空、非失败占位、与源文不同文、不含凭空尖括号——脏串直接写进交付物。
//
// 判据：只对**短源文格**生效（src ≤ shortGuardMaxSrcRunes，默认 12 rune），
// 译文 rune 数超过 max(ratio×src, floor) 且封顶 absCap 即判爆炸（默认 8× / 下限 80 / 上限 300）。
// 为什么限定短格：长段落翻译（尤其中→德/俄等长语系）长度比天然偏高，全文生效会误杀；
// 而「缩写展开」这类合法短译（AWS→亚马逊云科技）在 80 rune 下限内几乎不可能被拦。
// 阈值全部 env 可配（保守默认，宁可多走一次补漏重试，不静默交付可疑串）。
// IsLengthExplosion 导出「短格译文长度爆炸」这一档的判据（与内部写入点判定同一把尺子，不另立第二把）。
// 为什么需要导出：调用方要分得开**回落原文的成因**——
// 「上游压根没吐」（族一，重拨无用）／「被 max_tokens 截空」（族三，抬预算可救）／
// 「吐出一整封邮件那样的污染串」（族三，必须**单独重拨**而不是回同一批里再赌一次）。
// 三种成因的补救动作不一样，混成一味就会出现"该重拨的没重拨、不该重拨的白烧一万次"。
func IsLengthExplosion(src, out string) bool { return hasLengthExplosion(src, out) }

// hasLengthExplosion 「短格长度爆炸」判据本体（导出壳 IsLengthExplosion 之外，包内一律调这一个）。
// 参数：src=原文，out=候选译文；返回是否"短原文换来远超上限的输出"。
// 只在原文很短（≤shortGuardMaxSrcRunes）时启用：长段落本来就会出现译文比原文长的正常形态，
// 拿同一比例去判会把整篇合法译文误杀——这一档专治"6 个字的单元格吐出一整封邮件"。
func hasLengthExplosion(src, out string) bool {
	sr := []rune(strings.TrimSpace(src))
	if len(sr) == 0 || len(sr) > shortGuardMaxSrcRunes() {
		return false // 长段落/空源文不适用本判据（交既有链处理）
	}
	return len([]rune(strings.TrimSpace(out))) > shortGuardLimit(len(sr))
}

// shortGuardLimit 短格译文长度上限：min(max(ratio×srcRunes, floor), absCap)。
// 三段式的用意：ratio 管「随源文缩放」、floor 给极短格留足展开空间（1 字段落译成一句长句合法）、
// absCap 兜底——即使阈值被调大，短格也绝不允许出现「数三百倍」的邮件级长串。
func shortGuardLimit(srcRunes int) int {
	n := shortGuardRatio() * srcRunes
	if f := shortGuardFloor(); n < f {
		n = f
	}
	if c := shortGuardAbsCap(); n > c {
		n = c
	}
	return n
}

// guardEnvInt 读取守卫阈值的 env 整数项：空/非法/非正一律回退默认，防止误配置把闸门关死。
func guardEnvInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// 以下四个阈值函数单独抽出是为了让单测可用 t.Setenv 精确验证「env 可配」这条约定。
// shortGuardMaxSrcRunes 短文本判定的「源文够短」阈值（ runes ）：源文不超过该长度即按短单口径走比率护栏。
func shortGuardMaxSrcRunes() int { return guardEnvInt("LC_GUARD_SHORT_MAX_SRC_RUNES", 12) }

// shortGuardRatio 短文本长度膨胀比率上限：译文长度超过源文该倍数即判为可疑（长文本另有绝对上限）。
func shortGuardRatio() int { return guardEnvInt("LC_GUARD_SHORT_RATIO", 8) }

// shortGuardFloor 比率护栏的豁免下限（runes）：源文本就短于此值时比率天然虚高，不看比率、只看绝对上限。
func shortGuardFloor() int { return guardEnvInt("LC_GUARD_SHORT_FLOOR_RUNES", 80) }

// shortGuardAbsCap 短文本绝对长度上限（runes）：译文超过该绝对长度直接判爆，兜住比率法漏掉的中等长度源文。
func shortGuardAbsCap() int { return guardEnvInt("LC_GUARD_SHORT_ABS_CAP_RUNES", 300) }

// LengthExplosionInfo 供日志/告警用的长度比描述（provider/model 由调用侧补齐）。
// 命中 hasLengthExplosion 的槽位调用它，把「源 r 字 → 译 r 字（倍数 x，上限 y）」写成一行可聚合的哨兵字段。
func LengthExplosionInfo(src, out string) string {
	sr := len([]rune(strings.TrimSpace(src)))
	or := len([]rune(strings.TrimSpace(out)))
	ratio := 0.0
	if sr > 0 {
		ratio = float64(or) / float64(sr)
	}
	return fmt.Sprintf("src_runes=%d out_runes=%d ratio=%.1f limit=%d", sr, or, ratio, shortGuardLimit(sr))
}

// collectKBPass 汇总 KB 第一遍逐段直配的并行结果，决定「算命中并写入」还是「进模型补漏队列」。
// 参数：texts=有序源文段；kbHitIdx[i]=该段 KB 调用是否返回了内容；kbVal[i]=候选译文；
// preFilledSeg=「已预填交付、不进上游」的段（S8 敏感拦截段 ∪ 无需翻译段，见 HandleFile 的
// preFilled）——这些段既不算命中也不进补漏。
// 返回 accepted（可用命中的段号）与 needModelIdx（需送模型的段号，保持提取顺序）。
//
// ★ 判定必须走 IsTranslationUsable，**不能只判非空**：KB 脏行（源文=译文）会把源文
// 当译文命中，一旦写进 langTranslations，硬闸「按键存在判定是否译出」就永久跳过该段
// ——不重试、不计 untranslated、不告警（详见本文件头）。此处即使上游 goroutine 已判过
// 也再判一次：写入点与命中点分离（并行）时，以**写入前**的判定为准。
func collectKBPass(texts []string, kbHitIdx []bool, kbVal []string, preFilledSeg map[string]bool, usable func(src, out string) bool) (accepted []int, needModelIdx []int) {
	for i := range texts {
		if i < len(kbHitIdx) && kbHitIdx[i] && i < len(kbVal) && usable(texts[i], kbVal[i]) {
			accepted = append(accepted, i)
			continue
		}
		if preFilledSeg[texts[i]] {
			continue // ★ 已预填（S8 占位 / 无需翻译的原文），不入模型补漏
		}
		needModelIdx = append(needModelIdx, i)
	}
	return accepted, needModelIdx
}

// missingSegments 按提取顺序返回该语言**尚未有可交付译文**的源文段。
// 与 IsTranslationUsable 配对使用：不可用译文一律不写入 ⇒ 「键存在」严格等价于「已译出」，
// 于是硬闸重试、untranslated 计数与未译段清单三者共用同一份真相（P0 整改的落点）。
func missingSegments(texts []string, tr map[string]string) []string {
	missing := []string{}
	for _, t := range texts {
		if _, ok := tr[t]; !ok {
			missing = append(missing, t)
		}
	}
	return missing
}

// ============ 2026-10-17 第二批：非语言段与「谈论词条本身」两类脏译文的判据 ============
// 工单 T20261017234421W7H（交易看板截图 · pro · restore · en）实测交付物：64 段里 24 段是模型噪声——
// 数字/货币/日期/时间行被整排译成 "and"（`0`/`0.00`/`4716`/`¥1003.00`/`09-17 09:40:33`…），
// 符号行 `<` 被译成一整句英文方法论，`manual` 被译成
// 「The original term "manual" remains unchanged in the translation.」这类**谈论这个词本身**的
// 解释句，`manua` 被译成 `` ` and ` ``。这些串全部通过了旧判据（非空、与源文不同、无尖括号、
// 长度不爆炸）——旧判据只问「像不像一份译文」，没问「这一段**本来需不需要翻译**」
// 「译文的信息量是不是比源段还少」。故新增三条**结构**判据（不引入任何短语黑名单，措辞无关）：
//  ① nonLinguisticMustStayVerbatim —— 不需要翻译的段只能原样交付；
//  ② degenerateToFunctionWord        —— 源段是实义词，译文却整体退化成一个孤立功能词；
//  ③ quotedVerbatimSourceExplained   —— 译文把源段逐字引号引用再另起一句解释。
// 与 ① 配对的是文件主链的**预填**（identitySegments）：那些段根本不进上游，也不计未译出。
// ============================================================================

// isLoneKana 单个假名（含半角片假名）——OCR 把开关/图标误识成假名的典型形态。
// 与 ocr_translate_image.py 的 _is_lone_nonascii 是同一现网实证（绿色开关被读成 `の`）；
// 文件链在这里就把它按原文预填，既不再送模型，也不会在图片回填时被重画。
func isLoneKana(s string) bool {
	r := []rune(strings.TrimSpace(s))
	if len(r) != 1 {
		return false
	}
	// 书写体系判据只有一份实现（internal/textscript）：区间不再在本文件手抄，
	// 扩展区/半角形式/Common 字符（ー・々…）的统一口径都在那个包里。
	// ★ 这条判据**不带文档画像**（主方案 §10.2 定稿）：画像在 fileproc、判据在 engine，
	//   穿透四层只为一件事不值得；"开关被误识成の"由 OCR 清洗层的语言无关腿收口。
	return textscript.Of(r[0]).Kana()
}

// isCodeLikeSegment 代码/编号类短段：股票代码（002584.SZ）、策略标识（N_shape/dragon_return/fac_1）、
// 版本号/编号（v1.2、A-1）以及 2~4 位大写字母代码（SZ/SH/USD/ROX）。
// 判据取向：只收「无空格、仅字母数字与 _/. 、且带数字或分隔符」的形状；
// 刻意不收连字符/斜杠：`line-00` 这类「单词+编号」仍按正文送翻，避免把正常行误判成代码。
// manual/dragon/Hello 这类普通单词不带数字或分隔符，仍按正常文本送翻（不误伤）。
func isCodeLikeSegment(s string) bool {
	t := strings.TrimSpace(s)
	r := []rune(t)
	if len(r) == 0 || len(r) > 32 {
		return false
	}
	hasDigit, hasSep, hasLetter := false, false, false
	for _, c := range r {
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			hasLetter = true
		case c == '_' || c == '.':
			hasSep = true
		default:
			return false
		}
	}
	if !hasLetter && !hasDigit {
		return false // 纯分隔符不是编号（交给 IsSymbolOnlyLine 那一档）
	}
	// 纯字母（含 AI/AWS/USD/ROX 这类短缩写）不在这里判代码：缩写本身可能就是有意义的
	// 文件名/正文（AWS→亚马逊云科技 是正译），必须继续送翻；只有带数字/分隔符的编号才预填。
	return hasDigit || hasSep
}

// segmentNeedsTranslation 判定「这一段是否需要模型翻译」——按**字符类别**判，不按词表判。
// 含「非 ASCII 字母」（汉/假名/西里尔/阿拉伯/泰文…）或「≥2 连排 ASCII 字母」⇒ 需要翻译；
// 其余（纯数字、货币、日期时间、标点、单字母、符号、代码/编号、单假名）⇒ 不需要。
// 为什么按类别切：「0」「¥1003.00」「09-17 09:40:33」在任何语言里都是同一串字符，
// 模型对它们的输出只可能是幻觉（本工单里整排变成 "and"），回落原文才是正确交付。
// ★ 本函数有**两个消费者**，必须同源：IsTranslationUsable 的第 6 判据（拒绝模型噪声）
//
//	与文件主链的预填交付（NeedsIdentityDelivery，让这些段根本不进上游）。
func segmentNeedsTranslation(src string) bool {
	// ★ 2026-10-21 UAT 收口 M9：先把「整行根本不是文字」这一档显式挡掉，判据收在
	//   `symbol_lines.go` 的唯一一把尺子上（IsSymbolOnlyLine：任何书写体系的字母都没有）。
	//   与下面按字符类别扫的结果等价（无字母 ⇒ 不会命中任何一个 true 分支），这样写是为了：
	//     ① 让共享常量表（graphicSymbolRunes/contentSymbolRunes）有一个真正的消费点，
	//        Python 侧的回填门与它同源，而不是各写一份「什么算符号」；
	//     ② 给未来加「图形符号整行剔除」的调用方一个可读的入口，不必再自己数码位。
	//   反证：把这一行改成 `if false` 必须**没有**任何既有断言变红（行为等价），
	//   而新增的符号表等值锁与回填门静态锁仍各自红在它该红的地方。
	if IsSymbolOnlyLine(src) {
		return false
	}
	// ★ 2026-10-26 用户令：无实义词的极短段原样贴回。单假名（OCR 开关误识别）与
	//   代码/编号（股票代码、策略标识、版本号、2~4 位大写短码）都不该烧模型调用，
	//   更不该因为模型回吐 `<target>…` 而进入硬闸重试链。
	if isLoneKana(src) || isCodeLikeSegment(src) {
		return false
	}
	asciiRun := 0
	for _, r := range strings.TrimSpace(src) {
		switch {
		case r > unicode.MaxASCII:
			if unicode.IsLetter(r) {
				return true
			}
			asciiRun = 0
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			asciiRun++
			if asciiRun >= 2 {
				return true
			}
		default:
			asciiRun = 0
		}
	}
	return false
}

// NeedsIdentityDelivery 「这一段的交付形态就是原文本身」（数字/货币/日期/时间/符号/单字母）。
// 文件主链据此预填原文（见 identitySegments）：这些段不送上游、不进补漏、不计未译出。
func NeedsIdentityDelivery(src string) bool { return !segmentNeedsTranslation(src) }

// nonLinguisticMustStayVerbatim 判据 ①：不需要翻译的段，交付值只能是它自己（折叠空白后等值）。
// 为什么方向是「回落原文」而不是「丢弃该段」：这些段本身就是要交付的内容
// （金额、时间戳、代码），原文才是唯一正确形态；丢段会让成品缺格。
func nonLinguisticMustStayVerbatim(src, out string) bool {
	if segmentNeedsTranslation(src) {
		return false
	}
	return normalizeForCompare(src) != normalizeForCompare(out)
}

// functionWordNoise 封闭的功能词清单（冠词/连词/介词/系动词 + 各目标语最常见的连接词）。
// 只服务判据 ②「源段有实义，译文却整体退化成一个连接词」这一种形态，不参与任何其它判据——
// 因此它不是本项目明确否掉的那类「短语黑名单」（后者随目标语言与模型措辞线性膨胀、永远补不全）。
// ★ 刻意不收**假名**（の/は/が…）：单假名段在 OCR 里几乎只来自图标/开关误识（本工单的 `の`
//
//	就被译成 "and"），收进来等于给这一类噪声发通行证。
var functionWordNoise = map[string]bool{
	// 英语
	"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "to": true,
	"in": true, "on": true, "at": true, "by": true, "for": true, "with": true, "as": true,
	"is": true, "are": true, "was": true, "were": true, "be": true, "been": true, "it": true,
	"this": true, "that": true, "there": true, "here": true, "but": true, "so": true, "if": true,
	"not": true, "no": true, "yes": true, "from": true,
	// 西/葡/法/意/德
	"y": true, "e": true, "o": true, "de": true, "del": true, "la": true, "el": true, "los": true,
	"las": true, "un": true, "una": true, "en": true, "con": true, "por": true, "para": true,
	"es": true, "son": true, "et": true, "ou": true, "le": true, "les": true, "des": true,
	"du": true, "avec": true, "est": true, "sont": true, "und": true, "oder": true, "der": true,
	"die": true, "das": true, "ein": true, "eine": true, "von": true, "zu": true, "im": true,
	"mit": true, "für": true, "ist": true, "sind": true, "di": true, "il": true,
	// 俄/阿/泰/越/印尼
	"и": true, "или": true, "в": true, "во": true, "на": true, "с": true, "со": true,
	"و": true, "في": true, "من": true, "على": true,
	"และ": true, "หรือ": true, "và": true, "hoặc": true, "của": true,
	"dan": true, "atau": true, "yang": true,
	// 韩（助词）
	"과": true, "와": true, "의": true, "은": true, "는": true,
	// ★ 2026-11-22 真值验收 tv8 的 L150：`65–120 万<br>` 被交付成单个希伯来字母 `ו`（"and"）。
	//   旧表只有阿拉伯语的 `و`（U+0648），**希伯来语的 ו（U+05D5）不在其中**——两个字面几乎同形，
	//   于是这条整格丢数字的坏译被判「可用」直接进了成品（`ctxRetryProblem` 虽判出数字缺失，
	//   但重译失败时按设计保留旧译 ⇒ 客户看到的是一个孤零零的连接词）。
	//   只收**单字母前缀**（ו/ב/ל/ה/מ/ש/כ = and/in/to/the/from/that/as）：
	//   它们在任何多字实义源段上都不可能是合格译文；多字母虚词（רק/גם/של…）刻意不收——
	//   那些在短段上是正译（如「仅」→ רק），收进来会误杀。
	"ו": true, "ב": true, "ל": true, "ה": true, "מ": true, "ש": true, "כ": true,
	// 中
	"和": true, "与": true, "及": true, "的": true, "是": true, "在": true, "有": true,
	"也": true, "而": true, "就": true, "都": true, "或": true, "并": true, "则": true,
}

// trimDecor 剥掉字符串两端的装饰字符（引号/反引号/括号/标点/空白）。
// 模型常把孤立的词包装成 “ ` and ` “、`"and"` 这类形态，判据要按**内容**判而非按包装判。
func trimDecor(s string) string {
	return strings.Trim(s, "`*_\"'“”‘’()[]{}<>,.;:!?—-–—…·、。，；：！？（）【】「」『』 \t\n\u3000")
}

// bareFunctionWord 译文（去装饰后）是不是一个孤立功能词（"and"/"the"/"和"…）；是则回该词，否则回空。
func bareFunctionWord(out string) string {
	s := trimDecor(out)
	if s == "" || strings.ContainsAny(s, " \t\n") {
		return ""
	}
	if functionWordNoise[strings.ToLower(s)] {
		return s
	}
	return ""
}

// degenerateToFunctionWord 判据 ②：源段是实义词（见 segmentNeedsTranslation），
// 译文却整体退化成一个孤立功能词（实测 `manua` → “ ` and ` “、"0" → "and"、"の" → "and"）。
// 结构不变量：源段有实义而译文只剩一个连接词 ⇒ 信息量比源段还少，不可能是翻译，
// 只能是模型对「无上下文短串」的兜底噪声。
// ★ 放行条件（防误杀正译）：**源段本身就是功能词**时不做本判据——"和"→"and"、"and"→"y" 是正译。
func degenerateToFunctionWord(src, out string) bool {
	if bareFunctionWord(out) == "" {
		return false
	}
	if !segmentNeedsTranslation(src) {
		return false // 非语言段走判据 ①（那里要求原样交付，比本判据更严）
	}
	return !functionWordNoise[strings.ToLower(trimDecor(src))]
}

// quotePairs 译文里「把源段逐字引号引用」的引号对（中西文各一套）。
var quotePairs = [][2]string{
	{`"`, `"`}, {"“", "”"}, {`'`, `'`}, {"‘", "’"}, {"「", "」"}, {"『", "』"}, {"《", "》"},
}

// quotedVerbatimSourceExplained 判据 ③：模型不翻译、而是**谈论这一段**。
// 实测形态：源段 `manual` → `manual  \nThe original term "manual" remains unchanged in the
// translation.`（把源段逐字引起来，再用一整句解释它）。
// 结构不变量：合法译文不会「引号 + 源段逐字 + 引号」之后还挂着一整句话——出现即是在解释词条本身。
// 判据刻意只认「译文里**逐字**出现被引号包裹的源段」；源段被改写后再解释（旁白式）由对话侧
// 的清洗链负责，本函数不猜，宁可漏判。
func quotedVerbatimSourceExplained(src, out string) bool {
	s := strings.TrimSpace(src)
	if s == "" {
		return false
	}
	for _, q := range quotePairs {
		if !strings.Contains(out, q[0]) {
			continue
		}
		span := q[0] + s + q[1]
		i := strings.Index(out, span)
		if i < 0 {
			continue
		}
		if letterishCount(out[:i]+out[i+len(span):]) >= quotedExplainMinLetters {
			return true
		}
	}
	return false
}

// quotedExplainMinLetters 「引号外的解释句」判定阈值（字母/数字字符数）。
// 用字符数而不是词数：中文没有空格，按词数会把中文解释句判成 1 个词（漏判）；
// 而 8 对「The original term remains unchanged in the translation.」这类英文解释句绰绰有余，
// 对「引号里就是源文、引号外空无一物」的极简包装（`"manual"`）则不会触发。
const quotedExplainMinLetters = 8

// letterishCount 统计「字母或数字」字符数（任何文字系统都算）。
func letterishCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// ============ 2026-10-21（UAT 收口 M1）：拒译/答非所问的判据 ============
// 现网实证（发布前 E2E UAT 20261020，工单 07M5/07M4）：模型对整份文件只回一句
// "I am unable to provide the translation you requested"，旧八类判据逐条放行
// （非空、与源文不同文、不含凭空尖括号、长度不爆炸、源文是语言段、译文不是功能词、
// 也没有引号引用源文）⇒ 这句回绝同时进了**译文正文**与**产物文件名**（五件交付物同名）。
//
// 判据取向与 hasInstructionEcho 一致：**结构不变量优先，词表只作第一道快筛**——合法译文
// 不会在源文完全没有"翻译"字样的情况下，同时出现【回绝措辞】与【翻译二字】。
//
//	① paired 结构：译文含回绝措辞 且 含"翻译/translat" 且 **源文两者都没有**；
//	② n-gram 兜底：译文很短（≤260 rune）且 ≥60% 的 4-gram 落在回绝语料里，
//	   专治回绝话术换措辞（"I'm sorry, but I can't help with that translation"）。
//
// ★ 反向保护（防误杀正译）：源文自己就含回绝措辞或"翻译"字样时一律不判——本仓自己的
// 产品文档（"翻译服务不可用时…"）会被译成含 translat 的正常句子，不能当回绝拦掉。
var refusalPhrases = []string{
	// 英语：回绝某件事的固定说法（不收单独的 "sorry"——正常译文里出现它太常见）
	"unable to provide", "cannot provide", "can't provide", "not able to provide",
	"unable to translate", "cannot translate", "can't translate", "not able to translate",
	"unable to assist", "cannot assist", "can't assist", "not able to assist",
	"unable to comply", "cannot comply", "can't comply",
	"as an ai language model", "as a language model",
	"i'm sorry, but", "i am sorry, but", "i apologize, but",
	// 中文：回绝/推脱的成对说法（不收裸"无法/抱歉"——它们在正常正文里太常见）
	"无法提供", "不能提供", "无法翻译", "不能翻译", "无法完成", "不能完成",
	"无法协助", "不能协助", "抱歉，", "很抱歉，", "对不起，",
}

// refusalTaskWords 判定"这段文本在谈翻译这件事"的词根。用词根而不是整词，
// 让 translate/translation/translating/translations 只需要一条。
var refusalTaskWords = []string{"translat", "翻译", "翻訳", "번역", "перевод", "traducc", "traduc", "übersetz", "ترجم"}

// refusalCanonicalCorpus 回绝话术的**极窄**语料（只用来算字符 4-gram 覆盖率，
// 不做逐句匹配）。每条都是现网/常见模型真实回绝的形态，改动这一份要同步看
// TestIsTranslationUsableRejectsRefusalResidue 的正反腿。
var refusalCanonicalCorpus = []string{
	"i am unable to provide the translation you requested",
	"i am unable to provide a translation for this content",
	"i cannot provide a translation of this content",
	"i cannot translate this text",
	"i can't translate this text",
	"i'm sorry, but i cannot help with that translation",
	"i'm sorry, but i can't help with that translation",
	"as an ai language model, i cannot translate this content",
	"抱歉，我无法提供您要求的翻译",
	"很抱歉，我无法完成这个翻译",
	"无法提供这段文字的翻译",
}

// refusalGramSet 回绝语料的字符 4-gram 集合（包级初始化一次；语料是常量，无并发写）。
var refusalGramSet = buildRefusalGramSet()

// buildRefusalGramSet 把回绝语料拆成 4-gram 集合。用 rune 而不是 byte：
// 中文一字 3 字节，按字节切片会把一个汉字劈成两半，覆盖率读数失去意义。
func buildRefusalGramSet() map[string]bool {
	set := map[string]bool{}
	for _, line := range refusalCanonicalCorpus {
		r := []rune(strings.ToLower(normalizeForCompare(line)))
		for i := 0; i+refusalGramN <= len(r); i++ {
			set[string(r[i:i+refusalGramN])] = true
		}
	}
	return set
}

// refusalGramN 字符 n-gram 的长度。取 4：比 3 少误伤、比 5 更耐措辞微调。
const refusalGramN = 4

// deliveryTranslations 交付面最后一道同名清洗：把任何一段值里的**模型回绝整句**剥掉。
// 参数 langTr=原文段 → 该语言译文。返回一份新 map（不改写入侧那份）。
//
// ★ 为什么在采纳判据之外还要这一道（2026-10-26 用户裁决八-3b：
//
//	「风控拒译——改不拒绝，但**文档第一页和文件名写名请慎重核对**，我们不负责任」）：
//	交付面有四个口都会吐出这一句——正文/首页首行（.md 第一段）、xlsx 单元格、
//	docx/PDF 首页、产物文件名。现网 M1 那一次的形态是**五件交付物同名**
//	`I am unable to provide the translation you requested_en.*`：一处没拦就是整批成品都带着它。
//	采纳判据（refusalResidue）在第一道拦，这里按同一把尺子**逐句**再核一次——
//	取向是"宁可多剥一句，不许把回绝话交给客户"，但**剥不掉就按原文交付、绝不留白**。
//	误杀风险由源文豁免守住：客户自己的文档里就在谈"无法提供翻译服务"时，
//	那句照译是合法正文（refusalResidue 已按该段原文判过一次，同一豁免条件在这里照用）。
//
// normalizeImageTranslations 图片件「单行源文 → 单行译文」收敛（★ 2026-10-29 用户实证）。
//
// 现网形态：某段源文是单行 `manual`，模型回了 `"manual  \nManual"`，原位回填把两行画进
// **同一个框** ⇒ 客户看到同一个词翻了两遍（"manual / Manual"），.md 里也成了两行。
// 图片件每个框按构造就是**一行**，所以对单行源文做收敛：
//
//	· 各行去空白后忽略大小写相同（回声/重复）⇒ 只留最后一行（模型通常把译文放在后面）；
//	· 其余多行 ⇒ 用单个空格连接成一行（换行在这里没有语义，只有"画进一个框"的后果）；
//	· 去空白后为空 ⇒ 原样返回（交给下游的占位符/原文回落判据，不在这里造空串）。
//
// 多行源文（扫描件 PDF 的段落）**不动**——那里的换行是源文自己的结构。
// 只在图片链调用（`HandleFile` 的 image 分支），别搬到通用交付路径：
// docx/xlsx 的段级换行有各自的回写语义。
func normalizeImageTranslations(tr map[string]string) map[string]string {
	if len(tr) == 0 {
		return tr
	}
	out := make(map[string]string, len(tr))
	for src, v := range tr {
		if strings.Contains(src, "\n") {
			out[src] = v
			continue
		}
		lines := strings.Split(v, "\n")
		kept := make([]string, 0, len(lines))
		for _, ln := range lines {
			if s := strings.TrimSpace(ln); s != "" {
				kept = append(kept, s)
			}
		}
		switch {
		case len(kept) == 0:
			out[src] = v
		case len(kept) == 1:
			out[src] = kept[0]
		case sameFoldAll(kept):
			out[src] = kept[len(kept)-1]
		default:
			out[src] = strings.Join(kept, " ")
		}
	}
	return out
}

// sameFoldAll 各行忽略大小写是否完全相同（`manual`／`Manual` 这种回声-译文双行）。
func sameFoldAll(lines []string) bool {
	for i := 1; i < len(lines); i++ {
		if !strings.EqualFold(lines[0], lines[i]) {
			return false
		}
	}
	return true
}

// deterministicNumericDelivery 数量格的确定性交付：源段数字占主导且能算出绝对值时，
// 直接按 gate.NumberExpectations 的结果生成「原分隔符 + 绝对值」形态，不走模型。
//
// ★ 2026-11-22 tv13 三轮实证：模型对同一格会给出 `65–120 万`（回落）、`65–120 מיליון`
// （量级错 100 倍）、`ו`（静默残字）三种形态，判据修完仍挡不住上游漂移。金额格是
// 确定性换算，不该赌模型；这里在交付面直接按源文算绝对值，数字不过闸/残字一律不出现。
// 射程只到数字主导源（≤6 字母）且有 mult≠1 的量级词；百分比、年份、长句一律不适用。
func deterministicNumericDelivery(src string) string {
	if !isNumericDominantSource(src) {
		return ""
	}
	exps := gate.NumberExpectations(src)
	if len(exps) == 0 {
		return ""
	}
	vals := make([]string, 0, len(exps))
	for _, e := range exps {
		vals = append(vals, formatNumberWithCommas(e.Value))
	}
	idx := 0
	var sb strings.Builder
	rs := []rune(src)
	for i := 0; i < len(rs); {
		r := rs[i]
		if r >= '0' && r <= '9' {
			// 整段十进制字面量（含千分位）按一个期望值替换
			j := i
			for j < len(rs) && ((rs[j] >= '0' && rs[j] <= '9') || rs[j] == ',' || rs[j] == '.') {
				j++
			}
			if idx < len(vals) {
				sb.WriteString(vals[idx])
				idx++
			} else {
				sb.WriteString(string(rs[i:j]))
			}
			i = j
			continue
		}
		if r > unicode.MaxASCII && unicode.IsLetter(r) {
			i++ // 源语量级/单位词不进目标语产物（<br> 这类 ASCII 标签原样保留）
			continue
		}
		sb.WriteRune(r)
		i++
	}
	// 源语量级词被剥掉后留下的空格一并收掉（`3,000,000 +` → `3,000,000+`）；
	// 绝对值形态本身不需要空格，ASCII 标签与区间连接号都保留。
	out := strings.ReplaceAll(sb.String(), " ", "")
	out = strings.TrimRight(out, " /")
	return out
}

// formatNumberWithCommas 把整数形态浮点数格式化为千分位字符串，保留负号且不引入小数位。
func formatNumberWithCommas(v float64) string {
	s := strconv.FormatFloat(v, 'f', 0, 64)
	if len(s) <= 3 {
		return s
	}
	neg := ""
	if s[0] == '-' {
		neg, s = "-", s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return neg + s
}

// deliveryTranslations 交付前统一过一遍回绝话术剥离（采纳判据之外的第二道，口径见 stripRefusalSentences）。
func deliveryTranslations(lc string, langTr map[string]string) map[string]string {
	if len(langTr) == 0 {
		return langTr
	}
	// 回绝话术那一档与目标语言无关，先逐段剥；标识符那一档要看「交付给谁」，放在后面。
	out := make(map[string]string, len(langTr))
	for src, v := range langTr {
		// 金额/量级格先走确定性换算，模型那一版只作兜底不可用时的参考；
		// 这一支直接产出绝对值，量级漂移与短字母残字都进不了交付物。
		if det := deterministicNumericDelivery(src); det != "" {
			if det != v {
				// 只在模型产物与确定性换算不一致时出声：这正是量级漂移/残字被拦下的现场读数。
				observability.Info(context.Background(), "金额格按确定性换算交付", "src_chars", len([]rune(src)))
			}
			out[src] = det
			continue
		}
		cleaned := stripTrailingSymbolGarbage(stripRefusalSentences(src, v))
		// ★ 2026-11-22 tv13 终轮 L150：采纳判据在写入前判过，但交付前的剥尾巴/
		//   回拒绝话术是**第二道改写**，能把一个本来可用的译文改成短字母残片。
		//   这里在最后一道交付面上再问一次"数字格是不是被吞成残字"：
		//   剥后垃圾但原文可用 ⇒ 回退未剥版本；连原文也是垃圾 ⇒ 回落源文并进未译出清单。
		if isNumericCellShortLetterGarbage(src, cleaned) {
			if !isNumericCellShortLetterGarbage(src, v) {
				cleaned = v
			} else {
				cleaned = src
			}
		}
		out[src] = cleaned
	}
	enforceLatinIdentifierVerbatim(lc, out)
	return out
}

// symbolGarbageOps 行尾残渣的"结构符"集合：括号与运算符。
// 刻意**不收**逗号/句号/冒号/货币符号——正常译文本来就以它们收尾（`Total: ￥1,003.00` 结尾是金额），
// 收进来就会把合法数字当成残渣剥掉（那是"砍模型写对的"，比留着残渣坏得多）。
func isSymbolGarbageOp(r rune) bool {
	switch r {
	case '(', ')', '（', '）', '[', ']', '【', '】', '{', '}',
		'=', '＝', '+', '＋', '-', '－', '×', '*', '＊', '/', '／', '%', '％':
		return true
	}
	return false
}

// numericTail 这段"无字母尾巴"是不是一个**数**（数字族字符组成、且至少有一个数字）。
//
// 数字族＝数字 ＋ 分隔符（`,` `.` `，` `．` `、` `·` 撇号）＋ 正负号（`-` `+` `±` 及全角/破折号）
// ＋ 百分号 ＋ 括号 ＋ 空白。刻意**不收**分号/冒号/斜杠/乘号——那些是"把源文标点重拼一遍"
// 的典型成分，收进来就等于给真残渣发豁免（现网那条 `（） =；=-×；30` 正是靠 `；` 落回剥离支）。
func numericTail(tail []rune) bool {
	hasDigit := false
	for i, r := range tail {
		if unicode.IsDigit(r) {
			hasDigit = true
			continue
		}
		// ★ 2026-12-10 方案 A2（工单 148 seg26）：源文导出转义 `80%\+` 被模型照抄到译文，
		// 反斜杠不在数字族里 ⇒ numericTail=false ⇒ 整段 `80%\+` 被当符号残渣剥掉，
		// 客户拿到 `ירידה של`。反斜杠只是 Markdown 转义标记，不是残渣内容；
		// 只在它紧跟数字族字符时放行，真正的 `（） =；=-×；30` 仍因 `；` 落回剥离支。
		if r == '\\' && i+1 < len(tail) && isNumericTailRune(tail[i+1]) {
			continue
		}
		if !isNumericTailRune(r) {
			return false
		}
	}
	return hasDigit
}

// isNumericTailRune 数字族字符（只服务 numericTail，不参与其它判据）。
func isNumericTailRune(r rune) bool {
	switch r {
	case ' ', '\t', ',', '.', '，', '．', '、', '·', '\'', '’',
		'-', '－', '–', '—', '+', '＋', '±', '%', '％',
		'(', ')', '（', '）', '[', ']', '【', '】':
		return true
	}
	return false
}

// stripTrailingSymbolGarbage 剥掉译文末尾那段「模型把源文的标点/运算符/数字又吐了一遍」的残渣。
//
// ★ 2026-10-29 现网实证（同一张界面截图）：源文 `已实现=加权成本重放；浮动=市值-成本×数量；30s 刷新`
// 交付成 `Realized=…; …; 30s refresh （） =；=-×；30` —— 尾巴那串 `（） =；=-×；30`
// **不含任何字母**，是把源行的标点与数字重新拼了一遍，读起来像乱码，也确实占着版面。
// 它**不是**独立的一行符号（那些行早已被 identity 预填挡在上游，本图 11 个单字符框就是证据），
// 所以 §19 的「行尾骨架」判据（只认中文句读）也盖不到它。
//
// 判据（三条同时成立才剥，缺一不可）：
//  1. 从末尾往回走、**遇到任何书写体系的字母就停**——残渣的定义是"后面这段没有词"；
//  2. 这段至少 2 个字符（单个 `)`／`：` 是正常收尾，不是残渣）；
//  3. 这段里**结构符（括号/运算符）≥2 个**——纯数字（`1,003.00`）、单个冒号都不算，
//     所以"以金额/编号收尾"的正常译文一个字节都不会被吃掉。
//
// 剥完若为空（整段都是残渣）⇒ **保留原值**：宁可留一节残渣，也不交付空行（§19 族一「绝不留白」）。
func stripTrailingSymbolGarbage(out string) string {
	s := strings.TrimRight(out, " \t")
	rs := []rune(s)
	cut := len(rs)
	for cut > 0 {
		r := rs[cut-1]
		if unicode.IsLetter(r) {
			break // 字母＝词的边界，残渣到此为止
		}
		cut--
	}
	tail := rs[cut:]
	if len(tail) < 2 {
		return out
	}
	// ★ 2026-11-22 真值验收 §7.8：**数字尾巴不许剥**。
	// 现网形态（希伯来语 tv7）：`כ-20%`→`כ`、`מופחת-80%+`→`מופחת`、`… +150%`→`…`
	// ——源文里「约 20%」「降低 80%+」「+150%」这种**带正负号/百分号的数字**，
	// 走到"无字母尾巴"那一支时刚好凑够两个结构符（`-` 与 `%`、`+` 与 `%`），
	// 于是整段数字被当成标点残渣剥掉，客户看到的是一句没有数的句子。
	// 判据刻意窄：尾巴**含数字**且**全部字符都属于数字族**（数字/分隔符/正负号/百分号/括号/空白）
	// 才算"这是一个数"，照旧保留；真正的残渣（`（） =；=-×；30`）里有中文分号，
	// 不在数字族里，所以那条现网用例的行为一字不变。
	if numericTail(tail) {
		return out
	}
	ops := 0
	for _, r := range tail {
		if isSymbolGarbageOp(r) {
			ops++
		}
	}
	if ops < 2 {
		return out
	}
	rest := strings.TrimRight(string(rs[:cut]), " \t")
	// ★ 2026-11-21 三轮：若这一刀正好落在 `*` 串中间，且该串是偶数长度（成对强调标记），
	// 把整串纳入 rest 再继续剥它后面的残渣——否则 `**标题** （）` 会被劈成 `**标题`，
	// 写回层再按源补回时两头各加一个 ⇒ `****标题**`（tv_job3 实测 6 行奇数 `**`）。
	// 奇数长度的 `*` 串（`***`）不动：那种形态本身就残缺，硬并进去等于替模型猜意图。
	if cut < len(rs) && rs[cut] == '*' {
		j := cut
		for j < len(rs) && rs[j] == '*' {
			j++
		}
		if (j-cut)%2 == 0 {
			cut = j
			rest = strings.TrimRight(string(rs[:cut]), " \t")
		}
	}
	// 收尾处残留的分隔符一并收干净（`refresh ；` ⇒ `refresh`），但**不碰字母**。
	rest = strings.TrimRight(rest, ";；,，、·|")
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return out // 整段都是残渣：保留原值，绝不留白
	}
	// ★ 2026-11-21 三轮：这一刀不许把成对强调标记劈成单边。
	// 形态：`**标题**` 的尾部 `**` 落在"无字母尾巴"里，旧判据把它当标点残渣剥掉 ⇒ 交付 `**标题`，
	// 写回层再按源补回时两头各加一个 ⇒ `****标题**`（tv_job3 实测 6 行奇数 `**`）。
	// 判据刻意窄：只在"原文成对（偶数个 `**`）、剥完成单边（奇数个）"时放弃剥离——
	// 真正的残渣尾巴（`（） =；=-×；30`）不含 `**`，行为一字不变。
	if strings.Count(out, "**")%2 == 0 && strings.Count(rest, "**")%2 == 1 {
		return out
	}
	return rest
}

// enforceLatinIdentifierVerbatim 目标语是英文、而源段本身就是一枚**拉丁标识符**时，交付值只能是它自己。
//
// ★ 2026-10-29 用户实证：图上「战法」列的值本来就是 `manual`（英文键名），
// 交付出来成了 `handbook`——**OCR 已经修对了，是翻译那一腿把一个代码键当英文散文意译了**。
// 同一列的 `dragon`/`double_bump`/`N_shape`/`fac_1` 都因为带 `_`/数字被 `isCodeLikeSegment` 预填保住了，
// 唯独"纯小写字母"这一形状够不到那条判据（那条刻意不收纯字母：`AWS→亚马逊云科技` 是正译）。
//
// 三条边界，一条比一条窄，缺一不可：
//  1. **只在目标语 == en 时生效**：中文文档里的英文键翻成日文/法文时确实该翻（`manual→マニュアル`），
//     这一档只管"源串已经是英文字母串"这种**没有东西可翻**的形态；
//  2. **只在文档里确实有汉字时生效**（按本语言的**全部源段**判，不看单段）：
//     一份法语文档里的 `livre` 是真正文词，必须照翻成 book；一份中文 UI 截图里的
//     单个小写 ASCII 串几乎只可能是应用自己的键名（`manual`/`momentum`/`fac_1`）；
//  3. **只认「单个、全小写、仅由 a-z0-9 与 _ . 组成、含字母、长度 3~24」这一形状**：
//     带空格的正常句、首字母大写的 `Hello`/`Buy`、纯大写缩写 `AWS` 一律不碰。
//
// 动作＝**回落源串本身**（不是丢弃该段）：这些格子要的就是那串字符，丢了就是缺格。
// 与 §19 族二同一取向：这类段本来就没有可译内容，报"未译出"是把设计当缺陷，
// 而把它意译成同义词是把客户的代码键改坏了——比漏一格更坏。
func enforceLatinIdentifierVerbatim(lc string, tr map[string]string) {
	if lc != "en" || len(tr) == 0 {
		return
	}
	if !docHasHan(tr) {
		return
	}
	for src, v := range tr {
		if !latinIdentifierToken(src) {
			continue
		}
		if strings.TrimSpace(v) == src {
			continue // 逐字照抄才算"没动"——标识符的大小写是键名的一部分
		}
		tr[src] = src
	}
}

// docHasHan 这批源段里有没有汉字（有 ⇒ 这是一份中文环境的文档，英文小写串是键名不是正文）。
func docHasHan(tr map[string]string) bool {
	for src := range tr {
		for _, r := range src {
			if unicode.Is(unicode.Han, r) {
				return true
			}
		}
	}
	return false
}

// latinIdentifierToken 单个全小写拉丁标识符：`manual`/`momentum`/`fac_1`/`v2.2` 命中，
// `Buy`/`Hello`/`double bump`（带空格）/`0.00`（不含字母）/`AWS`（大写）一律不命中。
func latinIdentifierToken(s string) bool {
	t := strings.TrimSpace(s)
	r := []rune(t)
	if len(r) < 3 || len(r) > 24 {
		return false
	}
	hasLetter := false
	for _, c := range r {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '.':
			if c >= 'a' && c <= 'z' {
				hasLetter = true
			}
		default:
			return false // 空格、连字符、大写、任何非 ASCII 都退出这一档
		}
	}
	return hasLetter
}

// stripRefusalSentences 从一段译文里剥掉**开头的**模型回绝整句，保留其后的真实译文。
// 参数：src=该段原文（豁免判据要它），out=候选译文。
// 三步：① 整段判不出回绝 ⇒ 原样返回（绝大多数交付值走这一条，零开销）；
// ② 反复剥"开头那一句"（句末符 = . 。 ! ！ ? ？ ; ； 换行），每句都用**同一把**
//
//	refusalResidue 配该段原文判（源文自己谈这件事时豁免照旧生效）；
//
// ③ 剥空 ⇒ 返回该段**原文**（不留白；把回绝话交给客户比把原文交给客户更坏，用户令①同口径）。
//
// ★ 为什么这里自己走一遍句末，而不是复用句界切分器 `splitSentenceRaw`：
//
//	那个切分器按既有口径**不把英文句号「.」当切分点**（对话链刻意如此——缩写/序号满天飞）。
//	而现网 M1 那句回绝话是**英文**且以句号收尾："I am unable to provide the translation you requested."，
//	借它切就永远切不开，混合段会被整段判死、后面那半句正常译文跟着陪葬——
//	那正是本函数要避免的"砍多了"。句界的**判据**（哪些字符算句末）在这里显式列出来，
//	与对话链各自服务于自己的动作，不是同一件事的两把尺子。
func stripRefusalSentences(src, out string) string {
	if strings.TrimSpace(out) == "" {
		return out
	}
	if !refusalResidue(src, out) {
		return out // 绝大多数交付值一步走过去，零改动零开销
	}
	rest := out
	for {
		lead, tail, hasEnd := firstSentenceOf(rest)
		if !refusalResidue(src, lead) {
			break // 开头这一句是正常译文 ⇒ 停手，其后一个字都不动（只砍模型多出来的）
		}
		if !hasEnd {
			rest = "" // 整段没有句末且这一句就是回绝 ⇒ 全剥（M1 现网那句正是这一形态）
			break
		}
		rest = strings.TrimLeft(tail, " \t\n")
		if strings.TrimSpace(rest) == "" {
			break
		}
	}
	if strings.TrimSpace(rest) == "" {
		return strings.TrimSpace(src) // 剥空 ⇒ 回落原文交付，绝不留白（用户令①）
	}
	return rest
}

// firstSentenceOf 取开头的整句（含句末符）与其后的剩余部分。
// 参数：s=待切文本；返回 lead=第一句（含句末符）、tail=其余、hasEnd=是否找到句末符。
// 句末符集合显式列在 isRefusalTerminator 里（剥回绝话专用，不借对话链那套句界——
// 那个切分器刻意不把英文「.」当句末，见 stripRefusalSentences 上方那段）。
// 缩写/编号保护：大写字母后的「.」（"U.S."、"Dr."）与数字后的「.」都不算句末——
// 宁可少剥一句，也不许把 "The value is 2.0 million." 从中间切开。
func firstSentenceOf(s string) (lead, tail string, hasEnd bool) {
	r := []rune(s)
	for i, ch := range r {
		if !isRefusalTerminator(ch) {
			continue
		}
		if ch == '.' && i > 0 {
			prev := r[i-1]
			if (prev >= 'A' && prev <= 'Z') || (prev == ' ' && i > 1 && r[i-2] >= 'A' && r[i-2] <= 'Z') {
				continue
			}
			if prev >= '0' && prev <= '9' {
				continue
			}
		}
		return string(r[:i+1]), string(r[i+1:]), true
	}
	return s, "", false
}

// isRefusalTerminator 这一批字符算句末（剥回绝话专用；见 stripRefusalSentences 那条"为什么不复用切分器"）。
func isRefusalTerminator(ch rune) bool {
	switch ch {
	case '.', '。', '!', '！', '?', '？', ';', '；', '\n':
		return true
	}
	return false
}

// refusalResidue 判据 9：候选译文是模型「拒译/答非所问」的一段话。
func refusalResidue(src, out string) bool {
	o := strings.ToLower(normalizeForCompare(out))
	if o == "" {
		return false
	}
	s := strings.ToLower(normalizeForCompare(src))
	// ★ 源文自身就含回绝措辞或"翻译"词根 ⇒ 整条判据豁免（两条腿都豁免）：
	//   合法译文完全可能照译一句"不能提供该服务"、也完全可能谈"翻译服务维护中"。
	if sourceExemptFromRefusal(s) {
		return false
	}
	if refusalPairedStructure(o) {
		return true
	}
	return refusalNGramCovered(o)
}

// sourceExemptFromRefusal 源文本身是否谈到了「回绝」或「翻译」。
// 两者任一出现 ⇒ 候选译文里的相关字样都是**照译**而不是回绝，必须放行。
func sourceExemptFromRefusal(srcLower string) bool {
	for _, w := range refusalTaskWords {
		if strings.Contains(srcLower, w) {
			return true
		}
	}
	for _, p := range refusalPhrases {
		if strings.Contains(srcLower, p) {
			return true
		}
	}
	return false
}

// refusalPairedStructure 判据 9①：回绝措辞 + "翻译"词根同时出现。
// 参数 outLower 是**已小写、已折叠空白**的译文（源文豁免由 refusalResidue 先做）。
func refusalPairedStructure(outLower string) bool {
	hasTask := false
	for _, w := range refusalTaskWords {
		if strings.Contains(outLower, w) {
			hasTask = true
			break
		}
	}
	if !hasTask {
		return false
	}
	for _, p := range refusalPhrases {
		if strings.Contains(outLower, p) {
			return true
		}
	}
	return false
}

// refusalNGramCovered 判据 9②：短译文里 ≥60% 的 4-gram 落在回绝语料里。
// 长度上限 260 rune：回绝都是一两句话；放开上限会让一段很长、恰好谈"无法提供"的
// 正常译文被覆盖率误判（长文里零星命中几个 gram 就会被稀释，反而不会误判，但上限
// 同时也挡住了"拿一段长文包住回绝句"的逃逸，两个方向都更稳）。
func refusalNGramCovered(outLower string) bool {
	r := []rune(outLower)
	if len(r) < 8 || len(r) > 260 {
		return false
	}
	hits, total := 0, 0
	for i := 0; i+refusalGramN <= len(r); i++ {
		total++
		if refusalGramSet[string(r[i:i+refusalGramN])] {
			hits++
		}
	}
	return total > 0 && float64(hits)/float64(total) >= 0.6
}

// identityDelivery 「无需翻译」段的交付值＝原文本身。
// **单列成一个函数**是为了让装配扫描器（file_writepoints_guard_test.go）能把「预填即原文」
// 这一豁免形态按名字认出来——否则下一个人看不出这里那处裸 addTrans 是设计内还是漏判。
func identityDelivery(src string) string { return src }

// identityPrefillMarker —— 「无需翻译段按原文预填交付」这一形态在二进制里的**字面证据**。
// 为什么要有它（口径同 cmd/server/listen_systemd.go 的 sdTakeoverMarker，2026-10-18 真踩）：
// 发布件是 `-ldflags="-s -w"` 编出来的，而"函数名留不留在件里"**不可依赖**——同一棵树同一个件，
// `degenerateToFunctionWord` 命中 1、`identityDelivery` 命中 0（后者被内联后不进名字表）。
// 于是"编的是不是本棵工作树"只能靠一个**被真正引用**的字符串常量：本常量在 file.go 的预填日志里出现，
// 发布脚本 `deploy/release_20261018.sh` 的 P0-B 特征串与它**逐字等值**。
// 等值锁＝translation_guard_test.go 的 TestIdentityPrefillMarkerMatchesReleaseScript（现读脚本现算）。
const identityPrefillMarker = "PREFILL_IDENTITY_SEGMENTS_V1"

// identitySegments 汇总「交付形态就是原文本身」的段（NeedsIdentityDelivery 为真），
// 并为每种目标语言预填原文；返回值供调用方并入「不进上游」的段集合（见 HandleFile）。
// 三个目的：① 不送上游（数字/日期送翻只换来 "and" 这类幻觉，白花时间与积分）；
// ② 不进硬闸补漏（键存在即已译出，与 missingSegments 同口径）；③ 不计未译出告警
// ——否则每份含数字/日期的文档都会拖着一条「未译段」告警，而交付物其实完全正确。
// ★ 与 sensitiveBlockedSegments 同为「预填豁免」：这里写的是**原文**（不是占位符），
//
//	它过不了 IsTranslationUsable 的「同文」判据是设计内的（那条判据针对的是**模型回显**）。
func identitySegments(texts []string, langs []string, addTrans func(lc, orig, tr string)) map[string]bool {
	identity := map[string]bool{}
	for _, t := range texts {
		if identity[t] || !NeedsIdentityDelivery(t) {
			continue
		}
		identity[t] = true
		for _, lc := range langs {
			addTrans(lc, t, identityDelivery(t))
		}
	}
	return identity
}

// mergeSegSets 合并多个「段集合」（敏感拦截 / 无需翻译），供模型派发只看一次。
func mergeSegSets(sets ...map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, s := range sets {
		for k := range s {
			out[k] = true
		}
	}
	return out
}
