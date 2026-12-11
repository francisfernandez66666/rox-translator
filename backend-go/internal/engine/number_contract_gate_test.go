// ============ number_contract_gate_test.go · 职责说明 ============
// 工单149 A线「数字契约贯穿全链」的行为锁。核心不变式：
//   1. 契约取全量源文算（不是 qaSample 截断），换算值与 gate.NumberAudit 同一把尺子；
//   2. 契约进 user 消息、绝不进 system 稳定前缀（B4 缓存不变量）；
//   3. 开关关档时提示词逐字回退；
//   4. 救援采纳用双向 NumberAudit，译文多出的数字也必须被拒（A5）。
// 本文件只测行为，不改产品代码；夹具为内存数据，不写任何库。
// ============================================
package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/gate"
)

// TestNumberContractCarriesExactValue 精确换算值必须出现在契约里。
// 工单149 段196「65–120 万」的正确绝对值是 650000/1200000，模型自己算错成 500000。
func TestNumberContractCarriesExactValue(t *testing.T) {
	t.Setenv("NUM_CONTRACT_INJECT", "1")
	ctx := WithNumberContractSource(context.Background(), []string{"65–120 万<br>", "年费 300 万+"})
	got := numberContractFromCtx(ctx)
	for _, want := range []string{"650000", "1200000", "3000000"} {
		if !strings.Contains(got, want) {
			t.Fatalf("契约缺精确换算值 %q，实得：%q", want, got)
		}
	}
}

// TestNumberContractUsesFullSourceNotSample 契约必须取全量源文。
// 「65–120 万」在文档中部，截断的 2000 字采样可能漏掉它——这里用第 3 段命中来锁。
func TestNumberContractUsesFullSourceNotSample(t *testing.T) {
	t.Setenv("NUM_CONTRACT_INJECT", "1")
	ctx := WithNumberContractSource(context.Background(), []string{
		strings.Repeat("开头段落 ", 400), // 超过 2000 字采样
		"65–120 万",
	})
	got := numberContractFromCtx(ctx)
	if !strings.Contains(got, "650000") {
		t.Fatal("中后段量级词没进契约——疑似用了 qaSample 而非全量 texts")
	}
}

// TestNumberContractSwitchByteIdentical 关档时契约为空，提示词逐字不变。
func TestNumberContractSwitchByteIdentical(t *testing.T) {
	t.Setenv("NUM_CONTRACT_INJECT", "0")
	ctx := WithNumberContractSource(context.Background(), []string{"65–120 万"})
	if got := numberContractFromCtx(ctx); got != "" {
		t.Fatalf("关档应返回空串，实得：%q", got)
	}
}

// TestNumberContractAgreesWithGate 契约给出的换算值必须通过判据本身（同一把尺子）。
func TestNumberContractAgreesWithGate(t *testing.T) {
	t.Setenv("NUM_CONTRACT_INJECT", "1")
	src := "65–120 万"
	ctx := WithNumberContractSource(context.Background(), []string{src})
	note := numberContractFromCtx(ctx)
	if note == "" {
		t.Fatal("契约不应为空")
	}
	exps := gate.NumberExpectations(src)
	if len(exps) == 0 {
		t.Fatal("判据侧应先认出量级词")
	}
	// 契约文案里给出的每个绝对值都应能在判据的期望值里找到。
	for _, e := range exps {
		vals := formatNumberExpectations([]gate.NumberExpectation{e})
		for _, v := range vals {
			if !strings.Contains(note, v) {
				t.Fatalf("契约值与判据不一致：%q 不在 %q", v, note)
			}
		}
	}
}

// TestDeterministicNumericBeforeModel A6：数字主导格必须能确定性回填，且结果过判据自证。
// 这条锁给 M0472 提供射程——删掉救援链里的确定性短路后，本测试要红在「确定性回填失效」。
func TestDeterministicNumericBeforeModel(t *testing.T) {
	const src = "65–120 万<br>"
	det := deterministicNumericDelivery(src)
	if det == "" {
		t.Fatal("数字主导格应有确定性回填结果")
	}
	if miss, extra := gate.NumberAudit(src, det); len(miss) > 0 || len(extra) > 0 {
		t.Fatalf("确定性回填结果必须过双向判据自证，实得 %q：miss=%v extra=%v", det, miss, extra)
	}
}

// TestRescueAdoptionRejectsExtraNumber A5：译文多出源文没有的数字必须被拒。
// 工单149 段196 译文「500,000–1.2 百万」里 500000 就是多出的数。
func TestRescueAdoptionRejectsExtraNumber(t *testing.T) {
	src := "65–120 万"
	bad := "500,000–1.2 מיליון"
	if reason := ctxRetryProblem("he", src, bad); reason != gate.CheckNumberKeep {
		t.Fatalf("多出数字应被判「数字保持」不过，实得：%q", reason)
	}
	good := "650,000–1.2 מיליון"
	if reason := ctxRetryProblem("he", src, good); reason != "" {
		t.Fatalf("正确换算应通过，实得：%q", reason)
	}
	// ★ M0471 射程：只多不缺的夹具。源文数字全在，译文多出一个数 ⇒ 单向 NumbersPreserved
	// 会放行、双向 NumberAudit 必须拒。没有这条，「救援采纳漏判新增数字」测不出来。
	extraOnly := "65–120 万，另加 500000"
	if reason := ctxRetryProblem("he", src, extraOnly); reason != gate.CheckNumberKeep {
		t.Fatalf("译文多出数字应被拒（单向尺子会漏），实得：%q", reason)
	}
}
