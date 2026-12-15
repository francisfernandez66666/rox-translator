// ============ evals_key_probe_test.go · 工单153 E 条：evals 档 Key 健康观测 ============
//
// 锁定现网"全局探针 ok / 评分腿 401"的分裂形态在健康面可见：
//  1. stage_models.review_evals 配了一把失效 Key（401）⇒ evals_key_probe=invalid，
//     而 llm_key_probe（全局快照那把）仍 ok——两格互不影响；
//  2. 没配 review_evals 独立档（继承全局）⇒ unknown 放行，不改变现有行为；
//  3. EVALS_KEY_PROBE=0 ⇒ /api/health 两个新字段都不出现（逐字节回退）；
//  4. health 面真把这两格接出去（守卫级：判据全绿但没人调用＝零读数）。
//
// 复用 newModelsSaveServer 的内存 SQLite 夹具（方言钉死 SQLite），假上游用 httptest。
// =============================================
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"translator/internal/config"
	"translator/internal/store"
)

// seedReviewEvals 给 store 写一份 stage_models，其中 review_evals 指向指定的 base/key。
// ★ 按生产形态写密文（写侧 encryptStage 用 store.EncryptSecret）：夹具若写真文，
//
//	会掩盖「resolveJudge 把 enc:v1: 密文当 Bearer 发出」这类缺陷（工单153 现网实证）。
func seedReviewEvals(t *testing.T, s *Server, base, key string) {
	t.Helper()
	m := config.StageModels{
		config.StageReviewEvals: {APIBase: base, APIKey: store.EncryptSecret(key), Model: "judge-test"},
	}
	raw, _ := json.Marshal(m)
	if err := s.Store.SetConfig("stage_models", string(raw)); err != nil {
		t.Fatalf("写 stage_models 失败：%v", err)
	}
}

// waitEvalsProbeStatus 轮询等 evals 探针落到期望档位，超时即判失败。
func waitEvalsProbeStatus(t *testing.T, want string) evalsKeyProbeEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		evalsKeyProbeMu.Lock()
		cur := evalsKeyProbeCur
		evalsKeyProbeMu.Unlock()
		if cur.status == want && cur.checkedAt > 0 {
			return cur
		}
		time.Sleep(10 * time.Millisecond)
	}
	evalsKeyProbeMu.Lock()
	cur := evalsKeyProbeCur
	evalsKeyProbeMu.Unlock()
	t.Fatalf("等待 evals 探针状态 %q 超时，当前缓存=%+v", want, cur)
	return cur
}

// TestEvalsKeyProbeSplitInvalidVersusGlobalOK 评分腿 invalid、全局探针仍 ok 的分裂形态。
func TestEvalsKeyProbeSplitInvalidVersusGlobalOK(t *testing.T) {
	t.Setenv("EVALS_KEY_PROBE_TTL_SEC", "300")
	t.Setenv("EVALS_KEY_PROBE", "1")
	resetEvalsKeyProbe()
	resetLLMKeyProbe()
	t.Cleanup(func() { resetEvalsKeyProbe(); resetLLMKeyProbe() })

	// 全局假上游：200（全局 Key 没失效）。
	global := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer global.Close()
	// review_evals 假上游：401（评分腿 Key 失效）。
	judge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer judge.Close()

	s, _ := newModelsSaveServer(t)
	s.Cfg.OnlineAPIBase = global.URL
	s.Cfg.OnlineAPIKey = "sk-global-ok"
	seedReviewEvals(t, s, judge.URL, "sk-review-invalid")

	// evals 探针：首次异步，轮询应落到 invalid。
	st, _ := s.evalsKeyProbeState(context.Background())
	if st != llmKeyProbeUnknown {
		t.Fatalf("首读必须回 unknown（异步探测），实得 %q", st)
	}
	waitEvalsProbeStatus(t, llmKeyProbeInvalid)
	// 全局探针仍 ok（两格分裂）——显式拨一次全局探针读点。
	s.llmKeyProbeState(context.Background())
	waitProbeStatus(t, llmKeyProbeOK)
}

// TestEvalsKeyProbeDecryptsCipherKey 库内 review_evals key 是 enc:v1: 密文时，探针必须
// 解密成明文再当 Bearer 发出（工单153 现网：密文当 key 恒 401 ⇒ 健康面假 invalid）。
// 假上游只在 Bearer 等于明文时回 200，密文/损坏值一律 401——修复前这条必红在 invalid。
func TestEvalsKeyProbeDecryptsCipherKey(t *testing.T) {
	t.Setenv("EVALS_KEY_PROBE_TTL_SEC", "300")
	t.Setenv("EVALS_KEY_PROBE", "1")
	resetEvalsKeyProbe()
	t.Cleanup(resetEvalsKeyProbe)

	const plainKey = "pk-mobwo-REAL-plaintext"
	judge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+plainKey {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer judge.Close()

	s, _ := newModelsSaveServer(t)
	s.Cfg.OnlineAPIBase = "http://127.0.0.1:1"
	s.Cfg.OnlineAPIKey = "sk-global"
	seedReviewEvals(t, s, judge.URL, plainKey) // helper 内部 store.EncryptSecret 写密文

	st, _ := s.evalsKeyProbeState(context.Background())
	if st != llmKeyProbeUnknown {
		t.Fatalf("首读必须回 unknown（异步探测），实得 %q", st)
	}
	waitEvalsProbeStatus(t, llmKeyProbeOK) // 密文被正确解密 ⇒ 假上游收到明文 Bearer ⇒ ok
}

// TestEvalsKeyProbeUnconfiguredIsUnknown 未配独立档按 unknown 放行。
func TestEvalsKeyProbeUnconfiguredIsUnknown(t *testing.T) {
	t.Setenv("EVALS_KEY_PROBE", "1")
	resetEvalsKeyProbe()
	t.Cleanup(resetEvalsKeyProbe)
	s, _ := newModelsSaveServer(t)
	s.Cfg.OnlineAPIBase = "http://127.0.0.1:1"
	s.Cfg.OnlineAPIKey = "sk-global"
	// stage_models 未配 review_evals ⇒ ResolveJudgeForProbe.Configured=false ⇒ unknown 放行。
	st, checked := s.evalsKeyProbeState(context.Background())
	if st != llmKeyProbeUnknown || checked != 0 {
		t.Fatalf("未配独立档应 unknown/0，实得 %q/%d", st, checked)
	}
}

// TestHealthExportsEvalsKeyProbeFields 健康面接出两格字段、关档字段消失。
func TestHealthExportsEvalsKeyProbeFields(t *testing.T) {
	t.Setenv("EVALS_KEY_PROBE", "1")
	s, _ := newModelsSaveServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	s.handleHealth(rec, req)
	body := rec.Body.String()
	for _, key := range []string{`"evals_key_probe":`, `"evals_key_probe_checked_at":`} {
		if !strings.Contains(body, key) {
			t.Fatalf("/api/health 缺字段 %s（守卫：判据全绿但没接出＝零读数）", key)
		}
	}
	// 关档：两字段都不出现。
	t.Setenv("EVALS_KEY_PROBE", "0")
	rec2 := httptest.NewRecorder()
	s.handleHealth(rec2, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	body2 := rec2.Body.String()
	if strings.Contains(body2, `"evals_key_probe":`) || strings.Contains(body2, `"evals_key_probe_checked_at":`) {
		t.Fatal("EVALS_KEY_PROBE=0 时健康面不应出现 evals 探针字段")
	}
}
