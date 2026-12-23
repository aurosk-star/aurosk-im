package migrate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// ---------- 最小 fake SQL driver，用于覆盖 PGSource 的查询与扫描逻辑 ----------

type fakePGResult struct {
	cols []string
	rows [][]driver.Value
	err  error // 查询阶段错误
	iter error // 遍历 rows 后返回的错误（模拟 rows.Err）
}

type fakePGDriver struct {
	data map[string]*fakePGResult
}

type fakePGConn struct {
	data map[string]*fakePGResult
}

type fakePGRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
	iter error
}

var (
	fakePGMu       sync.Mutex
	fakePGRegistry = map[string]*fakePGDriver{}
)

func init() {
	sql.Register("aurosk_fake_pg", fakePGDriverOpener{})
}

type fakePGDriverOpener struct{}

func (fakePGDriverOpener) Open(name string) (driver.Conn, error) {
	fakePGMu.Lock()
	d := fakePGRegistry[name]
	fakePGMu.Unlock()
	if d == nil {
		return nil, fmt.Errorf("fake pg dsn not registered: %s", name)
	}
	return &fakePGConn{data: d.data}, nil
}

func registerFakePG(t *testing.T, data map[string]*fakePGResult) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("dsn-%d", time.Now().UnixNano())
	fakePGMu.Lock()
	fakePGRegistry[dsn] = &fakePGDriver{data: data}
	fakePGMu.Unlock()
	db, err := sql.Open("aurosk_fake_pg", dsn)
	if err != nil {
		t.Fatalf("open fake pg: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (c *fakePGConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare not supported")
}
func (c *fakePGConn) Close() error              { return nil }
func (c *fakePGConn) Begin() (driver.Tx, error) { return nil, errors.New("tx not supported") }
func (c *fakePGConn) Ping(context.Context) error {
	return nil
}

func (c *fakePGConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	for key, res := range c.data {
		if strings.Contains(query, key) {
			if res.err != nil {
				return nil, res.err
			}
			rows := res.rows
			// 模拟 keyset 分页：WHERE id > $1 ORDER BY id LIMIT $2。
			if strings.Contains(query, "WHERE id >") && len(args) >= 2 {
				lastID, _ := args[0].Value.(int64)
				limit, _ := args[1].Value.(int64)
				filtered := make([][]driver.Value, 0, len(rows))
				for _, row := range rows {
					id, _ := row[0].(int64)
					if id > lastID {
						filtered = append(filtered, row)
						if limit > 0 && int64(len(filtered)) >= limit {
							break
						}
					}
				}
				rows = filtered
			}
			return &fakePGRows{cols: res.cols, rows: rows, iter: res.iter}, nil
		}
	}
	return nil, fmt.Errorf("unexpected query: %s", query)
}

func (r *fakePGRows) Columns() []string { return r.cols }
func (r *fakePGRows) Close() error      { return nil }
func (r *fakePGRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		if r.iter != nil {
			return r.iter
		}
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestPGSourceLoadAll(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	data := map[string]*fakePGResult{
		"FROM users": {
			cols: []string{"id", "nickname", "avatar", "status", "created_at", "updated_at"},
			rows: [][]driver.Value{
				{int64(1), "alice", "https://a.png", "active", now, now},
				{int64(2), "bob", nil, "", now, now},
			},
		},
		"FROM conversations": {
			cols: []string{"id", "user_a_id", "user_b_id", "last_message", "last_message_at", "created_at", "updated_at"},
			rows: [][]driver.Value{
				{int64(10), int64(2), int64(1), "hi", now, now, now},
				{int64(11), int64(1), int64(3), nil, nil, now, now},
			},
		},
		"FROM messages": {
			cols: []string{"id", "conversation_id", "sender_id", "seq", "type", "content", "media_url", "media_meta", "read_at", "recalled_at", "created_at"},
			rows: [][]driver.Value{
				{int64(100), int64(10), int64(1), int64(1), "text", "hello", nil, nil, nil, nil, now},
				{int64(101), int64(10), int64(2), int64(2), "image", "", "https://a.png", []byte(`{"w":100}`), now, now, now},
			},
		},
		"FROM blocks": {
			cols: []string{"id", "blocker_id", "blocked_id", "created_at"},
			rows: [][]driver.Value{
				{int64(1), int64(1), int64(2), now},
			},
		},
	}
	db := registerFakePG(t, data)
	src := NewPGSource(db)
	ctx := context.Background()

	users, err := src.LoadUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("load users: %+v err=%v", users, err)
	}
	if users[0].Nickname != "alice" || users[0].Avatar != "https://a.png" || users[1].Avatar != "" {
		t.Fatalf("unexpected users: %+v", users)
	}
	convs, err := src.LoadConversations(ctx)
	if err != nil || len(convs) != 2 {
		t.Fatalf("load conversations: %+v err=%v", convs, err)
	}
	if convs[0].LastMessageAt == nil || convs[1].LastMessageAt != nil || convs[1].LastMessage != "" {
		t.Fatalf("unexpected conversations: %+v", convs)
	}
	msgs, err := src.LoadMessages(ctx)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("load messages: %+v err=%v", msgs, err)
	}
	if msgs[0].MediaMeta != nil || msgs[0].ReadAt != nil || msgs[0].RecalledAt != nil {
		t.Fatalf("unexpected message 0: %+v", msgs[0])
	}
	if string(msgs[1].MediaMeta) != `{"w":100}` || msgs[1].ReadAt == nil || msgs[1].RecalledAt == nil || msgs[1].MediaURL != "https://a.png" {
		t.Fatalf("unexpected message 1: %+v", msgs[1])
	}
	var meta map[string]any
	if err := json.Unmarshal(msgs[1].MediaMeta, &meta); err != nil || meta["w"] != float64(100) {
		t.Fatalf("media meta json: %s err=%v", msgs[1].MediaMeta, err)
	}
	blocks, err := src.LoadBlocks(ctx)
	if err != nil || len(blocks) != 1 || blocks[0].BlockerID != 1 || blocks[0].BlockedID != 2 {
		t.Fatalf("load blocks: %+v err=%v", blocks, err)
	}
	// NewPGSource 不拥有连接，Close 不应关闭调用方的 db。
	if err := src.Close(); err != nil {
		t.Fatalf("close non-own source: %v", err)
	}
	if err := db.Ping(); err != nil {
		t.Fatalf("db should remain open: %v", err)
	}
	var nilSrc *PGSource
	if err := nilSrc.Close(); err != nil {
		t.Fatalf("nil source close: %v", err)
	}
}

func TestPGSourceStreamMessages(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	data := map[string]*fakePGResult{
		"FROM messages": {
			cols: []string{"id", "conversation_id", "sender_id", "seq", "type", "content", "media_url", "media_meta", "read_at", "recalled_at", "created_at"},
			rows: [][]driver.Value{
				{int64(100), int64(10), int64(1), int64(1), "text", "m1", nil, nil, nil, nil, now},
				{int64(101), int64(10), int64(2), int64(2), "image", "", "https://a.png", []byte(`{"w":1}`), now, nil, now},
				{int64(102), int64(10), int64(1), int64(3), "text", "m3", nil, nil, nil, nil, now},
				{int64(103), int64(10), int64(2), int64(4), "text", "m4", nil, nil, nil, nil, now},
				{int64(104), int64(10), int64(1), int64(5), "text", "m5", nil, nil, nil, nil, now},
			},
		},
	}
	db := registerFakePG(t, data)
	src := NewPGSource(db)

	var batches [][]int64
	var all []MessageRow
	err := src.StreamMessages(context.Background(), 2, func(batch []MessageRow) error {
		ids := make([]int64, 0, len(batch))
		for _, m := range batch {
			ids = append(ids, m.ID)
		}
		batches = append(batches, ids)
		all = append(all, batch...)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamMessages: %v", err)
	}
	if len(batches) != 3 || len(batches[0]) != 2 || len(batches[1]) != 2 || len(batches[2]) != 1 {
		t.Fatalf("unexpected batches: %v", batches)
	}
	if len(all) != 5 || all[0].ID != 100 || all[4].ID != 104 {
		t.Fatalf("unexpected streamed messages: %+v", all)
	}
	if string(all[1].MediaMeta) != `{"w":1}` || all[1].ReadAt == nil || all[1].MediaURL != "https://a.png" {
		t.Fatalf("unexpected streamed message fields: %+v", all[1])
	}

	// 回调错误应中止并返回。
	sentinel := errors.New("stop")
	calls := 0
	if err := src.StreamMessages(context.Background(), 2, func(batch []MessageRow) error {
		calls++
		return sentinel
	}); !errors.Is(err, sentinel) || calls != 1 {
		t.Fatalf("callback error not propagated: err=%v calls=%d", err, calls)
	}

	// 查询错误。
	errData := map[string]*fakePGResult{
		"FROM messages": {err: errors.New("query boom")},
	}
	errDB := registerFakePG(t, errData)
	if err := NewPGSource(errDB).StreamMessages(context.Background(), 0, func([]MessageRow) error { return nil }); err == nil || !strings.Contains(err.Error(), "query boom") {
		t.Fatalf("expected query error, got %v", err)
	}
}

func TestPGSourceErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	// 查询错误。
	db := registerFakePG(t, map[string]*fakePGResult{
		"FROM users":         {err: errors.New("boom")},
		"FROM conversations": {err: errors.New("boom")},
		"FROM messages":      {err: errors.New("boom")},
		"FROM blocks":        {err: errors.New("boom")},
	})
	src := NewPGSource(db)
	if _, err := src.LoadUsers(ctx); err == nil {
		t.Fatalf("expected users query error")
	}
	if _, err := src.LoadConversations(ctx); err == nil {
		t.Fatalf("expected conversations query error")
	}
	if _, err := src.LoadMessages(ctx); err == nil {
		t.Fatalf("expected messages query error")
	}
	if _, err := src.LoadBlocks(ctx); err == nil {
		t.Fatalf("expected blocks query error")
	}

	// 扫描错误。
	db2 := registerFakePG(t, map[string]*fakePGResult{
		"FROM users": {
			cols: []string{"id", "nickname", "avatar", "status", "created_at", "updated_at"},
			rows: [][]driver.Value{{"not-an-int", "x", nil, "", now, now}},
		},
		"FROM conversations": {
			cols: []string{"id", "user_a_id", "user_b_id", "last_message", "last_message_at", "created_at", "updated_at"},
			rows: [][]driver.Value{{"bad", int64(1), int64(2), "", nil, now, now}},
		},
		"FROM messages": {
			cols: []string{"id", "conversation_id", "sender_id", "seq", "type", "content", "media_url", "media_meta", "read_at", "recalled_at", "created_at"},
			rows: [][]driver.Value{{"bad", int64(1), int64(1), int64(1), "text", "x", nil, nil, nil, nil, now}},
		},
		"FROM blocks": {
			cols: []string{"id", "blocker_id", "blocked_id", "created_at"},
			rows: [][]driver.Value{{"bad", int64(1), int64(2), now}},
		},
	})
	src2 := NewPGSource(db2)
	if _, err := src2.LoadUsers(ctx); err == nil {
		t.Fatalf("expected users scan error")
	}
	if _, err := src2.LoadConversations(ctx); err == nil {
		t.Fatalf("expected conversations scan error")
	}
	if _, err := src2.LoadMessages(ctx); err == nil {
		t.Fatalf("expected messages scan error")
	}
	if _, err := src2.LoadBlocks(ctx); err == nil {
		t.Fatalf("expected blocks scan error")
	}

	// rows.Err 遍历错误。
	iterErr := errors.New("iter boom")
	db3 := registerFakePG(t, map[string]*fakePGResult{
		"FROM users":         {cols: []string{"id", "nickname", "avatar", "status", "created_at", "updated_at"}, rows: nil, iter: iterErr},
		"FROM conversations": {cols: []string{"id", "user_a_id", "user_b_id", "last_message", "last_message_at", "created_at", "updated_at"}, rows: nil, iter: iterErr},
		"FROM messages":      {cols: []string{"id", "conversation_id", "sender_id", "seq", "type", "content", "media_url", "media_meta", "read_at", "recalled_at", "created_at"}, rows: nil, iter: iterErr},
		"FROM blocks":        {cols: []string{"id", "blocker_id", "blocked_id", "created_at"}, rows: nil, iter: iterErr},
	})
	src3 := NewPGSource(db3)
	if _, err := src3.LoadUsers(ctx); err == nil {
		t.Fatalf("expected users iter error")
	}
	if _, err := src3.LoadConversations(ctx); err == nil {
		t.Fatalf("expected conversations iter error")
	}
	if _, err := src3.LoadMessages(ctx); err == nil {
		t.Fatalf("expected messages iter error")
	}
	if _, err := src3.LoadBlocks(ctx); err == nil {
		t.Fatalf("expected blocks iter error")
	}

	// OpenPGSource 非法 DSN 错误。
	if _, err := OpenPGSource(ctx, "postgres://%zz"); err == nil {
		t.Fatalf("expected invalid dsn error")
	}
}

func TestRedisMuteSource(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

	var nilSource *RedisMuteSource
	if rows, err := nilSource.LoadMutes(ctx, now); err != nil || rows != nil {
		t.Fatalf("nil source: %+v err=%v", rows, err)
	}
	empty := &RedisMuteSource{}
	if rows, err := empty.LoadMutes(ctx, now); err != nil || rows != nil {
		t.Fatalf("empty source: %+v err=%v", rows, err)
	}

	addr := os.Getenv("IM_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("IM_TEST_REDIS_ADDR not set; skipping RedisMuteSource integration test")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr, DB: 8})
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Skipf("redis not reachable: %v", err)
	}
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Fatalf("flush db: %v", err)
	}
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background()).Err()
		_ = rdb.Close()
	})

	if err := rdb.Set(ctx, "mute:user:123", "1", time.Hour).Err(); err != nil {
		t.Fatalf("set mute key: %v", err)
	}
	// 无过期时间的键跳过。
	if err := rdb.Set(ctx, "mute:user:456", "1", 0).Err(); err != nil {
		t.Fatalf("set persistent key: %v", err)
	}
	// 空前缀键跳过。
	if err := rdb.Set(ctx, "mute:user:", "1", time.Hour).Err(); err != nil {
		t.Fatalf("set empty uid key: %v", err)
	}
	src := &RedisMuteSource{Client: rdb}
	rows, err := src.LoadMutes(ctx, now)
	if err != nil || len(rows) != 1 {
		t.Fatalf("load mutes: %+v err=%v", rows, err)
	}
	if rows[0].UID != "123" || rows[0].Reason != "migrated" {
		t.Fatalf("unexpected mute row: %+v", rows[0])
	}
	if d := rows[0].MutedUntil.Sub(now); d < 59*time.Minute || d > time.Hour {
		t.Fatalf("unexpected muted_until: %v", rows[0].MutedUntil)
	}

	// 自定义前缀。
	if err := rdb.Set(ctx, "ban:user:789", "1", time.Hour).Err(); err != nil {
		t.Fatalf("set custom prefix key: %v", err)
	}
	custom := &RedisMuteSource{Client: rdb, Prefix: "ban:user:"}
	rows, err = custom.LoadMutes(ctx, now)
	if err != nil || len(rows) != 1 || rows[0].UID != "789" {
		t.Fatalf("custom prefix load: %+v err=%v", rows, err)
	}

	// Redis 不可用返回错误。
	bad := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 50 * time.Millisecond, MaxRetries: -1})
	defer bad.Close()
	if _, err := (&RedisMuteSource{Client: bad}).LoadMutes(ctx, now); err == nil {
		t.Fatalf("expected scan error when redis unavailable")
	}
}
