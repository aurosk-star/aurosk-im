package im

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

// DefaultRateLimitConfig 是默认聊天限流配置。
var DefaultRateLimitConfig = imapi.RateLimitConfig{PerMinute: 30, PerDay: 500}

const rateLimitCacheTTL = 2 * time.Second

// RateLimitStore 负责按 app_id 读取/更新限流配置并做本地短缓存。
type RateLimitStore struct {
	store *Store
	mu    sync.Mutex
	cache map[string]cachedRateLimit
	ttl   time.Duration
	now   func() time.Time
}

type cachedRateLimit struct {
	cfg    imapi.RateLimitConfig
	expire time.Time
}

// NewRateLimitStore 创建限流配置存储。
func NewRateLimitStore(store *Store) *RateLimitStore {
	return &RateLimitStore{
		store: store,
		cache: make(map[string]cachedRateLimit),
		ttl:   rateLimitCacheTTL,
		now:   func() time.Time { return time.Now() },
	}
}

// Get 读取应用的限流配置，优先本地缓存，其次 MongoDB。
// 其他节点修改配置后，最多在本地缓存 TTL + Store 应用缓存 TTL 内生效。
func (r *RateLimitStore) Get(ctx context.Context, appID string) (imapi.RateLimitConfig, error) {
	now := r.now()
	r.mu.Lock()
	if entry, ok := r.cache[appID]; ok && now.Before(entry.expire) {
		r.mu.Unlock()
		return entry.cfg, nil
	}
	r.mu.Unlock()

	app, err := r.store.GetApp(ctx, appID)
	if err != nil {
		return imapi.RateLimitConfig{}, err
	}
	cfg := DefaultRateLimitConfig
	if app.RateLimit != nil {
		cfg = *app.RateLimit
	}
	r.setCache(appID, cfg)
	return cfg, nil
}

// Update 持久化配置并刷新当前节点本地缓存。
func (r *RateLimitStore) Update(ctx context.Context, appID string, cfg imapi.RateLimitConfig) error {
	if err := r.store.UpdateRateLimit(ctx, appID, cfg); err != nil {
		return err
	}
	r.setCache(appID, cfg)
	return nil
}

func (r *RateLimitStore) setCache(appID string, cfg imapi.RateLimitConfig) {
	r.mu.Lock()
	r.cache[appID] = cachedRateLimit{cfg: cfg, expire: r.now().Add(r.ttl)}
	r.mu.Unlock()
}

// RateLimiter 统一限流执行器：配置 MongoDB 时使用跨节点原子计数，否则使用进程内滑动窗口。
type RateLimiter struct {
	store *Store
	mem   *memoryRateLimiter
	now   func() time.Time

	denyMu sync.Mutex
	denied map[string]deniedRateLimit
}

type deniedRateLimit struct {
	reason string
	expire time.Time
}

const (
	rateLimitDenyCacheTTL = time.Second
	rateLimitDenyCacheMax = 100000
)

// NewRateLimiter 创建限流执行器。
func NewRateLimiter(store *Store) *RateLimiter {
	return &RateLimiter{
		store:  store,
		mem:    &memoryRateLimiter{windows: make(map[string]*rateWindow)},
		now:    func() time.Time { return time.Now() },
		denied: make(map[string]deniedRateLimit),
	}
}

// Allow 检查并记录一次发送；返回是否允许以及拒绝原因。
func (l *RateLimiter) Allow(ctx context.Context, appID, uid string, cfg imapi.RateLimitConfig) (bool, string) {
	if cfg.PerMinute <= 0 && cfg.PerDay <= 0 {
		return true, ""
	}
	now := l.now()
	// 已被拒绝的请求在极短窗口内直接拒绝，避免热点用户刷请求时反复打 MongoDB。
	if reason, ok := l.cachedDeny(appID, uid, now); ok {
		return false, reason
	}
	if l.store != nil {
		allowed, msg, err := l.allowMongo(ctx, appID, uid, cfg)
		if err == nil {
			if !allowed {
				l.cacheDeny(appID, uid, msg, now)
			}
			return allowed, msg
		}
		slog.Warn("im rate limiter mongo failed, falling back to memory", "error", err)
	}
	return l.mem.allow(appID, uid, cfg, now)
}

func (l *RateLimiter) cachedDeny(appID, uid string, now time.Time) (string, bool) {
	l.denyMu.Lock()
	defer l.denyMu.Unlock()
	if len(l.denied) == 0 {
		return "", false
	}
	key := appID + "\x00" + uid
	entry, ok := l.denied[key]
	if !ok {
		return "", false
	}
	if !now.Before(entry.expire) {
		delete(l.denied, key)
		return "", false
	}
	return entry.reason, true
}

func (l *RateLimiter) cacheDeny(appID, uid, reason string, now time.Time) {
	l.denyMu.Lock()
	defer l.denyMu.Unlock()
	if l.denied == nil {
		l.denied = make(map[string]deniedRateLimit)
	}
	if len(l.denied) >= rateLimitDenyCacheMax {
		for k, v := range l.denied {
			if !now.Before(v.expire) {
				delete(l.denied, k)
			}
		}
		if len(l.denied) >= rateLimitDenyCacheMax {
			l.denied = make(map[string]deniedRateLimit)
		}
	}
	l.denied[appID+"\x00"+uid] = deniedRateLimit{reason: reason, expire: now.Add(rateLimitDenyCacheTTL)}
}

// allowMongo 通过单文档 aggregation pipeline 原子完成窗口重置、限额判断与计数累加。
// 单文档更新在 MongoDB 中天然串行，因此多个 IM 节点并发请求不会超发。
func (l *RateLimiter) allowMongo(ctx context.Context, appID, uid string, cfg imapi.RateLimitConfig) (bool, string, error) {
	now := l.now().UTC()
	minuteBucket := now.Unix() / 60
	dayBucket := now.Unix() / 86400
	key := appID + ":" + uid
	expireAt := now.Add(48 * time.Hour)

	allowMinute := bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "$lte", Value: bson.A{int64(cfg.PerMinute), int64(0)}}},
		bson.D{{Key: "$lt", Value: bson.A{"$minute_count", int64(cfg.PerMinute)}}},
	}}}
	allowDay := bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "$lte", Value: bson.A{int64(cfg.PerDay), int64(0)}}},
		bson.D{{Key: "$lt", Value: bson.A{"$day_count", int64(cfg.PerDay)}}},
	}}}

	pipeline := mongo.Pipeline{
		{{Key: "$set", Value: bson.D{
			{Key: "minute_count", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$minute_bucket", int64(-1)}}}, minuteBucket}}},
				bson.D{{Key: "$ifNull", Value: bson.A{"$minute_count", int64(0)}}},
				int64(0),
			}}}},
			{Key: "minute_bucket", Value: minuteBucket},
			{Key: "day_count", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$day_bucket", int64(-1)}}}, dayBucket}}},
				bson.D{{Key: "$ifNull", Value: bson.A{"$day_count", int64(0)}}},
				int64(0),
			}}}},
			{Key: "day_bucket", Value: dayBucket},
		}}},
		{{Key: "$set", Value: bson.D{
			{Key: "allowed", Value: bson.D{{Key: "$and", Value: bson.A{allowMinute, allowDay}}}},
		}}},
		{{Key: "$set", Value: bson.D{
			{Key: "minute_count", Value: bson.D{{Key: "$cond", Value: bson.A{
				"$allowed",
				bson.D{{Key: "$add", Value: bson.A{"$minute_count", int64(1)}}},
				"$minute_count",
			}}}},
			{Key: "day_count", Value: bson.D{{Key: "$cond", Value: bson.A{
				"$allowed",
				bson.D{{Key: "$add", Value: bson.A{"$day_count", int64(1)}}},
				"$day_count",
			}}}},
			{Key: "expires_at", Value: expireAt},
		}}},
	}

	var result struct {
		Allowed     bool  `bson:"allowed"`
		MinuteCount int64 `bson:"minute_count"`
		DayCount    int64 `bson:"day_count"`
	}
	err := l.store.rateCounters.FindOneAndUpdate(ctx,
		bson.M{"_id": key},
		pipeline,
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&result)
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			// 并发 upsert 首次插入冲突时重试一次，后续更新会命中已存在文档。
			err = l.store.rateCounters.FindOneAndUpdate(ctx,
				bson.M{"_id": key},
				pipeline,
				options.FindOneAndUpdate().SetReturnDocument(options.After),
			).Decode(&result)
		}
		if err != nil {
			return false, "", err
		}
	}
	if result.Allowed {
		return true, "", nil
	}
	if cfg.PerMinute > 0 && result.MinuteCount >= int64(cfg.PerMinute) {
		return false, "发送太频繁，请稍后", nil
	}
	return false, "已达每日发送上限", nil
}

const (
	memoryRateLimiterCleanupInterval = 60 // 秒
	memoryRateLimiterMaxWindows      = 200000
)

type memoryRateLimiter struct {
	mu          sync.Mutex
	windows     map[string]*rateWindow
	lastCleanup int64
}

type rateWindow struct {
	minute []int64
	day    []int64
}

func (m *memoryRateLimiter) cleanupLocked(nowTs int64) {
	m.lastCleanup = nowTs
	for k, w := range m.windows {
		w.minute = pruneTimestamps(w.minute, nowTs-60)
		w.day = pruneTimestamps(w.day, nowTs-86400)
		if len(w.minute) == 0 && len(w.day) == 0 {
			delete(m.windows, k)
		}
	}
}

func (m *memoryRateLimiter) allow(appID, uid string, cfg imapi.RateLimitConfig, now time.Time) (bool, string) {
	key := appID + "\x00" + uid
	ts := now.Unix()
	m.mu.Lock()
	defer m.mu.Unlock()
	if ts-m.lastCleanup >= memoryRateLimiterCleanupInterval || len(m.windows) >= memoryRateLimiterMaxWindows {
		m.cleanupLocked(ts)
	}
	w, ok := m.windows[key]
	if !ok {
		if len(m.windows) >= memoryRateLimiterMaxWindows {
			// 极端内存压力下淘汰一个任意窗口，保证窗口数量有上界。
			for k := range m.windows {
				delete(m.windows, k)
				break
			}
		}
		w = &rateWindow{}
		m.windows[key] = w
	}
	w.minute = pruneTimestamps(w.minute, ts-60)
	w.day = pruneTimestamps(w.day, ts-86400)
	if cfg.PerMinute > 0 && len(w.minute) >= cfg.PerMinute {
		return false, "发送太频繁，请稍后"
	}
	if cfg.PerDay > 0 && len(w.day) >= cfg.PerDay {
		return false, "已达每日发送上限"
	}
	w.minute = append(w.minute, ts)
	w.day = append(w.day, ts)
	return true, ""
}

func pruneTimestamps(list []int64, cutoff int64) []int64 {
	out := list[:0]
	for _, t := range list {
		if t > cutoff {
			out = append(out, t)
		}
	}
	return out
}
