// ============ 本文件职责中文说明 ============
// A1 闸门：`IsTranslationUsable` 拆成「原因版 + 布尔版」的机械锁（★ 2026-12-04）。
//
// 守三件事：
//  1. 十个子原因码逐档钉字面量（对外排障契约，改名即让历史读数失去意义）；
//  2. 布尔版与原因版**同体**：同一输入下 `IsTranslationUsable == (issue=="")`，
//     而不是两处各写一份判据（两把尺子迟早打架）；
//  3. 全仓非测试源码里**零个** `=="IsTranslationUsable"` 分支——
//     黑箱名不许再被下游当分类标签用（那正是 A1 要拆掉的东西）。
//
// ============================================
package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// usabilityReasonCase 一档子原因的靶子样本（源文, 译文, 期望原因码）。
// ⚠️ 顺序敏感：这些样本只命中**第一个**判据，别让后一档的样本先撞上前一档。
type usabilityReasonCase struct {
	name string
	src  string
	out  string
	want string
}

// usabilityReasonCases 十档各一个最小样本（含「可用」对照腿）。
func usabilityReasonCases() []usabilityReasonCase {
	return []usabilityReasonCase{
		{"empty", "产品说明", "   ", usabilityEmpty},
		{"failure_mark", "产品说明", translationFailureMark, usabilityFailureMark},
		{"same_as_source", "产品说明书", "产品说明书", usabilitySameAsSource},
		// 中文回显被后处理洗成纯标点骨架（源文有可译文字、译文没有连续两个字母）。
		{"cjk_skeleton", "已实现=加权成本重放；浮动=市值-成本×数量；30s刷新", "=；=-×；30s", usabilityCJKSkeleton},
		// 指令回显：译文凭空多出尖括号标记（见 hasInstructionEcho 的结构指纹）。
		{"instruction_echo", "产品说明书", "Product manual <TRANSLATE_THIS>", usabilityInstructionEcho},
		{"refusal", "产品说明书", "I am unable to provide the translation you requested", usabilityRefusal},
		// 短格长度爆炸：6 字表格格被翻成整封邮件（阈值见 hasLengthExplosion）。
		{"length_explosion", "产品说明", strings.Repeat("This is a long explanation that should never be delivered for a tiny cell. ", 40), usabilityLengthExplosion},
		{"nonlinguistic_verbatim", "2024-01-02", "and", usabilityNonlinguistic},
		{"degenerate_function_word", "产品说明书", "and", usabilityDegenerate},
		{"quoted_source_explained", "产品说明书", `"产品说明书" means product manual in English.`, usabilityQuotedSourceExplained},
		{"usable", "产品说明书", "Product manual", ""},
	}
}

// TestUsabilityIssuePerCode 逐档判子原因码（对外契约）。
func TestUsabilityIssuePerCode(t *testing.T) {
	for _, c := range usabilityReasonCases() {
		t.Run(c.name, func(t *testing.T) {
			if got := translationUsabilityIssue(c.src, c.out); got != c.want {
				t.Fatalf("translationUsabilityIssue(%q,%q)=%q，期望 %q", c.src, c.out, got, c.want)
			}
		})
	}
}

// TestIsTranslationUsableDelegatesToIssue 布尔版与原因版**同体**（同一输入必然同结论）。
// 反证取向：把原因版某一档摘掉 ⇒ 这一档既 issue 变空、布尔也同步翻成 true，
// 所以这条用例同时钉住「两者不是两份实现」。
func TestIsTranslationUsableDelegatesToIssue(t *testing.T) {
	for _, c := range usabilityReasonCases() {
		t.Run(c.name, func(t *testing.T) {
			usable := IsTranslationUsable(c.src, c.out)
			wantUsable := c.want == ""
			if usable != wantUsable {
				t.Fatalf("IsTranslationUsable(%q,%q)=%v，期望 %v（原因码 %q）",
					c.src, c.out, usable, wantUsable, c.want)
			}
		})
	}
}

// TestNoIsTranslationUsableAsReason 全仓非测试源码里零个 `=="IsTranslationUsable"` 分支。
//
// 为什么只扫非测试文件：`file_writepoints_guard_test.go` 是**写入点守卫**，
// 它按函数名统计"这一处有没有过判据"，读的是 `guarded` 字段，不是原因码分类——
// 把它一起判红等于让守卫失去对 `IsTranslationUsable` 这个名字的识别能力。
// 真正要拦的是产品代码把黑箱名当 reason 用（那会让 A2/B 的分类全部退化成"其它"）。
func TestNoIsTranslationUsableAsReason(t *testing.T) {
	root := "."
	hits := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		for i, line := range strings.Split(string(b), "\n") {
			// 先剥行注释：说明文字里点出这个黑箱名属于"记录缺陷"，不是"还在用它分类"。
			if idx := strings.Index(line, "//"); idx >= 0 {
				line = line[:idx]
			}
			if strings.Contains(line, `=="IsTranslationUsable"`) || strings.Contains(line, `== "IsTranslationUsable"`) {
				t.Errorf("%s:%d 仍把黑箱名当 reason 用：%s", path, i+1, strings.TrimSpace(line))
				hits++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描源码失败: %v", err)
	}
	// 射程自证：至少扫到本文件所在包（translation_guard.go 必须被读到）。
	if _, err := os.Stat("translation_guard.go"); err != nil {
		t.Fatalf("射程异常：找不到 translation_guard.go（工作目录不对？）: %v", err)
	}
	if hits != 0 {
		t.Fatalf("发现 %d 处把 IsTranslationUsable 当 reason 用", hits)
	}
}
