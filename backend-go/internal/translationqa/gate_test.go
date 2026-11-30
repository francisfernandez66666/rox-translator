// ============ translationqa/gate_test.go · 职责说明 ============
// 文档级门禁的回归测试。测试数据全部在测试函数里按行构造，不落临时文件，
// 避免“测试数据清理不干净”污染仓库。
//
// 测试口径直接读内嵌的 regression_cases.json：
//   - he-3 基线必须命中已甄别出的残余缺陷；
//   - he-6 反例必须命中 P0；
//   - he-6 第 192 行保住了源文 761，反例守卫不得误报 SRC-01。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// buildRegressionDocs 构造 199 行对齐的源文、he-3 基线与 he-6 反例。
func buildRegressionDocs() (string, string, string) {
	src := make([]string, 199)
	h3 := make([]string, 199)
	h6 := make([]string, 199)
	genericCN := "这是用于占位的一段普通正文内容，没有任何特殊术语。"
	genericHE := "זהו טקסט רגיל המשמש כתחליף ואינו מכיל מונחים מיוחדים כלל."
	for i := 0; i < 199; i++ {
		src[i], h3[i], h6[i] = genericCN, genericHE, genericHE
	}

	src[0] = "# ROX LEAD-AI 项目立项与实施方案 0901 副本"
	h3[0] = "# ROX LEAD-AI תוכנית הקמת הפרויקט (עותק 0901)"
	h6[0] = "# רוקס ליד־איי תוכנית הקמת הפרויקט 0901 – עותק"

	src[6] = "覆盖 40+ 国家，6月2,512辆，同比+99.5%，份额>15%"
	h3[6] = "40+ מדינות, ביוני 2,512 יחידות, עלייה של 99.5%, נתח שוק >15%"
	h6[6] = "40+ מדינות, ביוני 2,512 יחידות, עלייה של +99.5%, נתח שוק >15%"

	src[11] = "品牌方缺乏对ROX线索的管控力"
	h3[11] = "חברת הבוטיק אינה שולטת בלידים של ROX"
	h6[11] = "חברת הבוטיק אינה שולטת בקווים של ROX"

	src[43] = "基于询盘内容和第三方公开数据完成背调"
	h3[43] = "בדיקת רקע בהתבסס על נתונים ציבוריים משלושה צדדים"
	h6[43] = "בדיקת רקע בהתבסס על נתונים ציבוריים משלושה צדדים"

	src[44] = "不匹配线索退回孵化池继续培育"
	h3[44] = "לידים שאינם מתאימים מוחזרים למאגר הדגירה להמשך טיפוח"
	h6[44] = "לידים שאינם מתאימים מוחזרים למאגר הדגירה להמשך טיפוח"

	src[46] = "④ 分发 线索按地域匹配经销商"
	h3[46] = "④ הפצה לידים לפי אזור לסוכני רכבים"
	h6[46] = "הפצה רמזים לפי אזור לסוכני רכבים"

	src[47] = "<br> 门店工单与反馈闭环"
	h3[47] = "<br> כרטיס עבודה ומשוב בסניף"
	h6[47] = "<sN> כרטיס עבודה ומשוב בסניף </sN>"

	src[69] = "5 智能评分模型输出线索分值"
	h3[69] = "5 מודל ניקוד לידים מפיק ציון לכל ליד"
	h6[69] = "5 מודל דיפלוי זיכרון מפיק ציון לכל ליד"

	src[70] = "6 分层分组引擎支撑差异化跟进"
	h3[70] = "6 מנוע פילוח וקיבוץ תומך במעקב מותאם"
	h6[70] = "6 מחלקות מפורגנות תומך במעקב מותאם"

	src[76] = "12 全链路归因 BI 看板"
	h3[76] = "12 דוח BI לתפעול עם מודל ייחוס מלא"
	h6[76] = "12 דוח BI של קיום ללא ייחוס"

	src[82] = "3.2 路径图（待画）"
	h3[82] = "3.2 תרשים דרכים (ממתין לאיור)"
	h6[82] = "3.2 תרשים דרכים (ממתין לאיור)"

	src[94], h3[94], h6[94] = "**3.5 知识库建设方案**", "**3.5 תוכנית בניית מאגר ידע**", "**3.5 תוכנית בניית מאגר ידע**"
	src[96], h3[96], h6[96] = "**3.6 纠错机制**", "**3.6 מנגנון תיקון**", "**3.6 מנגנון תיקון**"

	src[154] = "科目为自建运营团队编制"
	h3[154] = "סעיף של צוות הפעלה עצמאי"
	h6[154] = "תחומים של צוות חילוץ"

	src[167] = "2 个月 POC 上线"
	h3[167] = "השקת אב-טיפוס בתוך חודשיים: פיור-טוסט"
	h6[167] = "השקת אב-טיפוס בתוך חודשיים: פיור-טוסט"

	src[180] = "年费 300 万+，按席位收费"
	h3[180] = "עלות שנתית של 3 מיליון+ יואן, לפי מושב"
	h6[180] = "עלות שנתית של 3000000+ יואן, לפי מושב"

	src[191] = "**7****6****1 组织架构与协作机制**"
	h3[191] = "**6.1 ארגון ומנגנון שיתוף פעולה**"
	h6[191] = "**761 ארגון ומנגנון שיתוף פעולה**"

	src[193] = "图片链接 https://example.com/a.png"
	h3[193] = "תמונה https://example.com/a.png"
	h6[193] = "תמונה https://example.com/a.png"

	return strings.Join(src, "\n"), strings.Join(h3, "\n"), strings.Join(h6, "\n")
}

// hasHit 判断报告里是否有指定断言与行号的命中。
func hasHit(r *Report, id string, line int) bool {
	for _, h := range r.Hits {
		if h.ID == id && h.Line == line {
			return true
		}
	}
	return false
}

// TestHe3BaselineDefects 验证 he-3 基线的残余缺陷全部被系统拦住。
func TestHe3BaselineDefects(t *testing.T) {
	src, h3, _ := buildRegressionDocs()
	r := RunDocument(src, h3, "he")
	if r.State != "BLOCK" {
		t.Fatalf("he-3 基线应判 BLOCK，实际 %s，报告=%+v", r.State, r)
	}
	for _, tc := range []struct {
		id   string
		line int
	}{
		{idFID01, 7},
		{idTERM01, 44},
		{idTERM01, 45},
		{idTERM02, 0},
		{idTERM01, 168},
		{idSRC01, 192},
	} {
		if !hasHit(r, tc.id, tc.line) {
			t.Errorf("he-3 应命中 %s@%d，报告=%+v", tc.id, tc.line, r.Hits)
		}
	}
	if hasHit(r, idTERM03, 0) {
		t.Error("he-3 已保留品牌原样，TERM-03 不得误报")
	}
	if hasHit(r, idSTR04, 47) {
		t.Error("he-3 已保留 ④，STR-04 不得误报")
	}
	if hasHit(r, idSTR05, 48) {
		t.Error("he-3 无翻译引入标签，STR-05 不得误报")
	}
}

// TestHe6AdversarialCases 验证 he-6 反例的 P0 全部命中。
func TestHe6AdversarialCases(t *testing.T) {
	src, _, h6 := buildRegressionDocs()
	r := RunDocument(src, h6, "he")
	if r.State != "BLOCK" {
		t.Fatalf("he-6 反例应判 BLOCK，实际 %s", r.State)
	}
	for _, tc := range []struct {
		id   string
		line int
	}{
		{idTERM03, 0},
		{idSTR04, 47},
		{idSTR05, 48},
		{idTERM01, 70},
		{idTERM01, 71},
	} {
		if !hasHit(r, tc.id, tc.line) {
			t.Errorf("he-6 应命中 %s@%d，报告=%+v", tc.id, tc.line, r.Hits)
		}
	}
	// he-6 质量差，但第 192 行保住了源文 761，SRC-01 不得误报。
	if hasHit(r, idSRC01, 192) {
		t.Error("he-6 第 192 行保住 761，SRC-01 不得误报")
	}
}

// TestConfigAndRegressionsLoaded 验证六份开工产物已编进二进制且口径一致。
func TestConfigAndRegressionsLoaded(t *testing.T) {
	cfg, reg := Config(), RegressionSnapshot()
	if cfg.AssertionCount != 23 {
		t.Fatalf("断言数应为 23，实际 %d", cfg.AssertionCount)
	}
	if cfg.Baseline != "he-3" || reg.Baseline != "he-3" {
		t.Fatalf("基线口径不一致：config=%s regressions=%s", cfg.Baseline, reg.Baseline)
	}
	if len(cfg.Thresholds.FID04LengthRatio.Interval) != 2 {
		t.Fatal("FID-04 区间缺失")
	}
}
