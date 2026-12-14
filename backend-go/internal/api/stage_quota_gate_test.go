// ============================================================================
// stage_quota_gate_test.go — 方案 B4（rpm/tpm 写侧校验与回读）＋ 方案 F4 阶段卡三段
// （2026-12-13 工单152）。
//
// B4 锁的是「复核腿无法声明真实配额」那条链：stage_models 里 rpm/tpm 全为空，面板白名单
// 还会在保存时把这两个字段抹掉，于是复核腿只能吃 adaptiveReviewDefaultRPM=50 兜底、
// 429 前从不限速。这里判「保存→读回仍在」与「越界 400 且库内一字未动」。
//
// F4 阶段卡三段（与全局/路由两口成对）：
//
//	① 旧值明文 ＋ 提交掩码 ⇒ 库内仍是旧明文（主档与候选各判一次）；
//	② 旧值本身是掩码 ＋ 提交掩码 ⇒ 400，且 stage_models 库内字节逐字节等值；
//	③ 旧值明文 ＋ 提交新明文 ⇒ 落新值；
//	④ 3 个候选删掉第一条后保存 ⇒ 剩下两条各拿回**自己的** Key（身份匹配，不许按下标错位），
//	  且**不许**出现被置空（"下标越界 ⇒ 置空 ⇒ 继承全局密钥"是旧缺陷的静默形态）。
//
// 方言口径（AGENTS §一·4）：经 newModelsSaveServer 自钉内存 SQLite。
// ============================================================================
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"translator/internal/config"
	"translator/internal/store"
)

// getStageModels 以超管身份读阶段配置并解成结构体（含候选与 rpm/tpm）。
func getStageModels(t *testing.T, s *Server, token string) config.StageModels {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/models/stage", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.handleStageModels(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("读阶段配置应 200，实际 %d：%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Stages config.StageModels `json:"stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析阶段响应失败: %v", err)
	}
	return payload.Stages
}

// stageRawBytes stage_models 库内原始字节（判"库内零改动"用）。
func stageRawBytes(t *testing.T, s *Server) string {
	t.Helper()
	v, err := s.Store.GetConfig("stage_models")
	if err != nil {
		t.Fatalf("读 stage_models 失败: %v", err)
	}
	return v
}

// stageWithQuota 构造一份带 rpm/tpm 的阶段载荷（主档 + 1 个候选）。
func stageWithQuota(primaryRPM, primaryTPM, candRPM, candTPM int) map[string]interface{} {
	return map[string]interface{}{
		config.StageReview: map[string]interface{}{
			"provider": "primary", "api_base": "https://p.example/v1", "api_key": "sk-primary-REAL", "model": "model-p",
			"rpm": primaryRPM, "tpm": primaryTPM,
			"candidates": []map[string]interface{}{
				{"provider": "backup", "api_base": "https://b.example/v1", "api_key": "sk-backup-REAL", "model": "model-b",
					"rpm": candRPM, "tpm": candTPM},
			},
		},
	}
}

// TestStageSaveRoundTripsRPMTPM B4：保存→读回→rpm/tpm 仍在（主档与候选各判一次）。
func TestStageSaveRoundTripsRPMTPM(t *testing.T) {
	s, token := newModelsSaveServer(t)

	if code, out := postStages(t, s, token, stageWithQuota(60, 90000, 30, 45000)); code != http.StatusOK {
		t.Fatalf("保存应 200，实际 %d：%v", code, out)
	}
	// 库内原文也必须带这两个字段（catch 前端/后端任一侧白名单抹字段）。
	raw := stageRawBytes(t, s)
	if !strings.Contains(raw, `"rpm":60`) || !strings.Contains(raw, `"tpm":90000`) {
		t.Errorf("主档 rpm/tpm 未落库: %s", raw)
	}
	if !strings.Contains(raw, `"rpm":30`) || !strings.Contains(raw, `"tpm":45000`) {
		t.Errorf("候选 rpm/tpm 未落库: %s", raw)
	}

	got := getStageModels(t, s, token)[config.StageReview]
	if got.RPM != 60 || got.TPM != 90000 {
		t.Errorf("主档读回不一致: rpm=%d tpm=%d", got.RPM, got.TPM)
	}
	if len(got.Candidates) != 1 || got.Candidates[0].RPM != 30 || got.Candidates[0].TPM != 45000 {
		t.Errorf("候选读回不一致: %+v", got.Candidates)
	}
}

// TestStageSaveRejectsOutOfRangeRPMTPM B4：越界 400 整批不收、库内一字未动。
func TestStageSaveRejectsOutOfRangeRPMTPM(t *testing.T) {
	cases := []struct {
		name string
		st   map[string]interface{}
	}{
		{"主档 rpm 超上限", stageWithQuota(100001, 0, 0, 0)},
		{"主档 rpm 负数", stageWithQuota(-1, 0, 0, 0)},
		{"主档 tpm 超上限", stageWithQuota(0, 10000001, 0, 0)},
		{"主档 tpm 负数", stageWithQuota(0, -1, 0, 0)},
		{"候选 rpm 超上限", stageWithQuota(0, 0, 100001, 0)},
		{"候选 tpm 超上限", stageWithQuota(0, 0, 0, 10000001)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, token := newModelsSaveServer(t)
			// 先建立一份合法基线，再验证越界那次一字未改。
			if code, out := postStages(t, s, token, stageWithQuota(50, 50000, 20, 20000)); code != http.StatusOK {
				t.Fatalf("基线保存应 200，实际 %d：%v", code, out)
			}
			before := stageRawBytes(t, s)
			code, out := postStages(t, s, token, tc.st)
			if code != http.StatusBadRequest {
				t.Fatalf("越界应 400，实际 %d：%v", code, out)
			}
			if after := stageRawBytes(t, s); after != before {
				t.Errorf("被拒的保存改动了库内 stage_models:\nbefore=%s\nafter =%s", before, after)
			}
		})
	}
}

// TestStageSaveMaskBackfill F4 阶段卡三腿（①②③）。
func TestStageSaveMaskBackfill(t *testing.T) {
	t.Run("旧明文+掩码⇒回填旧明文", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		if code, out := postStages(t, s, token, stageWithQuota(0, 0, 0, 0)); code != http.StatusOK {
			t.Fatalf("种子保存应 200，实际 %d：%v", code, out)
		}
		// 读回掩码原样回传（＝未修改）。
		masked := getStageModels(t, s, token)[config.StageReview]
		if !strings.Contains(masked.APIKey, "****") || !strings.Contains(masked.Candidates[0].APIKey, "****") {
			t.Fatalf("读回值应为掩码: %+v", masked)
		}
		if code, out := postStages(t, s, token, map[string]interface{}{
			config.StageReview: masked,
		}); code != http.StatusOK {
			t.Fatalf("掩码回传保存应 200，实际 %d：%v", code, out)
		}
		snap := stageSnapshot(t, s.Store)[config.StageReview]
		if dec := store.DecryptSecret(snap.APIKey); dec != "sk-primary-REAL" {
			t.Errorf("主档回填错误: %q", dec)
		}
		if len(snap.Candidates) != 1 || store.DecryptSecret(snap.Candidates[0].APIKey) != "sk-backup-REAL" {
			t.Errorf("候选回填错误: %+v", snap.Candidates)
		}
	})

	t.Run("旧掩码+掩码⇒400且库内不变", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		seed := `{"review":{"provider":"primary","api_base":"https://p.example/v1","api_key":"sk-p****REAL","model":"model-p"}}`
		if err := s.Store.SetConfig("stage_models", seed); err != nil {
			t.Fatalf("写入存量掩码行失败: %v", err)
		}
		before := stageRawBytes(t, s)
		code, out := postStages(t, s, token, map[string]interface{}{
			config.StageReview: map[string]interface{}{
				"provider": "primary", "api_base": "https://p.example/v1", "api_key": "sk-p****REAL", "model": "model-p",
			},
		})
		if code != http.StatusBadRequest {
			t.Fatalf("源本身是掩码应 400，实际 %d：%v", code, out)
		}
		if after := stageRawBytes(t, s); after != before {
			t.Errorf("被拒的保存改动了库内字节:\nbefore=%s\nafter =%s", before, after)
		}
	})

	t.Run("旧明文+新明文⇒落新值", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		if code, out := postStages(t, s, token, stageWithQuota(0, 0, 0, 0)); code != http.StatusOK {
			t.Fatalf("种子保存应 200，实际 %d：%v", code, out)
		}
		code, out := postStages(t, s, token, map[string]interface{}{
			config.StageReview: map[string]interface{}{
				"provider": "primary", "api_base": "https://p.example/v1", "api_key": "sk-primary-NEW", "model": "model-p",
				"candidates": []map[string]interface{}{
					{"provider": "backup", "api_base": "https://b.example/v1", "api_key": "sk-backup-NEW", "model": "model-b"},
				},
			},
		})
		if code != http.StatusOK {
			t.Fatalf("新明文保存应 200，实际 %d：%v", code, out)
		}
		snap := stageSnapshot(t, s.Store)[config.StageReview]
		if dec := store.DecryptSecret(snap.APIKey); dec != "sk-primary-NEW" {
			t.Errorf("主档新明文未落地: %q", dec)
		}
		if len(snap.Candidates) != 1 || store.DecryptSecret(snap.Candidates[0].APIKey) != "sk-backup-NEW" {
			t.Errorf("候选新明文未落地: %+v", snap.Candidates)
		}
	})
}

// TestStageSaveDeleteFirstCandidateKeepsOwnKeys F4 阶段卡第4腿：
// 3 个候选删掉第一条后保存 ⇒ 剩下两条各拿回自己的 Key（身份匹配），不许置空。
func TestStageSaveDeleteFirstCandidateKeepsOwnKeys(t *testing.T) {
	s, token := newModelsSaveServer(t)

	seed3 := map[string]interface{}{
		config.StageReview: map[string]interface{}{
			"provider": "primary", "api_base": "https://p.example/v1", "api_key": "sk-primary-REAL", "model": "model-p",
			"candidates": []map[string]interface{}{
				{"provider": "c1", "api_base": "https://c1.example/v1", "api_key": "sk-c1-REAL", "model": "model-1"},
				{"provider": "c2", "api_base": "https://c2.example/v1", "api_key": "sk-c2-REAL", "model": "model-2"},
				{"provider": "c3", "api_base": "https://c3.example/v1", "api_key": "sk-c3-REAL", "model": "model-3"},
			},
		},
	}
	if code, out := postStages(t, s, token, seed3); code != http.StatusOK {
		t.Fatalf("种子保存应 200，实际 %d：%v", code, out)
	}

	// 模拟面板：读回（全掩码）后删掉第一个候选，再整档保存。
	masked := getStageModels(t, s, token)[config.StageReview]
	if len(masked.Candidates) != 3 {
		t.Fatalf("读回候选数应为 3，实际 %d", len(masked.Candidates))
	}
	masked.Candidates = masked.Candidates[1:]
	if code, out := postStages(t, s, token, map[string]interface{}{
		config.StageReview: masked,
	}); code != http.StatusOK {
		t.Fatalf("删候选后保存应 200，实际 %d：%v", code, out)
	}

	snap := stageSnapshot(t, s.Store)[config.StageReview]
	if len(snap.Candidates) != 2 {
		t.Fatalf("期望 2 个候选，实际 %d", len(snap.Candidates))
	}
	want := []struct{ base, key string }{
		{"https://c2.example/v1", "sk-c2-REAL"},
		{"https://c3.example/v1", "sk-c3-REAL"},
	}
	for i, c := range snap.Candidates {
		if c.APIBase != want[i].base {
			t.Fatalf("候选顺序错位: [%d]=%s want %s", i, c.APIBase, want[i].base)
		}
		dec := store.DecryptSecret(c.APIKey)
		if dec == "" {
			t.Errorf("候选 %d 的 Key 被置空（旧缺陷：置空＝静默继承全局密钥）", i)
		}
		if dec != want[i].key {
			t.Errorf("候选 %d 拿到的不是自己的 Key: got %q want %q（下标错位＝用别家 Key 打自己的端点）", i, dec, want[i].key)
		}
	}
}
