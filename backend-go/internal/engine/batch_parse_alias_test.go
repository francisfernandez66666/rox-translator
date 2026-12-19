// ============ batch_parse_alias_test.go · 批量解析数字标签别名的机械锁（2026-12-19 工单 E2N）============
// 钉住 B 条：<N> 别名与 <sN> 混排时按序号写回、嵌套数字标签被剥、三出口统一 normalize；
// 以及 engine 侧 stripNumericSlotTags 与 translationqa 侧 hasNumericSlotTag 的口径同源（parity）。
// B6 源码锚点钉死「剥离只在 parseBatchOutput 出口调用、不进 PostProcessTranslation 全局链」。
// ============================================
package engine

import (
	"os"
	"strings"
	"testing"

	"translator/internal/translationqa"
)

// TestParseBatchOutputNumericAlias B1：<1>x</1> 与 <s2>y</s2> 混排按序号写回。
func TestParseBatchOutputNumericAlias(t *testing.T) {
	t.Setenv("BATCH_NUMERIC_TAG_ALIAS", "on")
	content := "<s1>first</s1>\n<2>second</2>\n<s3><1>third</1></s3>"
	got := parseBatchOutput(content, 3)
	want := []string{"first", "second", "third"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("槽 %d ⇒ %q，期望 %q", i+1, got[i], want[i])
		}
	}
	// 关档：扫描入口回到 <s，<2> 不被识别，槽 2 留空；<1> 嵌套也不剥。
	t.Setenv("BATCH_NUMERIC_TAG_ALIAS", "0")
	off := parseBatchOutput(content, 3)
	if off[1] != "" {
		t.Errorf("关档后数字别名槽不应写回，实得 %q", off[1])
	}
	if off[2] != "<1>third</1>" {
		t.Errorf("关档后嵌套数字标签应原样保留，实得 %q", off[2])
	}
}

// TestParseBatchOutputNestedNumericTagStripped B2：<s1><1>x</1></s1> 剥成 x，且幂等。
func TestParseBatchOutputNestedNumericTagStripped(t *testing.T) {
	t.Setenv("BATCH_NUMERIC_TAG_ALIAS", "on")
	got := parseBatchOutput("<s1><1>x</1></s1>", 1)
	if got[0] != "x" {
		t.Errorf("嵌套数字标签应剥成 x，实得 %q", got[0])
	}
	// 幂等：剥一次到位，剥两次结果不变（标签体含 '<' 的外层按规则不剥）。
	once := stripNumericSlotTags("<1>x</1>")
	if once != "x" {
		t.Errorf("<1>x</1> 应剥成 x，实得 %q", once)
	}
	if twice := stripNumericSlotTags(once); twice != once {
		t.Errorf("重复剥应幂等，实得 %q", twice)
	}
}

// TestStripNumericSlotTagsNoFalsePositive B3：合法尖括号与比较式不误剥。
func TestStripNumericSlotTagsNoFalsePositive(t *testing.T) {
	t.Setenv("BATCH_NUMERIC_TAG_ALIAS", "on")
	cases := map[string]string{
		"a < 1":         "a < 1",
		"if a < 1":      "if a < 1",
		"x < 10 > y":    "x < 10 > y",
		"line<br>break": "line<br>break",
		"<s1>keep</s1>": "<s1>keep</s1>",
		"<1>x</2>":      "<1>x</2>",     // 开闭不同号不剥
		"<1>a<b>c</1>":  "<1>a<b>c</1>", // 标签体含 < 不剥
		"<1>" + strings.Repeat("x", 901) + "</1>": "<1>" + strings.Repeat("x", 901) + "</1>", // 超 900 rune 不剥
	}
	for in, want := range cases {
		if got := stripNumericSlotTags(in); got != want {
			t.Errorf("stripNumericSlotTags(%q) ⇒ %q，期望 %q", in, got, want)
		}
	}
}

// TestNumericSlotTagParity B5：engine 剥离口径与 translationqa 门禁判据同源（防两把尺子）。
func TestNumericSlotTagParity(t *testing.T) {
	t.Setenv("BATCH_NUMERIC_TAG_ALIAS", "on")
	fixtures := []string{
		"<1>x</1>",
		"<12>hello</12>",
		"<1>x</2>",
		"s1 <s1>keep</s1>",
		"a < 1",
		"<1>a<b>c</1>",
		"<1>" + strings.Repeat("x", 901) + "</1>",
		"<999>ok</999>",
	}
	for _, in := range fixtures {
		stripped := stripNumericSlotTags(in)
		engineHadTag := stripped != in
		gateHadTag := translationqa.HasNumericSlotTag(in)
		if engineHadTag != gateHadTag {
			t.Errorf("口径漂移：%q ⇒ engine 剥=%v / gate 命中=%v", in, engineHadTag, gateHadTag)
		}
	}
}

// TestStripNumericSlotTagsOnlyAtParseExit B6：源码锚点——剥离只在 parseBatchOutput 出口，
// 不进 PostProcessTranslation 全局链；且三处 return 全走 normalize(out)。
func TestStripNumericSlotTagsOnlyAtParseExit(t *testing.T) {
	b, err := os.ReadFile("postprocess.go")
	if err != nil {
		t.Fatalf("读 postprocess.go: %v", err)
	}
	s := string(b)
	start := strings.Index(s, "func PostProcessTranslation(")
	if start < 0 {
		t.Fatal("找不到 PostProcessTranslation")
	}
	next := strings.Index(s[start:], "\nfunc ")
	if next < 0 {
		next = len(s) - start
	}
	body := s[start : start+next]
	if strings.Contains(body, "stripNumericSlotTags(") {
		t.Fatal("stripNumericSlotTags 不得接进 PostProcessTranslation 全局链（会误伤合法 HTML/代码样例）")
	}
	eb, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatalf("读 engine.go: %v", err)
	}
	es := string(eb)
	ps := strings.Index(es, "func parseBatchOutput(")
	if ps < 0 {
		t.Fatal("找不到 parseBatchOutput")
	}
	pe := strings.Index(es[ps:], "\nfunc ")
	if pe < 0 {
		pe = len(es) - ps
	}
	pbody := es[ps : ps+pe]
	if strings.Count(pbody, "return normalize(out)") != 3 {
		t.Errorf("parseBatchOutput 三处 return 必须都走 normalize(out)，实得 %d 处",
			strings.Count(pbody, "return normalize(out)"))
	}
	if strings.Contains(pbody, "\treturn out\n") || strings.Contains(pbody, "\n\treturn out") {
		t.Error("parseBatchOutput 不得有裸 return out（方式2 的译文会绕过剥离）")
	}
}
