// ============ hardgate.go · layer=1 硬闸词库清洗主流程（2026-11-25）============
// 与老 tier3 清洗三条硬边界：
//
//	① 只按 layer=1 拉全量，tier 不过滤；
//	② 只调 Evaluate 取证据，绝不调用 Repair/Delete；
//	③ 动作只有 KEEP / REPLACE(canonical) / DEMOTE_LAYER2，写回与 TM 同事务。
//
// ============================================================
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"translator/internal/qualityjudge"
	"translator/internal/store"
)

// hardGateJudge 是硬闸裁定的最小依赖面；注入接口便于离线回放与单测替换。
type hardGateJudge interface {
	Evaluate(context.Context, string, string, string) (qualityjudge.Result, error)
}

// evidenceRec 记录一条判定证据及其出处，让裁定结果可追溯。
type evidenceRec struct {
	Time       string   `json:"time"`
	ID         int64    `json:"id"`
	TenantID   int64    `json:"tenant_id"`
	PackageID  int64    `json:"package_id"`
	Layer      int      `json:"layer"`
	Tier       int      `json:"tier"`
	Source     string   `json:"source_text"`
	Lang       string   `json:"target_lang"`
	Old        string   `json:"target_text"`
	Module     string   `json:"module"`
	Back       string   `json:"back"`
	Term       float64  `json:"term"`
	Semantic   float64  `json:"semantic"`
	Pass       bool     `json:"pass"`
	Conclusive bool     `json:"conclusive"`
	Reason     string   `json:"reason"`
	ReviewNote string   `json:"review_note"`
	Flags      []string `json:"flags"`
}

// decisionRec 是一条清理裁定（保留或删除及理由），逐行写出供人工复核。
type decisionRec struct {
	Time    string `json:"time"`
	ID      int64  `json:"id"`
	Source  string `json:"source_text"`
	Lang    string `json:"target_lang"`
	Old     string `json:"old"`
	Action  string `json:"action"`
	NewText string `json:"new_text,omitempty"`
	Reason  string `json:"reason"`
}

// hardStat 汇总本次清理的计数，末行输出给值班人对账。
type hardStat struct {
	Kept, Replaced, Demoted, Unknown, WriteFail int
}

// writeJSONLine 把一条记录序列化成 JSON 行写入文件，保持逐行可流式读取。
func writeJSONLine(f *os.File, v interface{}) error {
	if f == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// runHardGate 跑一个语种的硬闸清洗；apply=false 时只写 evidence/decision，不碰候选行。
func runHardGate(ctx context.Context, raw *sql.DB, st *store.Store, judge hardGateJudge,
	lang string, limit int, outDir string, apply bool, minScore float64) error {
	if judge == nil {
		return fmt.Errorf("quality judge 未初始化")
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return err
	}
	done, err := loadCheckpoint(outDir)
	if err != nil {
		return err
	}
	entries, err := loadHardGateEntries(raw, lang, limit, done)
	if err != nil {
		return err
	}
	winners := conflictWinners(entries)
	now := time.Now().UTC().Format(time.RFC3339)

	evPath := filepath.Join(outDir, "evidence.jsonl")
	decPath := filepath.Join(outDir, "decision.jsonl")
	// REPORT 才写 evidence/decision；APPLY 是断点续跑，重写会覆盖已产出的全量证据。
	var evf, decf *os.File
	if !apply {
		evf, err = os.OpenFile(evPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer evf.Close()
		decf, err = os.OpenFile(decPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer decf.Close()
	}

	var bf, cp *os.File
	backupPath := filepath.Join(outDir, "backup.jsonl")
	if apply {
		bf, err = os.OpenFile(backupPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer bf.Close()
		cp, err = os.OpenFile(filepath.Join(outDir, "checkpoint.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer cp.Close()
	}

	var stat hardStat
	writeSucceeded := false
	// 断点续跑必须沿用首轮全量集算出的裁决：只装失败子集会让 subset 重算
	// 误把全局胜者当败者，造成冲突越修越多。
	prior := map[int64]decisionRec{}
	if apply {
		if data, rerr := os.ReadFile(decPath); rerr == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var rec decisionRec
				if json.Unmarshal([]byte(line), &rec) == nil && rec.ID > 0 {
					prior[rec.ID] = rec
				}
			}
		}
	}
	for i, e := range entries {
		r, jerr := judge.Evaluate(ctx, e.SrcText, e.TgtText, e.TgtLang)
		if jerr != nil || !r.Conclusive {
			stat.Unknown++
		}
		d := decideHardGate(e, r, jerr, minScore, winners)
		if pr, ok := prior[e.ID]; ok {
			d.Flags = append(d.Flags, "PRIOR_DECISION")
			d.Action, d.NewText, d.Reason = pr.Action, pr.NewText, pr.Reason
		}
		ev := evidenceRec{
			Time: now, ID: e.ID, TenantID: e.TenantID, PackageID: e.PackageID,
			Layer: e.Layer, Tier: e.Tier, Source: e.SrcText, Lang: e.TgtLang,
			Old: e.TgtText, Module: e.Module, Back: r.Back, Term: r.Term,
			Semantic: r.Semantic, Pass: r.Pass, Conclusive: r.Conclusive,
			Reason: r.Reason, ReviewNote: r.ReviewNote, Flags: d.Flags,
		}
		if err := writeJSONLine(evf, ev); err != nil {
			return err
		}
		dec := decisionRec{Time: now, ID: e.ID, Source: e.SrcText, Lang: e.TgtLang,
			Old: e.TgtText, Action: d.Action, NewText: d.NewText, Reason: d.Reason}
		if err := writeJSONLine(decf, dec); err != nil {
			return err
		}

		if apply && d.Action != actionKeep {
			e2, herr := resolveTMHostForHardGate(raw, st, e)
			if herr != nil {
				stat.WriteFail++
				fmt.Printf("[kb-clean-hard] TM 宿主解析失败 id=%d: %v\n", e.ID, herr)
				continue
			}
			snap, serr := loadCleanEntrySnapshot(raw, e2)
			if serr != nil {
				stat.WriteFail++
				fmt.Printf("[kb-clean-hard] 写前快照失败 id=%d: %v\n", e.ID, serr)
				continue
			}
			tmBefore, terr := loadTMBefore(raw, e2)
			if terr != nil {
				stat.WriteFail++
				fmt.Printf("[kb-clean-hard] TM 原值备份失败 id=%d: %v\n", e.ID, terr)
				continue
			}
			rec := changeRec{Time: now, ID: e.ID, Src: e.SrcText, Lang: e.TgtLang,
				Before: e.TgtText, After: d.NewText, Action: d.Action, Reason: d.Reason, Snapshot: &snap,
				TMKey: tmKey(e2), TMBefore: tmBefore}
			if err := writeJSONLine(bf, rec); err != nil {
				return err
			}
			if err := bf.Sync(); err != nil {
				return err
			}
			var werr error
			if d.Action == actionReplace {
				werr = applyCleanChangeTx(ctx, raw, e2, d.NewText, false)
			} else {
				werr = demoteLayerTx(ctx, raw, e2)
			}
			if werr != nil {
				stat.WriteFail++
				fmt.Printf("[kb-clean-hard] 写回失败 id=%d: %v\n", e.ID, werr)
				continue
			}
			store.InvalidateKBTermCache()
			writeSucceeded = true
			switch d.Action {
			case actionReplace:
				stat.Replaced++
			case actionDemote:
				stat.Demoted++
			}
		} else if d.Action == actionKeep {
			stat.Kept++
		}
		// ★ 失败 id 绝不进 checkpoint：否则续跑会把它当已完成跳过，
		//   第一轮跑批的 231 条假闸残留就是这么留下的。
		if apply && (d.Action == actionKeep || writeSucceeded) {
			if _, err := fmt.Fprintf(cp, "%d\n", e.ID); err != nil {
				return err
			}
			if err := cp.Sync(); err != nil {
				return err
			}
			writeSucceeded = false
		}
		if (i+1)%50 == 0 {
			fmt.Printf("[kb-clean-hard] 进度 lang=%s %d/%d kept=%d replaced=%d demoted=%d unknown=%d fail=%d\n",
				lang, i+1, len(entries), stat.Kept, stat.Replaced, stat.Demoted, stat.Unknown, stat.WriteFail)
		}
	}
	if evf != nil {
		if err := evf.Sync(); err != nil {
			return err
		}
	}
	if decf != nil {
		if err := decf.Sync(); err != nil {
			return err
		}
	}
	mode := "REPORT"
	if apply {
		mode = "APPLY"
	}
	fmt.Printf("[kb-clean-hard] 完成 lang=%s mode=%s total=%d kept=%d replaced=%d demoted=%d unknown=%d writeFail=%d evidence=%s decision=%s backup=%s\n",
		lang, mode, len(entries), stat.Kept, stat.Replaced, stat.Demoted, stat.Unknown, stat.WriteFail, evPath, decPath, backupPath)
	if stat.WriteFail > 0 {
		return fmt.Errorf("%d 条写回失败", stat.WriteFail)
	}
	return nil
}

// resolveTMHostForHardGate 与老路径同一口径；不引入第二套宿主判定。
func resolveTMHostForHardGate(raw *sql.DB, st *store.Store, e cleanEntry) (cleanEntry, error) {
	if st == nil {
		return e, fmt.Errorf("store 为空，无法解析 TM 宿主")
	}
	host, err := store.TMHostTenantForPackage(raw, e.PackageID, e.TenantID)
	if err != nil {
		return e, err
	}
	e.TMHostTenant = host
	return e, nil
}

// assertCanonicalDecision 供启动自检：映射表必须恰好覆盖四个已拍板键，
// 且 en/ru 目标与用户定稿一致；改表忘了改测试时这里先红。
func assertCanonicalDecision() error {
	want := map[canonicalKey]string{
		{0, 18, "经销商", "en"}: "dealer",
		{0, 18, "经销商", "ru"}: "дилер",
		{1, 18, "经销商", "en"}: "dealer",
		{1, 18, "经销商", "ru"}: "дилер",
	}
	if len(hardgateCanonical) != len(want) {
		return fmt.Errorf("canonical 映射数量不符: got=%d want=%d", len(hardgateCanonical), len(want))
	}
	for k, v := range want {
		if hardgateCanonical[k] != v {
			return fmt.Errorf("canonical 映射错误: %+v got=%q want=%q", k, hardgateCanonical[k], v)
		}
	}
	return nil
}

// noRepairInHardGate 是文档约束的可执行提醒：hardgate 分支不得出现 Repair 调用。
// 本函数只用于测试断言 readFile 源码（见 hardgate_test.go），运行期不做反射。
func noRepairInHardGateSource(src string) bool {
	// 字面量拆开拼，避免自检函数自身源码把标记带进被扫文本。
	marker1 := "judge" + ".Repair("
	marker2 := "." + "Repair(ctx"
	return !strings.Contains(src, marker1) && !strings.Contains(src, marker2)
}
