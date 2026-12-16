// ============ rerun_script_pollution_gate_test.go · 职责说明 ============
// 工单162（2026-12-16）E 条集成锁：初稿拟在 persistTicketSegments 做"落库前复核"，
// 审计撤销——产物在 HandleFile 内部就落盘了，service 落库在它返回之后，改那里救不了产物；
// 且首跑 / 发版恢复 / 孤儿补偿三入口全部走同一 HandleFile → applySegmentGatesDetailedRetry
// → gate.RunWithTerms（检查 11）链，不存在重跑旁路。
//
// 两条腿：
//
//	① 源码锚点锁：三入口都拨 Engine.HandleFile，主链拨 applySegmentGatesDetailedRetry；
//	② 集成锁：假上游对 en 目标语一律吐希伯来语候选（模拟重跑拿错体系译文），
//	   真跑 HandleFile 后产物字节里不得出现任何希伯来字母（按体系计数，不按语种字面）。
//
// ============================================
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"translator/internal/config"
	"translator/internal/textscript"
)

// rerunHebrewCandidate 外来体系译文候选（按体系维度构造，不指向工单里的具体句子）。
const rerunHebrewCandidate = "ניסיונות וטעויות מהירים"

// rerunHarness 假上游：任何目标语为 en 的请求都回吐希伯来语候选。
type rerunHarness struct {
	eng   *Engine
	mu    sync.Mutex
	calls int
}

// handler 假上游的 HTTP 处理函数：按请求里的段号回吐外来体系候选，模拟重跑串语。
func (h *rerunHarness) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	user := ""
	for _, m := range req.Messages {
		if m.Role != "system" {
			user = m.Content
		}
	}
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()

	var sb strings.Builder
	if idx := echoBatchIndices(user); len(idx) > 0 {
		// 批量腿：按请求里现读的段号逐条回吐，段号不猜。
		for _, n := range idx {
			fmt.Fprintf(&sb, "<s%d>%s</s%d>\n", n, rerunHebrewCandidate, n)
		}
	} else {
		sb.WriteString("<t>" + rerunHebrewCandidate + "</t>")
	}
	fmt.Fprintf(w, `{"choices":[{"message":{"content":%s},"finish_reason":"stop"}]}`, quoteJSON(sb.String()))
}

// newRerunHarness 装配真 HandleFile 所需的最小 Engine（St/Ten/DB 留 nil，链路最短）。
func newRerunHarness(t *testing.T) *rerunHarness {
	t.Helper()
	h := &rerunHarness{}
	srv := httptest.NewServer(http.HandlerFunc(h.handler))
	t.Cleanup(srv.Close)
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite" // 自钉方言，防 UAT 的 PG env 泄漏进本包内存测试
	cfg.OnlineAPIBase = srv.URL + "/v1"
	cfg.OnlineAPIKey = "test-key"
	cfg.OnlineModel = "test-model"
	config.C = cfg
	t.Cleanup(func() { config.C = old })
	h.eng = NewEngine(cfg, nil, nil, nil)
	return h
}

// TestRerunEntriesShareHandleFile 源码锚点锁：首跑（stream）、重跑（ticket）、
// 孤儿补偿恢复（ticket）三入口都拨 HandleFile，产物链拨 applySegmentGatesDetailedRetry。
// 这里数"调用在不在"，防止日后有人给重跑加一条绕过门禁的旁路而无人察觉。
func TestRerunEntriesShareHandleFile(t *testing.T) {
	type anchor struct{ file, needle string }
	for _, a := range []anchor{
		{"../api/stream.go", "Engine.HandleFile("},            // 首跑（含流式）
		{"../service/ticket.go", "Engine.HandleFile("},        // 重跑/恢复
		{"file.go", "e.applySegmentGatesDetailedRetry("},      // 产物链共同门禁
		{"../service/ticket.go", "strings.TrimSpace(tr[s0])"}, // 真值表逐条取自同一份 Data.Translations
	} {
		b, err := os.ReadFile(a.file)
		if err != nil {
			t.Fatalf("读锚点文件失败 %s: %v", a.file, err)
		}
		if !strings.Contains(string(b), a.needle) {
			t.Errorf("%s 缺少锚点 %q：三入口可能已出现绕过门禁的旁路", a.file, a.needle)
		}
	}
}

// TestRerunForeignScriptNeverReachesArtifact 集成锁：en 段拿到 he 候选时，
// A（检查 11）+ B（采纳链）+ C（FID-03）+ D（清洗）共同保证产物里没有外来体系字母。
func TestRerunForeignScriptNeverReachesArtifact(t *testing.T) {
	h := newRerunHarness(t)
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "rerun_sample.txt")
	srcLines := []string{
		"快速试错并复盘季度进展",
		"支持多格式文件翻译",
		"请在维护周期内校准设备",
	}
	if err := os.WriteFile(srcPath, []byte(strings.Join(srcLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("写样例文件失败: %v", err)
	}
	options := map[string]interface{}{
		"target_langs": []interface{}{"en"},
		"mode":         "fast", // 最短链：无审校腿，链路与重跑一致
	}
	res := h.eng.HandleFile(context.Background(), srcPath, options, nil, nil)
	if res == nil {
		t.Fatal("HandleFile 返回 nil")
	}
	// 真值表代理：persistTicketSegments 按 (lang, 源文段) 把 Data.Translations 写进
	// ticket_segments（上一把锚点锁钉住这条映射），所以串语若没被产物链拦住，必然先在这里出现。
	// 三入口共用同一 HandleFile 链，真跑一次即可覆盖三入口的判据形态；入口接线由锚点锁证明。
	for lang, segs := range res.Data.Translations {
		for src, tr := range segs {
			if n := textscript.Share(tr)[textscript.Hebrew]; n > 0 {
				t.Errorf("真值表候选不得混入希伯来字母：lang=%s src=%q tr=%q hebrew=%d", lang, src, tr, n)
			}
		}
	}
	if len(res.Files) == 0 {
		// 文档门禁 BLOCK 拦下整单也是合法结局——关键是串语没进客户手里。
		return
	}
	for _, f := range res.Files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读产物 %s 失败: %v", f, err)
		}
		if n := textscript.Share(string(b))[textscript.Hebrew]; n > 0 {
			t.Errorf("产物 %s 含 %d 个希伯来字母 ⇒ 跨体系串语进了交付物", f, n)
		}
	}
}
