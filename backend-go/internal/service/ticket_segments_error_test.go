// ============ ticket_segments_error_test.go 职责说明 ============
// ★ 2026-12-09：逐段真值落库必须在两条 `res.Error` 早退**之前**。
//
// 引擎已经把驳回单的每段最终译文随结果带出；工单层若仍按 Error 早退，
// ticket_segments 依旧零行——这次丢的不是引擎数据，是接线。本文件只读源码，
// 用「HandleFile → persist → Error 早退」的先后次序机械钉住两条路径。
// ============================================
package service

import (
	"os"
	"strings"
	"testing"
)

func TestTicketSegmentsPersistBeforeErrorEarlyReturn(t *testing.T) {
	src, err := os.ReadFile("ticket.go")
	if err != nil {
		t.Fatalf("读 ticket.go 失败: %v", err)
	}
	s := string(src)
	const call = "s.persistTicketSegments("
	if n := strings.Count(s, call); n != 2 {
		t.Fatalf("逐段真值落库应恰好 2 处（多文件 + 单文件），实际 %d 处 ⇒ 有一档结果仍会丢稿", n)
	}
	// 成功路径上原有那两处重复调用必须摘掉，否则同一份结果落两遍（先删后插的事务白做一次）。
	for _, marker := range []string{
		"// ★ 逐段对照真值已在 HandleFile 之后、Error 早退之前落（见上），此处不再重复写。",
	} {
		if !strings.Contains(s, marker) {
			t.Fatalf("成功路径的重复落库注释不见了：%s", marker)
		}
	}
	// 两次 HandleFile 之后各紧跟着一次落库，且都走在 Error 早退之前。
	handles := []string{
		"res := s.Engine.HandleFile(fctx, tf.FilePath,",
		"res := s.Engine.HandleFile(fctx, t.FilePath,",
	}
	for _, h := range handles {
		hp := strings.Index(s, h)
		if hp < 0 {
			t.Fatalf("找不到 HandleFile 调用点：%s", h)
		}
		cp := strings.Index(s[hp:], call)
		if cp < 0 || cp > 1600 {
			t.Fatalf("%s 之后 1600 字符内没有逐段落库 ⇒ 驳回单仍会丢稿", h)
		}
		ep := strings.Index(s[hp:], `if res.Error != ""`)
		if ep < 0 {
			t.Fatalf("%s 之后找不到 Error 早退分支", h)
		}
		if ep < cp {
			t.Fatalf("%s 的 Error 早退排在逐段落库之前 ⇒ 驳回单零行", h)
		}
	}
}
