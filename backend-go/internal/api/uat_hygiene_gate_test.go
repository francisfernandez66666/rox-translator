// ============================================================================
// uat_hygiene_gate_test.go — ★ 2026-12-13 P0 测试卫生批（《修复实施方案_20261213》§2）
//
// 为什么这一族要有机械锁：P0-6/7/8/9/10 五处修法全部落在 **shell / python 夹具**里，
// 而 `scripts/gate_mutants.tsv` 的执行器只支持 go/ts 两种 kind。若不给它们配一条 Go 侧
// 静态锁，这些修法就是"改完即无保护"——下一个人顺手把 run_uat.sh 的抬墙删掉、
// 或把 mock_llm.py 的审校零命中回空串摘掉，**没有任何闸门会出声**，矩阵只会以
// 「某几条腿偶发红」的形态重新长回来（同 AGENTS §三「判据级断言代替不了守卫级」）。
//
// 判据取向（每条都对应一处真实回归）：
//
//	P0-5  engine/stagemodel_test.go：内存库必须是**具名 shared-cache** DSN（裸 `:memory:`
//	      是"每个连接一个库"⇒ 迁移落 A、查询落 B ⇒ 偶发 no such table ⇒ 复核拨错端点）。
//	      原方案把它登记成概率锁（-count=10），但执行器按 `-count=1` 跑、偶发形态可能一次都不现形；
//	      这里补一条**确定性形状腿**与那条行为锁并存（形状锁治"又写回裸 :memory:"，行为锁治"并发结构退化"）；
//	P0-6  run_uat.sh：日额度墙抬到 100000000（路线 A，绝不为 0）＋快照/还原腿（EXIT trap
//	      与 §7 之前显式调用）＋租户 permissions 必须按**数值 JSON** 回写（禁止 dbjsonset）；
//	P0-7  api_uat_txn.sh：清理腿的主键拼接唯一出口 join_ids（空项不许拼出 `IN (,,)`），
//	      且两条自证腿在位；
//	P0-8  api_uat.sh：A 段收尾捕获并复位计数器，B 段汇总必须把两段相加；
//	P0-9  api_uat_txn.sh：T74 源码锚点指向现役 `e.tmWriteUsable(`（退役的
//	      `fileTranslationUsable(` 会让这条锁恒红）；
//	P0-10 mock_llm.py：① 审校腿零命中回空串（且两处定点触发器都要计入命中），
//	      ② latin_payload 的后缀只取字母（hex 数字会撞 SRC-02a）。
//
// 判据按**代码行**判并先剥整行注释：这些脚本的注释里逐字写着被禁止的旧形态
// （例如 run_uat.sh 注释里就解释了为什么不能用 dbjsonset），不剥注释会把
// "写明了坑"读成"踩了坑"（本仓反复踩过的注释/代码同形坑，见 AGENTS §25-c 同族）。
// ============================================================================
package api

import (
	"strings"
	"testing"
)

// uatHygienePaths P0 卫生锁的射程（仓库相对路径，readRepoFileForTest 解析）。
// 前四份是 shell/python 夹具，最后一份是 P0-5 的 Go 测试助手（静态形状腿）。
var uatHygienePaths = []string{
	"scripts/uat/run_uat.sh",
	"scripts/uat/api_uat.sh",
	"scripts/uat/api_uat_txn.sh",
	"scripts/uat/mock_llm.py",
	"backend-go/internal/engine/stagemodel_test.go",
}

// stripUatHashCommentLines 剥以 `#` 开头的整行注释（shell 与 python 同形）。
// 只剥整行：行尾 `#` 可能是正文（URL 片段、颜色值），不猜。
func stripUatHashCommentLines(src string) string {
	var keep []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}

// hasUatLine 判某一行（去首尾空白后）是否逐字出现。
func hasUatLine(src, want string) bool {
	for _, line := range strings.Split(src, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// uatHygieneProblems 对「路径 → 源文」跑全部 P0 卫生判据；返回问题清单（空＝全部成立）。
// 真脚本与反证用的变异副本喂**同一个函数**（§三 那条：只测判据函数等于没测守卫）。
func uatHygieneProblems(files map[string]string) []string {
	var problems []string
	add := func(bad bool, msg string) {
		if bad {
			problems = append(problems, msg)
		}
	}

	// ---------- P0-5 engine/stagemodel_test.go：内存库形状 ----------
	// 只判**代码行**（先剥 `//` 整行注释）：该文件注释里逐字写着「裸 :memory: 是每个连接一个库」，
	// 不剥注释会把这段理由读成"又踩了坑"（本仓反复踩的注释/代码同形坑）。
	goSrc := stripGoLineComments(files["backend-go/internal/engine/stagemodel_test.go"])
	add(!strings.Contains(goSrc, "mode=memory&cache=shared"),
		"stagemodel_test.go: 内存库没用具名 shared-cache DSN（P0-5：裸 :memory: 是每连接一库，迁移与查询可能落不同库）")
	add(strings.Contains(goSrc, ":memory:"),
		"stagemodel_test.go: 内存库又回到裸 :memory:（P0-5 回归 ⇒ 复核批偶发拨错端点）")

	// ---------- P0-6 run_uat.sh：日额度墙抬档与交还 ----------
	run := stripUatHashCommentLines(files["scripts/uat/run_uat.sh"])
	add(!strings.Contains(run, "DAILY_WALL_CEILING=100000000"),
		"run_uat.sh: 日额度墙没抬到 100000000（P0-6 路线 A；抬成 0 会被 CheckDailyQuota 读成不限）")
	add(strings.Contains(run, "dbjsonset"),
		"run_uat.sh: 租户 permissions 又走 dbjsonset（字符串型数值 ⇒ Perms 反序列化失败 ⇒ 静默变成不限）")
	add(!strings.Contains(run, `DW_OPS_ROWS=$(dbq "SELECT COUNT(1) FROM system_config WHERE key='ops_policy'"`),
		"run_uat.sh: 日墙没有先快照 ops_policy 行的存在性（还原时会把『行不存在』与『空串行』写混）")
	add(!strings.Contains(run, `DW_TENANTS_BAK="$WORK/daily_wall_tenant_perms.bak"`),
		"run_uat.sh: 日墙缺少租户 permissions 原串快照文件（P0-6）")
	add(!strings.Contains(run, `dbq "UPDATE tenants SET permissions='$DW_P1_SQL' WHERE id=$DW_TID"`),
		"run_uat.sh: 租户 permissions 没有按数值 JSON 回写（P0-6）")
	add(!strings.Contains(run, "trap restore_daily_walls EXIT"),
		"run_uat.sh: 日墙没有 EXIT trap 兜中途退出（恢复只靠显式调用 ⇒ 中途 exit 会把抬高档位留在库里）")
	add(!hasUatLine(run, "restore_daily_walls"),
		"run_uat.sh: 日墙在 §7 汇总之前没有显式还原（EXIT trap 只是兜底路径）")

	// ---------- P0-7 api_uat_txn.sh：清理主键拼接唯一出口 ----------
	txn := stripUatHashCommentLines(files["scripts/uat/api_uat_txn.sh"])
	add(!strings.Contains(txn, "join_ids(){"),
		"api_uat_txn.sh: 清理主键拼接助手 join_ids 缺失（P0-7）")
	add(!strings.Contains(txn, "T98TIDS=$(join_ids"),
		"api_uat_txn.sh: T98 清理腿没有走 join_ids（空项会拼出 IN (,,) 语法错）")
	add(!strings.Contains(txn, "T103TIDS=$(join_ids"),
		"api_uat_txn.sh: T103 清理腿没有走 join_ids（P0-7）")
	add(strings.Contains(txn, `T98TIDS="`) || strings.Contains(txn, `T103TIDS="`),
		"api_uat_txn.sh: 清理腿又回到裸逗号拼接（P0-7 回归）")
	add(!strings.Contains(txn, `ckq T98-cleanup-idjoin-empty 0 "$(join_ids '' '')"`),
		"api_uat_txn.sh: join_ids 的空项自证腿缺失（判据变成空转）")
	add(!strings.Contains(txn, `ckq T98-cleanup-idjoin-skips-empty 5,7 "$(join_ids 5 '' 7)"`),
		"api_uat_txn.sh: join_ids 跳过空项的自证腿缺失")

	// ---------- P0-8 api_uat.sh：A/B 分段计数器 ----------
	api := stripUatHashCommentLines(files["scripts/uat/api_uat.sh"])
	add(!strings.Contains(api, "A_PASS=$PASS; A_FAIL=$FAIL"),
		"api_uat.sh: A 段收尾没有捕获并复位计数器（B 段读数会含 A 的累计）")
	add(!strings.Contains(api, `echo "==TOTAL-PASS=$((A_PASS + PASS)) FAIL=$((A_FAIL + FAIL))=="`),
		"api_uat.sh: TOTAL-PASS 没有把 A 段与 B 段相加（P0-8）")
	add(strings.Contains(api, "TOTAL-PASS=$PASS"),
		"api_uat.sh: TOTAL-PASS 又退回只报 B 段自身读数")

	// ---------- P0-9 api_uat_txn.sh：T74 源码锚点 ----------
	add(!strings.Contains(txn, `ckF T74-src-tm-writeback-usable 'if tmOn && e.tmWriteUsable(ctx'`),
		"api_uat_txn.sh: T74 源码锚点没指向现役 e.tmWriteUsable（P0-9）")
	add(strings.Contains(txn, `ckF T74-src-tm-writeback-usable 'if tmOn && e.fileTranslationUsable(ctx'`),
		"api_uat_txn.sh: T74 源码锚点仍在用退役的 fileTranslationUsable")

	// ---------- P0-10 mock_llm.py：两处夹具缺陷 ----------
	ml := stripUatHashCommentLines(files["scripts/uat/mock_llm.py"])
	add(!strings.Contains(ml, "def _pinned_line(body):"),
		"mock_llm.py: _pinned_line 缺失（P0-10① 的命中记账入口）")
	add(!strings.Contains(ml, "p = uat_pin(body)") || !strings.Contains(ml, "p = docgate_payload(body)"),
		"mock_llm.py: _pinned_line 没有同时覆盖 uat_pin 与 docgate_payload")
	add(!strings.Contains(ml, "if kind == 'review' and pinned_hits == 0:"),
		"mock_llm.py: 审校腿零命中没有回空串（P0-10①：会把提示词原文当译文回吐）")
	add(!strings.Contains(ml, `suffix = ''.join('abcdefghijklmnop'[int(c, 16)] for c in digest[:8])`),
		"mock_llm.py: latin_payload 后缀又回到十六进制（数字会撞 SRC-02a）")
	add(strings.Contains(ml, "suffix = digest[:8]"),
		"mock_llm.py: latin_payload 后缀又切 hexdigest 前 8 位")

	return problems
}

// TestUatHygieneFixesStayInPlace 对四份夹具现读源文跑同一把尺子。
// 文件读不到即 Fatal（"这一族没了"本身就是这条锁该出声的事，不许静默通过）。
func TestUatHygieneFixesStayInPlace(t *testing.T) {
	files := map[string]string{}
	for _, rel := range uatHygienePaths {
		files[rel] = readRepoFileForTest(t, rel)
	}
	problems := uatHygieneProblems(files)
	if len(problems) > 0 {
		t.Errorf("UAT 测试卫生锁不成立（P0 修复被回退，每一行都是一处独立回归）：\n  %s",
			strings.Join(problems, "\n  "))
	}
}

// TestUatHygieneGateCounterproof 射程自证：把每一处修法按真实坏法改回去，判据必须点名。
// 这条腿保证上面十条判据不是"文件里出现过某个词"的空转——每条变异只改一处、其余不动，
// 且期望的是**判据自己那条消息**（改档/改名式破坏会让某条腿失明，必须当场红）。
func TestUatHygieneGateCounterproof(t *testing.T) {
	read := func(rel string) string { return readRepoFileForTest(t, rel) }
	cases := []struct {
		name, rel, find, repl, want string
	}{
		{"P0-5-bare-memory", "backend-go/internal/engine/stagemodel_test.go",
			`dsn := fmt.Sprintf("file:engine_test_%d?mode=memory&cache=shared", engineTestDBSeq.Add(1))`,
			`dsn := fmt.Sprintf(":memory:")`,
			"stagemodel_test.go: 内存库没用具名 shared-cache DSN"},
		{"P0-6-ceiling", "scripts/uat/run_uat.sh",
			"DAILY_WALL_CEILING=100000000", "DAILY_WALL_CEILING=20000",
			"run_uat.sh: 日额度墙没抬到 100000000"},
		{"P0-6-restore-trap", "scripts/uat/run_uat.sh",
			"trap restore_daily_walls EXIT", "trap - EXIT",
			"run_uat.sh: 日墙没有 EXIT trap"},
		{"P0-7-t103", "scripts/uat/api_uat_txn.sh",
			`T103TIDS=$(join_ids "$T103ID" "$T107ID")`, `T103TIDS="$T103ID,$T107ID"`,
			"api_uat_txn.sh: T103 清理腿没有走 join_ids"},
		{"P0-8-total", "scripts/uat/api_uat.sh",
			`echo "==TOTAL-PASS=$((A_PASS + PASS)) FAIL=$((A_FAIL + FAIL))=="`, `echo "==TOTAL-PASS=$PASS FAIL=$FAIL=="`,
			"api_uat.sh: TOTAL-PASS 没有把 A 段与 B 段相加"},
		{"P0-9-anchor", "scripts/uat/api_uat_txn.sh",
			`ckF T74-src-tm-writeback-usable 'if tmOn && e.tmWriteUsable(ctx'`,
			`ckF T74-src-tm-writeback-usable 'if tmOn && e.fileTranslationUsable(ctx'`,
			"api_uat_txn.sh: T74 源码锚点没指向现役 e.tmWriteUsable"},
		{"P0-10a-review", "scripts/uat/mock_llm.py",
			"if kind == 'review' and pinned_hits == 0:", "if kind == 'review' and pinned_hits < 0:",
			"mock_llm.py: 审校腿零命中没有回空串"},
		{"P0-10b-hex", "scripts/uat/mock_llm.py",
			`suffix = ''.join('abcdefghijklmnop'[int(c, 16)] for c in digest[:8])`, "suffix = digest[:8]",
			"mock_llm.py: latin_payload 后缀又回到十六进制"},
	}
	for _, c := range cases {
		src := read(c.rel)
		mut := strings.Replace(src, c.find, c.repl, 1)
		if mut == src {
			t.Errorf("%s: 反证构造失败——%s 里找不到锚点 %q", c.name, c.rel, c.find)
			continue
		}
		files := map[string]string{}
		for _, rel := range uatHygienePaths {
			if rel == c.rel {
				files[rel] = mut
			} else {
				files[rel] = read(rel)
			}
		}
		problems := uatHygieneProblems(files)
		hit := false
		for _, p := range problems {
			if strings.Contains(p, c.want) {
				hit = true
				break
			}
		}
		if !hit {
			t.Errorf("%s: 变异后判据没有点名 %q（实得问题：%v）⇒ 这条腿是空转", c.name, c.want, problems)
		}
	}
}

// TestUatHygienePathsStayReadable 射程自证：四份夹具必须都读得到且非空。
// 单列一条腿，是为了让"路径改名"与"判据不成立"在屏幕上分得开。
func TestUatHygienePathsStayReadable(t *testing.T) {
	for _, rel := range uatHygienePaths {
		if src := readRepoFileForTest(t, rel); strings.TrimSpace(src) == "" {
			t.Errorf("%s 读出来是空文件 ⇒ P0 卫生锁整段空转", rel)
		}
	}
}
