// ============ semantic_sampler.go · 职责说明 ============
// S4「语义回译抽检闸」的组合根适配器（★ 2026-11-29）。
//
// 判据的唯一实现在 internal/qualityjudge（回译 + initial_evals 打分 + 复核兜底），
// 本文件只把它接成 engine.SemanticSampler，**不复制任何提示词/阈值/Key 解密逻辑**：
// 复制＝同一份判据在采集闸与交付闸两个时刻给出两个结论（项目反复踩过的形态）。
//
// 三条口径：
//  1. 阈值 0＝这一档关闭（qualityjudge.ConfigKeyMinScore 的既有语义），此时返回 nil，
//     引擎侧既不产生调用也不产生告警——「关掉」与「没配」必须同形（AGENTS §一·25-b）。
//  2. 客户端复用主引擎那一份（eng.LLM），确保 OnUsage 平台成本留痕与路由统计继承；
//     cfg/eng/store 任一缺失 ⇒ nil，引擎按 fail-open 只出声、不标记语言。
//  3. 结论只回答「过没过」，分数阈值永远只在 qualityjudge 一处（引擎侧自建阈值＝第二把尺子）。
//
// ============================================================
package main

import (
	"context"
	"fmt"

	"translator/internal/config"
	"translator/internal/engine"
	"translator/internal/llm"
	"translator/internal/qualityjudge"
	"translator/internal/store"
)

// qualitySemanticSampler 把 qualityjudge.Judge 适配成 engine.SemanticSampler。
type qualitySemanticSampler struct {
	j *qualityjudge.Judge
}

// EvaluateVerdict 判定「该段译文是否忠实于源段」。
//
// 为什么 Conclusive=false 也算 err：语义抽检要的是「有没有判出来」，而不是「判成了什么」。
// 把无法判定当成"通过"会让这一档在最需要它的时候（上游抖动/模型换档）静默空转；
// 当成"不通过"又会让客户为一次网络抖动白重跑一整单。返回 err 交给引擎 fail-open 出声。
func (a *qualitySemanticSampler) EvaluateVerdict(ctx context.Context, source, translation, lang string) (bool, string, error) {
	r, err := a.j.Evaluate(ctx, source, translation, lang)
	if err != nil {
		return false, "", err
	}
	if !r.Conclusive {
		return false, "", fmt.Errorf("语义判据未给出有效裁决: %s", r.Reason)
	}
	return r.Pass, r.Reason, nil
}

// newQualitySemanticSampler 构造适配器；不可用（未配/阈值 0/依赖缺失）返回 nil。
func newQualitySemanticSampler(cfg *config.Config, eng *engine.Engine, st *store.Store) engine.SemanticSampler {
	if cfg == nil || eng == nil || st == nil {
		return nil
	}
	// 阈值 0＝运营显式关闭语义判据（qualityjudge 的既有语义）。此处提前收手，
	// 免得每单都白拨两次模型再拿"必然通过"的结论（读数与事实相反的那一族）。
	if st.ConfigIntAllowZero(qualityjudge.ConfigKeyMinScore, int(qualityjudge.DefaultMinScore)) == 0 {
		return nil
	}
	client := eng.LLM
	if client == nil {
		client = llm.NewClient(cfg)
	}
	j := qualityjudge.New(cfg, client, st)
	if j == nil {
		return nil
	}
	return &qualitySemanticSampler{j: j}
}
