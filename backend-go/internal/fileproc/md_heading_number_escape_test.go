// ============ md_heading_number_escape_test.go · 职责说明 ============
// S1b「标题编号：转义点号」锁（★ 2026-11-29 批）。
//
// 现网实证（tv13 希伯来语交付件第 145/164 行）：
//
//	**5****\.1 三条路线总览**
//	**5****\.3 …**
//
// 源文在 Markdown 里把编号的点号转义成 `\.`（免得被当成有序列表），旧 `mdHeadingNumberBlock`
// 的 `default: goto done` 在 `\` 处整段放弃 ⇒ 编号留在翻译键里，模型把编号整段吃掉，
// 交付件里编号消失。
//
// ★ 期望翻转说明（AGENTS §一·5「翻转期望时必须把理由写下来」）：
// 旧 `md_heading_number_test.go` 把 `**2\.1** 小节标题` 列为**负向**对照（不享受编号骨架豁免）。
// 本批起翻转：转义点号编号与普通编号同属**结构不是文案**，必须留在骨架里；否则多级编号
// 永远进翻译键。翻转只覆盖「去掉转义后是 数字.数字 形态」这一窄档，
// `**v2\.1**`（带字母）与 `**2\.**`（点后无数字）仍是负向对照。
// ============================================
package fileproc

import (
	"strings"
	"testing"
)

// TestHeadingNumberSurvivesSplitBoldEscapedDot 转义点号编号必须留在骨架外，写回逐字节保留。
func TestHeadingNumberSurvivesSplitBoldEscapedDot(t *testing.T) {
	cases := []struct {
		name string
		md   string
		key  string // 必须被提取的正文键（编号与标记都不在键里）
		tr   string
		want string
	}{
		{
			name: "L145 实测形态（多级编号 + 连写加粗标记）",
			md:   "### **5****\\.1 三条路线总览**\n",
			key:  "三条路线总览",
			tr:   "סקירת שלושת המסלולים",
			want: "### **5****\\.1 סקירת שלושת המסלולים**\n",
		},
		{
			name: "编号自己成对加粗（**2\\.1**）",
			md:   "## **2\\.1** 小节标题\n",
			key:  "小节标题",
			tr:   "כותרת משנה",
			want: "## **2\\.1** כותרת משנה\n",
		},
		{
			name: "三级编号（2\\.1\\.3）",
			md:   "### **2\\.1\\.3** 细则\n",
			key:  "细则",
			tr:   "פירוט",
			want: "### **2\\.1\\.3** פירוט\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			keys := mdKeys(t, c.md)
			found := false
			for _, k := range keys {
				if k == c.key {
					found = true
				}
				if strings.Contains(k, "\\.") || strings.Contains(k, "**") {
					t.Fatalf("编号骨架仍进了翻译键：%q（全部键=%#v）", k, keys)
				}
			}
			if !found {
				t.Fatalf("缺少提取键 %q，实际=%#v", c.key, keys)
			}
			if got := mdApply(t, c.md, map[string]string{c.key: c.tr}); got != c.want {
				t.Fatalf("写回不符：\n源=%q\n期望=%q\n实得=%q", c.md, c.want, got)
			}
			mdIdentity(t, c.md)
		})
	}
}

// TestEscapedDotNonNumberIsNotSkeleton 反向对照：转义点但非「数字.数字」形态一个字节都不动。
// 与上一条成对——只测正向会让「把所有含 \. 的加粗块都当骨架」这种过度吞并一路绿。
func TestEscapedDotNonNumberIsNotSkeleton(t *testing.T) {
	cases := []struct{ name, md, key string }{
		{"带字母", "### **v2\\.1** 小节标题\n", "**v2\\.1** 小节标题"},
		{"点后无数字", "### **2\\.** 小节标题\n", "**2\\.** 小节标题"},
		{"点前无数字", "### **\\.1** 小节标题\n", "**\\.1** 小节标题"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			keys := mdKeys(t, c.md)
			mdHas(t, keys, c.key)
			mdIdentity(t, c.md)
		})
	}
}
