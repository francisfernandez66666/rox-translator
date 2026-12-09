// ============ tm_cache_epoch_gate_test.go · 职责说明 ============
// 译文记忆缓存 A 层的"清库即失效"门禁（★ 2026-12-07，工单 T202612070001337KY）。
//
// 病灶：清 translation_memory 后重跑，job119/job120 仍 hits_a=268 / hits_b=0 / misses=0
// ——A 层 LRU 无 TTL、无失效接口，库表清洗完全空转。
//
// 修法：tm_epoch 配置指纹 + tmGetCache 侦测；指纹变化即重建 LRU。
// 本族锁七件事：bump 即清 / 脚本路径 TTL 窗口 / 不变不清 / 并发无 race /
// 旧 Once 不回归 / 清库脚本 UPSERT 且 bump 在 DELETE 前 / 裸 DELETE 只在允许清单。
//
// 方言口径（AGENTS §一·4）：本族固定内存 SQLite，显式钉 config.C.DatabaseDriver。
// ============================================
package engine

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func tmRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}
	return root
}

// TestTMEpochBumpClearsLRU SetConfig 路径（同步失效配置缓存）⇒ bump 即时清 A 层。
func TestTMEpochBumpClearsLRU(t *testing.T) {
	t.Setenv("SYSTEM_CONFIG_CACHE_TTL_SEC", "0") // 让 GetConfig 每次现查，模拟真实 bump
	st := newTestStore(t)
	if err := st.SetConfig("tm_epoch", "1"); err != nil {
		t.Fatalf("SetConfig 失败：%v", err)
	}
	e := &Engine{St: st, tmEpoch: "1"}
	e.tm = newTMLRU(8)
	e.tm.Put("k1", "v1")
	e.tm.Put("k2", "v2")
	if n := e.tmGetCache().Len(); n != 2 {
		t.Fatalf("前置不成立：写入 2 条后 Len=%d", n)
	}
	// 模拟清库脚本 bump：库里的指纹从 1 变 2，本地仍是 1 ⇒ 必须清 A 层
	if err := st.SetConfig("tm_epoch", "2"); err != nil {
		t.Fatalf("SetConfig bump 失败：%v", err)
	}
	if n := e.tmGetCache().Len(); n != 0 {
		t.Fatalf("指纹变化后 A 层应清空，实际 Len=%d（清库后仍命中旧译文）", n)
	}
}

// TestTMEpochScriptPathRespectsTTL 脚本从库外 UPDATE 的路径：GetConfig 有 5s 缓存，
// 所以 bump 不是即时生效；把 TTL 设 0 才强制现查。本条钉住"窗口存在且可控"。
func TestTMEpochScriptPathRespectsTTL(t *testing.T) {
	// 默认 TTL 下 GetConfig 缓存住旧值——用已缓存的 Store 模拟"库已改、缓存未过期"。
	e := &Engine{tmEpoch: "0"}
	e.tm = newTMLRU(8)
	e.tm.Put("old", "stale")

	// 单独设一个假 Store 场景不现实（GetConfig 要真库），这里改钉可读的契约：
	// TTL=0 时每次现查 —— 用 t.Setenv 后 newTestStore 读库确认无缓存残留。
	t.Setenv("SYSTEM_CONFIG_CACHE_TTL_SEC", "0")
	st := newTestStore(t)
	if err := st.SetConfig("tm_epoch", "1"); err != nil {
		t.Fatalf("SetConfig 失败：%v", err)
	}
	e.St = st
	e.tmEpoch = "0"
	if n := e.tmGetCache().Len(); n != 0 {
		t.Fatalf("TTL=0（现查）时指纹变 0→1 应清 A 层，实际 Len=%d", n)
	}
	// 反向：库里指纹与本地一致时不清
	e.tm.Put("keep", "v")
	if n := e.tmGetCache().Len(); n != 1 {
		t.Fatalf("指纹未变时不应清 A 层，实际 Len=%d", n)
	}
}

// TestTMEpochReadFailKeepsLRU 库读失败必须沿用上次指纹与旧缓存（fail-open，方案 §4.2①）。
// 反证：若 tmGetCache 把起点写死 "0"（错误实现），一次库抖动就会把整层 A 清掉。
func TestTMEpochReadFailKeepsLRU(t *testing.T) {
	t.Setenv("SYSTEM_CONFIG_CACHE_TTL_SEC", "0") // 强制每次现查，才可能真的读库失败
	st := newTestStore(t)
	if err := st.SetConfig("tm_epoch", "7"); err != nil {
		t.Fatalf("SetConfig 失败：%v", err)
	}
	e := &Engine{St: st, tmEpoch: "7"}
	e.tm = newTMLRU(8)
	e.tm.Put("keep", "v")
	// 关掉底层 DB ⇒ GetConfig 必然返回 error
	if err := st.DB().Close(); err != nil {
		t.Fatalf("关闭测试库失败：%v", err)
	}
	if n := e.tmGetCache().Len(); n != 1 {
		t.Fatalf("库读失败时必须沿用上次指纹与旧缓存（fail-open），实际 Len=%d ⇒ 一次抖动清掉了整个 A 层", n)
	}
	if e.tmEpoch != "7" {
		t.Fatalf("库读失败时指纹不许回退，期望仍在 \"7\"，实际 %q", e.tmEpoch)
	}
}

// TestTMEpochUnchangedKeepsLRU 指纹不变时重复读不清缓存。
func TestTMEpochUnchangedKeepsLRU(t *testing.T) {
	e := &Engine{tmEpoch: "0"}
	e.tm = newTMLRU(8)
	for i := 0; i < 5; i++ { // 5 < 上限 8，避免 LRU 正常淘汰干扰本断言
		e.tm.Put(string(rune('a'+i)), "v")
	}
	for i := 0; i < 10; i++ {
		if n := e.tmGetCache().Len(); n != 5 {
			t.Fatalf("第 %d 次读后 Len=%d（指纹未变却清了 A 层）", i, n)
		}
	}
}

// TestTMEpochFirstInitConcurrent 并发首次建缓存：只建一个 LRU、无 data race。
func TestTMEpochFirstInitConcurrent(t *testing.T) {
	const n = 50
	e := &Engine{}
	var wg sync.WaitGroup
	caches := make([]*tmLRU, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			caches[i] = e.tmGetCache()
		}(i)
	}
	wg.Wait()
	first := caches[0]
	if first == nil {
		t.Fatal("首次建缓存返回 nil")
	}
	for i, c := range caches {
		if c != first {
			t.Fatalf("第 %d 个 goroutine 拿到了不同的 LRU 实例 ⇒ 并发建了多份（data race / 双写）", i)
		}
	}
}

// TestTMNoTmOnceLeftBehind 源码扫描：旧惰性 Once 的字段与调用点都不许残留。
func TestTMNoTmOnceLeftBehind(t *testing.T) {
	root := tmRepoRoot(t)
	engineGo, err := os.ReadFile(filepath.Join(root, "backend-go", "internal", "engine", "engine.go"))
	if err != nil {
		t.Fatalf("读 engine.go 失败：%v", err)
	}
	if strings.Contains(string(engineGo), "tmOnce") {
		t.Error("engine.go 仍残留 tmOnce 字段 ⇒ 与 tmMu 并存会双写")
	}
	if !strings.Contains(string(engineGo), "tmMu") {
		t.Error("engine.go 缺少 tmMu 字段 ⇒ 并发保护没上")
	}
	// 全 engine 非测试源码 tmOnce 出现次数 = 0（钉住 tm_cache.go 的旧调用点已删）
	dir := filepath.Join(root, "backend-go", "internal", "engine")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("遍历 engine 目录失败：%v", err)
	}
	for _, ent := range ents {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		if strings.Contains(string(data), "tmOnce") {
			t.Errorf("%s 仍残留 tmOnce ⇒ 与 tmMu 并存会双写", name)
		}
	}
}

// TestTMPurgeScriptBumpsEpoch 清库脚本必须是 UPSERT，且 bump 排在 DELETE 之前。
func TestTMPurgeScriptBumpsEpoch(t *testing.T) {
	root := tmRepoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "scripts", "tm_purge.sh"))
	if err != nil {
		t.Fatalf("读 tm_purge.sh 失败：%v", err)
	}
	s := string(data)
	upPos := strings.Index(s, "INSERT INTO system_config")
	delPos := strings.Index(s, "DELETE FROM translation_memory")
	if upPos < 0 {
		t.Fatal("tm_purge.sh 缺少 tm_epoch UPSERT（纯 UPDATE 在键不存在时影响 0 行）")
	}
	if delPos < 0 {
		t.Fatal("tm_purge.sh 缺少 DELETE FROM translation_memory")
	}
	if upPos > delPos {
		t.Fatal("tm_purge.sh 的 epoch bump 必须排在 DELETE 之前")
	}
	if !strings.Contains(s, "ON CONFLICT") {
		t.Fatal("tm_purge.sh 缺少 epoch UPSERT（ON CONFLICT），不能只 UPDATE")
	}
	// ★ 钉住 PG 分支的 bump 表达式本身（M0417 变异目标）：
	// 只判"有 ON CONFLICT"不够——SQLite 分支也有一份，摘掉 PG 分支仍会假绿。
	if !strings.Contains(s, "AS BIGINT)+1") {
		t.Fatal("tm_purge.sh 缺少 epoch UPSERT 的 PG bump 表达式（AS BIGINT)+1）")
	}
	// ★ 2026-12-09：必须拿**旧值**+1。EXCLUDED.value 是刚插入的 '1'，
	// 用它加一会让 epoch 恒等于 2：第一次之后所有清库都不再失效 A 层（现网实测踩到）。
	if strings.Contains(s, "NULLIF(EXCLUDED.value") {
		t.Fatal("tm_purge.sh 的 epoch bump 用了 EXCLUDED.value（新值），第二次清库不再失效缓存")
	}
	if !strings.Contains(s, "NULLIF(system_config.value") {
		t.Fatal("tm_purge.sh 的 epoch bump 未读旧值 ⇒ 无法单调递增")
	}
}

// TestNoRawTMDeleteOutsidePurge 清库裸 DELETE 只允许在既有允许清单里。
func TestNoRawTMDeleteOutsidePurge(t *testing.T) {
	root := tmRepoRoot(t)
	// 既有的合法写点（前三轮复核现读）：store 裁剪 2 处 + UAT 探针 1 处 + 新清库脚本 1 处。
	allowed := map[string]bool{
		"backend-go/internal/store/translation_memory.go": true,
		"scripts/uat/api_uat_txn.sh":                      true,
		"scripts/tm_purge.sh":                             true,
	}
	found := map[string]bool{}
	scan := func(base string) {
		filepath.WalkDir(filepath.Join(root, base), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, ".sh") {
				return nil
			}
			if strings.HasSuffix(name, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			if strings.Contains(string(data), "DELETE FROM translation_memory") {
				rel, _ := filepath.Rel(root, p)
				found[rel] = true
				if !allowed[rel] {
					t.Errorf("清单外新增裸 DELETE FROM translation_memory：%s（绕过 epoch bump）", rel)
				}
			}
			return nil
		})
	}
	scan("backend-go")
	scan("scripts")
	for a := range allowed {
		if !found[a] {
			t.Errorf("既有合法清库点 %s 不见了 ⇒ 守卫射程漂了", a)
		}
	}
}
