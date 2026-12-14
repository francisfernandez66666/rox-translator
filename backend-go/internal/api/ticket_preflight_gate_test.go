// ============ ticket_preflight_gate_test.go · F3 建单预检（2026-12-13 工单152）============
//
// 缺陷本体（现网形态）：上游 Key 已经死了两天，健康面一直回 ok，客户照常能建单——
// 单子入队、扣掉并发名额与等待时间，整单在翻译阶段全失败。F1/F2 让 `llm_key_probe`
// 能诚实说出 invalid 之后，F3 才敢在**建单口**用它拒单。
//
// 本文件钉四件事，缺一条都会让这一档悄悄变形：
//  1. invalid（仅 401/403）⇒ 文本与**文件**两个建单口都 503，且 `tickets` 零新增；
//     文件口还要求 `UploadDir/tickets` 下一份附件都没落盘（位置在 multipart 解析之前）。
//  2. unreachable ⇒ 照常建单（成对对照）。只测 ①会让"把所有状态都判成 invalid"
//     这一种坏法一路绿灯——用户端表现就是网络一抖全站不能建单。
//  3. unknown／ok ⇒ 照常建单；`UPSTREAM_PREFLIGHT=0` 与库档 `upstream_preflight=0`
//     都能关掉预检（回滚档必须真的能按下去，且 env 压过库档）。
//  4. env 脏值**不表态**：打错一个字母不许关闭预检（与 `seo_route_meta` 同口径）。
//
// 判据为什么必须走 handler 而不是直调 `preflightUpstreamCredential`：
// 直调只能证明"这个函数判得对"，证明不了"两个建单口都挂了它"。现网这一族最坏的形态
// 正是"锁全绿、而文件口没接线"（只给文本口挂＝文件单照旧排队再全失败）。
//
// 方言与全局态（AGENTS §一·4）：经 pinSqliteDialect 自钉内存 SQLite；
// `config.C` 与探针缓存都是进程级，本文件逐项快照/还原，绝不漏给同包其他用例。
package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"translator/internal/auth"
	"translator/internal/config"
	"translator/internal/iam"
	"translator/internal/llm"
	"translator/internal/store"
	"translator/internal/tenant"
)

// ticketPreflightProbe 一台上游预检专用服务器：真实 Store + 租户，Bill 留 nil
// （gateUsage 在 Bill==nil 时直接放行，本文件只测"预检这一道"，不重测计费闸）。
type ticketPreflightProbe struct {
	s   *Server
	tok string
	tid int64
}

// newTicketPreflightProbe 造一个可切档位的可控探针夹具（验两建单口的接线）。
func newTicketPreflightProbe(t *testing.T) *ticketPreflightProbe {
	t.Helper()
	pinSqliteDialect(t)
	// ★ config.C 是进程级全局：快照 → 改写 → 还原。UploadDir 指到临时目录，
	//   文件口成功/失败两条腿都不许往仓库里落盘。
	oldCfg := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	cfg.UploadDir = t.TempDir()
	cfg.OnlineAPIBase = "https://upstream.example.invalid/v1"
	cfg.OnlineAPIKey = "sk-preflight-probe-0001"
	cfg.OnlineAPIKeyIsPlaceholder = false
	// ★ 来源锚点必须是 env：否则 llmsource.Resolve 会把"构造期给的 Key"当成
	//   上一轮 ApplyTo 写回的产物清掉（AGENTS §一·3 ⑥），探针就会恒读 unknown——
	//   那会让本文件所有"invalid 应拒单"的用例变成条件恒假，看起来像产品没实现。
	cfg.OnlineAPIKeyOrigin = config.OriginAPIKeyEnv
	config.C = cfg
	t.Cleanup(func() { config.C = oldCfg })

	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存 sqlite 失败: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	st, err := store.New(sqlDB)
	if err != nil {
		t.Fatalf("store.New 失败: %v", err)
	}
	ts, err := tenant.NewStore(sqlDB)
	if err != nil {
		t.Fatalf("tenant.NewStore 失败: %v", err)
	}
	tn, err := ts.Create("uatpre", "上游预检探针租", "", `{"max_daily_tokens":100000000}`)
	if err != nil {
		t.Fatalf("建租户失败: %v", err)
	}
	u, err := st.CreateUser(tn.ID, "uatpre-admin", auth.PasswordHash("pw123456"), "预检探针管理员", iam.RoleTenantAdmin, 0, 0)
	if err != nil {
		t.Fatalf("建用户失败: %v", err)
	}
	tok, err := auth.Sign(u, time.Hour)
	if err != nil {
		t.Fatalf("签 token 失败: %v", err)
	}
	resetLLMKeyProbe()
	t.Cleanup(resetLLMKeyProbe)
	return &ticketPreflightProbe{s: &Server{Store: st, Ten: ts, Cfg: cfg}, tok: tok, tid: tn.ID}
}

// seedProbe 把探针缓存直接钉成指定状态（指纹取**本服务器此刻真会读到的那把 Key**）。
// 不走网络：本文件测的是"建单口怎么用这个状态"，探针自身的映射由 health_llmkeyprobe_test.go 负责。
func (p *ticketPreflightProbe) seedProbe(t *testing.T, status string) {
	t.Helper()
	key := p.s.liveLLM(context.Background()).OnlineAPIKey
	if key == "" {
		t.Fatalf("探针夹具拿不到 Key（快照被清空），无法构造 %s 状态", status)
	}
	fp := llm.KeyFingerprint(key)
	llmKeyProbeMu.Lock()
	llmKeyProbeCur = llmKeyProbeEntry{fp: fp, status: status, checkedAt: time.Now().Unix()}
	llmKeyProbeInflight = ""
	llmKeyProbeMu.Unlock()
}

// ticketCount 该租户现有工单行数（判"零建单"用库侧事实，不看响应码）。
func (p *ticketPreflightProbe) ticketCount(t *testing.T) int {
	t.Helper()
	list, err := p.s.Store.ListTickets(p.tid, 0, false)
	if err != nil {
		t.Fatalf("读工单列表失败: %v", err)
	}
	return len(list)
}

// postText 以登录态直调文本建单 handler（显式钉租户上下文，避免落到默认租户 1）。
func (p *ticketPreflightProbe) postText(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/tickets/create",
		strings.NewReader(`{"source_text":"你好，世界","target_langs":"en"}`))
	req.Header.Set("Authorization", "Bearer "+p.tok)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(tenant.WithTenant(req.Context(), p.tid))
	rec := httptest.NewRecorder()
	p.s.handleTicketCreate(rec, req)
	return rec
}

// postFile 以登录态直调文件建单 handler（一个最小 .docx 附件）。
func (p *ticketPreflightProbe) postFile(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("files", "sample.docx")
	if err != nil {
		t.Fatalf("构造 multipart 失败: %v", err)
	}
	if _, err := fw.Write([]byte("docx-bytes")); err != nil {
		t.Fatalf("写附件失败: %v", err)
	}
	if err := mw.WriteField("target_langs", "en"); err != nil {
		t.Fatalf("写字段失败: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("关闭 multipart 失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tickets/create-file", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+p.tok)
	req = req.WithContext(tenant.WithTenant(req.Context(), p.tid))
	rec := httptest.NewRecorder()
	p.s.handleTicketCreateFile(rec, req)
	return rec
}

// assertPreflightReject 判"这一枪是预检拒单"：503 + 专用 code + 唯一文案。
// ⚠️ 三条一起判：只看 503 会把"平台存储未初始化"等其他 503 判成预检命中。
func assertPreflightReject(t *testing.T, rec *httptest.ResponseRecorder, nth string) {
	t.Helper()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("%s：上游凭证无效应 503，got %d body=%s", nth, rec.Code, rec.Body.String())
	}
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s：错误体不是 JSON: %v body=%s", nth, err, rec.Body.String())
	}
	if body.Code != "UPSTREAM_CREDENTIAL_INVALID" {
		t.Fatalf("%s：应回专用 code，got %q body=%s", nth, body.Code, rec.Body.String())
	}
	if body.Message != upstreamPreflightMessage {
		t.Fatalf("%s：文案必须逐字等于 %q，got %q", nth, upstreamPreflightMessage, body.Message)
	}
	if strings.Contains(body.Message, "401") || strings.Contains(body.Message, "403") {
		t.Fatalf("%s：文案不许写具体状态码（实际可能是 403），got %q", nth, body.Message)
	}
}

// assertTicketCreated 判"照常建单"：200 + success:true + 有 ticket 对象。
func assertTicketCreated(t *testing.T, rec *httptest.ResponseRecorder, nth string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s：应照常建单 200，got %d body=%s", nth, rec.Code, rec.Body.String())
	}
	var body struct {
		Success bool                   `json:"success"`
		Ticket  map[string]interface{} `json:"ticket"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s：响应不是 JSON: %v body=%s", nth, err, rec.Body.String())
	}
	if !body.Success || body.Ticket == nil {
		t.Fatalf("%s：必须真出 ticket（信封 success 不足以证明建单成功），got %s", nth, rec.Body.String())
	}
}

// countUploadedTicketsFiles 数 UploadDir/tickets 下的附件（文件口"零落盘"的库外证据）。
func (p *ticketPreflightProbe) countUploadedTicketsFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(p.s.Cfg.UploadDir, "tickets"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("读上传目录失败: %v", err)
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			n++
		}
	}
	return n
}

// TestTicketCreatePreflightInvalidRejected ①：invalid ⇒ 文本与文件两个口都 503、零建单、零落盘。
func TestTicketCreatePreflightInvalidRejected(t *testing.T) {
	p := newTicketPreflightProbe(t)
	p.seedProbe(t, llmKeyProbeInvalid)
	before := p.ticketCount(t)

	assertPreflightReject(t, p.postText(t), "文本建单")
	if got := p.ticketCount(t); got != before {
		t.Fatalf("文本建单被拒后 tickets 不许新增：before=%d after=%d", before, got)
	}

	assertPreflightReject(t, p.postFile(t), "文件建单")
	if got := p.ticketCount(t); got != before {
		t.Fatalf("文件建单被拒后 tickets 不许新增：before=%d after=%d", before, got)
	}
	if n := p.countUploadedTicketsFiles(t); n != 0 {
		t.Fatalf("文件口预检必须在 multipart 落盘之前：UploadDir/tickets 下不该有附件，实得 %d 份", n)
	}
}

// TestTicketCreatePreflightUnreachableAllows ②：unreachable/unknown/ok 都必须照常建单。
func TestTicketCreatePreflightUnreachableAllows(t *testing.T) {
	for _, status := range []string{llmKeyProbeUnreachable, llmKeyProbeUnknown, llmKeyProbeOK} {
		t.Run(status, func(t *testing.T) {
			p := newTicketPreflightProbe(t)
			p.seedProbe(t, status)
			before := p.ticketCount(t)

			assertTicketCreated(t, p.postText(t), "文本建单/"+status)
			assertTicketCreated(t, p.postFile(t), "文件建单/"+status)
			if got := p.ticketCount(t); got != before+2 {
				t.Fatalf("%s 两枪都应真建单：before=%d after=%d", status, before, got)
			}
		})
	}
}

// TestUpstreamPreflightSwitchTiers ③/④：env > 库档 > 默认开；脏值不表态。
func TestUpstreamPreflightSwitchTiers(t *testing.T) {
	p := newTicketPreflightProbe(t)
	p.seedProbe(t, llmKeyProbeInvalid)

	// 默认档：库与 env 都没表态 ⇒ 开（invalid 拒单）。
	t.Setenv(envUpstreamPreflight, "")
	assertPreflightReject(t, p.postText(t), "默认档")

	// env 关：回滚档真的能按下去。
	t.Setenv(envUpstreamPreflight, "off")
	assertTicketCreated(t, p.postText(t), "env=off")

	// env 脏值不表态：不许因为打错一个字母就关掉预检。
	t.Setenv(envUpstreamPreflight, "maybe")
	assertPreflightReject(t, p.postText(t), "env=maybe（脏值回落默认开）")

	// 库档关：env 未表态时生效。
	t.Setenv(envUpstreamPreflight, "")
	if err := p.s.Store.SetConfig(configUpstreamPreflight, "0"); err != nil {
		t.Fatalf("写库档失败: %v", err)
	}
	assertTicketCreated(t, p.postText(t), "库档=0")

	// env 开压过库档关（环境变量 > 数据库配置）。
	t.Setenv(envUpstreamPreflight, "1")
	assertPreflightReject(t, p.postText(t), "env=1 压过库档 0")

	// 库档脏值不表态：回到默认开。
	t.Setenv(envUpstreamPreflight, "")
	if err := p.s.Store.SetConfig(configUpstreamPreflight, "nope"); err != nil {
		t.Fatalf("写库档脏值失败: %v", err)
	}
	assertPreflightReject(t, p.postText(t), "库档脏值回落默认开")
}
