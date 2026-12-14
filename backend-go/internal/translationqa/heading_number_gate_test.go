// ============ heading_number_gate_test.go · 职责说明 ============
// 工单149 B线「章节编号去排版依赖」的行为锁。核心不变式：
//  1. 标题编号在词后（RTL 排版）仍能被抽出；
//  2. 行首编号的旧形态继续工作（不能为了修 RTL 破坏 LTR）；
//  3. 纯数字碎片（源文 761）不得被当成章节编号；
//  4. 关档时回到行首口径，逐字节等价回退。
//
// 夹具为内存字符串，不写库。
// ============================================
package translationqa

import "testing"

// TestHeadingNumberAfterWord RTL 标题编号写在词后，必须被抽出（工单149 段204）。
func TestHeadingNumberAfterWord(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	line := `**בסיס פלטפורם 5.2 + תפעול מבוסס**`
	if got := headingNumber(line); got != "5.2" {
		t.Fatalf("词后编号应抽出 5.2，实得：%q", got)
	}
}

// TestHeadingNumberAtStartStillWorks 行首编号旧形态必须继续工作。
func TestHeadingNumberAtStartStillWorks(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	if got := headingNumber(`**5\.2 平台基座 \+ 自建运营**`); got != "5.2" {
		t.Fatalf("行首编号应抽出 5.2，实得：%q", got)
	}
}

// TestPureNumberNotHeading 纯数字碎片不是章节编号（交给 SRC-01 判）。
func TestPureNumberNotHeading(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	if got := headingNumber(`**761 导出碎片**`); got != "" {
		t.Fatalf("纯数字不应被当章节编号，实得：%q", got)
	}
}

// TestHeadingNumberOffFallback 关档时回到行首锚：词后编号抽不到，行首仍可。
func TestHeadingNumberOffFallback(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "0")
	if got := headingNumber(`**בסיס פלטפורם 5.2 + תפעול**`); got != "" {
		t.Fatalf("关档应只认行首，词后编号不该抽出，实得：%q", got)
	}
	if got := headingNumber(`**5\.2 平台基座**`); got != "5.2" {
		t.Fatalf("关档行首编号仍应抽出 5.2，实得：%q", got)
	}
}

// TestSTR03NoFalsePositiveWhenNumberMoved 整篇串起来跑 STR-03：源译都有 5.2 不应报缺失。
func TestSTR03NoFalsePositiveWhenNumberMoved(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := "**5\\.2 平台基座 \\+ 自建运营**"
	tr := "**בסיס פלטפורם 5.2 + תפעול מבוסס**"
	if missing := missingHeadingNumbers(src, tr); len(missing) != 0 {
		t.Fatalf("编号只是换了位置，不该报缺失，实得：%v", missing)
	}
}

// TestSTR03BoldDroppedNumberKept K1（2026-12-13 工单152）：
// 源标题译成普通行（粗体被正常剥掉）但编号还在 ⇒ 不报缺失。
// 反证：把判据退回「只看译文粗体标题」⇒ 本腿必红（变异体 M0517）。
func TestSTR03BoldDroppedNumberKept(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := "**3\\.7 系统接口清单**"
	tr := "3.7 System API List"
	if missing := missingHeadingNumbers(src, tr); len(missing) != 0 {
		t.Fatalf("编号 3.7 仍在译文里，不该报缺失（不许依赖粗体），实得：%v", missing)
	}
}

// TestSTR03ReallyLostNumberStillReported K3 反向对照：编号真没了必须仍报。
func TestSTR03ReallyLostNumberStillReported(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := "**3\\.7 系统接口清单**"
	tr := "System API List"
	if missing := missingHeadingNumbers(src, tr); len(missing) == 0 {
		t.Fatalf("译文完全没有 3.7，必须报缺失（反向对照失效＝判据恒真）")
	}
}

// TestSTR03BodyNumberNotHeading 源文正文里的数字不被当成章节编号（标题集合只从源侧标题抽）。
func TestSTR03BodyNumberNotHeading(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := "**3\\.7 系统接口清单**\n正文里提到 9.9 这个版本号"
	tr := "3.7 System API List\nMentions version 9.9 in body"
	if missing := missingHeadingNumbers(src, tr); len(missing) != 0 {
		t.Fatalf("正文数字不是章节编号，不该进集合，实得：%v", missing)
	}
}

// TestSTR03SubNumberBounds 数字边界：译文的 13.7 不算保留了源标题编号 3.7。
func TestSTR03SubNumberBounds(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := "**3\\.7 系统接口清单**"
	tr := "13.7 System API List"
	if missing := missingHeadingNumbers(src, tr); len(missing) == 0 {
		t.Fatalf("13.7 不等于 3.7，必须报缺失（边界判据失效）")
	}
	// 3.71 同理。
	if missing := missingHeadingNumbers(src, "3.71 System API List"); len(missing) == 0 {
		t.Fatalf("3.71 不等于 3.7，必须报缺失")
	}
}

// TestSTR03BoldPreservedHebrewUnchanged he|105 保粗体那一形态行为不变（回归对照）。
func TestSTR03BoldPreservedHebrewUnchanged(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := "**5\\.2 平台基座**"
	tr := "**בסיס פלטפורם 5.2**"
	if missing := missingHeadingNumbers(src, tr); len(missing) != 0 {
		t.Fatalf("保粗体旧形态不该受影响，实得：%v", missing)
	}
}
