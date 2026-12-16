// ============ number_claim_probe_test.go · 数字语义认领档 Key 健康观测锁（2026-12-16）============
// 钉住方案 §4.4：
//  1. 探针读 initial_evals 档（taskType 非 review），配置该档 Key 时能探到 ok/invalid；
//  2. 未独立配该档 ⇒ unknown 放行；只配 review_evals 不得被 initial 探针误读；
//  3. NUMBER_CLAIM_PROBE=0 ⇒ /api/health 两个字段都不出现（逐字节回退）；
//  4. /api/health 真把两格接出去（字段级守卫）。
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

// seedInitialEvals 给 store 写 stage_models.initial_evals（按生产形态写密文）。
func seedInitialEvals(t *testing.T, s *Server, base, key string) {
	t.Helper()
	m := config.StageModels{
		config.StageInitialEvals: {APIBase: base, APIKey: store.EncryptSecret(key), Model: "judge-test"},
	}
	raw, _ := json.Marshal(m)
	if err := s.Store.SetConfig("stage_models", string(raw)); err != nil {
		t.Fatalf("写 stage_models 失败：%v", err)
	}
}

// waitNumberClaimProbeStatus 轮询等认领探针落到期望档位。
func waitNumberClaimProbeStatus(t *testing.T, want string) numberClaimProbeEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		numberClaimProbeMu.Lock()
		cur := numberClaimProbeCur
		numberClaimProbeMu.Unlock()
		if cur.status == want && cur.checkedAt > 0 {
			return cur
		}
		time.Sleep(10 * time.Millisecond)
	}
	numberClaimProbeMu.Lock()
	cur := numberClaimProbeCur
	numberClaimProbeMu.Unlock()
	t.Fatalf("等待认领探针状态 %q 超时，当前缓存=%+v", want, cur)
	return cur
}

// TestNumberClaimProbeReadsInitialEvals 认领探针读 initial_evals 档：ok/invalid 两向。
func TestNumberClaimProbeReadsInitialEvals(t *testing.T) {
	t.Setenv("NUMBER_CLAIM_PROBE", "1")
	t.Setenv("NUMBER_CLAIM_PROBE_TTL_SEC", "300")
	resetNumberClaimProbe()
	t.Cleanup(resetNumberClaimProbe)

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer sk-initial-ok" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer okSrv.Close()
	s, _ := newModelsSaveServer(t)
	s.Cfg.OnlineAPIBase = "http://127.0.0.1:1"
	s.Cfg.OnlineAPIKey = "sk-global"
	seedInitialEvals(t, s, okSrv.URL, "sk-initial-ok")

	if st, _ := s.numberClaimProbeState(context.Background()); st != llmKeyProbeUnknown {
		t.Fatalf("首读必须 unknown（异步探测），实得 %q", st)
	}
	waitNumberClaimProbeStatus(t, llmKeyProbeOK)

	// 换一把 401 的 Key ⇒ 指纹变化 ⇒ 立即 unknown，再落 invalid。
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer badSrv.Close()
	seedInitialEvals(t, s, badSrv.URL, "sk-initial-bad")
	resetNumberClaimProbe()
	if st, _ := s.numberClaimProbeState(context.Background()); st != llmKeyProbeUnknown {
		t.Fatalf("换 Key 后首读应 unknown，实得 %q", st)
	}
	waitNumberClaimProbeStatus(t, llmKeyProbeInvalid)
}

// TestNumberClaimProbeDoesNotReadReviewEvals 只配 review_evals 时 initial 探针必须 unknown（证 taskType 非 review）。
func TestNumberClaimProbeDoesNotReadReviewEvals(t *testing.T) {
	t.Setenv("NUMBER_CLAIM_PROBE", "1")
	resetNumberClaimProbe()
	t.Cleanup(resetNumberClaimProbe)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	s, _ := newModelsSaveServer(t)
	s.Cfg.OnlineAPIBase = "http://127.0.0.1:1"
	s.Cfg.OnlineAPIKey = "sk-global"
	seedReviewEvals(t, s, srv.URL, "sk-review-only")
	st, checked := s.numberClaimProbeState(context.Background())
	if st != llmKeyProbeUnknown || checked != 0 {
		t.Fatalf("只配 review_evals 时认领探针应 unknown（探的是 initial_evals），实得 %q/%d", st, checked)
	}
}

// TestHealthExportsNumberClaimProbeFields 健康面接出两格字段、关档字段消失。
func TestHealthExportsNumberClaimProbeFields(t *testing.T) {
	t.Setenv("NUMBER_CLAIM_PROBE", "1")
	s, _ := newModelsSaveServer(t)
	rec := httptest.NewRecorder()
	s.handleHealth(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	body := rec.Body.String()
	for _, key := range []string{`"number_claim_probe":`, `"number_claim_probe_checked_at":`} {
		if !strings.Contains(body, key) {
			t.Fatalf("/api/health 缺字段 %s", key)
		}
	}
	t.Setenv("NUMBER_CLAIM_PROBE", "0")
	rec2 := httptest.NewRecorder()
	s.handleHealth(rec2, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	body2 := rec2.Body.String()
	if strings.Contains(body2, `"number_claim_probe":`) || strings.Contains(body2, `"number_claim_probe_checked_at":`) {
		t.Fatal("NUMBER_CLAIM_PROBE=0 时健康面不应出现认领探针字段")
	}
}
