// ============ file_docgate_block_segments_test.go 职责说明 ============
// ★ 2026-12-09：文档门禁驳回单的「逐段最终译文」必须随结果带出。
//
// 现网实证：工单 142 被 FID-01/FID-05/SRC-02a 驳回后，ticket_segments 零行；
// 引擎在阻断处只返回 `Error`，工单服务按 Error 早退，被门禁打掉的那一稿无处可查，
// 下一次只能靠门禁诊断反推。本测试跑真实 HandleFile 链，钉住两件事：
//  1. 阻断文案仍逐字不变（客户看到的 reject_reason 口径不许改）；
//  2. 同一份结果自带 SourceSegments + Translations（不序列化，只供工单落真值表）。
//
// ============================================
package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDocGateBlockResultKeepsFinalSegments 门禁阻断时仍保留逐段真值，供前端对照。
func TestDocGateBlockResultKeepsFinalSegments(t *testing.T) {
	// 断掉 DocP0 重译腿，避免桩候选人反复重译拖慢用例；门禁仍按真实 P0 阻断。
	t.Setenv("DOC_GATE_RESCUE", "0")
	u := &tmStubUpstream{good: "חברות במזרח התיכון"} // 故意不给「欧美」的合法写法 ⇒ FID-05 P0
	e := tmTestEngine(t, u)

	const src = "面向欧美单市场企业"
	p := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(p, []byte(src+"\n"), 0o644); err != nil {
		t.Fatalf("写样例文件失败: %v", err)
	}
	res := e.HandleFile(context.Background(), p,
		map[string]interface{}{"target_langs": []interface{}{"he"}, "mode": "fast", "delivery": "text"}, nil, nil)
	if res == nil {
		t.Fatal("HandleFile 返回 nil")
	}
	if res.Error == "" || !strings.Contains(res.Error, "文档门禁阻断") {
		t.Fatalf("文档门禁 P0 必须仍整单阻断，实得 Error=%q", res.Error)
	}
	if strings.Contains(res.Error, "SourceSegments") || strings.Contains(res.Error, "Translations") {
		t.Fatalf("拒绝串不得掺入内部真值字段：%q", res.Error)
	}
	if len(res.Data.SourceSegments) == 0 {
		t.Fatal("驳回结果丢了有序源文段 ⇒ 工单无法落逐段真值")
	}
	got := res.Data.Translations["he"][res.Data.SourceSegments[0]]
	if got == "" {
		t.Fatalf("驳回结果丢了这一段最终译文：src=%q", res.Data.SourceSegments[0])
	}
	if !strings.Contains(got, "מזרח התיכון") {
		t.Fatalf("落出的应该是门禁看到的那份稿子（未采纳也要留下），实得 %q", got)
	}
}
