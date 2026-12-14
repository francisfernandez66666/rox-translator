// ============ ticket_deliverable.go · 职责说明 ============
// F-03（2026-12-13 上线前字节级 UAT 批）：文件工单可能「零产物」却判 completed。
//
// 现网形态（工单 153）：status=completed，但 translations.zh=”、qa_report.rule=empty、
// artifacts=[]，download 回 409；同参数重放（159）正常 ⇒ 模型偶发空输出。
// 根因不是某处写错，而是**「完成态」与「有没有产物」从来没有被同一条判据连起来**：
//
//	· service 侧完成路径只凭 runErr == nil 就 Flush / chargeTokens / Status=completed；
//	· api 侧另有一份 ticketDeliverable/ticketHasDeliverable 只服务下载与任务详情。
//
// 于是「翻出来了没有」这件事在收尾那一刻无人问，收到的是 409 的时候已经晚了。
//
// 本文件把判据**下沉为 store 的纯函数**（自由函数，不挂 *Store 方法，避免触碰
// storefreeze 闸的导出方法数），service 完成态守卫与 api 两处调用点共用同一个实现——
// 禁止任何一侧再写第二份「有没有产物」的判断（AGENTS §一·11「多把尺子」）。
//
// 判据形态刻意**逐字镜像** api/tickets.go 的历史实现（不是"看起来更合理"的重写）：
//
//	· 文件单（t.FilePath != ""）：artifacts 任一 Path 非空 ⇒ 真；否则任一子文件
//	  ResultPath/TextResultPath 非空 ⇒ 真；否则回退工单级 ResultPath/TextResultPath；
//	· 文本单：final_result 必须能解出 {"translations":{...}} 且任一值 TrimSpace 后非空
//	  （直接判 FinalResult 非空串会把「空 translations 的 JSON」误判成有产物）。
//
// ============================================
package store

import (
	"encoding/json"
	"strings"
)

// TicketDeliverable 判断工单是否真有可交付产物（与 api 下载口历史判据逐字同口径）。
//
// 参数：t=工单对象（nil 视为无产物）；files=该单文件行（文本单可传 nil）；
// artifacts=该单产物行（仅文件单参与，文本单可传 nil）。
// 返回 true 只表示「对外可以交付」，**不表示**质检通过或译文可用性已过闸。
func TicketDeliverable(t *Ticket, files []*TicketFile, artifacts []*TicketArtifact) bool {
	if t == nil {
		return false
	}
	if t.FilePath != "" {
		// 第一档：两段式之后产物的事实源是 ticket_artifacts（对外 JSON 不暴露 Path，
		// 但判据读的是内存里的 Path；⚠️ 不要改成读 Name/Size，那些字段空路径也可能有值）。
		for _, a := range artifacts {
			if a != nil && a.Path != "" {
				return true
			}
		}
		// 第二档：逐子文件的回写产物（原格式）或纯文案 .md 兜底。
		for _, f := range files {
			if f != nil && (f.ResultPath != "" || f.TextResultPath != "") {
				return true
			}
		}
		// 第三档：历史单回退（多文件新单不写工单级列，但老单只有这两列）。
		return t.ResultPath != "" || t.TextResultPath != ""
	}
	// 文本单：final_result 是 {"translations":{...}} JSON；解析失败一律按「无产物」保守处理。
	var p struct {
		Translations map[string]string `json:"translations"`
	}
	if err := json.Unmarshal([]byte(t.FinalResult), &p); err != nil {
		return false
	}
	for _, tr := range p.Translations {
		if strings.TrimSpace(tr) != "" {
			return true
		}
	}
	return false
}
