// ============ tm_writeback_number_gate_test.go · 职责说明 ============
// 译文记忆写回的"数字等价"门禁（★ 2026-12-07，工单 T202612070001337KY）。
//
// 病灶：写库判据 fileTranslationUsable 只查可用性（空/骨架/回显/长文爆炸），不查数字；
// 差 10 倍的译法（万→千）被写进记忆库，下一单命中即整单驳回。文档级门禁 FID-01/SRC-02a
// 判得对，但那是交付阶段——脏译法早在写库时就进来了。
//
// 本族锁四件事：
//
//	M1 写回拒数字篡改（65–120万→65–120 אלף、2,512→6,512）
//	M2 写回放等值译法（150–250万→1,500,000–2,500,000）
//	M3 两处调用点（批量腿 / 逐段兜底）都走 tmWriteUsable
//	M4 写回判据与文档门禁同源（translationqa.NumberPairUsable）
//
// 方言口径（AGENTS §一·4）：本族固定内存 SQLite，显式钉 config.C.DatabaseDriver。
// ============================================
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"translator/internal/config"
	"translator/internal/tenant"
	"translator/internal/translationqa"
)

// tmBySrcStub 按 `<sN>源文</sN>` 查表回专属译文的假上游。
// 与 tmStubUpstream 的 good/echo 两态并存、互不干扰：本族要的是"这一句回这个错译"。
type tmBySrcStub struct {
	bySrc map[string]string // 源文 → 译文；未命中回 ""
	calls int
}

// tmSlotOpenRe 匹配假上游占位标记 <sN>，验证回填时段槽不丢。
var tmSlotOpenRe = regexp.MustCompile(`<s(\d+)>`)

// slotTexts 手工配对 <sN>...</sN>（Go RE2 不支持反向引用 \1，与 parseBatchOutput 同法）。
func slotTexts(user string) [][2]string {
	var out [][2]string
	pos := 0
	for {
		loc := tmSlotOpenRe.FindStringSubmatchIndex(user[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[1]
		tag := user[pos+loc[2] : pos+loc[3]]
		close := "</s" + tag + ">"
		end := strings.Index(user[start:], close)
		if end < 0 {
			break
		}
		out = append(out, [2]string{tag, strings.TrimSpace(user[start : start+end])})
		pos = start + end + len(close)
	}
	return out
}

// handler 按源文查表的假上游：给数字判据提供可控的真/错译文。
func (u *tmBySrcStub) handler(w http.ResponseWriter, r *http.Request) {
	u.calls++
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	user := ""
	for _, m := range body.Messages {
		if m.Role == "user" {
			user = m.Content
		}
	}
	content := ""
	for _, pair := range slotTexts(user) {
		content += fmt.Sprintf("<s%s>%s</s%s>\n", pair[0], u.bySrc[pair[1]], pair[0])
	}
	raw, _ := json.Marshal(content)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"choices":[{"message":{"content":%s},"finish_reason":"stop"}]}`, raw)
}

// tmBySrcEngine 用 bySrc 假上游装配 Engine（内存 SQLite + 钉死方言）。
func tmBySrcEngine(t *testing.T, u *tmBySrcStub) *Engine {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(u.handler))
	t.Cleanup(srv.Close)

	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	cfg.OnlineAPIBase = srv.URL + "/v1"
	cfg.OnlineAPIKey = "test-key"
	cfg.OnlineModel = "test-model"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	e := NewEngine(cfg, nil, nil, nil)
	e.St = newTestStore(t)
	return e
}

// tmWriteBackRun 跑一次批量腿（真实走写回判据与 tmStore）。
func tmWriteBackRun(t *testing.T, e *Engine, texts []string) {
	t.Helper()
	ctx := tenant.WithTenant(context.Background(), 1)
	_, _ = e.BatchTranslateMarkedOpts(ctx, texts, "he", 0, nil, BatchOptions{})
}

// TestTMWriteBackRejectsNumberMismatch 源译数字量级不等 ⇒ 内存与库表都不写。
func TestTMWriteBackRejectsNumberMismatch(t *testing.T) {
	u := &tmBySrcStub{bySrc: map[string]string{
		"65–120 万": "65–120 אלף", // 差 10 倍：万 → 千
	}}
	e := tmBySrcEngine(t, u)
	tmWriteBackRun(t, e, []string{"65–120 万"})

	if n := tmCountRows(t, e.St); n != 0 {
		t.Fatalf("TM 写回必须过数字等价判据：万→千的错译却写了 %d 行到库表（下一单命中即整单驳回）", n)
	}
	if n := e.tmGetCache().Len(); n != 0 {
		t.Fatalf("TM 写回必须过数字等价判据：万→千的错译却写了 %d 条到内存缓存", n)
	}
}

// TestTMWriteBackRejectsNumberTamper 数字被改（2,512→6,512）同样零写入。
func TestTMWriteBackRejectsNumberTamper(t *testing.T) {
	u := &tmBySrcStub{bySrc: map[string]string{
		"累计交付 2,512 辆": "累计交付 6,512 辆",
	}}
	e := tmBySrcEngine(t, u)
	tmWriteBackRun(t, e, []string{"累计交付 2,512 辆"})

	if n := tmCountRows(t, e.St); n != 0 {
		t.Fatalf("数字被改的译文却写了 %d 行到库表", n)
	}
	if n := e.tmGetCache().Len(); n != 0 {
		t.Fatalf("数字被改的译文却写了 %d 条到内存缓存", n)
	}
}

// TestTMWriteBackAcceptsEquivalentNumber 数字等值的译法正常写入两层（防"过度拒写"）。
func TestTMWriteBackAcceptsEquivalentNumber(t *testing.T) {
	u := &tmBySrcStub{bySrc: map[string]string{
		"150–250 万": "1,500,000–2,500,000", // 万 ↔ 全写，判据归一后等值
	}}
	e := tmBySrcEngine(t, u)
	tmWriteBackRun(t, e, []string{"150–250 万"})

	if n := tmCountRows(t, e.St); n != 1 {
		t.Fatalf("数字等值的译法应正常写库，实际 %d 行（拒写判据过严/恒 false）", n)
	}
	if n := e.tmGetCache().Len(); n != 1 {
		t.Fatalf("数字等值的译法应正常写内存缓存，实际 %d 条", n)
	}
}

// TestTMWriteBackBothCallSitesGuarded 源码扫描：两处 tmStore 调用点上文必须用 tmWriteUsable。
func TestTMWriteBackBothCallSitesGuarded(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "backend-go", "internal", "engine", "engine.go"))
	if err != nil {
		t.Fatalf("读 engine.go 失败：%v", err)
	}
	lines := strings.Split(string(data), "\n")
	found := 0
	for i, line := range lines {
		if !strings.Contains(line, "e.tmStore(ctx") {
			continue
		}
		found++
		lo := i - 5
		if lo < 0 {
			lo = 0
		}
		ctx := strings.Join(lines[lo:i], "\n")
		if !strings.Contains(ctx, "e.tmWriteUsable(") {
			t.Errorf("engine.go:%d 的 tmStore 写回点未过 tmWriteUsable（上文 5 行内找不到）\n%s", i+1, ctx)
		}
		if strings.Contains(ctx, "e.fileTranslationUsable(") {
			t.Errorf("engine.go:%d 的 tmStore 写回点仍走旧 fileTranslationUsable（数字错会入库）\n%s", i+1, ctx)
		}
	}
	if found != 2 {
		t.Fatalf("engine.go 应恰有 2 处 tmStore 写回点，实际 %d ⇒ 逐段写回必须过数字等价判据（守卫射程漂了）", found)
	}
}

// TestTMWriteBackGateUsesDocGateRuler 写回判据必须与文档门禁同源。
// 判据本体只有 translationqa 一份；M0415 变异 translationqa 实现本条必红。
func TestTMWriteBackGateUsesDocGateRuler(t *testing.T) {
	cases := []struct {
		src, tr string
		want    bool
	}{
		// ① 等值放行（10 组，含 normalizeNumberPair 的等价对射程）
		{"150–250 万", "1,500,000–2,500,000", true},
		{"65–120 万", "650,000–1.2 מיליון", true},
		{"45–80 万", "450,000–800,000", true},
		{"500–750 万", "5–7.5 מיליון", true},                    // 万 ↔ million
		{"6月销售 2,512 辆", "ביוני מכירות 2,512 יחידות", true},    // 6月 ↔ ביוני
		{"26年投产", "production in " + strconv.Itoa(2026), true}, // 两位年份 ↔ 2026
		{"成本约其 1/2", "成本约其 חצי", true},                         // 1/2 ↔ חצי
		{"面向 1 个市场", "面向 שוק אחד", true},                       // 1 个市场 ↔ שוק אחד
		{"2 个月 POC", "POC לשני חודשים", true},                  // 2个月 ↔ חודשיים
		{"12 组件", "12 רכיבים", true},                           // 等值数字
		// ② 真不等价（10 组，必须拒）
		{"65–120 万", "65–120 אלף", false},                  // 万→千，差 10 倍
		{"150–250 万", "150–250 אלף", false},                // 同上
		{"25–50 万", "25–50 אלף", false},                    // 同上
		{"80–120 万/年", "80–120 אלף/年", false},              // 同上
		{"累计交付 2,512 辆", "累计交付 6,512 辆", false},            // 数字被改
		{"预算 200 万", "预算 200 千", false},                    // 量级错
		{"原价 100 元", "原价 100 元，另加 50 元", false},            // SRC-02a 新增数字
		{"40\\+ 国年费 300 万\\+", "40 מדינות 300 אלף", false}, // 万→千
		{"交付 2,512 辆", "交付 62,512 辆", false},               // 数字被拼接
		{"规模 150–250 万", "150–250 מיליון", false},          // 万→百万，差 100 倍
	}
	for _, c := range cases {
		got := translationqa.NumberPairUsable(c.src, c.tr)
		if got != c.want {
			t.Errorf("数字判据必须与文档门禁同源：NumberPairUsable(%q,%q)=%v，期望 %v", c.src, c.tr, got, c.want)
		}
	}
}
