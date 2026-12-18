// ============ docgate_coverage_gate_test.go 职责说明 ============
// 文档门禁「完成度账本」（G1/G2/G3）与「客户可读位置」（H2）的行为锁（★ 2026-12-14）。
//
// 背景（工单 T202612070001337KY / 工单152）：旧形态门禁只看「已译子集」，
// 于是上游断掉导致的大批未译出段被整段丢掉——既不计入完成度，又让后面的段号
// 整体前移（现网 `第 54 段` 实际是 `seg_index=197`）。客户读到的是一份错误归因：
// 「文档校验没通过」，而真相是上游没返回。
//
// 这里钉五件事（每条都对应一个会静默坏掉的口径）：
//  1. 事实句只在本单真的存在未译出段时出现，单/多语种文案逐字等值；
//  2. 原因码 → 客户话术的映射完整，未知/空档回落「上游未返回可用译文」；
//  3. 主因投票的 tie-break 是固定次序（同一份输入永远同一主因，读数可复算）；
//  4. DOC_GATE_COVERAGE=0 逐字节回退：不出事实句，且遍历退回「只收已译子集」。
//
// ⚠️ 段号口径（未译出段占序位、`Line==0` ⇒「全文」、物理行号后缀）归
// `gate_segment_numbering_gate_test.go`——两个文件各判一维，别在这里再判一遍。
//
// 全部本地计算：不拨模型（docGateTestEngine 的空 Key 会让高频词判定 fail-open）、不落库。
// ==========================================================
package engine

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestDocCoverageFactLineWording 事实句的单/多语种文案逐字等值。
// 单语种沿用方案原句；多语种逐语种点名（按语种码排序，读数稳定）。
func TestDocCoverageFactLineWording(t *testing.T) {
	t.Run("empty-map", func(t *testing.T) {
		if got := docCoverageFactLine(nil); got != "" {
			t.Fatalf("没有账本时不许出事实句，实得 %q", got)
		}
	})
	t.Run("no-empty-bucket", func(t *testing.T) {
		// Translated/Identity 都非 0 但 Empty=0：三段互斥成立时这就是"全都译出了"，
		// 不许出「0/10 段未译出」这种零信息量句子（客户会以为有个问题）。
		got := docCoverageFactLine(map[string]docCoverage{
			"he": {Total: 10, Translated: 7, Identity: 3},
		})
		if got != "" {
			t.Fatalf("Empty=0 时不许出事实句，实得 %q", got)
		}
	})
	t.Run("single-lang", func(t *testing.T) {
		got := docCoverageFactLine(map[string]docCoverage{
			"he": {Total: 271, Translated: 84, Identity: 0, Empty: 187, Cause: reviewTimeout},
		})
		want := "本单 187/271 段未译出（原因：上游超时），已按原文保留并在交付文档末尾点名"
		if got != want {
			t.Fatalf("单语种事实句不等值：\n want=%q\n  got=%q", want, got)
		}
	})
	t.Run("multi-lang", func(t *testing.T) {
		// en 排在 he 之前 ⇒ 主因取 en 那一档（排序后第一个有 Empty 的语种）。
		got := docCoverageFactLine(map[string]docCoverage{
			"he": {Total: 10, Translated: 9, Empty: 1, Cause: reviewAuth},
			"en": {Total: 20, Translated: 18, Empty: 2, Cause: reviewRateLimited},
		})
		want := "本单 英语 2/20 段、希伯来语 1/10 段未译出（原因：上游限流），已按原文保留并在交付文档末尾点名"
		if got != want {
			t.Fatalf("多语种事实句不等值：\n want=%q\n  got=%q", want, got)
		}
	})
	t.Run("unknown-cause-fallback", func(t *testing.T) {
		got := docCoverageFactLine(map[string]docCoverage{
			"he": {Total: 5, Translated: 4, Empty: 1, Cause: "some_new_reason"},
		})
		if !strings.Contains(got, "原因：上游未返回可用译文") {
			t.Fatalf("未知原因码必须回落到最诚实的一档，实得 %q", got)
		}
	})
}

// TestDocCoverageCauseLabels 七个对外话术档位逐字等值（AGENTS §19 族一：说清是哪一族）。
// 空串与未知码同一档——未译出的**事实**成立，只是本单拿不到更细的成因。
func TestDocCoverageCauseLabels(t *testing.T) {
	cases := []struct {
		cause string
		want  string
	}{
		{reviewAuth, "上游鉴权失败"},
		{reviewRateLimited, "上游限流"},
		{reviewTimeout, "上游超时"},
		{reviewEmpty, "模型未返回可用译文"},
		{reviewBudgetDead, "模型输出预算耗尽"},
		{reviewTruncated, "模型输出被截断"},
		{reviewUpstream, "上游不可用"},
		{reviewCancelled, "任务已取消"},
		{reviewNoStage, "未配置复核模型"},
		{reviewOff, "复核模型未启用"},
		{"", "上游未返回可用译文"},
		{"not_a_reason", "上游未返回可用译文"},
	}
	for _, c := range cases {
		if got := docCoverageCauseLabel(c.cause); got != c.want {
			t.Fatalf("原因码 %q 的客户话术应为 %q，实得 %q", c.cause, c.want, got)
		}
	}
}

// TestDocFailureCounterDominantOrder 主因投票：计数大者胜；同票按「越不可救越优先」的固定次序。
// 这条锁的是**读数可复算**——同一份输入两次跑出不同主因，排障的人就无法对账。
func TestDocFailureCounterDominantOrder(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if got := newDocFailureCounter().dominant(); got != "" {
			t.Fatalf("没有任何失败时主因必须为空，实得 %q", got)
		}
	})
	t.Run("count-wins", func(t *testing.T) {
		// 顺序上 timeout 比 auth 靠后，但计数更大 ⇒ timeout 胜（不是"先出现的胜"）。
		c := newDocFailureCounter()
		c.note(reviewAuth)
		c.note(reviewTimeout)
		c.note(reviewTimeout)
		c.note(reviewTimeout)
		if got := c.dominant(); got != reviewTimeout {
			t.Fatalf("计数大者必须胜出，实得 %q", got)
		}
	})
	t.Run("tie-break-order", func(t *testing.T) {
		c := newDocFailureCounter()
		// 全档各一票：必须取 order 里的第一个（auth）。
		for _, r := range []string{
			reviewOff, reviewNoStage, reviewCancelled, reviewUpstream,
			reviewEmpty, reviewTruncated, reviewBudgetDead, reviewTimeout,
			reviewRateLimited, reviewAuth,
		} {
			c.note(r)
		}
		if got := c.dominant(); got != reviewAuth {
			t.Fatalf("全档同票必须取固定次序第一个 %q，实得 %q", reviewAuth, got)
		}
		// 摘掉 auth 这一票 ⇒ 下一个（rate_limited）必须接手。
		c2 := newDocFailureCounter()
		for _, r := range []string{
			reviewOff, reviewNoStage, reviewCancelled, reviewUpstream,
			reviewEmpty, reviewTruncated, reviewBudgetDead, reviewTimeout,
			reviewRateLimited,
		} {
			c2.note(r)
		}
		if got := c2.dominant(); got != reviewRateLimited {
			t.Fatalf("auth 缺席时必须轮到 %q，实得 %q", reviewRateLimited, got)
		}
	})
	t.Run("empty-note-ignored", func(t *testing.T) {
		c := newDocFailureCounter()
		c.note("")
		if got := c.dominant(); got != "" {
			t.Fatalf("空原因码不许进账，实得 %q", got)
		}
	})
}

// TestDocGateCoverageFullSetTraversal 段号必须与 texts 下标等值：
// 中间一段未译出时，它占序位但不进三桶；后面那段的门禁段号不许前移。
// DOC_GATE_COVERAGE=0 时退回旧形态（只收已译子集）⇒ 段号前移——这正是本锁要防的形态。
func TestDocGateCoverageFullSetTraversal(t *testing.T) {
	// 三个中文段：首尾有译文（触发 FID-02 中文残留 P0），中间缺键（真未译出）。
	texts := []string{
		"甲乙丙丁戊己庚辛壬癸",
		"第二段内容同样未译出",
		"子丑寅卯辰巳午未申酉",
	}
	run := func(t *testing.T) []string {
		t.Helper()
		ws, _ := docGateTestEngine().applySegmentGatesDetailedRetry(
			t.Context(), map[string]map[string]string{
				"he": {
					texts[0]: texts[0],
					texts[2]: texts[2],
				},
			}, false, texts, "", nil)
		return ws
	}

	t.Run("coverage-on", func(t *testing.T) {
		ws := run(t)
		joined := strings.Join(ws, "\n")
		// 注意：事实句与阻断句在**同一个 warning 元素**里（docGateBlockMessage 按元素取整条），
		// 所以这里必须把 warnings 切片原样交给它——先 join 再 split 会把首行事实句切走。
		block := docGateBlockMessage(ws)
		if block == "" {
			t.Fatalf("中文残留必须阻断，实得警告：\n%s", joined)
		}
		// 事实句在首行：1/3 未译出（中间那一段）。
		firstLine := strings.SplitN(block, "\n", 2)[0]
		if !strings.Contains(firstLine, "本单 1/3 段未译出") {
			t.Fatalf("事实句必须是驳回串首行且计数为 1/3，实得首行 %q（整段 %q）", firstLine, block)
		}
		// 段号等值：第 1/3 段命中；**不许**出现前移后的「第 2 段」。
		if !strings.Contains(block, "第 3 段") {
			t.Fatalf("未译出段必须占序位：第三段命中应报「第 3 段」，实得 %q", block)
		}
		if strings.Contains(block, "第 2 段") {
			t.Fatalf("段号前移是回归：不许把第三段报成「第 2 段」，实得 %q", block)
		}
	})

	t.Run("coverage-off-rollback", func(t *testing.T) {
		// 回滚档问的是**旧形态本身**：不出事实句，且只遍历已译子集 ⇒ 第三段报成「第 2 段」。
		t.Setenv("DOC_GATE_COVERAGE", "0")
		ws := run(t)
		joined := strings.Join(ws, "\n")
		if strings.Contains(joined, "本单 ") || strings.Contains(joined, "段未译出（原因") {
			t.Fatalf("回滚档不许出完成度事实句，实得：\n%s", joined)
		}
		block := docGateBlockMessage(ws)
		if block == "" {
			t.Fatalf("回滚档仍须阻断，实得警告：\n%s", joined)
		}
		if !strings.Contains(block, "第 2 段") {
			t.Fatalf("回滚档必须回到「只收已译子集」的旧遍历（第三段报「第 2 段」），实得 %q", block)
		}
	})
}

// TestDocCoverageIdentityOnlyNoFactLine 全是 identity 段（数字/日期/符号）：
// 它们并不是「未译出」（AGENTS §19 族二），事实句一条都不许出。
func TestDocCoverageIdentityOnlyNoFactLine(t *testing.T) {
	// 纯数字/日期源段 ⇒ NeedsIdentityDelivery 恒真，交付形态只能是它自己。
	texts := []string{"2026-12-14", "12345", "¥ 1,280.00"}
	ws, _ := docGateTestEngine().applySegmentGatesDetailedRetry(
		t.Context(), map[string]map[string]string{"he": {}}, false, texts, "", nil)
	joined := strings.Join(ws, "\n")
	if strings.Contains(joined, "段未译出（原因") {
		t.Fatalf("identity 段不是未译出，不许进事实句：\n%s", joined)
	}
}

// ===== ★ 2026-12-18 工单168 C线：事实句 cause 纳入质量类原因 =====

// TestCoverageCauseFromQualityLedger 质量类成因（cjk_skeleton）×7 在账本里，
// review 腿只报 1 次 rate_limited ⇒ 事实句必须说"模型未返回可用译文"，
// 不许再说"上游限流"（旧版 failCount.dominant() 只认 review 档，恒说限流）。
func TestCoverageCauseFromQualityLedger(t *testing.T) {
	ctx := withUntranslatedCauses(context.Background())
	for i := 0; i < 7; i++ {
		noteUntranslatedCause(ctx, "he", "质量拒收段"+strconv.Itoa(i),
			untranslatedRejectCause("cjk_skeleton"))
	}
	got := dominantUntranslatedCause(ctx, "he")
	if got != reviewEmpty {
		t.Fatalf("质量账主因应为 %q（模型未返回可用译文），实得 %q", reviewEmpty, got)
	}
	fact := docCoverageFactLine(map[string]docCoverage{
		"he": {Total: 271, Translated: 264, Empty: 7, Cause: got},
	})
	if !strings.Contains(fact, "模型未返回可用译文") || strings.Contains(fact, "上游限流") {
		t.Fatalf("质量账压过 review 限流计数后事实句不得再说上游限流，实得 %q", fact)
	}
	// 接线锁：C1 唯一读点必须在 gates.go 里真实存在（纯函数自救不了读点被摘）。
	src, err := os.ReadFile("gates.go")
	if err != nil {
		t.Fatalf("读 gates.go 失败：%v", err)
	}
	const anchor = `if cause := dominantUntranslatedCause(ctx, lc); cause != "" {`
	if n := strings.Count(string(src), anchor); n != 1 {
		t.Fatalf("C1 读点应恰好 1 处，实得 %d 处", n)
	}
}

// TestCoverageCauseFallsBackToReviewCounter 账本空 / UNTRANSLATED_CAUSE=0 时
// 必须逐字节回落到原 failCount 口径（仍可说"上游限流"）。
func TestCoverageCauseFallsBackToReviewCounter(t *testing.T) {
	if got := dominantUntranslatedCause(context.Background(), "he"); got != "" {
		t.Fatalf("无账本时主因必须为空串，实得 %q", got)
	}
	ctx := withUntranslatedCauses(context.Background())
	noteUntranslatedCause(ctx, "he", "一段", untranslatedRejectCause("cjk_skeleton"))
	t.Setenv("UNTRANSLATED_CAUSE", "0")
	if got := dominantUntranslatedCause(ctx, "he"); got != "" {
		t.Fatalf("关档时账本不装，主因必须为空串，实得 %q", got)
	}
	failCount := newDocFailureCounter()
	failCount.note(reviewRateLimited)
	fact := docCoverageFactLine(map[string]docCoverage{
		"he": {Total: 10, Translated: 9, Empty: 1, Cause: failCount.dominant()},
	})
	if !strings.Contains(fact, "上游限流") {
		t.Fatalf("回落档应仍走 failCount.dominant()，实得 %q", fact)
	}
}

// TestCoverageCauseLangScoped 账本键含语种（causeSlot），按语种统计不串档：
// en 10 条截断、he 1 条骨架 ⇒ he 事实句取 he 自己的主因。
func TestCoverageCauseLangScoped(t *testing.T) {
	ctx := withUntranslatedCauses(context.Background())
	for i := 0; i < 10; i++ {
		noteUntranslatedCause(ctx, "en", "en段"+strconv.Itoa(i),
			untranslatedRejectCause("length_explosion"))
	}
	noteUntranslatedCause(ctx, "he", "he段", untranslatedRejectCause("cjk_skeleton"))
	if got := dominantUntranslatedCause(ctx, "en"); got != reviewTruncated {
		t.Fatalf("en 主因应为截断，实得 %q", got)
	}
	if got := dominantUntranslatedCause(ctx, "he"); got != reviewEmpty {
		t.Fatalf("he 主因应为空产出（骨架），实得 %q", got)
	}
	if got := dominantUntranslatedCause(ctx, "fr"); got != "" {
		t.Fatalf("没有落账的语种必须返回空串，实得 %q", got)
	}
}

// TestCoverageCauseTieBreakStable 同票按 sort.Strings 的固定次序，50 次调用读数一致。
func TestCoverageCauseTieBreakStable(t *testing.T) {
	ctx := withUntranslatedCauses(context.Background())
	noteUntranslatedCause(ctx, "he", "骨架段", untranslatedRejectCause("cjk_skeleton"))
	noteUntranslatedCause(ctx, "he", "截断段", untranslatedRejectCause("length_explosion"))
	for i := 0; i < 50; i++ {
		if got := dominantUntranslatedCause(ctx, "he"); got != reviewEmpty {
			t.Fatalf("第 %d 次读数漂移：同票应稳定取 %q，实得 %q", i+1, reviewEmpty, got)
		}
	}
}
