// ============ docgate_term03_ack_test.go · 工单168 A线：整篇 TERM-03 按 ack 过滤 ============
//
// 旧版 RunDocumentAck 只跳行级项；整篇 TERM-03 照跑不读 ack。未译出段按原文保留时，
// 源文里的品牌词当然带不进译文——这是"没译"不是"译错"，却被整篇品牌 P0 二次判死
// （工单 T202612180841352IA 的驳回串唯一阻断源之一）。
//
// 四条锁：①全部命中行 acked ⇒ 不报；②任一行未 acked ⇒ 仍报；
// ③DOC_GATE_OVERALL_ACK=0 逐字节回退；④匹配沿用 containsLoose（多空格折叠）。
// 全部内存夹具，不触 DB、不拨模型。
// ============================================================
package translationqa

import (
	"os"
	"strings"
	"testing"
)

// 本文件专用品牌夹具：租户 KB 词条「训练师 → מאמן」（工单168 现网同形）。
// 用 ResolveBrands 而不是写死基线，锁的是 TERM-03 的 ack 过滤本身，与品牌数据内容无关。
func term03AckPolicy() BrandPolicy {
	return ResolveBrands([]TenantBrandEntry{{Source: "训练师", Canonical: "מאמן", Lang: "he"}})
}

// hasTerm03 从报告里只挑整篇品牌命中（Line==0），其它断言归各自测试文件。
func hasTerm03(r *Report) bool {
	for _, h := range r.Hits {
		if h.ID == idTERM03 {
			return true
		}
	}
	return false
}

// TestTerm03AckSkippedWhenAllSourceLinesAcked 品牌词所在行已按原文保留且 acked ⇒
// 整篇 TERM-03 不得出现；清空 ack 后同一夹具必须报，证明锁有射程。
func TestTerm03AckSkippedWhenAllSourceLinesAcked(t *testing.T) {
	const preserved = "3–4 人核心编制（AI 训练师 1、AI 运营 1–2）"
	src := strings.Join([]string{preserved, "正文占位行"}, "\n")
	tr := strings.Join([]string{preserved, "body placeholder line"}, "\n")
	policy := term03AckPolicy()

	if r := runDocumentCore(src, tr, "", "he", map[int]bool{1: true}, policy); hasTerm03(r) {
		t.Fatalf("品牌词所在行已 acked（按原文保留），整篇 TERM-03 不得再判死：%v", r.Hits)
	}
	if r := runDocumentCore(src, tr, "", "he", nil, policy); !hasTerm03(r) {
		t.Fatal("反向对照失效：ack 清空后整篇 TERM-03 必须照旧报 P0")
	}
}

// TestTerm03StillFiresWhenAnySourceLineNotAcked 品牌词出现两行、只 ack 一行 ⇒
// 未 ack 那行是真译错，整篇 TERM-03 必须继续报（不放走真错）。
func TestTerm03StillFiresWhenAnySourceLineNotAcked(t *testing.T) {
	src := strings.Join([]string{"第一行有 AI 训练师 1", "第二行也有训练师 2"}, "\n")
	tr := strings.Join([]string{"第一行有 AI 训练师 1", "שורה שנייה"}, "\n")
	policy := term03AckPolicy()

	// 全部 acked ⇒ 闭嘴。
	if r := runDocumentCore(src, tr, "", "he", map[int]bool{1: true, 2: true}, policy); hasTerm03(r) {
		t.Fatalf("两行都 acked 时不应有 TERM-03：%v", r.Hits)
	}
	// 只 ack 第一行 ⇒ 第二行缺 canonical，仍报。
	if r := runDocumentCore(src, tr, "", "he", map[int]bool{1: true}, policy); !hasTerm03(r) {
		t.Fatal("任一行未 acked 时整篇 TERM-03 必须仍报 P0")
	}
}

// TestTerm03AckSwitchRollback DOC_GATE_OVERALL_ACK=0 ⇒ ack 过滤短路，
// TERM-03 逐字节回到改造前（与 STR-03/SRC-02a 共用同一把总闸）。
func TestTerm03AckSwitchRollback(t *testing.T) {
	t.Setenv("DOC_GATE_OVERALL_ACK", "0")
	const preserved = "中文原文保留：AI 训练师 1"
	src := strings.Join([]string{preserved, "正文占位行"}, "\n")
	tr := strings.Join([]string{preserved, "body placeholder line"}, "\n")
	if r := runDocumentCore(src, tr, "", "he", map[int]bool{1: true}, term03AckPolicy()); !hasTerm03(r) {
		t.Fatalf("关档后 ack 不再覆盖整篇 TERM-03，必须照旧报 P0：%v", r.Hits)
	}
}

// TestOverallAckSRC02AAnchorInPlace M0542 的射程锁：12-16 P3 撤除写法补丁后，
// 旧夹具已无法在行为层区分 ack 覆盖（源译两侧数字天然一致），故本锁改钉
// SRC-02a 整篇断言的 ack 跳过锚点仍在（与 TERM-03 共用同一把总闸）。
func TestOverallAckSRC02AAnchorInPlace(t *testing.T) {
	srcBytes, err := os.ReadFile("gate.go")
	if err != nil {
		t.Fatalf("读 gate.go 失败：%v", err)
	}
	const anchor = `if docGateOverallAckEnabled() && ack[i+1] {`
	if n := strings.Count(string(srcBytes), anchor); n != 1 {
		t.Fatalf("SRC-02a 整篇断言须按 ack 行跳过（唯一锚点），实得 %d 处", n)
	}
}

// TestBrandTermAckedUsesContainsLoose 辅助函数与 TERM-03 / BrandPolicy.For 共用
// containsLoose：源文 "ROX  LEAD-AI" 的多空格必须折叠匹配；空命中返回 false。
func TestBrandTermAckedUsesContainsLoose(t *testing.T) {
	srcLines := []string{"ROX  LEAD-AI 项目立项", "无关行"}
	if !brandTermAcked(srcLines, "ROX LEAD-AI", map[int]bool{1: true}) {
		t.Fatal("多空格写法应按 containsLoose 折叠命中，且该行已 acked")
	}
	if brandTermAcked(srcLines, "ROX LEAD-AI", map[int]bool{2: true}) {
		t.Fatal("命中行未 acked 时必须返回 false")
	}
	if brandTermAcked(srcLines, "不存在的品牌", map[int]bool{1: true}) {
		t.Fatal("空命中必须返回 false，保持旧行为")
	}
	if brandTermAcked(srcLines, "ROX LEAD-AI", nil) {
		t.Fatal("无 ack Dict 时必须返回 false")
	}
}
