// ============ ticket_reject_reason_test.go · 职责说明 ============
// F-04（2026-12-13 上线前字节级 UAT 批）：诚实拒绝的原因必须只有一处措辞。
//
// 缺陷形态：详情面 `reject_reason` 说「未产出可交付译文」，下载口 409 说
// 「该工单没有可用译文产物」——同一件事两句话，客户读成两个缺陷，运营排障
// 也会以为是两条不同的失败路径（报告 F-04）。
//
// 本文件钉三件事：
//  1. 下载口 409 的正文逐字等于 engine.NoDeliverableDownloadMessage（不是另写一句）；
//  2. 该正文以 engine.NoDeliverableReason 为前缀（与引擎侧失败原因、完成态守卫的
//     reject_reason 共用同一个核心句）；
//  3. 英文会话下这句话真能翻成英文（词条漏了的话中文会原样透传）。
//
// 判据用真 handler + 真 Store（不 mock 判据函数），避免「测的是替身」。
// ============================================
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"translator/internal/engine"
	"translator/internal/store"
)

// TestGhostCompletedDownloadMessageSharesEngineReason F-04 主判据：
// completed 但零产物的鬼单，下载 409 的 message 必须与引擎措辞同源。
func TestGhostCompletedDownloadMessageSharesEngineReason(t *testing.T) {
	p := newArtProbe(t)
	// 有子文件行、但既无 result_path 也无 artifacts ⇒ 完成态零产物（现网 153 形态）。
	tk := p.mkTicket(t, store.TicketCompleted, p.writeFile(t, "a.docx", "src"))
	p.addFile(t, tk, "a.docx")

	rec := p.call(p.s.handleTicketDownload, p.tok, "id="+artID(tk.ID))
	if rec.Code != http.StatusConflict {
		t.Fatalf("零产物完成单下载应 409，实得 %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析 409 响应失败: %v（body=%s）", err, rec.Body.String())
	}
	if body.Message != engine.NoDeliverableDownloadMessage {
		t.Fatalf("下载 409 正文必须逐字等于 engine.NoDeliverableDownloadMessage，\n实得 %q\n期望 %q",
			body.Message, engine.NoDeliverableDownloadMessage)
	}
	if !strings.HasPrefix(body.Message, engine.NoDeliverableReason) {
		t.Fatalf("下载 409 正文必须以唯一原因句 %q 开头，实得 %q", engine.NoDeliverableReason, body.Message)
	}
	// 反向锁：旧的两套措辞不许长回来（「没有可用译文产物」是 F-04 的另一句话）。
	if strings.Contains(body.Message, "没有可用译文产物") {
		t.Fatalf("下载 409 不应再出现旧的第二套措辞「没有可用译文产物」，实得 %q", body.Message)
	}
}

// TestGhostCompletedDownloadMessageTranslatedForEN F-04 词条腿：
// 英文会话下 409 正文必须翻成英文（漏词条＝中文原样透传，英文客户看不懂原因）。
func TestGhostCompletedDownloadMessageTranslatedForEN(t *testing.T) {
	p := newArtProbe(t)
	tk := p.mkTicket(t, store.TicketCompleted, p.writeFile(t, "a.docx", "src"))
	p.addFile(t, tk, "a.docx")

	req := httptest.NewRequest(http.MethodGet, "/api/tickets/x?id="+artID(tk.ID), nil)
	req.Header.Set("Authorization", "Bearer "+p.tok)
	req.Header.Set("X-App-Lang", "en")
	rec := httptest.NewRecorder()
	p.s.withLang(http.HandlerFunc(p.s.handleTicketDownload)).ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("零产物完成单下载应 409，实得 %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析 409 响应失败: %v（body=%s）", err, rec.Body.String())
	}
	if body.Message == engine.NoDeliverableDownloadMessage {
		t.Fatalf("英文会话下 409 正文仍是中文原文（词条缺失，F-04 词条腿）：%q", body.Message)
	}
	if !strings.Contains(body.Message, "usable deliverable") {
		t.Fatalf("英文译文应含 usable deliverable，实得 %q", body.Message)
	}
}
