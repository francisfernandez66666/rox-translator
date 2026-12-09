// ============ engine/brand_hint.go · 职责说明 ============
// 品牌硬要求这一批新增腿的唯一运行开关。
//
// 三处注入点（批量首翻 BatchOptions、逐段 dynNotes、DocP0 重译）必须共读这一把尺子，
// 禁止各自 os.Getenv：三处各读一次时，关档会留下其中一条腿仍在注入，
// 屏幕上表现为「开关关了但提示词还在变」，排查时无从归因。
// =============================================
package engine

import "os"

// brandHintLogMark 是品牌硬要求注入日志的固定标记，生产按它抓读数。
const brandHintLogMark = "brand_hint"

// brandHintsEnabled 返回本单是否注入品牌硬要求；DOC_BRAND_HINT=0 时整批新增腿关闭。
// 只关新增的提示词注入，不改门禁判据、品牌 map 合并与 TM 写回判据（各有自己的开关）。
func brandHintsEnabled() bool {
	return os.Getenv("DOC_BRAND_HINT") != "0"
}

// brandPresenceEnabled 控制品牌缺漏观测（brand_dropped）这一新增腿。
func brandPresenceEnabled() bool {
	return os.Getenv("DOC_BRAND_PRESENCE") != "0"
}

// tmBrandGuardEnabled 控制译文记忆写回前的品牌自锁。
// 只关新增腿，不影响 12-07 上线的数字等价判据。
func tmBrandGuardEnabled() bool {
	return os.Getenv("TM_BRAND_GUARD") != "0"
}
