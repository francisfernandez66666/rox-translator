// ============================================================================
// model_routes_mask_backfill_test.go — 方案 F4（2026-12-13 工单152）：
// 「模型路由」保存口（handleModelRoutesSave）的掩码回填不得以「掩码」为源。
//
// 三个写侧里这一口按 `api_base+model` 双字段身份匹配回填（既有口径），F4 只补一道判：
// **命中旧值之后还要判旧值本身可用**（非空 ∧ 非掩码）——旧写法只判"提交的是掩码"，
// 库里那条若本身就是掩码就原样再写回，路由继续静默停用，而屏幕上是"保存成功"。
//
// 三条腿（与另两口成对，只测一条＝半把尺子）：
//
//	① 旧值明文 ＋ 提交掩码 ⇒ 保存后库内仍是旧明文（正向对照，回填本身还在）；
//	② 旧值本身是掩码 ＋ 提交掩码 ⇒ 400，且 model_routes 库内字节逐字节等值（判据看库，不看返回码）；
//	③ 旧值明文 ＋ 提交新明文 ⇒ 落新值（证明不是"一律拒"）。
//
// 方言口径（AGENTS §一·4）：经 newModelsSaveServer 自钉内存 SQLite。
// ============================================================================
package api

import (
	"net/http"
	"testing"
)

// TestModelRoutesSaveMaskBackfill F4 三腿（路由保存口）。
func TestModelRoutesSaveMaskBackfill(t *testing.T) {
	t.Run("旧明文+掩码⇒回填旧明文", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		if code := postRoutesSave(t, s, token, []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-REAL", "model": "model-a"},
		}); code != http.StatusOK {
			t.Fatalf("种子保存应 200，实际 %d", code)
		}
		code := postRoutesSave(t, s, token, []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-a****REAL", "model": "model-a"},
		})
		if code != http.StatusOK {
			t.Fatalf("掩码回填保存应 200，实际 %d", code)
		}
		if got := s.loadRoutesDecrypted(); len(got) != 1 || got[0].APIKey != "sk-routeA-REAL" {
			t.Errorf("掩码回填失败: %+v", got)
		}
	})

	t.Run("旧掩码+掩码⇒400且库内不变", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		seed := `[{"provider":"routeA","api_base":"https://a.example/v1","api_key":"sk-a****REAL","model":"model-a"}]`
		if err := s.Store.SetConfig("model_routes", seed); err != nil {
			t.Fatalf("写入存量掩码行失败: %v", err)
		}
		before := storedRoutesBytes(t, s)
		code := postRoutesSave(t, s, token, []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-a****REAL", "model": "model-a"},
		})
		if code != http.StatusBadRequest {
			t.Fatalf("源本身是掩码应 400，实际 %d", code)
		}
		if after := storedRoutesBytes(t, s); after != before {
			t.Errorf("被拒的保存改动了库内字节:\nbefore=%s\nafter =%s", before, after)
		}
	})

	t.Run("旧明文+新明文⇒落新值", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		if code := postRoutesSave(t, s, token, []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-OLD", "model": "model-a"},
		}); code != http.StatusOK {
			t.Fatalf("种子保存应 200，实际 %d", code)
		}
		code := postRoutesSave(t, s, token, []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-NEW", "model": "model-a"},
		})
		if code != http.StatusOK {
			t.Fatalf("新明文保存应 200，实际 %d", code)
		}
		if got := s.loadRoutesDecrypted(); len(got) != 1 || got[0].APIKey != "sk-routeA-NEW" {
			t.Errorf("新明文未落地: %+v", got)
		}
	})
}
