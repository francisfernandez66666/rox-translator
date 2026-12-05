// ============ 本文件职责中文说明 ============
// engine 包测试的进程级环境自钉（★ 2026-12-05 补）。
//
// 为什么需要 TestMain：
// 2026-12-04 批新增的「段级救援账本」segRescueLedger 是**进程级单例**，键＝
// ticketID|lang|sha256(src)。单测大多在「无工单上下文」（ticketID=0）下跑，
// 不同用例只要用了同一句源文就会共用同一个键——前面的用例把额度（默认 3）用尽，
// 后面的用例就变成"拨了但不采纳 / 干脆不拨"，单独跑恒绿、整包跑恒红。
// 这不是产品缺陷（产品里键里带 ticketID，不同工单互不影响），是**测试隔离**问题。
//
// 处置口径：
//   - 本包测试默认把 SEG_RESCUE_MAX 钉成 0（产品文档里写明的应急回滚位＝账本关闭、
//     退回旧行为），让所有历史用例回到"不受账本影响"的确定性环境；
//   - 专门验证账本行为的用例（seg_rescue_ledger_test.go / seg_fail_log_gate_test.go）
//     自己在用例内用 t.Setenv 设 2/3，t.Setenv 会覆盖本文件的进程默认值并在用例结束恢复；
//   - 每条用例开头仍应 resetSegRescueLedger()，本文件在 m.Run 前也清一次，双保险。
//
// 产品默认值不变：不设 env 时 segRescueMax() 仍返回 3，由 UAT 主矩阵覆盖。
// =============================================
package engine

import (
	"os"
	"testing"
)

// TestMain 在整包测试启动前钉住账本回滚位，跑完恢复原环境。
func TestMain(m *testing.M) {
	// 只在测试进程内生效；产品二进制不经过这里。
	prev, had := os.LookupEnv("SEG_RESCUE_MAX")
	_ = os.Setenv("SEG_RESCUE_MAX", "0")
	resetSegRescueLedger()
	code := m.Run()
	if had {
		_ = os.Setenv("SEG_RESCUE_MAX", prev)
	} else {
		_ = os.Unsetenv("SEG_RESCUE_MAX")
	}
	os.Exit(code)
}
