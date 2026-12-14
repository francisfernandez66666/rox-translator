// ============ continuation_prompt_echo_test.go 职责中文说明 ============
// F-05（2026-12-13）：续翻提示词「继续翻译：」被写进交付译文的回归锁。
//
// 现网载荷：`translations.zh = "早上好，会议九点开始。\n\n继续翻译："` ——
// autoCompleteTranslation 把续翻提示词随续翻载荷发上去，模型在 content 里回吐了提示词尾巴，
// mergeContinuation 把它当正文拼进 partial，PostProcessTranslation 又不认识这条尾巴。
//
// 四条腿：
//
//	N1 纯函数表：全角/半角冒号两种尾巴各剥一次；正常正文一字不动；
//	   幂等（f(f(x))==f(x)）；整段只有提示词 ⇒ 返回空串（供 A 判废）。
//	N2 B 腿（PostProcessTranslation 出口兜底）：尾行被剥、正文一字不少，
//	   且 `prompt_echo_stripped` 观测计数 +1（换件后现网读得到这一刀）。
//	N3 A 腿端到端（httptest 假上游）：① 回执只含提示词尾巴 ⇒ **不 merge**、判废、走全量重翻
//	   （上游调用恰 2 次）；② 回执「正文 + 尾巴」⇒ 只留正文（上游调用恰 1 次）。
//	N4 不清空：正文只剩一行提示词时不得把空串当译文交付，也不得把提示词塞进正文。
//
// 两腿分工（修改前必读）：
//   - A 是治本：必须在 mergeContinuation **之前**剥，否则"只含提示词的回报"会先被拼进交付物；
//   - B 是治标兜底：与 A **共用** stripContinuationPromptEcho 一份实现（禁止各写一份闭集）。
//
// 运行：go test ./internal/engine/ -run 'TestStripContinuationPromptEcho|TestPostProcessStripsPromptEcho|TestAutoCompleteStripsPromptEcho'
// ========================================
package engine

import (
	"context"
	"strings"
	"testing"
)

// TestStripContinuationPromptEcho N1：纯函数表（判据本体）。
func TestStripContinuationPromptEcho(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"全角冒号尾行", "正文第一段。\n\n继续翻译：", "正文第一段。"},
		{"半角冒号尾行", "正文第一段。\n\n继续翻译:", "正文第一段。"},
		{"尾行带极短片段", "正文第一段。\n继续翻译：请从断点继续", "正文第一段。"},
		{"正常正文一字不动", "正文第一段。第二段。", "正文第一段。第二段。"},
		// 片段过长 / 带句读 ⇒ 更像正文，宁可留着也不误杀
		{"长片段不剥", "正文。\n继续翻译：这是一段很长很长的说明文字，不像提示词", "正文。\n继续翻译：这是一段很长很长的说明文字，不像提示词"},
		{"带句读不剥", "正文。\n继续翻译：见下文。", "正文。\n继续翻译：见下文。"},
		// 整段只有提示词 ⇒ 空串（供 A 判废），绝不把它塞进正文
		{"整段只有提示词", "继续翻译：", ""},
		{"空白输入", "   ", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := stripContinuationPromptEcho(c.in); got != c.want {
				t.Fatalf("stripContinuationPromptEcho(%q) = %q, want %q", c.in, got, c.want)
			}
			// 幂等：剥一次后再剥结果不变（模型可能回吐两遍）
			once := stripContinuationPromptEcho(c.in)
			if twice := stripContinuationPromptEcho(once); twice != once {
				t.Fatalf("非幂等：f(x)=%q，f(f(x))=%q", once, twice)
			}
		})
	}
}

// TestPostProcessStripsPromptEcho N2：B 腿接线 + 观测计数。
func TestPostProcessStripsPromptEcho(t *testing.T) {
	before := purityCount("zh", "prompt_echo_stripped")
	got := PostProcessTranslation("早上好，会议九点开始。\n\n继续翻译：", "zh")
	if got != "早上好，会议九点开始。" {
		t.Fatalf("PostProcessTranslation 出口没剥净续翻提示词尾巴，got %q", got)
	}
	if after := purityCount("zh", "prompt_echo_stripped"); after != before+1 {
		t.Fatalf("prompt_echo_stripped 计数没跟上（%d→%d）：换件后现网读不到这一刀", before, after)
	}
	// 反向对照：正常正文不许记这一档（计数腿的射程自证，不是"凡过此函数就+1"）
	before2 := purityCount("zh", "prompt_echo_stripped")
	if out := PostProcessTranslation("早上好，会议九点开始。", "zh"); out != "早上好，会议九点开始。" {
		t.Fatalf("正常正文被改动，got %q", out)
	}
	if after2 := purityCount("zh", "prompt_echo_stripped"); after2 != before2 {
		t.Fatalf("正常正文误记 prompt_echo_stripped（%d→%d）", before2, after2)
	}
}

// TestAutoCompleteStripsPromptEcho N3/N4：A 腿端到端（假上游，零真实 LLM 调用）。
func TestAutoCompleteStripsPromptEcho(t *testing.T) {
	src := "这是一段用于验证续翻链路的源文，长度超过二十个字符。"

	t.Run("只含提示词尾巴 ⇒ 判废不 merge、走全量重翻", func(t *testing.T) {
		h := fwpGateEngine(t, "继续翻译：", "这是全量重翻得到的完整译文。")
		got := h.eng.autoCompleteTranslation(context.Background(), src, "zh", "这是已经翻译好的前半段内容，它已经占据了本篇需要的绝大部分篇幅，", h.eng.Cfg.OnlineAPIBase, h.eng.Cfg.OnlineAPIKey, h.eng.Cfg.OnlineModel, "en")
		if n := h.hitCount(); n != 2 {
			t.Fatalf("只含提示词的回执必须判废并走全量重翻（期望 2 次上游调用），实际 %d 次；got %q", n, got)
		}
		if strings.Contains(got, continuationPromptMarker) {
			t.Fatalf("交付译文仍含续翻提示词：%q", got)
		}
		if got != "这是全量重翻得到的完整译文。" {
			t.Fatalf("应采纳全量重翻结果，got %q", got)
		}
	})

	t.Run("正文 + 尾巴 ⇒ 只留正文（不触发全量重翻）", func(t *testing.T) {
		h := fwpGateEngine(t, "这里是从断点继续的剩余内容。\n\n继续翻译：")
		got := h.eng.autoCompleteTranslation(context.Background(), src, "zh", "这是已经翻译好的前半段内容，它已经占据了本篇需要的绝大部分篇幅，", h.eng.Cfg.OnlineAPIBase, h.eng.Cfg.OnlineAPIKey, h.eng.Cfg.OnlineModel, "en")
		if n := h.hitCount(); n != 1 {
			t.Fatalf("剥掉尾巴后已完整，不应再走全量重翻（期望 1 次上游调用），实际 %d 次", n)
		}
		if strings.Contains(got, continuationPromptMarker) {
			t.Fatalf("交付译文仍含续翻提示词：%q", got)
		}
		if !strings.Contains(got, "这是已经翻译好的前半段内容，它已经占据了本篇需要的绝大部分篇幅，") || !strings.Contains(got, "这里是从断点继续的剩余内容。") {
			t.Fatalf("正文内容不许被剥掉，got %q", got)
		}
	})
}
