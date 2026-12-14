// ============================================================================
// ticket_deliverable_test.go — F-03 完成态判据的纯函数六象限（2026-12-13 字节级 UAT 批）
//
// 职责：把「这一单到底有没有东西可交」钉成一条与 api 下载口同源的判据。
//
// 为什么单独锁：现网工单 153 是 completed + translations.zh=” + artifacts=[]（下载 409），
// 而同参数重放 159 正常 ⇒ 「完成态」与「有没有产物」从来没有被同一条判据连起来。
// 本文件的六象限就是那条判据的两支（文件单三档 / 文本单真假两档）。
//
// ⚠️ 两条刻意写成负向的边界（改了会让别的缺陷复发）：
//
//	· 文本单**必须解 JSON**：`{"translations":{"en":"   "}}` 是「有字段没内容」，
//	  直接判 FinalResult 非空串会把它当成交付成功；
//	· 坏 JSON 一律判无产物（保守侧）——宁可多问一次，不可把空壳报成成品。
//
// ============================================================================
package store

import "testing"

// TestTicketDeliverableFileTicket 文件单三支：子文件回写产物 / 纯文案 .md / 历史单工单级列。
func TestTicketDeliverableFileTicket(t *testing.T) {
	base := func() *Ticket { return &Ticket{ID: 1, FilePath: "/data/in.docx"} }

	// ① 子文件有原格式回写产物
	tk := base()
	if !TicketDeliverable(tk, []*TicketFile{{ResultPath: "/data/out.docx"}}, nil) {
		t.Fatal("文件单：子文件 ResultPath 非空应判有产物")
	}
	// ② 子文件只有纯文案 .md 兜底（还原失败时的设计交付形态）
	tk = base()
	if !TicketDeliverable(tk, []*TicketFile{{TextResultPath: "/data/out.md"}}, nil) {
		t.Fatal("文件单：子文件 TextResultPath 非空（纯文案兜底）应判有产物")
	}
	// ③ 历史单回退：无子文件行、无产物行，只有工单级列
	tk = base()
	tk.ResultPath = "/data/legacy.xlsx"
	if !TicketDeliverable(tk, nil, nil) {
		t.Fatal("文件单：工单级 ResultPath 非空（历史单）应判有产物")
	}
	tk = base()
	tk.TextResultPath = "/data/legacy.md"
	if !TicketDeliverable(tk, nil, nil) {
		t.Fatal("文件单：工单级 TextResultPath 非空（历史单）应判有产物")
	}
	// ④ 两段式新单：产物只在 ticket_artifacts（files 为空）
	tk = base()
	if !TicketDeliverable(tk, nil, []*TicketArtifact{{Path: "/data/a.xlsx"}}) {
		t.Fatal("文件单：artifacts 有 Path 应判有产物")
	}
	// ⑤ 全空 ⇒ 无产物（现网 153 的形态）
	tk = base()
	if TicketDeliverable(tk, []*TicketFile{{}}, []*TicketArtifact{{}}) {
		t.Fatal("文件单：全部为空应判无产物")
	}
	// ⑥ nil 防御
	if TicketDeliverable(nil, nil, nil) {
		t.Fatal("nil 工单应判无产物")
	}
}

// TestTicketDeliverableTextTicket 文本单：translations 任一非空才算交得出。
func TestTicketDeliverableTextTicket(t *testing.T) {
	cases := []struct {
		name string
		fr   string
		want bool
	}{
		{"有译文", `{"translations":{"en":"hello","zh":"你好"}}`, true},
		{"单语种有译文", `{"translations":{"ja":"こんにちは"}}`, true},
		{"全空白串", `{"translations":{"en":"   "}}`, false},
		{"空 translations", `{"translations":{}}`, false},
		{"缺 translations 键", `{"stage":"done"}`, false},
		{"坏 JSON", `not-json`, false},
		{"空串", ``, false},
	}
	for _, c := range cases {
		tk := &Ticket{ID: 2, FinalResult: c.fr}
		if got := TicketDeliverable(tk, nil, nil); got != c.want {
			t.Fatalf("%s: got=%v want=%v（final_result=%q）", c.name, got, c.want, c.fr)
		}
	}
}
