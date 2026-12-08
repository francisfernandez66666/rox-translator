package translationqa

import (
	"strings"
	"testing"
)

// TestProperNounCanonicalsForSingleSource 专名导出取值必须与判据表逐字一致，且返回深拷贝。
func TestProperNounCanonicalsForSingleSource(t *testing.T) {
	got := ProperNounCanonicalsFor("面向欧美单市场企业")
	want := properNounOptions["欧美"]
	if len(got["欧美"]) != len(want) {
		t.Fatalf("专名对照导出取值缺项：实得 %v，期望 %v", got["欧美"], want)
	}
	for i := range want {
		if got["欧美"][i] != want[i] {
			t.Fatalf("专名对照导出取值与判据表不一致：%q vs %q", got["欧美"][i], want[i])
		}
	}
	got["欧美"][0] = "被污染的值"
	if ProperNounCanonicalsFor("欧美")["欧美"][0] != want[0] {
		t.Fatal("导出 map/slice 必须深拷，调用方改动不得污染判据表")
	}
	if len(ProperNounCanonicalsFor("没有专名的普通段落")) != 0 {
		t.Fatal("未命中专名的源段必须返回空 map")
	}
}

// TestProperNounCanonicalsForCoversAllTableEntries 判据表扩容时导出层必须同步覆盖。
func TestProperNounCanonicalsForCoversAllTableEntries(t *testing.T) {
	for name := range properNounOptions {
		got := ProperNounCanonicalsFor("前缀" + name + "后缀")
		if len(got[name]) != len(properNounOptions[name]) {
			t.Fatalf("专名 %q 的导出取值漏项", name)
		}
	}
}

// TestNumberEquivalenceHintsForUsesSingleTable 数字等价提示只许从判据表长出，不许另起清单。
func TestNumberEquivalenceHintsForUsesSingleTable(t *testing.T) {
	got := NumberEquivalenceHintsFor("成本约 1/2，周期 2h")
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "1/2 → חצי") || !strings.Contains(joined, "2h → שעתיים") {
		t.Fatalf("数字等价提示另起清单一：实得 %q", joined)
	}
	for _, pair := range numberEquivalentPairs {
		if !strings.Contains(strings.Join(NumberEquivalenceHintsFor(pair.Source), "\n"), pair.Target) {
			t.Fatalf("判据表条目 %q → %q 未被导出", pair.Source, pair.Target)
		}
	}
	if len(NumberEquivalenceHintsFor("普通段落")) != 0 {
		t.Fatal("无等价写法的源段必须返回空切片")
	}
}
