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

// loadHeTermTSV 解析投放文件：跳过 # 注释与空行，按 TAB 切两列。
// 列数不是 2 直接判错（多一个 TAB 会让译法被截断，而 seed 脚本照样写库）。
func loadHeTermTSV(t *testing.T) [][2]string {
	t.Helper()
	raw, err := os.ReadFile(heTermTSVPath)
	if err != nil {
		t.Fatalf("读不到投放数据 %s：%v", heTermTSVPath, err)
	}
	var rows [][2]string
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 2 {
			t.Fatalf("第 %d 行列数=%d（必须恰好 2 列）：%q", i+1, len(cols), line)
		}
		rows = append(rows, [2]string{strings.TrimSpace(cols[0]), strings.TrimSpace(cols[1])})
	}
	return rows
}

// TestHeTermTSVMatchesGateRules 两处落盘逐条等值（双向：条数、源词、规定译法）。
func TestHeTermTSVMatchesGateRules(t *testing.T) {
	rows := loadHeTermTSV(t)
	rules := gate.HebrewTermRules()
	if len(rows) != len(rules) {
		t.Fatalf("投放数据 %d 条 ≠ 闸门常量表 %d 条（少一条＝KB 拿不到规定译法）", len(rows), len(rules))
	}
	for i, r := range rules {
		if rows[i][0] != r.Source {
			t.Fatalf("第 %d 条源词不一致：TSV=%q 常量表=%q", i+1, rows[i][0], r.Source)
		}
		if rows[i][1] != r.Required {
			t.Fatalf("第 %d 条规定译法不一致（%s）：TSV=%q 常量表=%q", i+1, r.Source, rows[i][1], r.Required)
		}
	}
}

// TestHeTermTSVShape 投放数据自身形态：源词非空/不重复、译法含希伯来字母且不含汉字。
// 这几条不是"洁癖"：源词重复会让 seed 脚本的第二条被 `WHERE NOT EXISTS` 静默跳过，
// 译法里混汉字则会把中文写进 KB 硬闸的规定译法，模型越译越坏。
func TestHeTermTSVShape(t *testing.T) {
	rows := loadHeTermTSV(t)
	if len(rows) < 16 {
		t.Fatalf("投放数据只有 %d 条，少于 DOCX 表 1 的 16 条（闸门已失明）", len(rows))
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		src, dst := row[0], row[1]
		if src == "" || dst == "" {
			t.Fatalf("空字段：%q → %q", src, dst)
		}
		if seen[src] {
			t.Fatalf("源词重复：%q（seed 的 WHERE NOT EXISTS 会静默跳过第二条）", src)
		}
		seen[src] = true
		if !reHebrewLetter.MatchString(dst) {
			t.Fatalf("%q 的译法 %q 不含希伯来字母", src, dst)
		}
		if reHanLetter.MatchString(dst) {
			t.Fatalf("%q 的译法 %q 混入汉字（没翻，或把源词抄进了译法列）", src, dst)
		}
	}
}
