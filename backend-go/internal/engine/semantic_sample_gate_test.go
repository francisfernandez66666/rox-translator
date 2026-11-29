// ============ semantic_sample_gate_test.go · 职责说明 ============
// S4「语义回译抽检闸」行为锁（★ 2026-11-29）。
//
// 钉住的四件事，每一件都对应一个**曾经会静默出错**的形态：
//  1. 抽检是**确定性等距**的：同一份文件重跑必须抽同一批段，否则"这次抽到、上次没抽到"
//     会被读成"译文时好时坏"；
//  2. 判不通过只**标记语言 + 出声**，不自动重译（主观分重译易震荡、烧整单钱）；
//  3. 判据不可用（err）只出声、**不标记**——一次网络抖动不许把整单打成"译文有问题"；
//  4. 每次判据调用的 ctx 上必须带 `llm.PlatformSemanticSample` 平台成本标记，
//     否则这笔质检成本会扣到客户账上（且没有任何报错）。
//
// 另钉两条"别把这一档做成空转"的形态：档位 0 ⇒ 一次都不调；identity/空/未译段不送判据。
// ============================================================
package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"translator/internal/llm"
)

// fakeSemanticSampler 记录调用次数与 ctx 上的平台成本标记。
type fakeSemanticSampler struct {
	calls    int
	marks    []string
	failAt   int  // 第几次调用（1 起）返回 err；0=从不
	failPass bool // 被判不通过的那一段（按调用序号）
	passSeq  []bool
}

func (f *fakeSemanticSampler) EvaluateVerdict(ctx context.Context, source, translation, lang string) (bool, string, error) {
	f.calls++
	if mark, ok := llm.PlatformCostFromCtx(ctx); ok {
		f.marks = append(f.marks, mark)
	}
	if f.failAt > 0 && f.calls == f.failAt {
		return false, "", errors.New("upstream timeout")
	}
	if f.calls <= len(f.passSeq) {
		if !f.passSeq[f.calls-1] {
			return false, "回译语义相反", nil
		}
	}
	return true, "", nil
}

// TestSemanticSampleIndexesAreDeterministicAndEven 抽检下标必须确定、等距、覆盖首尾。
func TestSemanticSampleIndexesAreDeterministicAndEven(t *testing.T) {
	candidates := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	got := semanticSampleIndexes(candidates, 2)
	want := []int{0, 5}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("等距抽检结果应为 %v，实得 %v", want, got)
	}
	// 再跑一次必须逐字相同（确定性）
	again := semanticSampleIndexes(candidates, 2)
	if len(again) != len(got) || again[0] != got[0] || again[1] != got[1] {
		t.Fatalf("同一输入两次抽检结果不同：%v vs %v", got, again)
	}
	// 抽检数 ≥ 候选数 ⇒ 全取
	all := semanticSampleIndexes([]int{3, 4}, 5)
	if len(all) != 2 || all[0] != 3 || all[1] != 4 {
		t.Fatalf("候选不足时应全取，实得 %v", all)
	}
	// 0 档 ⇒ 不抽
	if n := semanticSampleIndexes(candidates, 0); n != nil {
		t.Fatalf("0 档不应抽任何段，实得 %v", n)
	}
}

// TestSemanticSampleCandidatesSkipNonMeaningful 空段/identity/未译/原文=译文 一律不送判据。
func TestSemanticSampleCandidatesSkipNonMeaningful(t *testing.T) {
	texts := []string{"", "  ", "0", "D", "未译出的一段", "正常句子", "品牌名 LangCross"}
	tr := map[string]string{
		"正常句子":          "a normal sentence",
		"品牌名 LangCross": "品牌名 LangCross", // 与源文逐字相同＝规定保留
	}
	got := semanticSampleCandidates(texts, tr)
	if len(got) != 1 || texts[got[0]] != "正常句子" {
		t.Fatalf("候选应只有「正常句子」，实得 %v（段：%v）", got, texts)
	}
}

// TestSemanticSampleFlagsLanguageOnLowScore 判不通过 ⇒ 该语言进 flagged、出警告、不自动重译。
func TestSemanticSampleFlagsLanguageOnLowScore(t *testing.T) {
	t.Setenv(semanticSampleEnv, "2")
	e := &Engine{SemEval: &fakeSemanticSampler{passSeq: []bool{false}}}
	texts := []string{"第一段正常内容", "第二段正常内容", "第三段正常内容", "第四段正常内容"}
	tr := map[string]string{
		"第一段正常内容": "first", "第二段正常内容": "second",
		"第三段正常内容": "third", "第四段正常内容": "fourth",
	}
	langTranslations := map[string]map[string]string{"he": tr}
	before := len(tr)

	flagged, warnings := e.semanticSampleWarnings(context.Background(), texts, langTranslations, []string{"he"})
	if len(flagged) != 1 || flagged[0] != "he" {
		t.Fatalf("低分应标记语言 he，实得 %v", flagged)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "语义抽检未通过") {
		t.Fatalf("应出一条「未通过」警告，实得 %v", warnings)
	}
	if len(tr) != before {
		t.Fatalf("抽检不许改动译文映射（不自动重译）：前 %d 条，后 %d 条", before, len(tr))
	}
}

// TestSemanticSampleFailOpenOnError 判据不可用 ⇒ 只出声、不标记（一次抖动不等于译文有问题）。
func TestSemanticSampleFailOpenOnError(t *testing.T) {
	t.Setenv(semanticSampleEnv, "1")
	e := &Engine{SemEval: &fakeSemanticSampler{failAt: 1}}
	texts := []string{"一段正常内容"}
	langTranslations := map[string]map[string]string{"he": {"一段正常内容": "content"}}

	flagged, warnings := e.semanticSampleWarnings(context.Background(), texts, langTranslations, []string{"he"})
	if len(flagged) != 0 {
		t.Fatalf("判据不可用不许标记语言，实得 %v", flagged)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "语义抽检不可用") {
		t.Fatalf("应出一条「不可用」警告（与「未通过」分开报），实得 %v", warnings)
	}
}

// TestSemanticSampleDisabledMakesNoCalls 0 档/未注入 ⇒ 一次都不调（这一档未启用不算缺陷）。
func TestSemanticSampleDisabledMakesNoCalls(t *testing.T) {
	texts := []string{"一段正常内容"}
	langTranslations := map[string]map[string]string{"he": {"一段正常内容": "content"}}

	t.Setenv(semanticSampleEnv, "0")
	f := &fakeSemanticSampler{}
	e := &Engine{SemEval: f}
	flagged, warnings := e.semanticSampleWarnings(context.Background(), texts, langTranslations, []string{"he"})
	if f.calls != 0 || len(flagged) != 0 || len(warnings) != 0 {
		t.Fatalf("0 档必须完全不调用，实得 calls=%d flagged=%v warnings=%v", f.calls, flagged, warnings)
	}

	// 未注入判据（生产：阈值 0/依赖缺失时 cmd/server 返回 nil）同样不调用、不告警。
	t.Setenv(semanticSampleEnv, "2")
	e2 := &Engine{}
	flagged2, warnings2 := e2.semanticSampleWarnings(context.Background(), texts, langTranslations, []string{"he"})
	if len(flagged2) != 0 || len(warnings2) != 0 {
		t.Fatalf("未注入判据不许出声（没配≠有缺陷），实得 flagged=%v warnings=%v", flagged2, warnings2)
	}
}

// TestSemanticSampleMarksPlatformCost 每次判据调用都必须带平台成本标记。
func TestSemanticSampleMarksPlatformCost(t *testing.T) {
	t.Setenv(semanticSampleEnv, "2")
	f := &fakeSemanticSampler{}
	e := &Engine{SemEval: f}
	texts := []string{"甲段正常内容", "乙段正常内容", "丙段正常内容", "丁段正常内容"}
	tr := map[string]string{"甲段正常内容": "a", "乙段正常内容": "b", "丙段正常内容": "c", "丁段正常内容": "d"}
	e.semanticSampleWarnings(context.Background(), texts, map[string]map[string]string{"he": tr}, []string{"he"})
	if f.calls == 0 {
		t.Fatal("抽检应至少调用一次判据")
	}
	if len(f.marks) != f.calls {
		t.Fatalf("每次调用都必须带平台成本标记：calls=%d marks=%d", f.calls, len(f.marks))
	}
	for i, m := range f.marks {
		if m != llm.PlatformSemanticSample {
			t.Fatalf("第 %d 次调用的平台标记应为 %q，实得 %q", i+1, llm.PlatformSemanticSample, m)
		}
	}
}

// TestSemanticSampleCountClamp 档位读取：脏值折回默认、负数按关、超上限钳到 5。
func TestSemanticSampleCountClamp(t *testing.T) {
	cases := map[string]int{"": semanticSampleDefault, "0": 0, "-1": 0, "3": 3, "99": semanticSampleMax, "abc": semanticSampleDefault}
	for raw, want := range cases {
		t.Setenv(semanticSampleEnv, raw)
		if got := semanticSampleCount(); got != want {
			t.Fatalf("%s=%q 应读成 %d，实得 %d", semanticSampleEnv, raw, want, got)
		}
	}
}
