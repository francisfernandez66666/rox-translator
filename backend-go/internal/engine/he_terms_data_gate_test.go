// ============ he_terms_data_gate_test.go · 职责说明 ============
// S6 数据投放锁（★ 2026-11-29 批）：`testdata/he_terms_20261129.tsv` 与
// `gate.HebrewTermRules()` 必须**逐条等值**。
//
// 为什么需要这条锁：闸门判据（Go 常量表）与 KB 投放数据（TSV → seed 脚本）是两处落盘，
// 只改一侧不会报错——闸门会拦下"表里有、库里没有"的错译，但 KB 硬闸（检查 9）拿不到
// 规定译法，于是模型照旧写错、闸门只会在交付后判死重译，客户多等一轮。
// 这条锁把"两把尺子"变成"一把尺子两处投影"。
package engine

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"translator/internal/gate"
)

// heTermTSVPath 投放数据文件（相对本包目录；go test 的工作目录就是包目录）。
const heTermTSVPath = "testdata/he_terms_20261129.tsv"

// reHebrewLetter 希伯来字母区间（锁定译法必须真的含希伯来文字，防止复制粘贴时混入中文）。
var reHebrewLetter = regexp.MustCompile(`[\x{0590}-\x{05FF}]`)

// reHanLetter 汉字（锁定译法里出现汉字＝没翻，或把源词抄进了译法列）。
var reHanLetter = regexp.MustCompile(`\p{Han}`)

// heTermRow 三列投放行：lang / source / required（★ 工单150 §8.5：TSV 按语种扩展）。
type heTermRow struct{ Lang, Source, Required string }

// loadHeTermTSV 解析投放文件：跳过 # 注释与空行，按 TAB 切三列。
// 列数不是 3 直接判错（多/少 TAB 会让语种或译法错位，seed 脚本照样写库）。
func loadHeTermTSV(t *testing.T) []heTermRow {
	t.Helper()
	raw, err := os.ReadFile(heTermTSVPath)
	if err != nil {
		t.Fatalf("读不到投放数据 %s：%v", heTermTSVPath, err)
	}
	var rows []heTermRow
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 3 {
			t.Fatalf("第 %d 行列数=%d（必须恰好 3 列 lang/source/required）：%q", i+1, len(cols), line)
		}
		rows = append(rows, heTermRow{strings.TrimSpace(cols[0]), strings.TrimSpace(cols[1]), strings.TrimSpace(cols[2])})
	}
	return rows
}

// TestHeTermTSVMatchesGateRules 两处落盘逐条等值（★ 工单150 §8.5：12 语种 × 段级规则）。
func TestHeTermTSVMatchesGateRules(t *testing.T) {
	rows := loadHeTermTSV(t)
	// 期望集：把全部 12 语种的 HebrewTermRulesFor 展开，按 (lang, source) 建索引。
	want := map[string]string{}
	langs := []string{"he", "en", "zh-hant", "ja", "ko", "de", "fr", "es", "pt", "ru", "ar", "th"}
	for _, lang := range langs {
		for _, r := range gate.HebrewTermRulesFor(lang) {
			want[lang+"\t"+r.Source] = r.Required
		}
	}
	if len(rows) != len(want) {
		t.Fatalf("投放数据 %d 条 ≠ 闸门常量表展开 %d 条（少一条＝某语种 KB 拿不到规定译法）", len(rows), len(want))
	}
	for _, row := range rows {
		key := row.Lang + "\t" + row.Source
		req, ok := want[key]
		if !ok {
			t.Fatalf("TSV 有闸门表不存在的条目：%q（lang=%q source=%q）", key, row.Lang, row.Source)
		}
		if row.Required != req {
			t.Fatalf("规定译法不一致（%s/%s）：TSV=%q 常量表=%q", row.Lang, row.Source, row.Required, req)
		}
	}
}

// TestHeTermTSVShape 投放数据自身形态：源词非空/不重复、译法含希伯来字母且不含汉字。
// 这几条不是"洁癖"：源词重复会让 seed 脚本的第二条被 `WHERE NOT EXISTS` 静默跳过，
// 译法里混汉字则会把中文写进 KB 硬闸的规定译法，模型越译越坏。
func TestHeTermTSVShape(t *testing.T) {
	rows := loadHeTermTSV(t)
	if len(rows) < 17*12 {
		t.Fatalf("投放数据只有 %d 条，少于 17 词 × 12 语种的 %d 条", len(rows), 17*12)
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.Lang == "" || row.Source == "" || row.Required == "" {
			t.Fatalf("空字段：%+v", row)
		}
		key := row.Lang + "\t" + row.Source
		if seen[key] {
			t.Fatalf("(语种,源词) 重复：%q", key)
		}
		seen[key] = true
		if row.Lang == "he" && !reHebrewLetter.MatchString(row.Required) {
			t.Fatalf("he 译法 %q 不含希伯来字母", row.Required)
		}
		// 汉字在 zh-hant / ja（日文汉字）是合法目标语写法；只有非 CJK 语种出现汉字才是"抄了源词没翻"。
		cjkTarget := row.Lang == "zh-hant" || row.Lang == "ja"
		if reHanLetter.MatchString(row.Required) && !cjkTarget {
			t.Fatalf("%s/%s 的译法 %q 混入汉字（没翻或抄源词）", row.Lang, row.Source, row.Required)
		}
	}
}
