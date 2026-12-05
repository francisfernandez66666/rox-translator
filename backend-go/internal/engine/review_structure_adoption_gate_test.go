// ============ review_structure_adoption_gate_test.go · 职责说明 ============
// ★ 2026-12-04 C4「润色采纳前结构不许变差」的行为锁＋接线锁。
//
// 缺陷本体（现网工单 T20261202163403KCP）：`④ 分发` 在初翻时带着 `④`，复核模型把它
// 改写成不带 `④` 的一行；旧形态**直接采纳**，文档门禁随后报 STR-04，整单驳回。
// 也就是说：这条链上「初翻正确 → 润色改坏 → 门禁发现 → 交付失败」，
// **没有任何一道拦在采纳点**。本文件证明那一道现在在四个采纳点都装着。
//
// 三层判据（缺一层就会出现"改了一处、另一处复发"）：
//  1. 纯函数层：三类丢失（枚举/数字/行数）各一档，外加"多出标记不算缺陷"的反向对照；
//  2. 行为层：单段腿（ReviewTranslation）、批量腿（ReviewTranslationBatch）、
//     文件采纳面（reviewBatchSafe）、重译采纳闸（gc.check）四处各拒绝一次；
//  3. 接线层：四处调用点的源码里必须真的写着 reviewOutputKeepsStructure——
//     行为层测不到"某一处被摘掉"，因为上游那一处往往先拒绝了（两段式判据的经典空锁形态，
//     AGENTS §25-c 已经踩过一次）。
//
// 只起 httptest 假上游，不连真库、不碰真模型。
// ========================================
package engine

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestReviewOutputKeepsStructure 纯函数层：三类丢失 + 两枚"不算缺陷"的反向对照。
func TestReviewOutputKeepsStructure(t *testing.T) {
	cases := []struct {
		name  string
		oldTr string
		newTr string
		want  string
	}{
		{"枚举标记丢失（本工单形态）", "④ 分发", "Distribution", reviewLostEnum},
		{"多个枚举标记丢一个", "①② 标题", "① Title", reviewLostEnum},
		{"数字 token 丢失", "价格 100 元", "Price yuan", reviewLostNumber},
		{"行数变少", "第一行\n第二行", "只留一行", reviewLineCountDrop},
		{"原样通过", "④ 分发 Distribution", "④ 分发 Distribution", ""},
		// 反向对照一：多出标记不构成缺陷（补充说明是合法译法，不该被这道闸打死）。
		{"多出枚举标记放行", "标题", "① 标题", ""},
		{"多出数字放行", "价格 100 元", "价格 100 元（含税 13 元）", ""},
		// 反向对照二：新稿为空＝"这一轮没产出"，不是"结构变差"。
		// 若这里返回原因码，日志会把"复核失败"写成"丢字符"，把人引去修错地方。
		{"新稿为空不算结构丢失", "④ 分发", "   ", ""},
		// 行数相等时行尾换行不算差异（避免"旧稿带尾换行、新稿不带"造成假丢失）。
		{"尾换行不算行数丢失", "一行\n", "一行", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reviewOutputKeepsStructure(c.oldTr, c.oldTr, c.newTr); got != c.want {
				t.Fatalf("期望原因码 %q，实得 %q", c.want, got)
			}
		})
	}
}

// TestReviewTranslationDropsStructureLosingPolish 采纳点①（单段腿）。
// 假上游吐回不带 `④` 的润色稿 ⇒ 必须返回空串（调用方据此保留初翻）。
func TestReviewTranslationDropsStructureLosingPolish(t *testing.T) {
	const src = "④ 分发"
	const old = "④ Distribution"
	e, _ := reviewTestEngine(t, func(string) string { return "Distribution" }, "")
	if got := e.ReviewTranslation(context.Background(), src, old, "en", ""); got != "" {
		t.Fatalf("润色稿丢了 `④`，单段腿必须丢弃并返回空串，实得 %q", got)
	}
	// 正向对照：保留 `④` 的润色稿必须被采纳——否则这条锁测的是"复核整个不工作"，
	// 而不是"结构丢失被拦"。少了这一腿，摘掉整段复核也照样绿。
	e2, _ := reviewTestEngine(t, func(string) string { return "④ Distribution (revised)" }, "")
	if got := e2.ReviewTranslation(context.Background(), src, old, "en", ""); !strings.Contains(got, "④") {
		t.Fatalf("保留 `④` 的润色稿必须被采纳，实得 %q", got)
	}
}

// TestReviewTranslationBatchDropsStructureLosingEntry 采纳点②（批量腿，逐条）。
// 三条里只有第二条丢了 `④` ⇒ 只丢那一条，另外两条照旧采纳（与逐条纯度判定同粒度）。
func TestReviewTranslationBatchDropsStructureLosingEntry(t *testing.T) {
	srcs := []string{"④ 甲", "⑤ 乙", "⑥ 丙"}
	old := []string{"④ Alpha", "⑤ Beta", "⑥ Gamma"}
	e, _ := reviewTestEngine(t, func(string) string {
		return "1. ④ Alpha revised\n2. Beta revised\n3. ⑥ Gamma revised"
	}, "")
	out := e.ReviewTranslationBatch(context.Background(), srcs, old, "en", "")
	if !strings.Contains(out[0], "④") {
		t.Fatalf("第一条保留 `④`，必须被采纳，实得 %q", out[0])
	}
	if out[1] != old[1] {
		t.Fatalf("第二条丢了 `⑤`，必须保留原译文 %q，实得 %q", old[1], out[1])
	}
	if !strings.Contains(out[2], "⑥") {
		t.Fatalf("第三条保留 `⑥`，必须被采纳，实得 %q", out[2])
	}
}

// TestReviewBatchSafeKeepsMarker 采纳点③（文件链采纳面）。
// 这条同时钉住"两段式"形态：批量腿已先拒一次，这里再守一道；
// 一旦有人把批量腿换成别的复核实现，这一道仍然把 `④` 留住。
func TestReviewBatchSafeKeepsMarker(t *testing.T) {
	srcs := []string{"④ 分发", "⑤ 收尾"}
	old := []string{"④ Distribution", "⑤ Wrap up"}
	e, _ := reviewTestEngine(t, func(string) string {
		return "1. Distribution\n2. Wrap up"
	}, "")
	out := e.reviewBatchSafe(context.Background(), srcs, old, "en", nil)
	if !strings.HasPrefix(out[0], "④") {
		t.Fatalf("文件采纳面必须留住 `④`（否则文档门禁照旧整单驳回），实得 %q", out[0])
	}
	if !strings.HasPrefix(out[1], "⑤") {
		t.Fatalf("文件采纳面必须留住 `⑤`，实得 %q", out[1])
	}
}

// TestGateCheckRejectsStructureLosingRewrite 采纳点④（gc.check 的重译采纳闸）。
//
// 构造：源文有数字不一致 ⇒ 闸门首轮不过 ⇒ 走带反馈重译腿；重译稿修好了数字却丢了 `④`，
// 结构保真必须把它挡在门外（保留旧稿里的 `④`）。
func TestGateCheckRejectsStructureLosingRewrite(t *testing.T) {
	const src = "|④ 分发|100 元|"
	const old = "|④ Distribution|200 yuan|"
	run := func(reply string) string {
		e, _ := reviewTestEngine(t, func(string) string { return reply }, "")
		gc := e.newGateCtx(context.Background())
		got, _ := gc.check(src, "en", old, true, e, context.Background())
		return got
	}
	// 负向：重译稿数字对了、`④` 没了 ⇒ 不采纳。
	if got := run("|Distribution|100 yuan|"); !strings.Contains(got, "④") {
		t.Fatalf("重译稿丢了 `④`，采纳闸必须拒绝并保留旧稿，实得 %q", got)
	}
	// 正向对照：重译稿数字对、`④` 也在 ⇒ 必须采纳（证明这条腿本来就在跑）。
	if got := run("|④ Distribution|100 yuan|"); !strings.Contains(got, "100") || strings.Contains(got, "200") {
		t.Fatalf("合格重译稿必须被采纳，实得 %q", got)
	}
}

// TestReviewStructureGuardWiredAtFourAdoptionPoints 接线层：四个采纳点各必须调用同一个判据。
//
// 为什么行为层不够：采纳点②先拒之后，③ 的行为几乎必然相同；同理 ④ 是另一条腿，
// 但它和 ② 的输入不同、平时各自被单测覆盖，任一处被摘掉都不会让别的用例变红
// （AGENTS §25-c「两段式判据里只测第一道会让第二道成为空锁」）。
// 所以按**调用点全集**扫源码，并要求每处都出现同一个函数名。
func TestReviewStructureGuardWiredAtFourAdoptionPoints(t *testing.T) {
	type point struct {
		file string
		// want 是该文件里必须出现的那一段调用形态（含紧邻判据，防止只写在上方注释里）
		want string
	}
	points := []point{
		{"engine.go", "if reason := reviewOutputKeepsStructure(source, translation, content); reason != \"\""},
		{"engine.go", "if reason := reviewOutputKeepsStructure(sources[idx-1], out[idx-1], revised); reason != \"\""},
		{"file.go", "if reason := reviewOutputKeepsStructure(sources[i], translations[i], rev[j]); reason != \"\""},
		{"gates.go", "reviewOutputKeepsStructure(source, source, fixed) == \"\""},
	}
	for _, p := range points {
		b, err := os.ReadFile(p.file)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", p.file, err)
		}
		if !strings.Contains(string(b), p.want) {
			t.Fatalf("%s 的采纳点缺少结构保真判据（期望出现 %q）——四处缺一处，下一份件就会以另一形态复发", p.file, p.want)
		}
	}
}

// TestReviewStructureGuardUsesSharedRuler 反向锁：不允许在别处再写一份"结构保真"判据。
// 判据唯一实现＝review_structure.go 的 reviewOutputKeepsStructure；别处出现对
// gate.EnumerationMarkers 的二次遍历并自行判"少"就属第二把尺子。
func TestReviewStructureGuardUsesSharedRuler(t *testing.T) {
	b, err := os.ReadFile("review_structure.go")
	if err != nil {
		t.Fatalf("读 review_structure.go 失败: %v", err)
	}
	src := string(b)
	if !strings.Contains(src, "func reviewOutputKeepsStructure(") {
		t.Fatal("唯一实现 reviewOutputKeepsStructure 不在 review_structure.go")
	}
	if !strings.Contains(src, "gate.EnumerationMarkers(") {
		t.Fatal("结构保真必须复用 gate 的枚举标记尺子（AGENTS 单一事实源），不许自带一份标记表")
	}
}
