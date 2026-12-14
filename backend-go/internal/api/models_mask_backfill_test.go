// ============================================================================
// models_mask_backfill_test.go — 方案 F4（2026-12-13 工单152）：「全局模型」保存口的
// 掩码回填不得以「掩码」为源，且必须「同槽」。
//
// 锁定的缺陷本体（现网 401 归因指向"Key 失效"的那一族）：
//
//	旧写法按 `merged[i] ↔ oldRoutes[i]` 同一下标回填，并假定"合并列表结构与库内一致"。
//	这个前提有两个不成立的入口：
//	 ① `handleModelRoutesSave` 写入的是 req.Routes 原样、**从不 prepend 全局项** ⇒ 库里
//	    oldRoutes[0] 是第一条真路由；此时在「全局模型」tab 保存，merged[0]（全局槽）会拿到
//	    **别家路由的 Key**（用别人的 Key 打自己的端点，401 被读成"Key 失效"）。
//	 ② 库里已有全局项时，前端整表回传会拼出 [全局] + [全局, 路由…] ⇒ 每保存一次列表长一条。
//
// 四条腿（同槽四腿，专测 handleModelsSave）：
//
//	① 全局槽掩码只从 online_api_key 回填，绝不借 oldRoutes[0]（负向：≠ 路由 A 的 Key）；
//	② len(oldRoutes)==len(req.Routes) 时位置对齐仍在（两条各回自己的明文）；
//	③ 长度不等且身份匹配不到 ⇒ 400，库内零改动（不许猜）；
//	④ 整表已有同一条 global 项 ⇒ 保存后条数不变（去重，防列表自我增生）。
//
// 另三条 F4 通用腿（三个写侧各判一次的那一组，本文件负责全局/路由合并口）：
//
//	⑤ 旧值明文 ＋ 提交掩码 ⇒ 库内仍是旧明文（正向对照，证明回填本身还在）；
//	⑥ 旧值本身是掩码 ＋ 提交掩码 ⇒ 400，且库内字节逐字节等值；
//	⑦ 旧值明文 ＋ 提交新明文 ⇒ 落新值（证明不是"一律拒"）。
//
// 静态腿：`func hasMask` 只许是薄委托 `secret.IsSecretMasked`（M0522 的靶子）。
//
// 方言口径（AGENTS §一·4）：经 newModelsSaveServer 自钉内存 SQLite（具名 shared-cache DSN）。
// ============================================================================
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"translator/internal/store"
)

// postModelsSave 以超管身份调用「全局模型」保存口，返回状态码与响应体。
func postModelsSave(t *testing.T, s *Server, token string, body map[string]interface{}) (int, map[string]interface{}) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("序列化请求失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/models", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.handleModelsSave(rec, req)
	out := map[string]interface{}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// postRoutesSave 以超管身份调用「路由」保存口（该口从不 prepend 全局项）。
func postRoutesSave(t *testing.T, s *Server, token string, routes []map[string]interface{}) int {
	t.Helper()
	raw, err := json.Marshal(map[string]interface{}{"routes": routes})
	if err != nil {
		t.Fatalf("序列化请求失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/models/routes", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.handleModelRoutesSave(rec, req)
	return rec.Code
}

// seedOnlineKey 直接把在线翻译 Key 写库（模拟运营此前配好的全局 Key）。
func seedOnlineKey(t *testing.T, s *Server, plain string) {
	t.Helper()
	if err := s.Store.SetConfig("online_api_key", store.EncryptSecret(plain)); err != nil {
		t.Fatalf("写入 online_api_key 失败: %v", err)
	}
}

// storedRoutesBytes 读 model_routes 库内原始字节（判"库内零改动"用，不看返回码）。
func storedRoutesBytes(t *testing.T, s *Server) string {
	t.Helper()
	v, err := s.Store.GetConfig("model_routes")
	if err != nil {
		t.Fatalf("读 model_routes 失败: %v", err)
	}
	return v
}

// TestModelsSaveMaskGlobalSlotOnlyFromOnlineKey 同槽①：全局槽的掩码只从 online_api_key 回填。
//
// 现场形态：库里 oldRoutes[0] 是路由 A（路由 tab 存的，无全局前置项），运营在「全局模型」
// tab 只改了 rpm 之类无关字段、Key 位置留着掩码 ⇒ 旧写法会把路由 A 的 Key 填进全局槽。
func TestModelsSaveMaskGlobalSlotOnlyFromOnlineKey(t *testing.T) {
	s, token := newModelsSaveServer(t)

	// 种子：路由 tab 只写一条路由 A（不 prepend 全局项）；全局 Key 另存 online_api_key。
	if code := postRoutesSave(t, s, token, []map[string]interface{}{
		{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-REAL", "model": "model-a"},
	}); code != http.StatusOK {
		t.Fatalf("种子路由保存应 200，实际 %d", code)
	}
	seedOnlineKey(t, s, "sk-global-REAL")

	// 全局模型 tab 保存：提交掩码 Key（＝未修改），无 routes。
	code, out := postModelsSave(t, s, token, map[string]interface{}{
		"api_base": "https://g.example/v1",
		"model":    "model-g",
		"api_key":  "sk-g****REAL", // 任意掩码形态
	})
	if code != http.StatusOK {
		t.Fatalf("全局保存应 200，实际 %d：%v", code, out)
	}

	got := s.loadRoutesDecrypted()
	if len(got) != 1 {
		t.Fatalf("期望合并后 1 条（全局项），实际 %d：%+v", len(got), got)
	}
	if got[0].Provider != "global" || got[0].Model != "model-g" {
		t.Fatalf("首条应为全局项，实际 %+v", got[0])
	}
	// 正向：拿到的是 online_api_key 那份。
	if got[0].APIKey != "sk-global-REAL" {
		t.Errorf("全局槽回填应取 online_api_key，实际 %q", got[0].APIKey)
	}
	// 负向（本轮缺陷的最小复现）：绝不能借 oldRoutes[0]（路由 A）的 Key。
	if got[0].APIKey == "sk-routeA-REAL" {
		t.Errorf("全局槽借了路由 A 的 Key（跨槽回填，正是 401 归因指向 Key 失效的根因）")
	}
}

// TestModelsSaveMaskPositionAlignStillWorks 同槽②：条数相等时位置对齐仍在。
func TestModelsSaveMaskPositionAlignStillWorks(t *testing.T) {
	s, token := newModelsSaveServer(t)

	if code := postRoutesSave(t, s, token, []map[string]interface{}{
		{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-REAL", "model": "model-a"},
		{"provider": "routeB", "api_base": "https://b.example/v1", "api_key": "sk-routeB-REAL", "model": "model-b"},
	}); code != http.StatusOK {
		t.Fatalf("种子路由保存应 200，实际 %d", code)
	}

	// 两条都用掩码回传（＝未修改），无全局单模型字段 ⇒ off=0，merged 条数 == oldRoutes 条数。
	code, out := postModelsSave(t, s, token, map[string]interface{}{
		"routes": []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-a****REAL", "model": "model-a"},
			{"provider": "routeB", "api_base": "https://b.example/v1", "api_key": "sk-b****REAL", "model": "model-b"},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("保存应 200，实际 %d：%v", code, out)
	}
	got := s.loadRoutesDecrypted()
	if len(got) != 2 {
		t.Fatalf("期望 2 条路由，实际 %d", len(got))
	}
	if got[0].APIKey != "sk-routeA-REAL" || got[1].APIKey != "sk-routeB-REAL" {
		t.Errorf("位置对齐回填错位: got [%q %q]", got[0].APIKey, got[1].APIKey)
	}
}

// TestModelsSaveMaskLengthMismatchUnmatchedRejected 同槽③：长度不等 + 身份匹配不到 ⇒ 400 且库内零改动。
func TestModelsSaveMaskLengthMismatchUnmatchedRejected(t *testing.T) {
	s, token := newModelsSaveServer(t)

	if code := postRoutesSave(t, s, token, []map[string]interface{}{
		{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-REAL", "model": "model-a"},
		{"provider": "routeB", "api_base": "https://b.example/v1", "api_key": "sk-routeB-REAL", "model": "model-b"},
	}); code != http.StatusOK {
		t.Fatalf("种子路由保存应 200，实际 %d", code)
	}
	before := storedRoutesBytes(t, s)

	// 提交一条全新的路由（身份 a/b 都对不上）、Key 是掩码 ⇒ 长度 1≠2 且身份匹配不到。
	code, out := postModelsSave(t, s, token, map[string]interface{}{
		"routes": []map[string]interface{}{
			{"provider": "routeC", "api_base": "https://c.example/v1", "api_key": "sk-c****REAL", "model": "model-c"},
		},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("匹配不到应 400，实际 %d：%v", code, out)
	}
	if after := storedRoutesBytes(t, s); after != before {
		t.Errorf("被拒的保存改动了库内 model_routes:\nbefore=%s\nafter =%s", before, after)
	}
}

// TestModelsSaveDedupGlobalItem 同槽④：整表已有同一条 global 项 ⇒ 保存后条数不变。
func TestModelsSaveDedupGlobalItem(t *testing.T) {
	s, token := newModelsSaveServer(t)

	// 第一次：写入全局单模型项（merged=[global]）。
	code, out := postModelsSave(t, s, token, map[string]interface{}{
		"api_base": "https://g.example/v1",
		"model":    "model-g",
		"api_key":  "sk-global-REAL",
	})
	if code != http.StatusOK {
		t.Fatalf("首次保存应 200，实际 %d：%v", code, out)
	}
	if routeCount := len(s.loadRoutesDecrypted()); routeCount != 1 {
		t.Fatalf("首次保存后期望 1 条，实际 %d", routeCount)
	}

	// 第二次：面板整表回传（routes 里已有那条 global）+ 同样的单模型字段，Key 用掩码。
	code, out = postModelsSave(t, s, token, map[string]interface{}{
		"api_base": "https://g.example/v1",
		"model":    "model-g",
		"api_key":  "sk-g****REAL",
		"routes": []map[string]interface{}{
			{"provider": "global", "api_base": "https://g.example/v1", "api_key": "sk-g****REAL", "model": "model-g", "weight": 100},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("二次保存应 200，实际 %d：%v", code, out)
	}
	got := s.loadRoutesDecrypted()
	if len(got) != 1 {
		t.Errorf("同一条 global 项被 prepend 了第二条（列表自我增生）：%d 条 %+v", len(got), got)
	}
	if len(got) == 1 && got[0].APIKey != "sk-global-REAL" {
		t.Errorf("去重后 Key 应仍为旧明文，实际 %q", got[0].APIKey)
	}
}

// TestModelsSaveMaskBackfillThreeStates F4 通用三腿（⑤⑥⑦）。
func TestModelsSaveMaskBackfillThreeStates(t *testing.T) {
	t.Run("旧明文+掩码⇒回填旧明文", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		if code := postRoutesSave(t, s, token, []map[string]interface{}{
			{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-REAL", "model": "model-a"},
		}); code != http.StatusOK {
			t.Fatalf("种子保存应 200，实际 %d", code)
		}
		code, out := postModelsSave(t, s, token, map[string]interface{}{
			"routes": []map[string]interface{}{
				{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-a****REAL", "model": "model-a"},
			},
		})
		if code != http.StatusOK {
			t.Fatalf("应 200，实际 %d：%v", code, out)
		}
		if got := s.loadRoutesDecrypted(); len(got) != 1 || got[0].APIKey != "sk-routeA-REAL" {
			t.Errorf("回填失败: %+v", got)
		}
	})

	t.Run("旧掩码+掩码⇒400且库内不变", func(t *testing.T) {
		s, token := newModelsSaveServer(t)
		// 直接把"存量掩码行"写进库（模拟历史遗留 data：model_routes[0] 本身就是 12 字符掩码）。
		seed := `[{"provider":"routeA","api_base":"https://a.example/v1","api_key":"sk-a****REAL","model":"model-a"}]`
		if err := s.Store.SetConfig("model_routes", seed); err != nil {
			t.Fatalf("写入存量掩码行失败: %v", err)
		}
		before := storedRoutesBytes(t, s)
		code, out := postModelsSave(t, s, token, map[string]interface{}{
			"routes": []map[string]interface{}{
				{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-a****REAL", "model": "model-a"},
			},
		})
		if code != http.StatusBadRequest {
			t.Fatalf("源本身是掩码应 400，实际 %d：%v", code, out)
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
		code, out := postModelsSave(t, s, token, map[string]interface{}{
			"routes": []map[string]interface{}{
				{"provider": "routeA", "api_base": "https://a.example/v1", "api_key": "sk-routeA-NEW", "model": "model-a"},
			},
		})
		if code != http.StatusOK {
			t.Fatalf("应 200，实际 %d：%v", code, out)
		}
		if got := s.loadRoutesDecrypted(); len(got) != 1 || got[0].APIKey != "sk-routeA-NEW" {
			t.Errorf("新明文未落地: %+v", got)
		}
	})
}

// TestHasMaskIsThinDelegation 静态腿：全仓「什么是掩码」只许一个定义（M0522 的靶子）。
//
// 判据按源码函数体判，不按"文件里出现过 IsSecretMasked"——后者任何注释都能喂饱。
func TestHasMaskIsThinDelegation(t *testing.T) {
	src, err := os.ReadFile("admin.go")
	if err != nil {
		t.Fatalf("读取 admin.go 失败: %v", err)
	}
	code := string(src)
	// 先剥行注释，避免说明注释里写着旧形态把判据喂饱（AGENTS §三 那条）。
	var kept []string
	for _, line := range strings.Split(code, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		kept = append(kept, line)
	}
	body := strings.Join(kept, "\n")
	idx := strings.Index(body, "func hasMask(k string) bool")
	if idx < 0 {
		t.Fatalf("未找到 hasMask 定义（锚点漂了，闸门已失效）")
	}
	rest := body[idx:]
	end := strings.Index(rest, "\n}")
	if end < 0 {
		t.Fatalf("hasMask 函数体切不出来（锚点漂了，闸门已失效）")
	}
	fn := rest[:end]
	if !strings.Contains(fn, "secret.IsSecretMasked") {
		t.Errorf("hasMask 必须薄委托 secret.IsSecretMasked，实际：%s", fn)
	}
	if strings.Contains(fn, `"****"`) {
		t.Errorf("hasMask 仍自带掩码定义（全仓两把尺子）: %s", fn)
	}
}
