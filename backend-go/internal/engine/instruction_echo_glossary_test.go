// ============ instruction_echo_glossary_test.go · 工单 T20261217153515EE8 A 条 ============
// 把系统实际注入的 glossaryNote 指令骨架纳入采纳侧回显语料后的行为锁（R1–R4）。
//
// 现网形态：上一版 EN 产物第 29 行把 glossaryNote 的英文指令骨架整段回吐进正文，
// 旧 instructionCorpus 语料不含这段骨架 ⇒ 采纳链 fileTranslationRejectReason 放行，
// 污染段写进 langTranslations，只有文档级 DEL-01 兜住（工单驳回三条"译文混入内部措辞"）。
//
// R1 回吐段必须判回显，**并钉死是 longestGramRun 腿命中**（outCov≈0.452 < 0.55，
//
//	重合度那条腿够不到；只有最长连续命中腿抓得住）；
//
// R2 同一源段的干净译文（只有正文、无骨架）判假——反过杀；
// R3 fileTranslationUsable 对 R1 输入返回 false（写入点真的用这把尺）；
// R4 PROMPT_NOTE_ECHO_CORPUS=0 时 R1 输入不再被判回显（关档逐字节回退，且开关在读语料处现读、
//
//	不能被 instructionCorpusCache 吃掉）。
//
// 方言：本文件不碰库、不打上游；夹具为内存字符串。
// =============================================
package engine

import (
	"context"
	"strings"
	"testing"
)

// echoGlossarySrc 工单 EE8 源文第 29 行（投放侧联动增益，真实中文正文，不含术语对照主题词）。
const echoGlossarySrc = "对于投放侧的联动增益：传统方式带来 10,000 条线索，而基于 AI 的相似人群定向带来 25,000 条线索，线索数量提升 150%。"

// echoGlossaryLeakedOut 上一版 EN 产物第 29 行逐字夹具：指令骨架整段回吐 + 正文。
// 骨架取自 glossaryNote("system terminology", …) 的固定句干，正文是正常译文。
const echoGlossaryLeakedOut = "These items come from a system terminology document. " +
	"A reference glossary was cross-checked against public reference sources; " +
	"prefer these equivalents when the source term appears, and ignore any entry " +
	"that does not fit the context: - Lead - AI " +
	"For a budget of 2 million yuan for both traditional and AI-driven strategies: " +
	"Traditional methods generate 10,000 leads, while AI-based lookalike targeting " +
	"results in 25,000 leads – an increase of 150% in the number of leads obtained."

// echoGlossaryCleanOut 同一源段的干净英文译文（只有正文、无骨架）——R2 过杀锁。
const echoGlossaryCleanOut = "For a budget of 2 million yuan for both traditional and AI-driven strategies: " +
	"Traditional methods generate 10,000 leads, while AI-based lookalike targeting " +
	"results in 25,000 leads, an increase of 150% in the number of leads obtained."

// TestInstructionEchoGlossarySkeletonLeak R1：指令骨架回吐段必须判回显，且钉 longestGramRun 腿。
// 只断言 true 不够——必须现算证明是"最长连续命中"腿抓的（重合度腿 outCov<0.55 够不到），
// 否则将来有人把地板抬到 200 让本条靠别的分支假绿也无人报警。
func TestInstructionEchoGlossarySkeletonLeak(t *testing.T) {
	if !isProseInstructionEcho(echoGlossarySrc, echoGlossaryLeakedOut, "en", "") {
		t.Fatal("glossaryNote 骨架回吐段必须判为指令回显")
	}
	corpus := echoCorpusForTest()
	outN := normalizeEchoText(echoGlossaryLeakedOut)
	srcN := normalizeEchoText(echoGlossarySrc)
	outCov := gramCoverage(outN, corpus)
	srcCov := gramCoverage(srcN, corpus)
	run := longestGramRun(outN, corpus)
	// 第一腿（outCov≥0.55 && diff≥0.30）不触发——钉死，防止本锁靠它假绿。
	if outCov >= 0.55 && outCov-srcCov >= 0.30 {
		t.Fatalf("本夹具应由最长连续命中腿抓，不应触发重合度腿：outCov=%.3f srcCov=%.3f", outCov, srcCov)
	}
	// 第二腿必须真触发：run ≥ 地板 20，且 outCov-srcCov ≥ 0.20。
	if run < instrEchoRunFloorGrams || outCov-srcCov < 0.20 {
		t.Fatalf("最长连续命中腿未满足：run=%d(地板%d) outCov=%.3f srcCov=%.3f diff=%.3f",
			run, instrEchoRunFloorGrams, outCov, srcCov, outCov-srcCov)
	}
	// 间距自证：真实回吐段 run 应有充足余量（实测约 150+），不是贴着地板过。
	if run < instrEchoRunFloorGrams*2 {
		t.Fatalf("回吐段 run=%d 距地板 %d 余量不足，判据易翻", run, instrEchoRunFloorGrams)
	}
}

// TestInstructionEchoGlossaryCleanNotKilled R2：干净译文（无骨架）不得被误杀。
func TestInstructionEchoGlossaryCleanNotKilled(t *testing.T) {
	if isProseInstructionEcho(echoGlossarySrc, echoGlossaryCleanOut, "en", "") {
		t.Fatal("只有正文的干净译文不得被判为指令回显（反过杀）")
	}
	corpus := echoCorpusForTest()
	if run := longestGramRun(normalizeEchoText(echoGlossaryCleanOut), corpus); run >= instrEchoRunFloorGrams {
		t.Fatalf("干净译文最长命中 run=%d 已到地板 %d，过杀风险", run, instrEchoRunFloorGrams)
	}
}

// TestInstructionEchoGlossaryAdoptionGate R3：写入点统一判据真的用这把尺。
func TestInstructionEchoGlossaryAdoptionGate(t *testing.T) {
	if (&Engine{}).fileTranslationUsable(context.Background(), echoGlossarySrc, echoGlossaryLeakedOut, "en") {
		t.Fatal("fileTranslationUsable 必须拒绝骨架回吐段（否则污染段会写进 langTranslations）")
	}
	if !(&Engine{}).fileTranslationUsable(context.Background(), echoGlossarySrc, echoGlossaryCleanOut, "en") {
		t.Fatal("fileTranslationUsable 必须放行干净译文")
	}
}

// TestInstructionEchoGlossaryKillSwitch R4：PROMPT_NOTE_ECHO_CORPUS=0 逐字节回退。
// 开关在读语料处现读，不能被 instructionCorpusCache 吃掉——这里刻意先跑一次开档让缓存填充，
// 再关档重测同一段，确认关档后判据读不到骨架语料。
func TestInstructionEchoGlossaryKillSwitch(t *testing.T) {
	// 先开档跑一次，确保 instructionCorpus 的缓存已被填充。
	if !isProseInstructionEcho(echoGlossarySrc, echoGlossaryLeakedOut, "en", "") {
		t.Fatal("开档前置：骨架回吐段应被判回显")
	}
	t.Setenv("PROMPT_NOTE_ECHO_CORPUS", "0")
	if isProseInstructionEcho(echoGlossarySrc, echoGlossaryLeakedOut, "en", "") {
		t.Fatal("关档后骨架回吐段不得再被判回显（开关须在缓存之外现读）")
	}
	// 关档下语料里确实没有骨架句干——直接现算，防止"回显靠别的分支命中"的假绿。
	corpus := echoCorpusForTest()
	if strings.Contains(normalizeEchoText(corpus), normalizeEchoText("These items come from a system terminology document")) {
		t.Fatal("关档语料不应含 glossaryNote 骨架句干")
	}
}
