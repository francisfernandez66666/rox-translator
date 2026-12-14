// ============ adaptive_log_gate_test.go · 工单152 方案 L1/L3：日志读数不许撒谎 ============
//
// 两条现网实证：
//  1. `engine.go:2586` 写的是 `.Key`（忘了括号）⇒ 日志里 728 条
//     `"key":"!ERROR:json: unsupported type: func() string"`——**域标签这一格从来不是指纹**，
//     排障的人拿着它去比对任何一把 Key 都对不上；
//  2. 401/403 与 5xx 走同一行"5xx 乘性减"⇒ 运维被支去抬超时/换模型，而真凶是凭证失效。
//
// 这一族没有可断言的返回值（日志不进 API），所以按"调用形态"做源码级锁：
// 钉的是**那一行真的会写出去的东西**，并配两条负向（func 值 / 混档文案不许回来）。
// ============================================
package engine

import (
	"strings"
	"testing"
)

// readEngineSrc 复用 glossary_test.go 里已有的同名助手（同包，不重复声明）。

// TestConfigFailLogUsesKeyFingerprint L1：fail-fast 那一行的 "key" 必须是字符串指纹。
func TestConfigFailLogUsesKeyFingerprint(t *testing.T) {
	src := readEngineSrc(t, "engine.go")
	idx := strings.Index(src, `"上游配置故障，已试阶段内候选仍失败，fail-fast 不回落初翻模型"`)
	if idx < 0 {
		t.Fatal("fail-fast 日志行不见了（改名可以，但必须同时更新本锁——别静默删掉这行读数）")
	}
	// 该日志可能跨两行（行尾续行），把紧随其后的 400 字节一起纳入。
	tail := src[idx:]
	if len(tail) > 400 {
		tail = tail[:400]
	}
	if strings.Contains(tail, "adaptiveDomainFromStatus(base, model, key, err).Key)") {
		t.Fatal("日志里的 key 仍是 `.Key`（func 值）——会打成 \"unsupported type: func() string\"，必须用 .KeyFP 或 .Key()")
	}
	if !strings.Contains(tail, ".KeyFP") {
		t.Fatal("fail-fast 日志必须写域键指纹（.KeyFP）；写 .Key() 也允许，但两者都得是本锁点名的形态")
	}
}

// TestAdaptiveAuthBranchPrecedesServerBranch L2/L3：auth 档必须排在 5xx 档之前。
func TestAdaptiveAuthBranchPrecedesServerBranch(t *testing.T) {
	src := readEngineSrc(t, "adaptive_rate.go")
	auth := strings.Index(src, "case isAuthErr(err):")
	server := strings.Index(src, "case isServerError(err):")
	if auth < 0 || server < 0 {
		t.Fatalf("adaptiveObserve 的两个分档缺失（auth=%d server=%d）", auth, server)
	}
	if auth > server {
		t.Fatal("isAuthErr 分支必须排在 isServerError 之前——isServerError 含 401，顺序反了 401 就会被按 5xx 乘性减")
	}
	// 凭证档必须自己带 code 读数（否则排障只能看文案猜是 401 还是 403）。
	authBlock := src[auth:server]
	if !strings.Contains(authBlock, `"code", code`) {
		t.Fatal("凭证失效日志必须带真实 code（401 与 403 的动作不同：换键 vs 开权限）")
	}
	if strings.Contains(authBlock, "ObserveServerError") {
		t.Fatal("凭证失效分支不许调用 ObserveServerError（那正是被治掉的缺陷形态）")
	}
}

// TestServerErrorLogCarriesCode L3：5xx 那一行必须带 code，且文案点明 5xx。
func TestServerErrorLogCarriesCode(t *testing.T) {
	src := readEngineSrc(t, "adaptive_rate.go")
	idx := strings.Index(src, `"自适应调速：5xx 乘性减"`)
	if idx < 0 {
		t.Fatal("5xx 日志文案不见了（它可以改，但本锁要一起改——别让 401 与 5xx 又混成一行）")
	}
	block := src[idx:]
	if len(block) > 300 {
		block = block[:300]
	}
	if !strings.Contains(block, `"code", code`) {
		t.Fatal("5xx 日志必须带真实状态码：\"抬哪个超时\"要靠它区分 500/502/503")
	}
	// 负向：日志字段不许把 error 文案当结构体塞进去（老形态会打出 func 值/整个 struct）。
	if strings.Contains(block, `"err", err`) {
		t.Fatal("日志里不许塞 error 值（结构化 JSON 会失真，且可能带 Key 片段）")
	}
}
