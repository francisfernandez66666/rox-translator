// ============ adaptive_metrics_gate_test.go · 工单150 §七 E1 观测面锁 ============
//
// E1 要求「429 是突发型，必须能在看板上看见」：/metrics 出
// rate_limited_total / adaptive_wait_ms / wait_total 三个累计量。
//
// 这一面没有任何行为夹具（起完整 Server 只为一个文本渲染太重），所以按本仓既有
// metrics 面口径做**源码级**锁，但钉的是两件真会坏的事：
//  1. 三个指标名必须在场（被改名/删掉 ⇒ 看板静默变空）；
//  2. 每个指标必须真的读 AdaptiveStats 的**对应字段**（换错字段 = 指标在动但读数撒谎，
//     这种坏法比缺指标更难发现）。
//
// 域内细节（端点/模型/Key 指纹）刻意不进 /metrics：那是敏感信息，只留在日志里按 trace_id 追。
// ============================================
package api

import (
	"os"
	"strings"
	"testing"
)

// TestAdaptiveMetricsExported 三个累计量必须在 /metrics 出栈并读到对应字段。
func TestAdaptiveMetricsExported(t *testing.T) {
	raw, err := os.ReadFile("metrics.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	pairs := []struct {
		line string
		why  string
	}{
		{`translator_adaptive_rate_limited_total %d\n", st.RateLimited)`, "429 乘性减次数必须读 RateLimited"},
		{`translator_adaptive_wait_ms_total %d\n", st.WaitMs)`, "真等待毫秒必须读 WaitMs"},
		{`translator_adaptive_wait_total %d\n", st.WaitCount)`, "真等待次数必须读 WaitCount"},
		// ★ 工单152 方案 A5/L4：域数（瞬时）与凭证失效/TPM 拦截两个累计量。
		//   域数是"惩罚到底写进有没有人读的域"唯一可看板化的读数（现网空转时它恒为 0）。
		{`translator_adaptive_domains %d\n", st.Domains)`, "域数必须读 Domains（A5：域键真建起来了没）"},
		{`translator_adaptive_auth_failures_total %d\n", st.AuthFailures)`, "凭证失效次数必须读 AuthFailures（L2/L4）"},
		{`translator_adaptive_tpm_blocked_total %d\n", st.TpmBlocked)`, "TPM 拦截次数必须读 TpmBlocked（C）"},
	}
	for _, p := range pairs {
		if !strings.Contains(src, p.line) {
			t.Fatalf("/metrics 缺 %s（E1 观测面）", p.why)
		}
	}
	if !strings.Contains(src, "st := engine.AdaptiveStats()") {
		t.Fatal("/metrics 的 adaptive 段未接 engine.AdaptiveStats()（指标会恒 0）")
	}
	// 负向：域内细节不许进指标标签（敏感信息只留日志）。
	for _, bad := range []string{"st.Endpoint", "st.Model", "st.KeyFP"} {
		if strings.Contains(src, bad) {
			t.Fatalf("/metrics 的 adaptive 段出现了域内细节 %s（端点/模型/Key 指纹不得进监控面）", bad)
		}
	}
}
