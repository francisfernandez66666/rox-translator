// ============ judge_probe.go · Judge 档凭证的只读解析出口（工单153 E 条）============
//
// 问题背景（工单153 §1.1）：evals 的取键链 resolveJudge 早在工单152 就已走 llmsource.Current
// 全热读，没有"构造期钉死"的缺陷。真实缺口是 /api/health 的 llm_key_probe 只探**全局快照**那把
// Key，没探 stage_models.review_evals 这把评分腿专用 Key——于是"全局探针 ok / 评分腿 401"并存，
// 坏了没人看见。E 条只补观测读数，不动 resolveJudge、不动"评分失败不影响采纳"。
//
// 本文件只做一件事：把 resolveJudge 的判据以只读方式导出给健康面复用（U3：唯一出口仍在
// evals.go 的 resolveJudge，本文件不复制优先级逻辑）。探测请求与四态映射在 api 包复用
// 既有 probeLLMKey，避免两把尺子。
// =============================================
package evals

import (
	"encoding/json"

	"translator/internal/config"
	"translator/internal/store"
)

// JudgeCredential 是健康面探一档 Judge Key 所需的只读三元组（绝不含明文打印）。
type JudgeCredential struct {
	Base       string
	Key        string
	Model      string
	Configured bool // true＝stage_models 里独立配了该档（base+model），false＝继承全局
}

// ResolveJudgeForProbe 用 resolveJudge 的唯一判据解析某档 Judge 凭证，供 /api/health 只读复用。
// taskType: "review" → review_evals；其它 → initial_evals（与 resolveJudge 同口径）。
// 用临时 Evaluator 承载 cfg/store，不创建客户端、不发任何请求、不写库。
//
// Configured 单独从 stage_models 读"该档是否有独立 base+model"：没配的语种/档位继承全局，
// 健康面按 unknown 放行（与全局探针同形），不制造"没配却报 invalid"的假警。
func ResolveJudgeForProbe(cfg *config.Config, st *store.Store, taskType string) JudgeCredential {
	e := &Evaluator{Cfg: cfg, Store: st}
	base, key, model := e.resolveJudge(taskType)
	cred := JudgeCredential{Base: base, Key: key, Model: model}
	if st != nil {
		if raw, err := st.GetConfig("stage_models"); err == nil && raw != "" {
			var m config.StageModels
			if json.Unmarshal([]byte(raw), &m) == nil {
				stage := config.StageInitialEvals
				if taskType == "review" {
					stage = config.StageReviewEvals
				}
				if sm, ok := m[stage]; ok && sm.APIBase != "" && sm.Model != "" {
					cred.Configured = true
				} else if sm, ok := m[config.StageEvals]; ok && sm.APIBase != "" && sm.Model != "" {
					cred.Configured = true // 旧键兜底：与 resolveJudge 同口径
				}
			}
		}
	}
	return cred
}
