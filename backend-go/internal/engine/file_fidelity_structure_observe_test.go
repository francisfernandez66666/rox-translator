// ============ file_fidelity_structure_observe_test.go · 职责说明 ============
// S3「交付结构观测」锁（★ 2026-11-29 批）。
//
// 现网实证（tv13 希伯来语交付件）：标题编号 `5.1` 整段消失、源 ①–⑥ 交付成 ①–⑤ 且 ⑤ 重复——
// 而保真闸门既有七档（行数/表格竖线/围栏/加粗/行内代码/删除线/HTML 标签）一条都看不见：
// 行数没变、`|` 没变、标记也没变，变的是「标题个数、枚举条目数、数字个数」。
//
// 本文件钉三件事：
//  1. 三档各自有射程（任一维收缩都必须被抓到，不能只测一维）；
//  2. **只报「少于」**：译侧更多从不出声（补充说明/列表化都是合法译法）；
//  3. kill-switch 只关这三档，既有七档照跑（射程自证：同一条用例里既有档必须仍出声）。
//
// 另配一条守卫级接线锁：三档必须在交付路径上真的被跑到（file.go 的 collectFidelityWarnings
// 调用点 + gateWarnings 合并），否则判据级用例全绿也测不到「这条腿没接线」。
// ============================================
package engine

import (
	"os"
	"strings"
	"testing"
)

// TestStructureObserveEachDimHasRange 三档各有射程：每一维单独收缩都必须被点名。
func TestStructureObserveEachDimHasRange(t *testing.T) {
	cases := []struct {
		name string
		src  string
		out  string
		dim  string
	}{
		{
			name: "标题数（6 → 5）",
			src:  "## 一\n## 二\n## 三\n## 四\n## 五\n## 六\n",
			out:  "## א\n## ב\n## ג\n## ד\n## ה\n",
			dim:  "标题数",
		},
		{
			name: "枚举标记数（①–⑥ → ①–⑤）",
			src:  "① פתיחה\n② הכנה\n③ הפעלה\n④ התאמה\n⑤ בדיקה\n⑥ סיום\n",
			out:  "① פתיחה\n② הכנה\n③ הפעלה\n④ התאמה\n⑤ בדיקה\n",
			dim:  "枚举标记数",
		},
		{
			name: "数字个数（标题编号 5.1 被吃掉）",
			src:  "**5\\.1 三条路线总览**\n正文\n**5\\.3 结算**\n",
			out:  "סקירת שלושת המסלולים\n正文\nהסדר\n",
			dim:  "数字个数",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := structureFidelityWarningsOpts("he", c.src, c.out, true)
			joined := strings.Join(w, "\n")
			if !strings.Contains(joined, "产物"+c.dim+"少于原文") {
				t.Fatalf("维度 %q 收缩未被观测到，实得警告：\n%s", c.dim, joined)
			}
			if !strings.Contains(joined, "少于原文") || !strings.Contains(joined, "请对照原文件核对") {
				t.Fatalf("读数必须说明「少于」并给出可行动作：\n%s", joined)
			}
		})
	}
}

// TestStructureObserveGrowthIsSilent 译侧结构更多从不出声（只报「少于」）。
// 反向对照：同一份输入若把「少于」判据写成「不相等」，本用例必红。
func TestStructureObserveGrowthIsSilent(t *testing.T) {
	src := "## 一\n正文 1\n"
	out := "## א\n## ב\n## ג\n正文 1\n补充 2 3 4\n① 附注\n"
	joined := strings.Join(structureFidelityWarningsOpts("he", src, out, true), "\n")
	for _, dim := range []string{"标题数", "枚举标记数", "数字个数"} {
		if strings.Contains(joined, dim+"少于原文") {
			t.Fatalf("译侧结构更多不得报「少于」：%s\n%s", dim, joined)
		}
	}
}

// TestStructureObserveKillSwitchOnlyCoversNewDims kill-switch 只关三档，既有七档照跑。
// 射程自证：同一条用例里「表格 '|' 数」必须仍然出声——否则这个开关会顺手把存量
// 保真信号一起关掉，而屏幕上看起来只是"这次结构没变少"。
func TestStructureObserveKillSwitchOnlyCoversNewDims(t *testing.T) {
	src := "## 一\n## 二\n## 三\n| a | b |\n| c | d |\n"
	out := "## א\n| a | b |\n"
	w := structureFidelityWarningsOpts("he", src, out, false)
	joined := strings.Join(w, "\n")
	for _, dim := range []string{"标题数", "枚举标记数", "数字个数"} {
		if strings.Contains(joined, dim) {
			t.Fatalf("kill-switch 未生效：%s 仍在告警\n%s", dim, joined)
		}
	}
	if !strings.Contains(joined, "表格 '|' 数") {
		t.Fatalf("kill-switch 射程越界：既有七档不许被关掉，实得：\n%s", joined)
	}
}

// TestStructureObserveEnvSwitch env 档位真生效（off/0/false 三档都认，其它一律开）。
func TestStructureObserveEnvSwitch(t *testing.T) {
	for _, v := range []string{"off", "0", "false", "OFF", " False "} {
		t.Setenv("FILE_STRUCTURE_OBSERVE", v)
		if structureObserveEnabled() {
			t.Fatalf("env=%q 必须关", v)
		}
	}
	for _, v := range []string{"", "on", "1", "true", "yes"} {
		t.Setenv("FILE_STRUCTURE_OBSERVE", v)
		if !structureObserveEnabled() {
			t.Fatalf("env=%q 必须保持开（脏值不许读成关）", v)
		}
	}
}

// TestStructureObserveWiredInDeliveryPath 守卫级接线锁（变异体 M0382 的靶子）：
// 三档必须在交付路径上真的被跑到——collectFidelityWarnings 在 file.go 被调用，
// 且其产物并进 gateWarnings。判据级用例全绿也测不到"这条腿没接线"。
func TestStructureObserveWiredInDeliveryPath(t *testing.T) {
	b, err := os.ReadFile("file.go")
	if err != nil {
		t.Fatalf("读 file.go 失败: %v", err)
	}
	s := string(b)
	iCall := strings.Index(s, "collectFidelityWarnings(filePath, ext, texts, langTranslations, langArtifact, finalLangs)")
	if iCall < 0 {
		t.Fatal("接线缺失：交付路径必须调用 collectFidelityWarnings")
	}
	if !strings.Contains(s[iCall:], "gateWarnings = append(gateWarnings, fidelityWarnings...)") {
		t.Fatal("接线缺失：结构观测产物必须并进 gateWarnings（否则客户看不到）")
	}
}
