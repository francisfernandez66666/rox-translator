// ============ seconds_until_dayend_test.go · 职责说明 ============
// F-07（2026-12-13 上线前字节级 UAT 批）：日额度墙的 `Retry-After` 秒数只有一份算法，
// 它就是 `store.SecondsUntilUTCDayEnd`（委托 `dayStartUnix` + `secondsPerUTCDay`）。
//
// 为什么这段要单独钉：`WithRetryAfter(0)` 的语义是「不用等」——它**不写头**，
// 客户端于是对着一个必定再拒的墙立刻重试（真实退避被打成忙等）。所以「算出来是 0」与
// 「算错了几天」是这条链上唯二两种坏法，两条都必须有断言：
//
//	D1 日界正点（UTC 00:00:00）⇒ 满一个自然日 86400；
//	D2 日界前最后一秒（23:59:59）⇒ 1（不是 0，也不是 2）；
//	D3 桶内单调不增：同一天里越晚秒数越小，跨日界那一刻回到满档；
//	D4 上界：任何输入都不许超过一个自然日（含"本地时区输入"——按 UTC 解释）。
//
// 纯函数，不碰库、不碰全局态，任何方言下都成立（AGENTS §一·4 不适用）。
// =============================================
package store

import (
	"testing"
	"time"
)

// TestSecondsUntilUTCDayEnd D1/D2：日界正点与最后一秒的等值档。
func TestSecondsUntilUTCDayEnd(t *testing.T) {
	utc := time.UTC
	cases := []struct {
		name string
		now  time.Time
		want int64
	}{
		// 日界正点：整整一个自然日可用（跨日那一刻计数已归零）。
		{"UTC 日界正点=86400", time.Date(2026, 12, 13, 0, 0, 0, 0, utc), 86400},
		// 日界前最后一秒：必须给 1，不许给 0（0＝不写头＝客户端立刻重打一个必拒的墙）。
		{"日界前最后一秒=1", time.Date(2026, 12, 13, 23, 59, 59, 0, utc), 1},
		// 常规中点：正午恰为半个自然日。
		{"正午=43200", time.Date(2026, 12, 13, 12, 0, 0, 0, utc), 43200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := SecondsUntilUTCDayEnd(c.now); got != c.want {
				t.Fatalf("SecondsUntilUTCDayEnd(%s) = %d，期望 %d（日界只认 dayStartUnix）",
					c.now.Format(time.RFC3339), got, c.want)
			}
		})
	}
}

// TestSecondsUntilUTCDayEndRange D3/D4：值域恒在 [1,86400]，且桶内单调不增、跨日界复位。
//
// 这一条挡的是两族实现漂移：
//   - 有人把 `dayStartUnix` 换成「减法 24h」（闰秒累计会漂出 ±37 秒 ⇒ 越界）；
//   - 有人把钳位写成 `< 0`，零值直接漏到 `WithRetryAfter(0)`（不写头）。
func TestSecondsUntilUTCDayEndRange(t *testing.T) {
	base := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	prev := int64(1 << 62)
	for h := 0; h <= 24; h++ {
		now := base.Add(time.Duration(h) * time.Hour)
		got := SecondsUntilUTCDayEnd(now)
		if got < 1 || got > 86400 {
			t.Fatalf("+%dh 的秒数越界：%d（必须落在 [1,86400]）", h, got)
		}
		if h < 24 {
			// 同一天内越晚越小：相等都算漂移（秒级输入下每步差 3600）。
			if got >= prev {
				t.Fatalf("桶内不单调：+%dh 得 %d，上一档 %d（日界必须单向前进）", h, got, prev)
			}
		} else if got != 86400 {
			t.Fatalf("跨日界必须复位成 86400，got %d（日计数器在用同一个 dayStartUnix）", got)
		}
		prev = got
	}
	// 本地时区输入按 UTC 解释（DayStartBound 与 UsageDaily 的 day 主键都是 UTC 口径）：
	// 拿 +08 的 23:59:59 当入参，真值是 UTC 15:59:59 ⇒ 距日界 28801 秒，不是 1。
	loc := time.FixedZone("UTC+8", 8*3600)
	in := time.Date(2026, 12, 13, 23, 59, 59, 0, loc)
	if got, want := SecondsUntilUTCDayEnd(in), int64(28801); got != want {
		t.Fatalf("非 UTC 入参必须按 UTC 解释：got %d want %d", got, want)
	}
}
