// ============ claim_test.go · 认领层缓存与窄接口的单测（2026-12-16）============
// 钉住 §2.5 的三条：请求级缓存键含语种（he 写法不串 en）、每单每语言上限、按源段回执回灌。
package numberclaim

import (
	"context"
	"testing"
)

// TestCacheKeyLangScoped 缓存键必须按语种隔离，防 he 写法串到 en。
func TestCacheKeyLangScoped(t *testing.T) {
	missing := []Claim{{Literal: "7", Value: 7}}
	en := CacheKeyFor("源段", "July", "en", missing)
	he := CacheKeyFor("源段", "יולי", "he", missing)
	if en == he {
		t.Fatal("缓存键必须含语种：en 与 he 的认领结果不得串")
	}
	if en != CacheKeyFor("源段", "July", "en", missing) {
		t.Fatal("相同输入必须得到相同缓存键（请求级去重的前提）")
	}
	// 缺失字面量变化也必须换键。
	other := CacheKeyFor("源段", "July", "en", []Claim{{Literal: "8", Value: 8}})
	if en == other {
		t.Fatal("缺失字面量串入键，不同缺失不得复用同一回执")
	}
}

// TestCacheRoundTrip 认领结果写入后必须能按同键原样读回。
func TestCacheRoundTrip(t *testing.T) {
	c := NewCache()
	ctx := WithCache(context.Background(), c)
	if CacheFrom(ctx) != c {
		t.Fatal("WithCache/CacheFrom 往返失败")
	}
	key := CacheKeyFor("s", "t", "en", []Claim{{Literal: "7", Value: 7}})
	if _, ok := c.GetNumbers(key); ok {
		t.Fatal("空缓存不应命中")
	}
	want := []Claim{{Literal: "7", Value: 7, Evidence: "July", Reason: "July 是 7 月", Confident: true}}
	c.PutNumbers(key, want)
	got, ok := c.GetNumbers(key)
	if !ok || len(got) != 1 || got[0].Evidence != "July" {
		t.Fatalf("数字回执往返失败：ok=%v got=%+v", ok, got)
	}
}

// TestCacheCallLimitPerLang 每单每语言独立计数，限额用尽后拒调。
func TestCacheCallLimitPerLang(t *testing.T) {
	c := NewCache()
	if !c.TakeCall("en", 2) || !c.TakeCall("en", 2) {
		t.Fatal("限额 2 应允许前两次")
	}
	if c.TakeCall("en", 2) {
		t.Fatal("第三次应被限额挡住")
	}
	if !c.TakeCall("he", 2) {
		t.Fatal("每单每语言独立计数：he 不受 en 用尽影响")
	}
	if c.Calls("en") != 2 {
		t.Fatalf("en 调用计数应为 2，实得 %d", c.Calls("en"))
	}
	// limit<=0 表示不限。
	if !c.TakeCall("de", 0) || !c.TakeCall("de", 0) {
		t.Fatal("limit=0 不设上限")
	}
}

// TestCacheAcceptedForSource 按语种+源段回执必须去重证据且不跨语种串用。
func TestCacheAcceptedForSource(t *testing.T) {
	c := NewCache()
	c.RecordAccepted("en", "源段A", []Claim{{Literal: "7", Evidence: "July"}, {Literal: "7", Evidence: "July"}})
	c.RecordAccepted("en", "源段A", []Claim{{Literal: "7", Evidence: "July"}}) // 重复证据
	c.RecordAccepted("he", "源段A", []Claim{{Literal: "7", Evidence: "יולי"}})
	got := c.AcceptedForSource("en", "源段A")
	if len(got) != 1 || got[0].Evidence != "July" {
		t.Fatalf("按源段回执必须去重证据：%+v", got)
	}
	if he := c.AcceptedForSource("he", "源段A"); len(he) != 1 || he[0].Evidence != "יולי" {
		t.Fatalf("he 回执必须独立保存：%+v", he)
	}
	if len(c.AcceptedForSource("en", "源段B")) != 0 {
		t.Fatal("未认领的源段不得有回执")
	}
	if len(c.AcceptedForSource("de", "源段A")) != 0 {
		t.Fatal("同源段不同语种不得串用回执")
	}
}
