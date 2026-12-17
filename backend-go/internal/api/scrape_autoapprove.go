// ============ scrape_autoapprove.go · 采集待审池自动处置（2026-11-25）============
// 用户定案：采集后台审批去掉人工环节。pending 条目/安全句在采集 rq 内
// 走同一回译判据 + 确定性闸，自动 approve/reject 落终态；pending 必须清零。
//
// 口径：
//   - 中文源 + 判据有效达标 ⇒ 按原 layer 自动入库（layer=1 进硬闸）；
//   - 中文源判错/无法判定、非中文源（回译判据不适用）⇒ 确定性闸过则降 layer=2 入库；
//   - 确定性闸不过 ⇒ rejected + 审计原因；
//   - 任一腿失败都不得静默 approve。
//
// ============================================================
package api

import (
	"context"
	"fmt"
	"strings"

	"translator/internal/gate"
	"translator/internal/observability"
	"translator/internal/qualityjudge"
	"translator/internal/store"
)

// stagedJudge 是分阶段裁定的窄接口，隔离外部判定实现便于单测替换。
type stagedJudge interface {
	Evaluate(context.Context, string, string, string) (qualityjudge.Result, error)
}

// disposeStagedEntry 返回 (是否入库, 入库层, 原因)。纯判定，不写库，便于单测。
func disposeStagedEntry(ctx context.Context, judge stagedJudge, e *store.KBStagedEntry) (bool, int, string) {
	deterministic := func() (bool, string) {
		if strings.TrimSpace(e.TgtText) == "" || strings.TrimSpace(e.SrcText) == "" {
			return false, "源文或译文为空"
		}
		if !gate.TargetTextMatchesLang(e.TgtLang, e.TgtText) {
			return false, "目标书写系统不符"
		}
		if reason := gate.StructuralReject(e.SrcLang, e.SrcText, e.TgtLang, e.TgtText); reason != "" {
			return false, "结构化闸拒绝: " + reason
		}
		if strings.TrimSpace(e.SrcText) == strings.TrimSpace(e.TgtText) {
			return false, "源译同形"
		}
		return true, ""
	}

	if judge != nil && strings.EqualFold(strings.TrimSpace(e.SrcLang), "zh") {
		r, err := judge.Evaluate(ctx, e.SrcText, e.TgtText, e.TgtLang)
		if err == nil && r.Conclusive && r.Pass {
			if ok, why := deterministic(); ok {
				return true, e.Layer, "回译判据达标: " + r.Reason
			} else {
				return false, 0, "回译达标但确定性闸拒绝: " + why
			}
		}
		reason := "回译判据未达标"
		if err != nil {
			reason += ": " + err.Error()
		} else if !r.Conclusive {
			reason += ": 无法判定"
		} else {
			reason += ": " + r.Reason
		}
		if ok, why := deterministic(); ok {
			return true, 2, reason + "；确定性闸通过，降 L2 入库 (" + why + ")"
		} else {
			return false, 0, reason + "；" + why
		}
	}
	if ok, why := deterministic(); ok {
		return true, 2, "非中文源/无判据，确定性闸通过，降 L2 入库 (" + why + ")"
	} else {
		return false, 0, why
	}
}

// deterministicPhraseOK 安全句只有确定性闸：非空、非同形、目标书写系统匹配。
func deterministicPhraseOK(p *store.KBStagedPhrase) bool {
	if strings.TrimSpace(p.Phrase) == "" || strings.TrimSpace(p.Replacement) == "" {
		return false
	}
	if strings.TrimSpace(p.Phrase) == strings.TrimSpace(p.Replacement) {
		return false
	}
	return gate.TargetTextMatchesLang(p.Lang, p.Replacement)
}

// autoDisposeStaged 由采集调度器调用，把 pending 池判完，不留人工节点。
func (s *Server) autoDisposeStaged(ctx context.Context) error {
	if s == nil || s.Store == nil {
		return fmt.Errorf("store 为空")
	}
	var judge stagedJudge
	if s.Cfg != nil && s.Engine != nil && s.Engine.LLM != nil {
		judge = qualityjudge.New(s.Cfg, qualityJudgeClient(s.Cfg, s.Engine), s.Store)
	}
	applied := 0
	rejected := 0
	rewardChars := map[int64]int64{}      // 投稿租户 → 通过条目源文字符数（与人工审批同口径）
	for round := 0; round < 20; round++ { // 单轮最多 4000 条，防止一次 ticker 吃满
		items, err := s.Store.ListStagedEntries("", "pending", "", 200, 0)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			break
		}
		for _, e := range items {
			approve, layer, reason := disposeStagedEntry(ctx, judge, e)
			if approve {
				e.Layer = layer
				if err := s.Store.AutoApproveEntry(store.SharedHostTenant, e); err != nil {
					observability.Warn(ctx, "采集 pending 自动入库失败", "id", e.ID, "err", err.Error())
					continue
				}
				applied++
				if e.TenantID > 0 {
					rewardChars[e.TenantID] += int64(len([]rune(e.SrcText)))
				}
			} else {
				if _, err := s.Store.SetStagedStatus("entries", []int64{e.ID}, "rejected"); err != nil {
					return err
				}
				rejected++
			}
			s.Store.LogAudit(store.SharedHostTenant, 0, "kb_scrape_auto_dispose", "kb_staged_entries",
				fmt.Sprintf("id=%d approve=%t layer=%d reason=%s", e.ID, approve, layer, reason))
		}
	}
	// 安全句：只走确定性闸（无源译术语语义判据）
	for round := 0; round < 20; round++ {
		phrases, err := s.Store.ListStagedPhrases("pending", "", 200, 0)
		if err != nil {
			return err
		}
		if len(phrases) == 0 {
			break
		}
		ids := make([]int64, 0, len(phrases))
		for _, p := range phrases {
			if !deterministicPhraseOK(p) {
				_, _ = s.Store.SetStagedStatus("phrases", []int64{p.ID}, "rejected")
				s.Store.LogAudit(store.SharedHostTenant, 0, "kb_scrape_auto_dispose", "kb_staged_phrases",
					fmt.Sprintf("id=%d approve=false reason=确定性闸拒绝", p.ID))
				rejected++
				continue
			}
			if _, err := s.Store.SaveSafetyPhraseEx(store.SharedHostTenant, p.PackageID, p.Lang, p.Phrase, p.Kind, p.Replacement); err != nil {
				observability.Warn(ctx, "采集 pending 安全句入库失败", "id", p.ID, "err", err.Error())
				continue
			}
			ids = append(ids, p.ID)
			applied++
		}
		if len(ids) > 0 {
			if _, err := s.Store.SetStagedStatus("phrases", ids, "approved"); err != nil {
				return err
			}
		}
	}
	// 奖励口径与 admin_scrape.go:304-321 完全一致：只按通过条目发，失败不计。
	for tenantID, chars := range rewardChars {
		if tenantID <= 0 || chars <= 0 {
			continue
		}
		if granted, tokens, used := s.Store.GrantKBRewardByChars(tenantID, 0, 0, chars); granted {
			s.Store.LogAudit(tenantID, 0, "kb_review_reward", "balance_accounts",
				fmt.Sprintf("%d/%d", tokens, used))
		}
	}
	if applied > 0 {
		s.invKB()
		s.rebuildIndexAsync()
	}
	observability.Info(ctx, "采集 pending 自动处置完成", "applied", applied, "rejected", rejected)
	return nil
}
