package im

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func TestRateLimiterMongoSharedAcrossNodes(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	limiterA := NewRateLimiter(env.store)
	limiterB := NewRateLimiter(env.store)
	cfg := imapi.RateLimitConfig{PerMinute: 2, PerDay: 100}

	if ok, msg := limiterA.Allow(ctx, testAppID, "u1", cfg); !ok || msg != "" {
		t.Fatalf("first send should be allowed: ok=%v msg=%q", ok, msg)
	}
	if ok, msg := limiterB.Allow(ctx, testAppID, "u1", cfg); !ok || msg != "" {
		t.Fatalf("second send from other node should be allowed: ok=%v msg=%q", ok, msg)
	}
	if ok, msg := limiterB.Allow(ctx, testAppID, "u1", cfg); ok || !strings.Contains(msg, "频繁") {
		t.Fatalf("third send should be rejected by shared counter: ok=%v msg=%q", ok, msg)
	}
	if ok, _ := limiterA.Allow(ctx, testAppID, "u2", cfg); !ok {
		t.Fatalf("other uid should not be limited")
	}
	dayCfg := imapi.RateLimitConfig{PerMinute: 0, PerDay: 1}
	if ok, _ := limiterA.Allow(ctx, testAppID, "u3", dayCfg); !ok {
		t.Fatalf("first daily send should be allowed")
	}
	if ok, msg := limiterB.Allow(ctx, testAppID, "u3", dayCfg); ok || !strings.Contains(msg, "每日") {
		t.Fatalf("second daily send should be rejected: ok=%v msg=%q", ok, msg)
	}
	if ok, _ := limiterA.Allow(ctx, testAppID, "u4", imapi.RateLimitConfig{}); !ok {
		t.Fatalf("zero config should allow")
	}
}

func TestRateLimiterMongoConcurrent(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	limiter := NewRateLimiter(env.store)
	cfg := imapi.RateLimitConfig{PerMinute: 5, PerDay: 100}
	const workers = 30
	var allowed atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if ok, _ := limiter.Allow(context.Background(), testAppID, "hot", cfg); ok {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := allowed.Load(); got != 5 {
		t.Fatalf("allowed = %d, want exactly 5", got)
	}
}

func TestRateLimiterMongoWindowReset(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	limiter := NewRateLimiter(env.store)
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	limiter.now = func() time.Time { return now }
	cfg := imapi.RateLimitConfig{PerMinute: 2, PerDay: 3}
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if ok, _ := limiter.Allow(ctx, testAppID, "u", cfg); !ok {
			t.Fatalf("send %d should be allowed", i)
		}
	}
	now = now.Add(61 * time.Second)
	if ok, _ := limiter.Allow(ctx, testAppID, "u", cfg); !ok {
		t.Fatalf("send after minute reset should be allowed")
	}
	if ok, msg := limiter.Allow(ctx, testAppID, "u", cfg); ok || !strings.Contains(msg, "每日") {
		t.Fatalf("day limit should reject: ok=%v msg=%q", ok, msg)
	}
	now = now.Add(24 * time.Hour)
	if ok, _ := limiter.Allow(ctx, testAppID, "u", cfg); !ok {
		t.Fatalf("send after day reset should be allowed")
	}
}

func TestLoginGuardMongoSharedAcrossNodes(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	guardA := NewLoginGuard(env.store)
	guardB := NewLoginGuard(env.store)
	guardA.now = func() time.Time { return now }
	guardB.now = func() time.Time { return now }

	for i := 0; i < loginGuardMaxFailures; i++ {
		if i%2 == 0 {
			guardA.Failure(ctx, "admin:user:admin")
		} else {
			guardB.Failure(ctx, "admin:user:admin")
		}
	}
	if !guardA.Blocked(ctx, "admin:user:admin") || !guardB.Blocked(ctx, "admin:user:admin") {
		t.Fatalf("both nodes should be blocked after %d shared failures", loginGuardMaxFailures)
	}
	if guardA.Blocked(ctx, "admin:user:other") {
		t.Fatalf("unrelated key should not be blocked")
	}
	guardB.Reset(ctx, "admin:user:admin")
	if guardA.Blocked(ctx, "admin:user:admin") {
		t.Fatalf("reset should unblock all nodes")
	}
	for i := 0; i < loginGuardMaxFailures; i++ {
		guardA.Failure(ctx, "admin:user:admin")
	}
	if !guardB.Blocked(ctx, "admin:user:admin") {
		t.Fatalf("should be blocked again")
	}
	now = now.Add(loginGuardWindow + time.Second)
	if guardB.Blocked(ctx, "admin:user:admin") {
		t.Fatalf("lock should expire after window")
	}
}

func TestRateLimitStoreLocalPropagation(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	env.rateCfg.ttl = 50 * time.Millisecond
	other := NewRateLimitStore(env.store)
	other.ttl = 50 * time.Millisecond

	cfg, err := env.rateCfg.Get(ctx, testAppID)
	if err != nil || cfg.PerMinute != 30 || cfg.PerDay != 500 {
		t.Fatalf("default config: %+v err=%v", cfg, err)
	}
	if err := env.rateCfg.Update(ctx, testAppID, imapi.RateLimitConfig{PerMinute: 7, PerDay: 70}); err != nil {
		t.Fatalf("update: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	got, err := other.Get(ctx, testAppID)
	if err != nil || got.PerMinute != 7 || got.PerDay != 70 {
		t.Fatalf("other store did not refresh: %+v err=%v", got, err)
	}
	if _, err := other.Get(ctx, "missing-app"); err == nil {
		t.Fatalf("expected error for missing app")
	}
}

func TestGuardsFallbackWhenMongoUnavailable(t *testing.T) {
	ctx := context.Background()
	client, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:1/?serverSelectionTimeoutMS=50"))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	store := newStore(client, "unreachable")

	callCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	limiter := NewRateLimiter(store)
	cfg := imapi.RateLimitConfig{PerMinute: 1, PerDay: 10}
	if ok, _ := limiter.Allow(callCtx, testAppID, "u", cfg); !ok {
		t.Fatalf("first send should be allowed via memory fallback")
	}
	if ok, msg := limiter.Allow(callCtx, testAppID, "u", cfg); ok || !strings.Contains(msg, "频繁") {
		t.Fatalf("memory fallback should reject second send: ok=%v msg=%q", ok, msg)
	}

	guard := NewLoginGuard(store)
	for i := 0; i < loginGuardMaxFailures; i++ {
		guard.Failure(callCtx, "fallback-key")
	}
	if !guard.Blocked(callCtx, "fallback-key") {
		t.Fatalf("memory fallback should block after failures")
	}
}
