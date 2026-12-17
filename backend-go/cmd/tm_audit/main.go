// ============ cmd/tm_audit · 职责说明 ============
// 全库译文记忆数字等价审计（只读 CLI，★ 2026-12-07）。
//
// 判据只有一份：translationqa.NumberPairUsable —— 与文档门禁 FID-01/SRC-02a
// 及译文记忆写回判据同源（见 tm_numberpair_gate_test.go 的 M0418 锁）。
// 本文件只是 CLI 壳：读 CSV（列序 id,tgt_lang,src,out,...，首行表头），
// 逐行判源译数字是否等价，输出 BAD 行；BAD>0 时 exit 1。
//
// 用法：
//
//	go run ./cmd/tm_audit /path/to/tm_dump.csv
//	（CSV 由 scripts/tm_audit.sh 从库导出后传入）
//
// ============================================
package main

import (
	"encoding/csv"
	"fmt"
	"os"
	"strings"

	"translator/internal/translationqa"
)

// main 是 tm_audit 命令行入口：审计译文记忆条目并输出统计。
func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: tm_audit <tm_dump.csv>")
		os.Exit(2)
	}
	f, err := os.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "open csv failed:", err)
		os.Exit(2)
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	recs, err := r.ReadAll()
	if err != nil {
		fmt.Fprintln(os.Stderr, "read csv failed:", err)
		os.Exit(2)
	}
	bad := 0
	total := 0
	brandGuard := os.Getenv("TM_BRAND_GUARD") != "0"
	for i, rec := range recs {
		if i == 0 || len(rec) < 4 {
			continue
		}
		total++
		id, lang, src, out := rec[0], rec[1], rec[2], rec[3]
		// 数字与品牌两条写库判据都收在这里，与 tmWriteUsable 同源；
		// 记忆跨租户复用，审计统一用 baseline policy。
		// ★ 2026-12-16 方案 §4.1：离线审计刻意保留两参 NumberPairUsable（纯规则层严格口径，
		// 不调认领模型、不依赖请求级缓存）；在线写库走 NumberPairUsableWithClaims（写法等价由
		// 认领回执放行）。两者同属一把规则层尺子——差异只在于是不是接上了认领减免层。
		if !translationqa.NumberPairUsable(src, out) ||
			(brandGuard && !translationqa.BrandVerbatimUsable(src, out, lang, translationqa.BaselinePolicy())) {
			bad++
			fmt.Printf("BAD\t%s\t%s\tSRC=%s\tOUT=%s\n", id, lang,
				strings.ReplaceAll(src, "\n", "\\n"), strings.ReplaceAll(out, "\n", "\\n"))
		}
	}
	fmt.Printf("TOTAL=%d BAD=%d\n", total, bad)
	if bad > 0 {
		os.Exit(1)
	}
}
