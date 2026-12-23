package im

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func TestDefaultRateLimitConfig(t *testing.T) {
	if DefaultRateLimitConfig.PerMinute != 30 || DefaultRateLimitConfig.PerDay != 500 {
		t.Errorf("DefaultRateLimitConfig = %+v, 期望 30/500", DefaultRateLimitConfig)
	}
}

func TestRateLimiterPerMinuteLimit(t *testing.T) {
	lim := NewRateLimiter(nil) // store=nil，使用内存滑动窗口
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }
	ctx := context.Background()
	cfg := imapi.RateLimitConfig{PerMinute: 2, PerDay: 10}

	for i := 0; i < 2; i++ {
		ok, msg := lim.Allow(ctx, "app", "u1", cfg)
		if !ok || msg != "" {
			t.Fatalf("第 %d 次应允许, 实际 ok=%v msg=%q", i+1, ok, msg)
		}
	}
	ok, msg := lim.Allow(ctx, "app", "u1", cfg)
	if ok || msg != "发送太频繁，请稍后" {
		t.Fatalf("超过每分钟上限应拒绝, 实际 ok=%v msg=%q", ok, msg)
	}

	// 窗口过期后恢复。
	now = now.Add(61 * time.Second)
	if ok, msg := lim.Allow(ctx, "app", "u1", cfg); !ok || msg != "" {
		t.Fatalf("窗口过期后应允许, 实际 ok=%v msg=%q", ok, msg)
	}
}

func TestRateLimiterDailyLimit(t *testing.T) {
	lim := NewRateLimiter(nil)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }
	ctx := context.Background()
	cfg := imapi.RateLimitConfig{PerMinute: 0, PerDay: 2}

	for i := 0; i < 2; i++ {
		if ok, msg := lim.Allow(ctx, "app", "u1", cfg); !ok || msg != "" {
			t.Fatalf("第 %d 次应允许, 实际 ok=%v msg=%q", i+1, ok, msg)
		}
	}
	if ok, msg := lim.Allow(ctx, "app", "u1", cfg); ok || msg != "已达每日发送上限" {
		t.Fatalf("超过每日上限应拒绝, 实际 ok=%v msg=%q", ok, msg)
	}

	// 每日窗口过期后恢复。
	now = now.Add(86401 * time.Second)
	if ok, msg := lim.Allow(ctx, "app", "u1", cfg); !ok || msg != "" {
		t.Fatalf("每日窗口过期后应允许, 实际 ok=%v msg=%q", ok, msg)
	}
}

func TestRateLimiterZeroConfigUnlimited(t *testing.T) {
	lim := NewRateLimiter(nil)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }
	ctx := context.Background()

	for _, cfg := range []imapi.RateLimitConfig{
		{PerMinute: 0, PerDay: 0},
		{PerMinute: -1, PerDay: -1},
	} {
		for i := 0; i < 20; i++ {
			if ok, msg := lim.Allow(ctx, "app", "u1", cfg); !ok || msg != "" {
				t.Fatalf("cfg=%+v 第 %d 次应允许, 实际 ok=%v msg=%q", cfg, i+1, ok, msg)
			}
		}
	}
}

func TestRateLimiterOnlyPerMinuteOrPerDay(t *testing.T) {
	lim := NewRateLimiter(nil)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }
	ctx := context.Background()

	// 仅限制每分钟。
	cfgMin := imapi.RateLimitConfig{PerMinute: 1, PerDay: 0}
	if ok, _ := lim.Allow(ctx, "app", "u1", cfgMin); !ok {
		t.Fatal("第 1 次应允许")
	}
	if ok, msg := lim.Allow(ctx, "app", "u1", cfgMin); ok || msg != "发送太频繁，请稍后" {
		t.Fatalf("应触发每分钟限流, 实际 ok=%v msg=%q", ok, msg)
	}
	now = now.Add(61 * time.Second)
	if ok, _ := lim.Allow(ctx, "app", "u1", cfgMin); !ok {
		t.Fatal("每分钟窗口过期后应允许")
	}

	// 仅限制每日，每分钟为 0 不限制。
	cfgDay := imapi.RateLimitConfig{PerMinute: 0, PerDay: 1}
	if ok, _ := lim.Allow(ctx, "app", "u2", cfgDay); !ok {
		t.Fatal("u2 第 1 次应允许")
	}
	if ok, msg := lim.Allow(ctx, "app", "u2", cfgDay); ok || msg != "已达每日发送上限" {
		t.Fatalf("应触发每日限流, 实际 ok=%v msg=%q", ok, msg)
	}
}

func TestRateLimiterDenyCache(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim := NewRateLimiter(nil)
	lim.now = func() time.Time { return now }
	lim.denied["app\x00u1"] = deniedRateLimit{reason: "发送太频繁，请稍后", expire: now.Add(rateLimitDenyCacheTTL)}
	cfg := imapi.RateLimitConfig{PerMinute: 1, PerDay: 10}
	if ok, msg := lim.Allow(context.Background(), "app", "u1", cfg); ok || msg != "发送太频繁，请稍后" {
		t.Fatalf("cached denial should reject, got ok=%v msg=%q", ok, msg)
	}
	// 过期后应移除缓存并回到正常限流逻辑（内存窗口首次允许）。
	now = now.Add(rateLimitDenyCacheTTL + time.Millisecond)
	if ok, msg := lim.Allow(context.Background(), "app", "u1", cfg); !ok || msg != "" {
		t.Fatalf("expired denial should allow, got ok=%v msg=%q", ok, msg)
	}
	if _, ok := lim.denied["app\x00u1"]; ok {
		t.Fatal("expired denial entry should be removed")
	}
	// 缓存达到上限时应清理并保持有界。
	lim2 := NewRateLimiter(nil)
	lim2.now = func() time.Time { return now }
	lim2.denied = make(map[string]deniedRateLimit, rateLimitDenyCacheMax)
	for i := 0; i < rateLimitDenyCacheMax; i++ {
		lim2.denied[fmt.Sprintf("k%d", i)] = deniedRateLimit{reason: "x", expire: now.Add(-time.Second)}
	}
	lim2.cacheDeny("app", "u2", "x", now)
	if len(lim2.denied) > rateLimitDenyCacheMax {
		t.Fatalf("deny cache size = %d, want <= %d", len(lim2.denied), rateLimitDenyCacheMax)
	}
}

func TestRateLimiterIndependentKeys(t *testing.T) {
	lim := NewRateLimiter(nil)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }
	ctx := context.Background()
	cfg := imapi.RateLimitConfig{PerMinute: 1, PerDay: 10}

	if ok, _ := lim.Allow(ctx, "app1", "u1", cfg); !ok {
		t.Fatal("app1/u1 首次应允许")
	}
	if ok, _ := lim.Allow(ctx, "app1", "u1", cfg); ok {
		t.Fatal("app1/u1 第二次应被限流")
	}
	// 不同 uid 互不影响。
	if ok, _ := lim.Allow(ctx, "app1", "u2", cfg); !ok {
		t.Error("app1/u2 应独立计数")
	}
	// 不同 appID 互不影响。
	if ok, _ := lim.Allow(ctx, "app2", "u1", cfg); !ok {
		t.Error("app2/u1 应独立计数")
	}
}

func TestMemoryRateLimiter(t *testing.T) {
	m := &memoryRateLimiter{windows: make(map[string]*rateWindow)}
	base := time.Unix(1000, 0)
	cfg := imapi.RateLimitConfig{PerMinute: 2, PerDay: 3}

	if ok, msg := m.allow("app", "u1", cfg, base); !ok || msg != "" {
		t.Fatalf("第 1 次应允许: ok=%v msg=%q", ok, msg)
	}
	if ok, msg := m.allow("app", "u1", cfg, base); !ok || msg != "" {
		t.Fatalf("第 2 次应允许: ok=%v msg=%q", ok, msg)
	}
	// 同一时刻第 3 次触发每分钟限流。
	if ok, msg := m.allow("app", "u1", cfg, base); ok || msg != "发送太频繁，请稍后" {
		t.Fatalf("第 3 次应触发每分钟限流: ok=%v msg=%q", ok, msg)
	}

	// 61 秒后分钟窗口清空，但每日计数为 2 < 3，应允许并达到每日上限 3。
	if ok, msg := m.allow("app", "u1", cfg, base.Add(61*time.Second)); !ok || msg != "" {
		t.Fatalf("分钟窗口过期后应允许: ok=%v msg=%q", ok, msg)
	}
	// 再过 61 秒，分钟窗口空但每日已满。
	if ok, msg := m.allow("app", "u1", cfg, base.Add(122*time.Second)); ok || msg != "已达每日发送上限" {
		t.Fatalf("应触发每日限流: ok=%v msg=%q", ok, msg)
	}

	// 超过 24 小时后每日窗口清空。
	if ok, msg := m.allow("app", "u1", cfg, base.Add(86401*time.Second)); !ok || msg != "" {
		t.Fatalf("每日窗口过期后应允许: ok=%v msg=%q", ok, msg)
	}
}

func TestMemoryRateLimiterZeroUnlimited(t *testing.T) {
	m := &memoryRateLimiter{windows: make(map[string]*rateWindow)}
	now := time.Unix(2000, 0)
	cfg := imapi.RateLimitConfig{}
	for i := 0; i < 10; i++ {
		if ok, msg := m.allow("app", "u1", cfg, now); !ok || msg != "" {
			t.Fatalf("0 配置应不限制: ok=%v msg=%q", ok, msg)
		}
	}
}

func TestPruneTimestamps(t *testing.T) {
	got := pruneTimestamps([]int64{1, 2, 3, 4}, 2)
	want := []int64{3, 4}
	if len(got) != len(want) {
		t.Fatalf("pruneTimestamps = %v, 期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pruneTimestamps[%d] = %d, 期望 %d", i, got[i], want[i])
		}
	}

	// 等于 cutoff 的时间戳应被裁剪（保留 > cutoff）。
	if got := pruneTimestamps([]int64{5}, 5); len(got) != 0 {
		t.Errorf("等于 cutoff 应被裁剪, 实际 %v", got)
	}
	if got := pruneTimestamps([]int64{5}, 4); len(got) != 1 || got[0] != 5 {
		t.Errorf("大于 cutoff 应保留, 实际 %v", got)
	}
	if got := pruneTimestamps([]int64{1, 2, 3}, 3); len(got) != 0 {
		t.Errorf("全部过期应返回空, 实际 %v", got)
	}
	if got := pruneTimestamps(nil, 10); len(got) != 0 {
		t.Errorf("nil 输入应返回空, 实际 %v", got)
	}
	if got := pruneTimestamps([]int64{}, 10); len(got) != 0 {
		t.Errorf("空输入应返回空, 实际 %v", got)
	}
}
