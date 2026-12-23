// Package migrate 实现主库 PostgreSQL 到 IM MongoDB 的数据迁移。
package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// 目标集合名称。
const (
	collUsers         = "users"
	collConversations = "conversations"
	collMessages      = "messages"
	collBlocks        = "blocks"
	collMutes         = "mutes"
	collEvents        = "events"
	collCounters      = "counters"
)

// 计数器名称。
const (
	counterConversation = "conversation"
	counterMessage      = "message"
	counterEvent        = "event"
)

// 目标集合文档结构（与 internal/im/models.go 保持一致，但不直接依赖该包）。

type userDoc struct {
	ID        string    `bson:"_id"`
	AppID     string    `bson:"app_id"`
	UID       string    `bson:"uid"`
	Nickname  string    `bson:"nickname"`
	Avatar    string    `bson:"avatar"`
	Status    string    `bson:"status"`
	CreatedAt time.Time `bson:"created_at"`
	UpdatedAt time.Time `bson:"updated_at"`
}

type conversationDoc struct {
	ID               int64      `bson:"_id"`
	AppID            string     `bson:"app_id"`
	Type             string     `bson:"type,omitempty"`
	UserAUID         string     `bson:"user_a_uid"`
	UserBUID         string     `bson:"user_b_uid"`
	LastMessage      string     `bson:"last_message"`
	LastMessageAt    *time.Time `bson:"last_message_at,omitempty"`
	LastSeq          int64      `bson:"last_seq"`
	UserALastReadSeq int64      `bson:"user_a_last_read_seq"`
	UserBLastReadSeq int64      `bson:"user_b_last_read_seq"`
	UserAUnread      int        `bson:"user_a_unread"`
	UserBUnread      int        `bson:"user_b_unread"`
	CreatedAt        time.Time  `bson:"created_at"`
	UpdatedAt        time.Time  `bson:"updated_at"`
}

type messageDoc struct {
	ID             int64          `bson:"_id"`
	AppID          string         `bson:"app_id"`
	ConversationID int64          `bson:"conversation_id"`
	SenderUID      string         `bson:"sender_uid"`
	Seq            int64          `bson:"seq"`
	Type           string         `bson:"type"`
	Content        string         `bson:"content"`
	MediaURL       string         `bson:"media_url"`
	MediaMeta      map[string]any `bson:"media_meta,omitempty"`
	ReadAt         *time.Time     `bson:"read_at,omitempty"`
	RecalledAt     *time.Time     `bson:"recalled_at,omitempty"`
	CreatedAt      time.Time      `bson:"created_at"`
}

type blockDoc struct {
	ID         string    `bson:"_id"`
	AppID      string    `bson:"app_id"`
	BlockerUID string    `bson:"blocker_uid"`
	BlockedUID string    `bson:"blocked_uid"`
	CreatedAt  time.Time `bson:"created_at"`
}

type muteDoc struct {
	ID         string    `bson:"_id"`
	AppID      string    `bson:"app_id"`
	UID        string    `bson:"uid"`
	MutedUntil time.Time `bson:"muted_until"`
	Reason     string    `bson:"reason"`
	CreatedAt  time.Time `bson:"created_at"`
	UpdatedAt  time.Time `bson:"updated_at"`
}

type counterDoc struct {
	ID  string `bson:"_id"`
	Seq int64  `bson:"seq"`
}

// Options 是迁移参数。
type Options struct {
	PGDSN         string
	MongoURI      string
	MongoDatabase string
	AppID         string
	RedisAddr     string
	RedisPassword string
	RedisDB       int
	Now           func() time.Time
	VerifyOnly    bool
	// BatchSize 是流式写入/读取消息的批大小，默认 1000。
	BatchSize int
	// Source / MuteSource 可选，用于测试或调用方注入自定义数据源；
	// 为空时分别按 PGDSN 与 RedisAddr 构造。
	Source     Source
	MuteSource MuteSource
}

func (o *Options) applyDefaults() error {
	if strings.TrimSpace(o.MongoDatabase) == "" {
		o.MongoDatabase = "heart_im"
	}
	if strings.TrimSpace(o.AppID) == "" {
		o.AppID = "heart"
	}
	if strings.TrimSpace(o.MongoURI) == "" {
		return errors.New("mongo-uri 不能为空")
	}
	if o.BatchSize <= 0 {
		o.BatchSize = 1000
	}
	if o.Source == nil && strings.TrimSpace(o.PGDSN) == "" {
		return errors.New("pg-dsn 不能为空")
	}
	return nil
}

func (o *Options) currentTime() time.Time {
	if o.Now != nil {
		return o.Now().UTC()
	}
	return time.Now().UTC()
}

// VerifyError 表示迁移后校验存在差异。
type VerifyError struct {
	Diffs []string
}

func (e *VerifyError) Error() string {
	return "迁移校验失败:\n  - " + strings.Join(e.Diffs, "\n  - ")
}

// Report 是迁移执行报告。
type Report struct {
	AppID             string
	Database          string
	VerifyOnly        bool
	Users             int
	Conversations     int
	Messages          int
	Blocks            int
	Mutes             int
	MaxConversationID int64
	MaxMessageID      int64
	UnreadTotal       int
	Counters          map[string]int64
	Verified          bool
	Diffs             []string
	Duration          time.Duration
}

// String 输出中文迁移报告。
func (r *Report) String() string {
	if r == nil {
		return "IM 数据迁移报告: <nil>\n"
	}
	var b strings.Builder
	mode := "迁移"
	if r.VerifyOnly {
		mode = "仅校验（不写入）"
	}
	b.WriteString("IM 数据迁移报告\n")
	fmt.Fprintf(&b, "应用 ID: %s\n", r.AppID)
	fmt.Fprintf(&b, "目标数据库: %s\n", r.Database)
	fmt.Fprintf(&b, "执行模式: %s\n", mode)
	fmt.Fprintf(&b, "users: %d\n", r.Users)
	fmt.Fprintf(&b, "conversations: %d\n", r.Conversations)
	fmt.Fprintf(&b, "messages: %d\n", r.Messages)
	fmt.Fprintf(&b, "blocks: %d\n", r.Blocks)
	fmt.Fprintf(&b, "mutes: %d\n", r.Mutes)
	fmt.Fprintf(&b, "最大会话 ID: %d\n", r.MaxConversationID)
	fmt.Fprintf(&b, "最大消息 ID: %d\n", r.MaxMessageID)
	fmt.Fprintf(&b, "未读总数: %d\n", r.UnreadTotal)

	b.WriteString("计数器: ")
	if len(r.Counters) == 0 {
		b.WriteString("(无)\n")
	} else {
		keys := make([]string, 0, len(r.Counters))
		for k := range r.Counters {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, r.Counters[k]))
		}
		b.WriteString(strings.Join(parts, " "))
		b.WriteString("\n")
	}
	if r.Duration > 0 {
		fmt.Fprintf(&b, "耗时: %s\n", r.Duration.Round(time.Millisecond))
	}
	if r.Verified {
		b.WriteString("校验结果: 通过\n")
	} else {
		b.WriteString("校验结果: 失败\n")
	}
	if len(r.Diffs) > 0 {
		b.WriteString("差异明细:\n")
		for _, d := range r.Diffs {
			fmt.Fprintf(&b, "  - %s\n", d)
		}
	}
	return b.String()
}

// Run 执行完整的迁移流程：连接 MongoDB、读取源数据、幂等写入、推进计数器并校验。
func Run(ctx context.Context, opts Options) (*Report, error) {
	start := time.Now()
	if err := opts.applyDefaults(); err != nil {
		return nil, err
	}
	now := opts.currentTime()

	client, err := mongo.Connect(options.Client().ApplyURI(opts.MongoURI))
	if err != nil {
		return nil, fmt.Errorf("连接 MongoDB 失败: %w", err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("连接 MongoDB 失败（ping 校验未通过）: %w", err)
	}
	db := client.Database(opts.MongoDatabase)

	source := opts.Source
	if source == nil {
		pgSource, err := OpenPGSource(ctx, opts.PGDSN)
		if err != nil {
			return nil, err
		}
		defer pgSource.Close()
		source = pgSource
	}

	muteSource := opts.MuteSource
	if muteSource == nil && strings.TrimSpace(opts.RedisAddr) != "" {
		rdb := redis.NewClient(&redis.Options{
			Addr:     opts.RedisAddr,
			Password: opts.RedisPassword,
			DB:       opts.RedisDB,
		})
		defer rdb.Close()
		if err := rdb.Ping(ctx).Err(); err != nil {
			return nil, fmt.Errorf("连接 Redis 失败: %w", err)
		}
		muteSource = &RedisMuteSource{Client: rdb}
	}

	users, err := source.LoadUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取用户数据失败: %w", err)
	}
	conversations, err := source.LoadConversations(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取会话数据失败: %w", err)
	}
	blocks, err := source.LoadBlocks(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取拉黑数据失败: %w", err)
	}
	var mutes []MuteRow
	if muteSource != nil {
		mutes, err = muteSource.LoadMutes(ctx, now)
		if err != nil {
			return nil, fmt.Errorf("读取禁言数据失败: %w", err)
		}
	}

	userDocs := buildUserDocs(opts.AppID, users)
	blockDocs := buildBlockDocs(opts.AppID, blocks)
	muteDocs := buildMuteDocs(opts.AppID, mutes, now)
	tracker := newConvStatsTracker(conversations)

	report := &Report{
		AppID:         opts.AppID,
		Database:      opts.MongoDatabase,
		VerifyOnly:    opts.VerifyOnly,
		Users:         len(userDocs),
		Conversations: len(conversations),
		Blocks:        len(blockDocs),
		Mutes:         len(muteDocs),
	}

	if !opts.VerifyOnly {
		if err := ensureIndexes(ctx, db); err != nil {
			return nil, err
		}
		if err := bulkReplace(ctx, db.Collection(collUsers), userDocs, func(d userDoc) any { return d.ID }); err != nil {
			return nil, fmt.Errorf("写入 users 失败: %w", err)
		}
	}

	// 流式读取并分批写入消息，同时累计会话统计，避免一次性将全部消息载入内存。
	messagesColl := db.Collection(collMessages)
	handleMessageBatch := func(batch []MessageRow) error {
		for _, m := range batch {
			tracker.apply(m)
			report.Messages++
			if m.ID > report.MaxMessageID {
				report.MaxMessageID = m.ID
			}
		}
		if opts.VerifyOnly {
			return nil
		}
		docs, err := buildMessageDocs(opts.AppID, batch)
		if err != nil {
			return err
		}
		if err := bulkReplace(ctx, messagesColl, docs, func(d messageDoc) any { return d.ID }); err != nil {
			return fmt.Errorf("写入 messages 失败: %w", err)
		}
		return nil
	}
	if streamer, ok := source.(MessageStreamer); ok {
		if err := streamer.StreamMessages(ctx, opts.BatchSize, handleMessageBatch); err != nil {
			return nil, fmt.Errorf("读取/写入消息数据失败: %w", err)
		}
	} else {
		messages, err := source.LoadMessages(ctx)
		if err != nil {
			return nil, fmt.Errorf("读取消息数据失败: %w", err)
		}
		for start := 0; start < len(messages); start += opts.BatchSize {
			end := start + opts.BatchSize
			if end > len(messages) {
				end = len(messages)
			}
			if err := handleMessageBatch(messages[start:end]); err != nil {
				return nil, err
			}
		}
	}
	convDocs := tracker.buildDocs(opts.AppID, conversations)
	for _, d := range convDocs {
		if d.ID > report.MaxConversationID {
			report.MaxConversationID = d.ID
		}
		report.UnreadTotal += d.UserAUnread + d.UserBUnread
	}

	if !opts.VerifyOnly {
		if err := bulkReplace(ctx, db.Collection(collConversations), convDocs, func(d conversationDoc) any { return d.ID }); err != nil {
			if mongo.IsDuplicateKeyError(err) {
				return nil, fmt.Errorf("写入 conversations 失败：存在重复会话 pair 或唯一索引冲突: %w", err)
			}
			return nil, fmt.Errorf("写入 conversations 失败: %w", err)
		}
		if err := bulkReplace(ctx, db.Collection(collBlocks), blockDocs, func(d blockDoc) any { return d.ID }); err != nil {
			return nil, fmt.Errorf("写入 blocks 失败: %w", err)
		}
		if err := bulkReplace(ctx, db.Collection(collMutes), muteDocs, func(d muteDoc) any { return d.ID }); err != nil {
			return nil, fmt.Errorf("写入 mutes 失败: %w", err)
		}
		counters := db.Collection(collCounters)
		if err := updateCounterMax(ctx, counters, counterConversation, report.MaxConversationID); err != nil {
			return nil, err
		}
		if err := updateCounterMax(ctx, counters, counterMessage, report.MaxMessageID); err != nil {
			return nil, err
		}
		if err := updateCounterMax(ctx, counters, counterEvent, 0); err != nil {
			return nil, err
		}
	}

	counters, err := readCounters(ctx, db.Collection(collCounters))
	if err != nil {
		return nil, err
	}
	report.Counters = counters

	diffs, err := verifyMigration(ctx, db, report, convDocs)
	if err != nil {
		return nil, err
	}
	report.Diffs = diffs
	report.Verified = len(diffs) == 0
	report.Duration = time.Since(start)
	if len(diffs) > 0 {
		return report, &VerifyError{Diffs: diffs}
	}
	return report, nil
}

func buildUserDocs(appID string, rows []UserRow) []userDoc {
	docs := make([]userDoc, 0, len(rows))
	for _, r := range rows {
		uid := strconv.FormatInt(r.ID, 10)
		docs = append(docs, userDoc{
			ID:        appID + ":" + uid,
			AppID:     appID,
			UID:       uid,
			Nickname:  r.Nickname,
			Avatar:    r.Avatar,
			Status:    r.Status,
			CreatedAt: r.CreatedAt.UTC(),
			UpdatedAt: r.UpdatedAt.UTC(),
		})
	}
	return docs
}

type convStats struct {
	lastSeq int64
	aRead   int64
	bRead   int64
	aUnread int
	bUnread int
}

type convStatsTracker struct {
	pairByConv  map[int64][2]string
	statsByConv map[int64]*convStats
}

func newConvStatsTracker(rows []ConversationRow) *convStatsTracker {
	// 先按字符串字典序规范 pair：a < b，并记录每个会话对应的两侧 uid。
	t := &convStatsTracker{
		pairByConv:  make(map[int64][2]string, len(rows)),
		statsByConv: make(map[int64]*convStats, len(rows)),
	}
	for _, r := range rows {
		a := strconv.FormatInt(r.UserAID, 10)
		b := strconv.FormatInt(r.UserBID, 10)
		if a > b {
			a, b = b, a
		}
		t.pairByConv[r.ID] = [2]string{a, b}
		if _, ok := t.statsByConv[r.ID]; !ok {
			t.statsByConv[r.ID] = &convStats{}
		}
	}
	return t
}

func (t *convStatsTracker) apply(m MessageRow) {
	pair, ok := t.pairByConv[m.ConversationID]
	if !ok {
		return
	}
	st := t.statsByConv[m.ConversationID]
	if m.Seq > st.lastSeq {
		st.lastSeq = m.Seq
	}
	sender := strconv.FormatInt(m.SenderID, 10)
	switch sender {
	case pair[0]:
		// user_a 发送的消息影响 user_b 的已读/未读。
		if m.ReadAt != nil {
			if m.Seq > st.bRead {
				st.bRead = m.Seq
			}
		} else {
			st.bUnread++
		}
	case pair[1]:
		// user_b 发送的消息影响 user_a 的已读/未读。
		if m.ReadAt != nil {
			if m.Seq > st.aRead {
				st.aRead = m.Seq
			}
		} else {
			st.aUnread++
		}
	}
}

func (t *convStatsTracker) buildDocs(appID string, rows []ConversationRow) []conversationDoc {
	docs := make([]conversationDoc, 0, len(rows))
	for _, r := range rows {
		pair := t.pairByConv[r.ID]
		st := t.statsByConv[r.ID]
		var lastMessageAt *time.Time
		if r.LastMessageAt != nil {
			utc := r.LastMessageAt.UTC()
			lastMessageAt = &utc
		}
		docs = append(docs, conversationDoc{
			ID:               r.ID,
			AppID:            appID,
			Type:             "direct",
			UserAUID:         pair[0],
			UserBUID:         pair[1],
			LastMessage:      r.LastMessage,
			LastMessageAt:    lastMessageAt,
			LastSeq:          st.lastSeq,
			UserALastReadSeq: st.aRead,
			UserBLastReadSeq: st.bRead,
			UserAUnread:      st.aUnread,
			UserBUnread:      st.bUnread,
			CreatedAt:        r.CreatedAt.UTC(),
			UpdatedAt:        r.UpdatedAt.UTC(),
		})
	}
	return docs
}

func buildConversationDocs(appID string, rows []ConversationRow, msgs []MessageRow) []conversationDoc {
	tracker := newConvStatsTracker(rows)
	for _, m := range msgs {
		tracker.apply(m)
	}
	return tracker.buildDocs(appID, rows)
}

func buildMessageDocs(appID string, rows []MessageRow) ([]messageDoc, error) {
	docs := make([]messageDoc, 0, len(rows))
	for _, r := range rows {
		var meta map[string]any
		if len(r.MediaMeta) > 0 {
			trimmed := strings.TrimSpace(string(r.MediaMeta))
			if trimmed != "" && trimmed != "null" {
				if err := json.Unmarshal(r.MediaMeta, &meta); err != nil {
					return nil, fmt.Errorf("解析消息 %d 的 media_meta 失败: %w", r.ID, err)
				}
			}
		}
		docs = append(docs, messageDoc{
			ID:             r.ID,
			AppID:          appID,
			ConversationID: r.ConversationID,
			SenderUID:      strconv.FormatInt(r.SenderID, 10),
			Seq:            r.Seq,
			Type:           r.Type,
			Content:        r.Content,
			MediaURL:       r.MediaURL,
			MediaMeta:      meta,
			ReadAt:         utcTimePtr(r.ReadAt),
			RecalledAt:     utcTimePtr(r.RecalledAt),
			CreatedAt:      r.CreatedAt.UTC(),
		})
	}
	return docs, nil
}

func buildBlockDocs(appID string, rows []BlockRow) []blockDoc {
	docs := make([]blockDoc, 0, len(rows))
	for _, r := range rows {
		blocker := strconv.FormatInt(r.BlockerID, 10)
		blocked := strconv.FormatInt(r.BlockedID, 10)
		docs = append(docs, blockDoc{
			ID:         appID + ":" + blocker + ":" + blocked,
			AppID:      appID,
			BlockerUID: blocker,
			BlockedUID: blocked,
			CreatedAt:  r.CreatedAt.UTC(),
		})
	}
	return docs
}

func buildMuteDocs(appID string, rows []MuteRow, now time.Time) []muteDoc {
	docs := make([]muteDoc, 0, len(rows))
	for _, r := range rows {
		reason := r.Reason
		if reason == "" {
			reason = "migrated"
		}
		docs = append(docs, muteDoc{
			ID:         appID + ":" + r.UID,
			AppID:      appID,
			UID:        r.UID,
			MutedUntil: r.MutedUntil.UTC(),
			Reason:     reason,
			CreatedAt:  now,
			UpdatedAt:  now,
		})
	}
	return docs
}

func utcTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// migrateConversationIndexes 为历史会话补齐 type=direct 并移除旧的单聊唯一索引，
// 避免群聊文档缺少 user_a/user_b 时与旧唯一索引冲突。
func migrateConversationIndexes(ctx context.Context, db *mongo.Database) error {
	coll := db.Collection(collConversations)
	if _, err := coll.UpdateMany(ctx,
		bson.M{"$or": bson.A{
			bson.M{"type": bson.M{"$exists": false}},
			bson.M{"type": ""},
		}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "type", Value: "direct"}}}},
	); err != nil {
		return fmt.Errorf("迁移历史会话 type 失败: %w", err)
	}
	cur, err := coll.Indexes().List(ctx)
	if err != nil {
		return fmt.Errorf("列出会话索引失败: %w", err)
	}
	defer cur.Close(ctx)
	var legacyNames []string
	for cur.Next(ctx) {
		var spec struct {
			Name    string `bson:"name"`
			Key     bson.M `bson:"key"`
			Unique  bool   `bson:"unique"`
			Partial bson.M `bson:"partialFilterExpression"`
		}
		if err := cur.Decode(&spec); err != nil {
			return fmt.Errorf("解析会话索引失败: %w", err)
		}
		if spec.Unique && len(spec.Partial) == 0 && len(spec.Key) == 3 &&
			spec.Key["app_id"] != nil && spec.Key["user_a_uid"] != nil && spec.Key["user_b_uid"] != nil {
			legacyNames = append(legacyNames, spec.Name)
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	for _, name := range legacyNames {
		if err := coll.Indexes().DropOne(ctx, name); err != nil {
			return fmt.Errorf("删除旧会话唯一索引 %s 失败: %w", name, err)
		}
	}
	return nil
}

// ensureIndexes 幂等创建迁移所需索引。
func ensureIndexes(ctx context.Context, db *mongo.Database) error {
	if err := migrateConversationIndexes(ctx, db); err != nil {
		return err
	}
	specs := []struct {
		name   string
		models []mongo.IndexModel
	}{
		{
			name: collUsers,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "uid", Value: 1}}, Options: options.Index().SetUnique(true)},
			},
		},
		{
			name: collConversations,
			models: []mongo.IndexModel{
				{
					Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "user_a_uid", Value: 1}, {Key: "user_b_uid", Value: 1}},
					Options: options.Index().
						SetName("uniq_direct_pair").
						SetUnique(true).
						SetPartialFilterExpression(bson.M{"user_a_uid": bson.M{"$exists": true}}),
				},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "user_a_uid", Value: 1}, {Key: "last_message_at", Value: -1}}},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "user_b_uid", Value: 1}, {Key: "last_message_at", Value: -1}}},
				{
					Keys:    bson.D{{Key: "app_id", Value: 1}, {Key: "members.uid", Value: 1}, {Key: "last_message_at", Value: -1}},
					Options: options.Index().SetName("idx_group_members"),
				},
			},
		},
		{
			name: collMessages,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "conversation_id", Value: 1}, {Key: "seq", Value: 1}}, Options: options.Index().SetUnique(true)},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "conversation_id", Value: 1}, {Key: "created_at", Value: 1}}},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "sender_uid", Value: 1}}},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "idempotency_key", Value: 1}}, Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.M{"idempotency_key": bson.M{"$type": "string"}})},
			},
		},
		{
			name: collBlocks,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "blocker_uid", Value: 1}, {Key: "blocked_uid", Value: 1}}, Options: options.Index().SetUnique(true)},
			},
		},
		{
			name: collMutes,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "uid", Value: 1}}, Options: options.Index().SetUnique(true)},
			},
		},
		{
			name: collEvents,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "_id", Value: 1}}},
				{Keys: bson.D{{Key: "created_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(7 * 24 * 3600)},
			},
		},
	}
	for _, spec := range specs {
		if _, err := db.Collection(spec.name).Indexes().CreateMany(ctx, spec.models); err != nil {
			if mongo.IsDuplicateKeyError(err) {
				return fmt.Errorf("创建集合 %s 的唯一索引失败：集合中已存在重复数据或唯一索引冲突（如重复会话 pair）: %w", spec.name, err)
			}
			return fmt.Errorf("创建集合 %s 的索引失败: %w", spec.name, err)
		}
	}
	return nil
}

// bulkReplace 按 _id 分批执行 upsert 替换，保证重复执行幂等。
func bulkReplace[T any](ctx context.Context, coll *mongo.Collection, docs []T, idOf func(T) any) error {
	const batchSize = 1000
	for start := 0; start < len(docs); start += batchSize {
		end := start + batchSize
		if end > len(docs) {
			end = len(docs)
		}
		models := make([]mongo.WriteModel, 0, end-start)
		for _, d := range docs[start:end] {
			models = append(models, mongo.NewReplaceOneModel().
				SetFilter(bson.M{"_id": idOf(d)}).
				SetReplacement(d).
				SetUpsert(true))
		}
		if _, err := coll.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(true)); err != nil {
			return err
		}
	}
	return nil
}

// updateCounterMax 将计数器推进到至少 min（只增不减）。
func updateCounterMax(ctx context.Context, coll *mongo.Collection, name string, min int64) error {
	_, err := coll.UpdateOne(ctx,
		bson.M{"_id": name},
		bson.D{{Key: "$max", Value: bson.D{{Key: "seq", Value: min}}}},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("更新计数器 %s 失败: %w", name, err)
	}
	return nil
}

func readCounters(ctx context.Context, coll *mongo.Collection) (map[string]int64, error) {
	cur, err := coll.Find(ctx, bson.M{"_id": bson.M{"$in": []string{counterConversation, counterMessage, counterEvent}}})
	if err != nil {
		return nil, fmt.Errorf("读取计数器失败: %w", err)
	}
	defer cur.Close(ctx)
	out := make(map[string]int64)
	for cur.Next(ctx) {
		var c counterDoc
		if err := cur.Decode(&c); err != nil {
			return nil, fmt.Errorf("解析计数器失败: %w", err)
		}
		out[c.ID] = c.Seq
	}
	if err := cur.Err(); err != nil {
		return nil, fmt.Errorf("遍历计数器失败: %w", err)
	}
	return out, nil
}

// verifyMigration 校验数量、会话最大 seq 与计数器。
func verifyMigration(ctx context.Context, db *mongo.Database, report *Report, convDocs []conversationDoc) ([]string, error) {
	appID := report.AppID
	var diffs []string

	checks := []struct {
		coll   string
		label  string
		source int
	}{
		{collUsers, "users", report.Users},
		{collConversations, "conversations", report.Conversations},
		{collMessages, "messages", report.Messages},
		{collBlocks, "blocks", report.Blocks},
	}
	for _, c := range checks {
		actual, err := db.Collection(c.coll).CountDocuments(ctx, bson.M{"app_id": appID})
		if err != nil {
			return nil, fmt.Errorf("统计 %s 数量失败: %w", c.coll, err)
		}
		if int(actual) != c.source {
			diffs = append(diffs, fmt.Sprintf("%s 数量不一致: 源=%d mongo=%d", c.label, c.source, actual))
		}
	}

	// 校验每个会话的源最大 seq 与 Mongo 中该会话最大 seq 一致；一次聚合扫描代替逐会话查询。
	messagesColl := db.Collection(collMessages)
	mongoMaxByConv, err := maxSeqByConversation(ctx, messagesColl, appID)
	if err != nil {
		return nil, err
	}
	for _, conv := range convDocs {
		mongoMax := mongoMaxByConv[conv.ID]
		if mongoMax != conv.LastSeq {
			diffs = append(diffs, fmt.Sprintf("会话 %d 最大 seq 不一致: 源=%d mongo=%d", conv.ID, conv.LastSeq, mongoMax))
		}
	}

	mongoMaxConv, err := maxIDInCollection(ctx, db.Collection(collConversations), appID)
	if err != nil {
		return nil, err
	}
	mongoMaxMsg, err := maxIDInCollection(ctx, messagesColl, appID)
	if err != nil {
		return nil, err
	}
	actualMaxConv := maxInt64(report.MaxConversationID, mongoMaxConv)
	actualMaxMsg := maxInt64(report.MaxMessageID, mongoMaxMsg)

	counters := report.Counters
	if seq, ok := counters[counterConversation]; !ok {
		diffs = append(diffs, fmt.Sprintf("缺少计数器 %s", counterConversation))
	} else if seq < actualMaxConv {
		diffs = append(diffs, fmt.Sprintf("计数器 %s 偏小: 当前=%d 实际最大会话ID=%d", counterConversation, seq, actualMaxConv))
	}
	if seq, ok := counters[counterMessage]; !ok {
		diffs = append(diffs, fmt.Sprintf("缺少计数器 %s", counterMessage))
	} else if seq < actualMaxMsg {
		diffs = append(diffs, fmt.Sprintf("计数器 %s 偏小: 当前=%d 实际最大消息ID=%d", counterMessage, seq, actualMaxMsg))
	}
	if seq, ok := counters[counterEvent]; !ok {
		diffs = append(diffs, fmt.Sprintf("缺少计数器 %s", counterEvent))
	} else if seq < 0 {
		diffs = append(diffs, fmt.Sprintf("计数器 %s 非法: 当前=%d", counterEvent, seq))
	}
	return diffs, nil
}

func maxSeqByConversation(ctx context.Context, coll *mongo.Collection, appID string) (map[int64]int64, error) {
	cur, err := coll.Aggregate(ctx, mongo.Pipeline{
		bson.D{{Key: "$match", Value: bson.M{"app_id": appID}}},
		bson.D{{Key: "$group", Value: bson.M{
			"_id":     "$conversation_id",
			"max_seq": bson.M{"$max": "$seq"},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("聚合会话最大 seq 失败: %w", err)
	}
	defer cur.Close(ctx)
	out := make(map[int64]int64)
	for cur.Next(ctx) {
		var row struct {
			ConversationID int64 `bson:"_id"`
			MaxSeq         int64 `bson:"max_seq"`
		}
		if err := cur.Decode(&row); err != nil {
			return nil, fmt.Errorf("解析会话最大 seq 失败: %w", err)
		}
		out[row.ConversationID] = row.MaxSeq
	}
	if err := cur.Err(); err != nil {
		return nil, fmt.Errorf("遍历会话最大 seq 失败: %w", err)
	}
	return out, nil
}

func maxIDInCollection(ctx context.Context, coll *mongo.Collection, appID string) (int64, error) {
	var doc struct {
		ID int64 `bson:"_id"`
	}
	err := coll.FindOne(ctx,
		bson.M{"app_id": appID},
		options.FindOne().SetSort(bson.D{{Key: "_id", Value: -1}}).SetProjection(bson.D{{Key: "_id", Value: 1}}),
	).Decode(&doc)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return 0, nil
		}
		return 0, fmt.Errorf("查询集合 %s 最大 _id 失败: %w", coll.Name(), err)
	}
	return doc.ID, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
