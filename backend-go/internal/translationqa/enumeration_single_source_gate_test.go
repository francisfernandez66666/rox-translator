// ============ enumeration_single_source_gate_test.go · 职责说明 ============
// ★ 2026-12-04 C2「同一把尺子」等值锁：文档级 STR-04 与段级 gate.EnumerationAudit
// 必须对**同一对行**给出同一个结论（含 §2.5 选项 B 的同序号纯数字容忍腿）。
//
// 这条锁存在的理由：修前 translationqa 自带一份 `reCircled`/`circledMultiSet`，
// 与 gate 的枚举表是两把尺子——任一侧加一族标记，就会出现「段级报、文档级不报」
// 或「文档级误报、段级放行」的分裂，而两处各自都有单测、都会绿。
// 因此这里不测"STR-04 实现细节"，只测**两个入口的结论恒等**：
//
//	gate 判 missing/dup 非空 ⇔ 文档级出现 STR-04 P0。
//
// ========================================
package translationqa

import (
	"strings"
	"testing"

	segGate "translator/internal/gate"
)

// TestEnumerationDocumentMatchesSegmentRuler 文档级与段级逐行结论必须一致。
//
// 用例覆盖四档：标记整条丢失／同序号纯数字行首（容忍）／换号（必须判缺）／重复。
func TestEnumerationDocumentMatchesSegmentRuler(t *testing.T) {
	cases := []struct {
		name string
		src  string
		tr   string
	}{
		{"丢失行首标记", "④ 分发", "Distribution"},
		{"同序号纯数字行首容忍", "④ 分发", "4. Distribution"},
		{"圆括号同序号容忍", "④ 分发", "(4) Distribution"},
		{"换号必须判缺", "④ 分发", "3. Distribution"},
		{"标记全在", "①②③ 标题", "①②③ Title"},
		{"重复标记", "① 甲 ② 乙", "① A ① B"},
		{"表格行丢标记", "|④ 分发|说明|", "|Distribution|notes|"},
		{"无标记普通行", "普通一句话。", "Just one sentence."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 段级尺子（唯一实现）
			missing, duplicated, _ := segGate.EnumerationAudit(c.src, c.tr)
			segBlocked := len(missing) > 0 || len(duplicated) > 0

			// 文档级：整篇只有这一行，行号必为 1。
			rep := RunDocument(c.src, c.tr, "he")
			docBlocked := false
			for _, h := range rep.Hits {
				if h.ID == idSTR04 && h.Line == 1 && h.Severity == "P0" {
					docBlocked = true
				}
			}
			if docBlocked != segBlocked {
				t.Fatalf("文档级 STR-04 与段级 EnumerationAudit 结论不一致：doc=%v seg=%v（missing=%v dup=%v）",
					docBlocked, segBlocked, missing, duplicated)
			}
			// 顺带钉住 Detail 文案格式（历史日志与排障口径，AGENTS 要求对外排障契约逐字稳定）。
			if docBlocked {
				hit := findSTR04(rep, 1)
				if hit == nil || !strings.Contains(hit.Detail, "枚举序号 源=") {
					t.Fatalf("STR-04 Detail 必须保持「枚举序号 源=[…] 译=[…]」格式，实得 %+v", hit)
				}
			}
		})
	}
}

// TestEnumerationBlockedOnlyCountsSTR04P0 EnumerationBlocked 是 C3「先修再终」的判据入口：
// 只认 STR-04 的 P0，其它 P0（STR-01/STR-02）不许被当成"可修"而放行。
func TestEnumerationBlockedOnlyCountsSTR04P0(t *testing.T) {
	if EnumerationBlocked(nil) {
		t.Fatal("nil 报告必须回 false")
	}
	other := &Report{Hits: []Hit{{ID: "STR-02", Severity: "P0"}}}
	if EnumerationBlocked(other) {
		t.Fatal("非 STR-04 的 P0 不许被当作可修档")
	}
	warnOnly := &Report{Hits: []Hit{{ID: idSTR04, Severity: "P1"}}}
	if EnumerationBlocked(warnOnly) {
		t.Fatal("STR-04 的非 P0 命中不构成阻断")
	}
	blocked := &Report{Hits: []Hit{{ID: idSTR04, Severity: "P0"}}}
	if !EnumerationBlocked(blocked) {
		t.Fatal("STR-04 的 P0 必须被识别为阻断")
	}
}

// findSTR04 取指定行的 STR-04 命中（无则 nil）。
func findSTR04(r *Report, line int) *Hit {
	for i := range r.Hits {
		if r.Hits[i].ID == idSTR04 && r.Hits[i].Line == line {
			return &r.Hits[i]
		}
	}
	return nil
}
