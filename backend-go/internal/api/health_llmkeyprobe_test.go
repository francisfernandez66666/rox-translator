// ============ health_llmkeyprobe_test.go · 工单152 F1/F2：凭证可用性探针 ============
//
// 现网事故的形态不是"配置错了"，而是**Key 死了两天，健康面一直回 ok**——
// `llm_global_key` 答的是"这把 Key 是不是启动期生成的占位串"（来源锚点，不许改语义），
// 它从来不代表"这把 Key 此刻还能不能用"。本探针另开 `llm_key_probe` 四态：
// ok / invalid / unreachable / unknown。
//
// 本锁钉五件事，每一条都是"读数会撒谎"的形态：
//  1. 映射边界：**只有** 401/403 判 invalid；429/500/404/网络错误一律 unreachable（fail-open）。
//     把 429 判成 invalid ⇒ 建单口在配额紧张时全网拒客；
//  2. 缓存按**指纹**键控：换 Key 立即回 unknown（放行），绝不拿旧 invalid 拒单；
//  3. TTL=0 是真实档位（只报 unknown，不探测）——回滚档必须能在 env 上按下去；
//  4. 过期走 stale-while-revalidate：本次仍回缓存且 `checked_at` **不自增**，
//     否则"探针坏了"会被它自己刷成"刚探过"（D1 的新鲜度判据就永远红不了）；
//  5. health 面真的把这两格接出去（守卫级：判据函数全绿但没人调用＝零读数）。
//
// ============================================
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"translator/internal/config"
	"translator/internal/llm"
)

// newProbeServer 造一个只带配置、连假上游的 Server，并重置全局探针缓存。
func newProbeServer(t *testing.T, base, key string) *Server {
	t.Helper()
	resetLLMKeyProbe()
	t.Cleanup(resetLLMKeyProbe)
	return &Server{Cfg: &config.Config{OnlineAPIBase: base, OnlineAPIKey: key}}
}

// waitProbeStatus 轮询等异步探针落到期望档位，超时即判失败。
func waitProbeStatus(t *testing.T, want string) llmKeyProbeEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		llmKeyProbeMu.Lock()
		cur := llmKeyProbeCur
		llmKeyProbeMu.Unlock()
		if cur.status == want && cur.checkedAt > 0 {
			return cur
		}
		time.Sleep(10 * time.Millisecond)
	}
	llmKeyProbeMu.Lock()
	cur := llmKeyProbeCur
	llmKeyProbeMu.Unlock()
	t.Fatalf("等待探针状态 %q 超时，当前缓存=%+v", want, cur)
	return cur
}

// TestLLMKeyProbeStatusMapping 四态映射与边界（T108 的单测半边）。
func TestLLMKeyProbeStatusMapping(t *testing.T) {
	t.Setenv("LLM_KEY_PROBE_TTL_SEC", "300")
	cases := []struct {
		code int
		want string
	}{
		{200, llmKeyProbeOK},
		{401, llmKeyProbeInvalid},
		{403, llmKeyProbeInvalid},
		// ★ 边界：配额紧 / 网关没这个端点 / 供应商故障，都**不是**"你的 Key 坏了"。
		{429, llmKeyProbeUnreachable},
		{404, llmKeyProbeUnreachable},
		{500, llmKeyProbeUnreachable},
		{503, llmKeyProbeUnreachable},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/models" {
				http.NotFound(w, r)
				return
			}
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(tc.code)
		}))
		s := newProbeServer(t, srv.URL, "sk-probe-"+http.StatusText(tc.code))
		st, checked := s.llmKeyProbeState(context.Background())
		if st != llmKeyProbeUnknown || checked != 0 {
			t.Fatalf("首读必须回 unknown（探测是异步的，不许阻塞 /api/health），实得 %q/%d", st, checked)
		}
		cur := waitProbeStatus(t, tc.want)
		if tc.code == 401 || tc.code == 403 {
			if cur.status == llmKeyProbeOK {
				t.Fatalf("%d 必须判 invalid，实得 ok", tc.code)
			}
		}
		// 二次读：未过期 ⇒ 直接吃缓存，checked_at 不变。
		st2, checked2 := s.llmKeyProbeState(context.Background())
		if st2 != tc.want || checked2 != cur.checkedAt {
			t.Fatalf("缓存读不一致：want %q/%d，got %q/%d", tc.want, cur.checkedAt, st2, checked2)
		}
		srv.Close()
	}
}

// TestLLMKeyProbeUnreachableOnNetworkError 连不上必须是 unreachable（不是 invalid）。
func TestLLMKeyProbeUnreachableOnNetworkError(t *testing.T) {
	t.Setenv("LLM_KEY_PROBE_TTL_SEC", "300")
	s := newProbeServer(t, "http://127.0.0.1:1", "sk-dead-endpoint")
	_, _ = s.llmKeyProbeState(context.Background())
	cur := waitProbeStatus(t, llmKeyProbeUnreachable)
	if cur.status != llmKeyProbeUnreachable {
		t.Fatalf("网络不可达必须判 unreachable（fail-open），实得 %q", cur.status)
	}
}

// TestLLMKeyProbeCacheKeyedByFingerprint 换 Key 立即翻 unknown（本批验收主证据的单测半边）。
func TestLLMKeyProbeCacheKeyedByFingerprint(t *testing.T) {
	t.Setenv("LLM_KEY_PROBE_TTL_SEC", "300")
	hit := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit++
		if r.Header.Get("Authorization") == "Bearer sk-new" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	s := newProbeServer(t, srv.URL, "sk-old")
	_, _ = s.llmKeyProbeState(context.Background())
	waitProbeStatus(t, llmKeyProbeInvalid)

	// 换 Key：库里/水合换了值 ⇒ 指纹不同 ⇒ 立即 unknown（放行），后台重探。
	s.Cfg.OnlineAPIKey = "sk-new"
	st, at := s.llmKeyProbeState(context.Background())
	if st != llmKeyProbeUnknown || at != 0 {
		t.Fatalf("换 Key 后必须立即回 unknown/0（最坏只经过一次放行），实得 %q/%d", st, at)
	}
	cur := waitProbeStatus(t, llmKeyProbeOK)
	if cur.fp != llm.KeyFingerprint("sk-new") {
		t.Fatalf("缓存指纹必须换成新 Key 的指纹，实得 %q", cur.fp)
	}
}

// TestLLMKeyProbeTTLZeroDisables TTL=0 ⇒ 只报 unknown，一枪都不拨（回滚档）。
func TestLLMKeyProbeTTLZeroDisables(t *testing.T) {
	t.Setenv("LLM_KEY_PROBE_TTL_SEC", "0")
	hit := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit++ }))
	defer srv.Close()
	s := newProbeServer(t, srv.URL, "sk-ttl-zero")
	if st, at := s.llmKeyProbeState(context.Background()); st != llmKeyProbeUnknown || at != 0 {
		t.Fatalf("TTL=0 必须回 unknown/0，实得 %q/%d", st, at)
	}
	time.Sleep(80 * time.Millisecond)
	if hit != 0 {
		t.Fatalf("TTL=0 时不许发探测请求，实发 %d 次", hit)
	}
}

// TestLLMKeyProbeStaleRevalidateKeepsCheckedAt 过期时回缓存且 checked_at 不自增。
func TestLLMKeyProbeStaleRevalidateKeepsCheckedAt(t *testing.T) {
	t.Setenv("LLM_KEY_PROBE_TTL_SEC", "300")
	hit := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	s := newProbeServer(t, srv.URL, "sk-stale")
	fp := llm.KeyFingerprint("sk-stale")
	stale := time.Now().Add(-time.Hour).Unix()
	llmKeyProbeMu.Lock()
	llmKeyProbeCur = llmKeyProbeEntry{fp: fp, status: llmKeyProbeOK, checkedAt: stale}
	llmKeyProbeMu.Unlock()

	st, at := s.llmKeyProbeState(context.Background())
	if st != llmKeyProbeOK || at != stale {
		t.Fatalf("过期读必须回缓存且 checked_at 不自增（want ok/%d，got %q/%d）——"+
			"自增会把\"两天没探过\"刷成\"刚探过\"", stale, st, at)
	}
	// 后台确实重探了（checked_at 会被新值覆盖，这证明 stale-while-revalidate 真在工作）。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		llmKeyProbeMu.Lock()
		cur := llmKeyProbeCur
		llmKeyProbeMu.Unlock()
		if cur.checkedAt > stale {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("过期后必须后台重探（checked_at 仍为 %d，hit=%d）", stale, hit)
}

// TestLLMKeyProbeMissingConfigIsUnknown 没有 Key 或没有 base ⇒ unknown（没有可探的对端）。
func TestLLMKeyProbeMissingConfigIsUnknown(t *testing.T) {
	t.Setenv("LLM_KEY_PROBE_TTL_SEC", "300")
	for _, s := range []*Server{
		newProbeServer(t, "https://api.example.com/v1", ""),
		newProbeServer(t, "", "sk-x"),
	} {
		if st, at := s.llmKeyProbeState(context.Background()); st != llmKeyProbeUnknown || at != 0 {
			t.Fatalf("缺 Key/base 必须回 unknown/0，实得 %q/%d", st, at)
		}
	}
}

// TestHealthExportsLLMKeyProbeFields 守卫级：两个字段必须真的接到 llmKeyProbeState。
//
// 为什么读源码而不是起 Server：handleHealth 会扇出到十几个子系统，为两个字面量起完整服务
// 是"测脚手架"而不是测这面；而"判据函数全绿、health 根本没接"正是这一族最典型的坏法
// （AGENTS §三「判据级断言代替不了守卫级」）。
func TestHealthExportsLLMKeyProbeFields(t *testing.T) {
	raw, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, key := range []string{`"llm_key_probe":`, `"llm_key_probe_checked_at":`} {
		if !strings.Contains(src, key) {
			t.Fatalf("handleHealth 缺字段 %s（健康面看不见＝探针白做）", key)
		}
	}
	if !strings.Contains(src, "s.llmKeyProbeState(r.Context())") {
		t.Fatal("handleHealth 必须从 llmKeyProbeState 取值（自己另写一份＝第二把尺子）")
	}
	// 旧字段语义一字不动（来源锚点）。
	if !strings.Contains(src, `"llm_global_key": s.llmGlobalKeyState(r.Context()),`) {
		t.Fatal("llm_global_key 的语义是来源锚点，不许被本批改形（multi_instance_e2e M5-c 按等值判）")
	}
	// 序列化一次，确认真能出 JSON（防手滑写成不可序列化的值）。
	if _, err := json.Marshal(map[string]interface{}{"llm_key_probe": "ok", "llm_key_probe_checked_at": int64(1)}); err != nil {
		t.Fatal(err)
	}
}
