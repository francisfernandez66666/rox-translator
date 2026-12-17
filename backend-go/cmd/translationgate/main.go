// ============ cmd/translationgate/main.go · 职责说明 ============
// 文档级翻译质量门禁的命令行入口。
//
// 用法：
//
//	translationgate <源文.md> <译文.md> [目标语言码，默认 he]
//
// 输出：标准输出打印一份 JSON 报告；进程退出码与门禁状态一致：
//
//	0 = PASS，1 = WARN，2 = BLOCK。
//
// 这个命令只做“判定”，不改任何译文文件——它服务于回归测试与流水线验收，
// 确保翻译系统改造前后可以用同一把尺子比对。
// =============================================
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"translator/internal/translationqa"
)

// main 是 translationgate 命令行入口：按规则判定翻译产物能否放行。
func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "用法: translationgate <源文.md> <译文.md> [目标语言码]")
		os.Exit(2)
	}
	lang := "he"
	if len(os.Args) >= 4 {
		lang = os.Args[3]
	}
	source, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取源文失败:", err)
		os.Exit(2)
	}
	target, err := os.ReadFile(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取译文失败:", err)
		os.Exit(2)
	}
	report := translationqa.RunDocument(string(source), string(target), lang)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "输出报告失败:", err)
		os.Exit(2)
	}

	// 可选第四参数：报告目录。门禁的三份输出在此落盘，供流水线归档。
	if len(os.Args) >= 5 {
		outDir := os.Args[4]
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "创建报告目录失败:", err)
			os.Exit(2)
		}
		writeJSON(filepath.Join(outDir, "gate_report.json"), report)
		writeJSON(filepath.Join(outDir, "problem_list.json"), report.Hits)
		writeJSON(filepath.Join(outDir, "source_issues.json"), report.SourceIssues)
	}
	os.Exit(report.ExitCode)
}

// writeJSON 把一个对象写成缩进 JSON；失败直接打印到 stderr，不静默吞错。
func writeJSON(path string, v any) {
	f, err := os.Create(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "写报告失败:", path, err)
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(os.Stderr, "写报告失败:", path, err)
	}
}
