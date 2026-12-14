// ============ adaptive_domain_gate_test.go · 工单152 方案 A：域键归一 ============
//
// 病灶（现网实证）：Wait 用配置面 api_base（常见 `…/v1`），Observe 用 StatusError 里的
// 完整端点（`…/v1/chat/completions`）——两把不同的域键。429 的乘性减写进 B 域，
// 下一次 Wait 查 A 域，于是 AIMD 在现网**结构性空转**（方案 A 原文）。
//
// 这一族最坏的形态是"看着有调速、其实一次都没生效"：日志里 429 有读数、间隔也非零，
// 只是它们从来不在被查询的那把键上。所以本锁判的是**两侧同一把键**这件事本身，
// 而不是"函数返回了某个字符串"。
//
// 两枚反证方向（M0498/M0499 使用）：
//   - 把 normalizeAdaptiveEndpoint 改成原样返回 ⇒ T1/T2 红；
//   - 只归一其中一侧（域键构造保留 raw endpoint）⇒ T2 红。
//
// ============================================
package engine

import (
	"testing"

	"translator/internal/adaptive"
	"translator/internal/llm"
)

// TestNormalizeAdaptiveEndpointShapes 归一函数的四类写法必须落到同一个串。
func TestNormalizeAdaptiveEndpointShapes(t *testing.T) {
	want := "https://api.example.com/v1"
	cases := []string{
		"https://api.example.com/v1",
		"https://api.example.com/v1/",
		" https://api.example.com/v1/chat/completions ",
		"https://api.example.com/v1/chat/completions/",
	}
	for _, in := range cases {
		if got := normalizeAdaptiveEndpoint(in); got != want {
			t.Fatalf("normalizeAdaptiveEndpoint(%q) = %q，want %q（域键归一漏了这一种写法）", in, got, want)
		}
	}
	// 反向对照：embedding / 别的路径不能被误剥（只收 chat 后缀）。
	if got := normalizeAdaptiveEndpoint("https://api.example.com/v1/embeddings"); got != "https://api.example.com/v1/embeddings" {
		t.Fatalf("embeddings 端点被误归一成 %q（后缀清单只许收 chat/completions）", got)
	}
}

// TestSameRouteEndpointUsesSameRuler 路由配额匹配与域键必须同一把尺子。
func TestSameRouteEndpointUsesSameRuler(t *testing.T) {
	if !sameRouteEndpoint("https://api.example.com/v1", "https://api.example.com/v1/chat/completions") {
		t.Fatal("声明面 `…/v1` 与实际端点 `…/v1/chat/completions` 必须视为同一路由（否则配额匹配静默失效）")
	}
	if sameRouteEndpoint("https://a.example.com/v1", "https://b.example.com/v1") {
		t.Fatal("不同主机被误判为同一路由")
	}
}

// TestAdaptiveDomainUnifiesWaitAndObserveEndpoints 核心：拨号前算的域键与 429 后算的域键逐字相等。
func TestAdaptiveDomainUnifiesWaitAndObserveEndpoints(t *testing.T) {
	base := "https://api.example.com/v1/"
	full := "https://api.example.com/v1/chat/completions"
	model := "review-model"
	key := "sk-unit-test-key"

	dWait := adaptiveDomainFromStatus(base, model, key, nil)
	se := &llm.StatusError{
		Code:           429,
		Endpoint:       full,
		Model:          model,
		KeyFingerprint: llm.KeyFingerprint(key),
	}
	dObs := adaptiveDomainFromStatus(base, model, key, se)

	if dWait.Key() != dObs.Key() {
		t.Fatalf("域键裂了：Wait 侧=%q，Observe 侧=%q —— 429 的乘性减会写进没人读的域（AIMD 空转）",
			dWait.Key(), dObs.Key())
	}
	// 反向对照：未归一时两者本应不同（证明本判据不是"两个字符串碰巧一样"）。
	rawWait := adaptive.Domain{Endpoint: base, Model: model, KeyFP: llm.KeyFingerprint(key)}
	rawObs := adaptive.Domain{Endpoint: full, Model: model, KeyFP: llm.KeyFingerprint(key)}
	if rawWait.Key() == rawObs.Key() {
		t.Fatal("反证夹具自身失效：两种原始写法本应产生不同域键，否则本锁测不到任何东西")
	}
}

// TestAdaptiveDomainKeepsStatusKeyFingerprint 指纹必须来自同一把 Key（空指纹不覆盖真实指纹）。
func TestAdaptiveDomainKeepsStatusKeyFingerprint(t *testing.T) {
	d := adaptiveDomainFromStatus("https://x/v1", "m", "sk-abc", &llm.StatusError{Code: 500, Endpoint: "https://x/v1", Model: "m"})
	if d.KeyFP != llm.KeyFingerprint("sk-abc") {
		t.Fatalf("StatusError 未带指纹时不得把域键指纹清空（got %q）——否则 Wait/Observe 又裂一次", d.KeyFP)
	}
	d2 := adaptiveDomainFromStatus("https://x/v1", "m", "sk-abc", nil)
	if d2.Key() != d.Key() {
		t.Fatal("nil 与 5xx 两种路径算出的域键必须相同")
	}
	// errors.As 可穿透包装：链路里 err 常被 fmt.Errorf("%w") 包一层。
	d3 := adaptiveDomainFromStatus("https://x/v1", "m", "sk-abc",
		&wrappedErr{inner: &llm.StatusError{Code: 429, Endpoint: "https://x/v1/chat/completions", Model: "m", KeyFingerprint: llm.KeyFingerprint("sk-abc")}})
	if d3.Key() != d.Key() {
		t.Fatal("包一层的 StatusError 必须仍被识别（errors.As 语义），否则真实链路里域键仍是两把")
	}
}

// wrappedErr 复刻链路里常见的 fmt.Errorf("%w") 包装。
type wrappedErr struct{ inner error }

// Error 让包装错误实现 error 接口，验 errors.As 贯穿域键解析。
func (w *wrappedErr) Error() string { return "wrapped: " + w.inner.Error() }

// Unwrap 暴露内层 StatusError，验网关包装后仍能取到端点/指纹。
func (w *wrappedErr) Unwrap() error { return w.inner }
