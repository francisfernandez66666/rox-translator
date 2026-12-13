// ============ gate_regression_replay_test.go · 职责说明 ============
// 工单149 D3「历史驳回 P0 回放集」的判据锁。两件事：
//  1. 覆盖率：scripts/gate_regression_cases.tsv 必须覆盖历史 9 次驳回出现过的 10 个断言 ID，
//     每行字段完整——新增断言不上登记就红（防「判据加了没人回放」）；
//  2. 真触发抽查：能用单段最小夹具真触发的断言（FID-01/SRC-02a/TERM-03）
//     现读跑一次 RunDocument，确认判据没被后续改动悄悄摘掉。
//
// 不追求每条都真触发：STR-01 需行数超阈值、FID-07 需 productText、
// STR-03 需标题行形态（已由 heading_number_gate_test.go 专门覆盖），那类只做登记覆盖。
// 夹具全为最小脱敏片段，不写库、不联网。
// ============================================
package translationqa

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// historicalAssertionIDs 历史 9 次驳回覆盖过的断言 ID（现读，补 SRC-02a）。
var historicalAssertionIDs = []string{
	"SRC-01", "STR-04", "FID-01", "FID-02", "FID-05",
	"SRC-02a", "TERM-03", "STR-01", "FID-07", "STR-03",
	// ★ 工单150 D5：术语维度缺陷首次进回放集（工单150 唯一 P0＝TERM-01）。
	"TERM-01", "TERM-05", "FID-04",
}

// readReplayCases 读回放集 TSV，跳过注释与空行；返回 (ID -> [源, 译, 期望, 工单])。
func readReplayCases(t *testing.T) map[string][]string {
	t.Helper()
	// 从 backend-go/internal/translationqa/ 上溯三级到仓库根的 scripts/。
	path := filepath.Join("..", "..", "..", "scripts", "gate_regression_cases.tsv")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("回放集不存在或未接线：%s：%v", path, err)
	}
	defer f.Close()
	out := map[string][]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimPrefix(sc.Text(), "\ufeff") // 兼容带 BOM 的 TSV 首行
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 5 {
			t.Fatalf("回放集字段数应为 5，实得 %d：%q", len(cols), line)
		}
		out[strings.TrimSpace(cols[0])] = cols[1:]
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("读回放集失败：%v", err)
	}
	return out
}

// TestReplayCoversAllHistoricalIDs 覆盖锁：10 个历史 ID 必须全部登记且字段非空。
func TestReplayCoversAllHistoricalIDs(t *testing.T) {
	cases := readReplayCases(t)
	for _, id := range historicalAssertionIDs {
		row, ok := cases[id]
		if !ok {
			t.Errorf("历史断言 %s 未在回放集登记", id)
			continue
		}
		for i, v := range row[:3] {
			if strings.TrimSpace(v) == "" {
				t.Errorf("回放集 %s 第 %d 列为空", id, i+2)
			}
		}
	}
}

// TestReplayCasesActuallyFire 真触发抽查：单段最小夹具能触发的断言必须真的命中。
func TestReplayCasesActuallyFire(t *testing.T) {
	cases := readReplayCases(t)
	for _, id := range []string{"FID-01", "SRC-02a", "TERM-03", "TERM-01"} {
		row := cases[id]
		if len(row) < 2 {
			t.Fatalf("回放集 %s 缺夹具", id)
		}
		src, tr := strings.ReplaceAll(row[0], `\n`, "\n"), strings.ReplaceAll(row[1], `\n`, "\n")
		rep := RunDocument(src, tr, "he")
		hit := false
		for _, h := range rep.Hits {
			if h.ID == id {
				hit = true
				break
			}
		}
		if !hit {
			t.Errorf("回放集 %s 的最小夹具未真触发该断言：src=%q tr=%q hits=%+v", id, src, tr, rep.Hits)
		}
	}
}
