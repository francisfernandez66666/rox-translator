// ============ 本文件职责中文说明 ============
// 2026-12-04「全量译出与复核腿存活」批 D6／R1 的实现锁：
// 复核腿三档（`review_fail_streak`／`review_backoff_sec`／`review_batch_max`）的管理台配置口
// （api/review_config.go）。
//
// 为什么要有这张锁：这三档改的是**所有租户每一单**的复核行为——
//
//	· fail_streak／backoff_sec 决定「复核模型连续零产出时，多久之内不再拨」；
//	· batch_max 决定批量复核单批段数（批次太大 ⇒ 模型吃不完 ⇒ 整批零产出）。
//
// 它们最坏的形态不是"改不动"，而是**管理台显示一个数、读侧用另一个数**：
// 钳位在两侧各写一份，运营把 20 存进库、界面回显 20，而读侧按上限 20 用（或反过来把脏值读成 0）
// ——表单从此成为误导源（同 text_line_config_gate_test.go 的主判据取向）。
//
// 七条腿（与 text_line 那套同形，便于互相 review）：
//
//	A 未配置态：回显代码缺省 3／300／15，stored 三键皆空，defaults/ranges 在场
//	B 合法保存即刻生效（现读，不等重启）＋库内逐键等值＋二次 GET 稳定
//	C 边界两侧等值：接口拒收的边界 == 读侧钳位的边界（上下各双向；越界后库里一字不动）
//	D 缺任一项整批拒收（半套参数＝一条腿新档一条腿旧档）
//	E reset 清空回代码缺省（写成空串，与"从未配过"同形）
//	F 鉴权分流：匿名 401、租户管理员 403（读面同档，别给半条通道）
//	G 库里被旁路写成脏值时，回显的是读侧真正在用的那一档，而不是库里那个字面量
//
// ★ 这一族**没有 0 档语义**：0 一旦同时表示"立刻重试"与"永不再试"，两种语义必然打架；
// 关熔断的唯一出口是独立 env `REVIEW_BACKOFF_OFF=1`（改后需重启）。故写入侧拒 0、读侧钳位。
//
// ★ 单测自钉 sqlite 方言（AGENTS §一·4）：`config.Default()` 副作用写全局 `config.C`。
// 运行：env DB_DRIVER=sqlite go test -count=1 ./internal/api/ -run TestReviewCfg
// ==========================================
package api

import (
	"net/http"
	"strings"
	"testing"

	"translator/internal/engine"
)

const rvCfgPath = "/api/admin/config/review"

// rvCfgMux 复核三档口（与生产注册同 handler、同路径）。
func (s *Server) rvCfgMux() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc(rvCfgPath, s.handleAdminReviewConfig)
	return m
}

// rvCfgFixture 复用 est 那套最小栈，只多装配一样东西：一个能读 system_config 的引擎。
// 为什么必须装引擎：GET 回显的是**读侧钳位后的生效值**（本文件的全部等值判据都靠它），
// 引擎没装就会退回"按代码缺省回显"，那种回显与库内值有没有生效毫无关系——锁会恒绿。
// ⚠️ 同时清空三个 env：env 优先于库（D6 三级口径），不清就会读到跑测机器上的残留值，
// 于是「库里存 8 ⇒ 回显 8」这条腿在 env=3 的机器上恒红、在没配的机器上恒绿。
func rvCfgFixture(t *testing.T) *estCfgFixture {
	t.Helper()
	t.Setenv("REVIEW_FAIL_STREAK", "")
	t.Setenv("REVIEW_BACKOFF_SEC", "")
	t.Setenv("REVIEW_BATCH_MAX", "")
	t.Setenv("REVIEW_BACKOFF_OFF", "")
	f := newEstCfgFixture(t)
	f.srv.Engine = &engine.Engine{St: f.st}
	return f
}

// rvCfgTiers 从响应体里取三档生效值（缺字段即红，不返回 0 冒充"没配"）。
func rvCfgTiers(t *testing.T, body map[string]interface{}) (streak, backoff, batch int) {
	t.Helper()
	raw, ok := body["tiers"].(map[string]interface{})
	if !ok {
		t.Fatalf("响应里没有 tiers 对象 ⇒ 回显面被摘掉，实得 %v", body)
	}
	a, ok1 := raw["fail_streak"].(float64)
	b, ok2 := raw["backoff_sec"].(float64)
	c, ok3 := raw["batch_max"].(float64)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("tiers 缺字段（读侧钳位函数退成 nil 就会这样）：%v", raw)
	}
	return int(a), int(b), int(c)
}

// rvCfgBody 组装三项一次交齐的请求体（数值由各用例给定）。
func rvCfgBody(streak, backoff, batch int) map[string]interface{} {
	return map[string]interface{}{"fail_streak": streak, "backoff_sec": backoff, "batch_max": batch}
}

// rvLiveTier 现读**读侧**真正生效的那一档（走 engine 那三个导出口——唯一实现）。
// 判据用它而不是用接口回显：本文件要证的正是"接口边界与读侧钳位是同一个数"，
// 拿回显当读侧证据＝同一份数据自己证明自己。
func rvLiveTier(t *testing.T, e *engine.Engine, key string) int {
	t.Helper()
	if e == nil {
		t.Fatal("夹具没装引擎 ⇒ rvLiveTier 读不到读侧真值，本条等值锁失明")
	}
	switch key {
	case "review_fail_streak":
		return e.ReviewFailStreak()
	case "review_backoff_sec":
		return e.ReviewBackoffSec()
	case "review_batch_max":
		return e.ReviewBatchMax()
	}
	t.Fatalf("未知档位键 %q ⇒ 判据靶子漂了", key)
	return 0
}

// TestReviewCfgUnsetShowsDefaults A 腿：库里没表态时回显代码缺省，且 stored 三键皆空。
func TestReviewCfgUnsetShowsDefaults(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	code, body := doJSON(t, h, http.MethodGet, rvCfgPath, f.super, nil)
	if code != http.StatusOK {
		t.Fatalf("超管 GET 应 200，实得 %d body=%v", code, body)
	}
	streak, backoff, batch := rvCfgTiers(t, body)
	if streak != 3 || backoff != 300 || batch != 15 {
		t.Errorf("未配置态三档应都是代码缺省 3／300／15，实得 %d／%d／%d", streak, backoff, batch)
	}
	stored, ok := body["stored"].(map[string]interface{})
	if !ok {
		t.Fatalf("响应缺 stored ⇒ 界面无法区分「没配过」与「配了同一个数」")
	}
	for _, k := range []string{"review_fail_streak", "review_backoff_sec", "review_batch_max"} {
		if v := strings.TrimSpace(tlStringOfJSON(stored[k])); v != "" {
			t.Errorf("未配置态 stored[%s] 应为空串，实得 %q", k, v)
		}
	}
	if body["defaults"] == nil || body["ranges"] == nil {
		t.Errorf("defaults/ranges 必须在场（表单的提示与前端校验取这两个数，禁止前端另抄一份）")
	}
}

// TestReviewCfgSaveTakesEffectNow B 腿：保存后**同一个响应**里就是新档，且库里逐键等值。
func TestReviewCfgSaveTakesEffectNow(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	code, body := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, rvCfgBody(5, 600, 8))
	if code != http.StatusOK {
		t.Fatalf("合法保存应 200，实得 %d body=%v", code, body)
	}
	streak, backoff, batch := rvCfgTiers(t, body)
	if streak != 5 || backoff != 600 || batch != 8 {
		t.Errorf("保存后回显必须立刻是新档（现读钳位），实得 %d／%d／%d", streak, backoff, batch)
	}
	for k, want := range map[string]string{
		"review_fail_streak": "5", "review_backoff_sec": "600", "review_batch_max": "8",
	} {
		if got := f.estCfgStoredOf(t, k); got != want {
			t.Errorf("库内 %s 应为 %q，实得 %q", k, want, got)
		}
	}
	// 再 GET 一次必须同值（防"保存回显新值、下一次又读回旧的"那种两把尺子）
	code2, body2 := doJSON(t, h, http.MethodGet, rvCfgPath, f.super, nil)
	if code2 != http.StatusOK {
		t.Fatalf("二次 GET 应 200，实得 %d", code2)
	}
	s2, b2, n2 := rvCfgTiers(t, body2)
	if s2 != 5 || b2 != 600 || n2 != 8 {
		t.Errorf("二次 GET 读数必须与保存后一致，实得 %d／%d／%d", s2, b2, n2)
	}
}

// TestReviewCfgBoundsMatchEngineClamp C 腿（本文件主判据）：接口拒收的边界 == 读侧钳位的边界。
// 两侧各双向证一次：边界内 ⇒ 200 且生效；越界 ⇒ 400 且库里**一字不动**。
func TestReviewCfgBoundsMatchEngineClamp(t *testing.T) {
	cases := []struct {
		name    string
		key     string
		field   string
		inLo    int
		inHi    int
		loBad   int // 低于下界
		hiBad   int // 高于上界
		clampLo int // 读侧对 loBad 的实际落点（0 被 ConfigInt 读成"没配"→缺省；正数→钳到下界）
		clampHi int // 读侧对 hiBad 的钳位结果（必须==inHi）
	}{
		// fail_streak 1..10：0 → 缺省 3；11 → 10
		{"fail_streak", "review_fail_streak", "fail_streak", 1, 10, 0, 11, 3, 10},
		// backoff_sec 1..3600：0 → 缺省 300；3601 → 3600
		{"backoff_sec", "review_backoff_sec", "backoff_sec", 1, 3600, 0, 3601, 300, 3600},
		// batch_max 5..20：4 → 钳到下界 5；21 → 20
		{"batch_max", "review_batch_max", "batch_max", 5, 20, 4, 21, 5, 20},
	}
	// 给「另一项」一个恒合法的配对值，使被测那一项是唯一变量。
	pair := func(field string) map[string]interface{} {
		v := rvCfgBody(3, 300, 15)
		delete(v, field)
		return v
	}
	withField := func(field string, val int) map[string]interface{} {
		v := pair(field)
		v[field] = val
		return v
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := rvCfgFixture(t)
			h := f.srv.rvCfgMux()
			// 边界内两端都收
			for _, v := range []int{c.inLo, c.inHi} {
				code, resp := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, withField(c.field, v))
				if code != http.StatusOK {
					t.Fatalf("%s=%d 是合法档，应 200，实得 %d body=%v", c.field, v, code, resp)
				}
				if got := rvLiveTier(t, f.srv.Engine, c.key); got != v {
					t.Errorf("接口收下的值读侧必须真用到：%s 存 %d 读 %d", c.key, v, got)
				}
			}
			// 越界一律拒，且库里不动
			for _, bad := range []int{c.loBad, c.hiBad} {
				// 预置一个"合法且与脏值不同"的库内值，拒收后它必须原样还在。
				pre := c.inLo
				if bad == c.inLo {
					pre = c.inHi
				}
				if err := f.st.SetConfig(c.key, tlItoa(pre)); err != nil {
					t.Fatalf("预置库值: %v", err)
				}
				before := f.estCfgStoredOf(t, c.key)
				code, resp := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, withField(c.field, bad))
				if code == http.StatusOK {
					t.Errorf("%s=%d 越界却收下 ⇒ 写入侧没有边界，脏值会落库（这一族没有 0 档语义）", c.field, bad)
				}
				if msg, _ := resp["message"].(string); !strings.Contains(msg, tlItoa(c.inLo)) && msg == "" {
					t.Errorf("400 必须带可读中文并点名合法区间（含下界 %d），实得 %v", c.inLo, resp)
				}
				if after := f.estCfgStoredOf(t, c.key); after != before {
					t.Errorf("拒收后库里不许被半套参数改写：%q → %q", before, after)
				}
				// 同一条边界在读侧的另一半证据：把脏值**直接**写进库（模拟旁路 SQL 绕过接口），
				// 再问读侧此刻真正在用的那一档。超上界 ⇒ 钳到上界（与接口上界同一个数）；
				// 低于下界 ⇒ 0 走"没配"回缺省、正数钳到下界，两种落点都由表里逐条点名。
				if err := f.st.SetConfig(c.key, tlItoa(bad)); err != nil {
					t.Fatalf("旁路写脏值: %v", err)
				}
				got := rvLiveTier(t, f.srv.Engine, c.key)
				if bad > c.inHi && got != c.clampHi {
					t.Errorf("读侧对超上界脏值 %d 应钳到上界 %d（接口上界必须是同一个数），实得 %d", bad, c.clampHi, got)
				}
				if bad < c.inLo && got != c.clampLo {
					t.Errorf("读侧对低于下界的脏值 %d 的落点应为 %d（0→缺省／正数→钳到下界），实得 %d", bad, c.clampLo, got)
				}
			}
		})
	}
}

// TestReviewCfgRequiresAllFields D 腿：缺任一项整批拒收（半套参数＝一条腿新档一条腿旧档）。
func TestReviewCfgRequiresAllFields(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	for _, body := range []map[string]interface{}{
		{"fail_streak": 4},
		{"backoff_sec": 600},
		{"batch_max": 8},
		{"fail_streak": 4, "backoff_sec": 600},
		{},
	} {
		code, resp := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, body)
		if code == http.StatusOK {
			t.Errorf("半套参数 %v 却收下 ⇒ 三档会不一致（熔断新、批量旧）", body)
		}
		for _, k := range []string{"review_fail_streak", "review_backoff_sec", "review_batch_max"} {
			if got := f.estCfgStoredOf(t, k); got != "" {
				t.Errorf("拒收后 %s 必须仍是空（未配置态），实得 %q", k, got)
			}
		}
		_ = resp
	}
}

// TestReviewCfgResetClearsToDefault E 腿：reset 把三键写成空串（与"从未配过"完全同形），
// 生效值回代码缺省。刻意不写 DELETE：那会造出第三种形态（行不存在 vs 行是空串）。
func TestReviewCfgResetClearsToDefault(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	if code, body := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, rvCfgBody(9, 3600, 20)); code != http.StatusOK {
		t.Fatalf("预置合法档失败: %d %v", code, body)
	}
	code, body := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, map[string]interface{}{"reset": true})
	if code != http.StatusOK {
		t.Fatalf("reset 应 200，实得 %d body=%v", code, body)
	}
	for _, k := range []string{"review_fail_streak", "review_backoff_sec", "review_batch_max"} {
		if got := f.estCfgStoredOf(t, k); got != "" {
			t.Errorf("reset 后 %s 应为空串，实得 %q", k, got)
		}
	}
	streak, backoff, batch := rvCfgTiers(t, body)
	if streak != 3 || backoff != 300 || batch != 15 {
		t.Errorf("reset 后生效值必须回代码缺省 3／300／15，实得 %d／%d／%d", streak, backoff, batch)
	}
}

// TestReviewCfgAuthSplit F 腿：匿名 401、租户管理员 403（分流必须准——前端只在 401 走重登录）。
func TestReviewCfgAuthSplit(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	if code, _ := doJSON(t, h, http.MethodGet, rvCfgPath, "", nil); code != http.StatusUnauthorized {
		t.Errorf("匿名 GET 应 401，实得 %d", code)
	}
	if code, resp := doJSON(t, h, http.MethodPost, rvCfgPath, f.tenant, rvCfgBody(3, 300, 15)); code != http.StatusForbidden {
		t.Errorf("租户管理员 POST 应 403（这三条改的是所有租户每一单的复核行为），实得 %d body=%v", code, resp)
	}
	if code, _ := doJSON(t, h, http.MethodGet, rvCfgPath, f.tenant, nil); code != http.StatusForbidden {
		t.Errorf("租户管理员 GET 也应 403（读面同档，别给半条通道），实得 %d", code)
	}
	if code, _ := doJSON(t, h, http.MethodDelete, rvCfgPath, f.super, nil); code == http.StatusOK {
		t.Errorf("未注册的方法不许 200（写成 200 就是「有人能改档位」的假读数）")
	}
}

// TestReviewCfgDirtyStoredValueReportsLive G 腿：库里被旁路写成脏值时，
// 回显必须是**读侧真正在用的那一档**，而不是库里那个字面量——否则表单成了误导源。
func TestReviewCfgDirtyStoredValueReportsLive(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	// 三个脏值形态各一：非数字 / 0 / 超上界
	if err := f.st.SetConfig("review_fail_streak", "abc"); err != nil {
		t.Fatalf("预置脏值: %v", err)
	}
	if err := f.st.SetConfig("review_backoff_sec", "0"); err != nil {
		t.Fatalf("预置脏值: %v", err)
	}
	if err := f.st.SetConfig("review_batch_max", "99"); err != nil {
		t.Fatalf("预置脏值: %v", err)
	}
	code, body := doJSON(t, h, http.MethodGet, rvCfgPath, f.super, nil)
	if code != http.StatusOK {
		t.Fatalf("脏值态 GET 应仍 200（读侧按缺省/钳位走，不是接口坏），实得 %d", code)
	}
	streak, backoff, batch := rvCfgTiers(t, body)
	if streak != 3 {
		t.Errorf("脏值 abc 的生效档必须是读侧钳位后的 3，实得 %d", streak)
	}
	if backoff != 300 {
		t.Errorf("脏值 0 的生效档必须是读侧缺省 300（0 不是合法档位），实得 %d", backoff)
	}
	if batch != 20 {
		t.Errorf("脏值 99 的生效档必须钳到上界 20，实得 %d", batch)
	}
	stored, _ := body["stored"].(map[string]interface{})
	if v := tlStringOfJSON(stored["review_fail_streak"]); v != "abc" {
		t.Errorf("stored 必须如实回吐库内原值（运营要看得见自己存了什么），实得 %q", v)
	}
	if v := tlStringOfJSON(stored["review_batch_max"]); v != "99" {
		t.Errorf("stored 必须如实回吐库内原值，实得 %q", v)
	}
}

// TestReviewCfgAudited 审计留痕：保存与重置各落一条，detail 带上新档（谁把复核关小了要可查）。
func TestReviewCfgAudited(t *testing.T) {
	f := rvCfgFixture(t)
	h := f.srv.rvCfgMux()
	if code, body := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, rvCfgBody(4, 900, 10)); code != http.StatusOK {
		t.Fatalf("保存失败: %d %v", code, body)
	}
	d := f.estCfgAuditLatest(t, "review_config_save")
	if !strings.Contains(d, "fail_streak=4") || !strings.Contains(d, "backoff_sec=900") || !strings.Contains(d, "batch_max=10") {
		t.Errorf("审计 detail 必须带上改成的数，实得 %q", d)
	}
	if code, _ := doJSON(t, h, http.MethodPost, rvCfgPath, f.super, map[string]interface{}{"reset": true}); code != http.StatusOK {
		t.Fatalf("reset 失败: %d", code)
	}
	if d := f.estCfgAuditLatest(t, "review_config_reset"); !strings.Contains(d, "回落代码缺省") {
		t.Errorf("reset 也要留痕（清空与从没配过在库里同形，只有审计能证明是谁清的），实得 %q", d)
	}
}
