package im

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	loginGuardMaxFailures = 5
	loginGuardWindow      = 15 * time.Minute
)

type loginGuardEntry struct {
	failures    int
	firstAt     time.Time
	lockedUntil time.Time
}

// LoginGuard 提供管理端登录与服务端鉴权失败限流。
// 配置 MongoDB 时跨节点共享失败计数（TTL 自动清理），异常时降级到进程内存储。
type LoginGuard struct {
	mu          sync.Mutex
	entries     map[string]*loginGuardEntry
	maxFailures int
	window      time.Duration
	store       *Store
	now         func() time.Time
	lastCleanup time.Time
}

// NewLoginGuard 创建失败限流器。
func NewLoginGuard(store *Store) *LoginGuard {
	return &LoginGuard{
		entries:     make(map[string]*loginGuardEntry),
		maxFailures: loginGuardMaxFailures,
		window:      loginGuardWindow,
		store:       store,
		now:         func() time.Time { return time.Now().UTC() },
	}
}

// Blocked 判断指定维度是否已被锁定。
// MongoDB 异常时记录告警并降级到进程内计数，避免完全 fail-open。
func (g *LoginGuard) Blocked(ctx context.Context, key string) bool {
	if g == nil {
		return false
	}
	if g.store != nil {
		blocked, err := g.blockedMongo(ctx, key)
		if err == nil && blocked {
			return true
		}
		if err != nil {
			slog.Warn("im login guard mongo blocked check failed, fallback to memory", "error", err)
		}
		// 即使 MongoDB 正常返回未锁定，也检查降级期间写入的内存记录。
	}
	return g.blockedMemory(key)
}

func (g *LoginGuard) blockedMemory(key string) bool {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanupLocked(now)
	e := g.entries[key]
	if e == nil {
		return false
	}
	if now.After(e.lockedUntil) && now.Sub(e.firstAt) > g.window {
		delete(g.entries, key)
		return false
	}
	return now.Before(e.lockedUntil)
}

func (g *LoginGuard) blockedMongo(ctx context.Context, key string) (bool, error) {
	now := g.now()
	err := g.store.loginGuards.FindOne(ctx, bson.M{
		"_id":          key,
		"locked_until": bson.M{"$gt": now},
	}).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Failure 记录一次失败；达到阈值后锁定一个窗口期。
// MongoDB 正常时使用单文档 pipeline 原子更新；失败时降级记录到内存。
func (g *LoginGuard) Failure(ctx context.Context, key string) {
	if g == nil {
		return
	}
	if g.store != nil {
		if err := g.failureMongo(ctx, key); err == nil {
			return
		} else {
			slog.Warn("im login guard mongo failure record failed, fallback to memory", "error", err)
		}
	}
	g.failureMemory(key)
}

func (g *LoginGuard) failureMongo(ctx context.Context, key string) error {
	now := g.now()
	cutoff := now.Add(-g.window)
	lockedUntil := now.Add(g.window)
	expireAt := now.Add(2 * g.window)

	pipeline := mongo.Pipeline{
		{{Key: "$set", Value: bson.D{
			{Key: "window_start", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$lte", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$window_start", time.Time{}}}}, cutoff}}},
				now,
				"$window_start",
			}}}},
			{Key: "failures", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$lte", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$window_start", time.Time{}}}}, cutoff}}},
				int64(0),
				bson.D{{Key: "$ifNull", Value: bson.A{"$failures", int64(0)}}},
			}}}},
			{Key: "locked_until", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$lte", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$window_start", time.Time{}}}}, cutoff}}},
				time.Time{},
				bson.D{{Key: "$ifNull", Value: bson.A{"$locked_until", time.Time{}}}},
			}}}},
		}}},
		{{Key: "$set", Value: bson.D{
			{Key: "failures", Value: bson.D{{Key: "$add", Value: bson.A{"$failures", int64(1)}}}},
			{Key: "locked_until", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$gte", Value: bson.A{bson.D{{Key: "$add", Value: bson.A{"$failures", int64(1)}}}, int64(g.maxFailures)}}},
				lockedUntil,
				"$locked_until",
			}}}},
			{Key: "expires_at", Value: expireAt},
		}}},
	}
	_, err := g.store.loginGuards.UpdateOne(ctx,
		bson.M{"_id": key},
		pipeline,
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && mongo.IsDuplicateKeyError(err) {
		_, err = g.store.loginGuards.UpdateOne(ctx,
			bson.M{"_id": key},
			pipeline,
			options.UpdateOne(),
		)
	}
	return err
}

func (g *LoginGuard) failureMemory(key string) {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanupLocked(now)
	e := g.entries[key]
	if e == nil {
		e = &loginGuardEntry{firstAt: now}
		g.entries[key] = e
	}
	if now.Sub(e.firstAt) > g.window {
		e.failures = 0
		e.firstAt = now
		e.lockedUntil = time.Time{}
	}
	e.failures++
	if e.failures >= g.maxFailures {
		e.lockedUntil = now.Add(g.window)
	}
}

// Reset 清除指定维度的失败计数（登录成功后调用）。
func (g *LoginGuard) Reset(ctx context.Context, key string) {
	if g == nil {
		return
	}
	if g.store != nil {
		if _, err := g.store.loginGuards.DeleteOne(ctx, bson.M{"_id": key}); err != nil {
			slog.Warn("im login guard mongo reset failed", "error", err)
		}
	}
	g.mu.Lock()
	delete(g.entries, key)
	g.mu.Unlock()
}

// cleanupLocked 惰性清理过期内存条目，避免降级期间条目持续增长。
func (g *LoginGuard) cleanupLocked(now time.Time) {
	if !g.lastCleanup.IsZero() && now.Sub(g.lastCleanup) < g.window {
		return
	}
	g.lastCleanup = now
	for k, e := range g.entries {
		if now.After(e.lockedUntil) && now.Sub(e.firstAt) > g.window {
			delete(g.entries, k)
		}
	}
}
