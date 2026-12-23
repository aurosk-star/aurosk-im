package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type fakeSource struct {
	users         []UserRow
	conversations []ConversationRow
	messages      []MessageRow
	blocks        []BlockRow
}

func (f *fakeSource) LoadUsers(ctx context.Context) ([]UserRow, error) {
	return f.users, nil
}

func (f *fakeSource) LoadConversations(ctx context.Context) ([]ConversationRow, error) {
	return f.conversations, nil
}

func (f *fakeSource) LoadMessages(ctx context.Context) ([]MessageRow, error) {
	return f.messages, nil
}

func (f *fakeSource) LoadBlocks(ctx context.Context) ([]BlockRow, error) {
	return f.blocks, nil
}

type fakeMuteSource struct {
	mutes []MuteRow
}

func (f *fakeMuteSource) LoadMutes(ctx context.Context, now time.Time) ([]MuteRow, error) {
	return f.mutes, nil
}

func testMongoURI(t *testing.T) string {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("IM_TEST_MONGO_URI"))
	if uri == "" {
		t.Skip("未设置 IM_TEST_MONGO_URI，跳过 MongoDB 集成测试")
	}
	return uri
}

func testDBName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("heart_im_test_%d", time.Now().UnixNano())
}

func connectTestClient(t *testing.T, uri string) *mongo.Client {
	t.Helper()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("连接测试 MongoDB 失败: %v", err)
	}
	if err := client.Ping(context.Background(), nil); err != nil {
		_ = client.Disconnect(context.Background())
		t.Fatalf("ping 测试 MongoDB 失败: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Disconnect(context.Background())
	})
	return client
}

func cleanupTestDB(t *testing.T, uri, dbName string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		client, err := mongo.Connect(options.Client().ApplyURI(uri))
		if err != nil {
			return
		}
		defer client.Disconnect(context.Background())
		_ = client.Database(dbName).Drop(ctx)
	})
}

func fixedNow() time.Time {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
}

func baseOptions(uri, dbName string, src Source) Options {
	return Options{
		MongoURI:      uri,
		MongoDatabase: dbName,
		AppID:         "heart",
		Now:           fixedNow,
		Source:        src,
	}
}

func fullTestData() (*fakeSource, *fakeMuteSource, time.Time) {
	created := time.Date(2025, 5, 1, 10, 0, 0, 0, time.UTC)
	updated := time.Date(2025, 5, 2, 11, 0, 0, 0, time.UTC)
	lastAt := time.Date(2025, 5, 3, 12, 0, 0, 0, time.UTC)
	read1 := time.Date(2025, 5, 3, 12, 1, 0, 0, time.UTC)
	read2 := time.Date(2025, 5, 3, 12, 2, 0, 0, time.UTC)
	recalled := time.Date(2025, 5, 3, 12, 3, 0, 0, time.UTC)

	src := &fakeSource{
		users: []UserRow{
			{ID: 1, Nickname: "alice", Avatar: "", Status: "active", CreatedAt: created, UpdatedAt: updated},
			{ID: 2, Nickname: "bob", Avatar: "http://example.com/a.png", Status: "active", CreatedAt: created, UpdatedAt: updated},
		},
		conversations: []ConversationRow{
			{ID: 10, UserAID: 5, UserBID: 2, LastMessage: "hi", LastMessageAt: &lastAt, CreatedAt: created, UpdatedAt: updated},
			{ID: 11, UserAID: 1, UserBID: 3, LastMessage: "", LastMessageAt: nil, CreatedAt: created, UpdatedAt: updated},
		},
		messages: []MessageRow{
			{ID: 100, ConversationID: 10, SenderID: 5, Seq: 1, Type: "text", Content: "m1", CreatedAt: created},
			{
				ID: 101, ConversationID: 10, SenderID: 2, Seq: 2, Type: "image", Content: "m2",
				MediaURL: "http://example.com/a.png", MediaMeta: json.RawMessage(`{"w":100,"h":200}`),
				ReadAt: &read1, CreatedAt: created,
			},
			{ID: 102, ConversationID: 10, SenderID: 5, Seq: 3, Type: "text", Content: "m3", ReadAt: &read2, RecalledAt: &recalled, CreatedAt: created},
			{ID: 103, ConversationID: 10, SenderID: 2, Seq: 4, Type: "text", Content: "m4", CreatedAt: created},
			{ID: 200, ConversationID: 11, SenderID: 1, Seq: 1, Type: "text", Content: "m5", CreatedAt: created},
		},
		blocks: []BlockRow{
			{ID: 7, BlockerID: 1, BlockedID: 2, CreatedAt: created},
		},
	}
	mutes := &fakeMuteSource{
		mutes: []MuteRow{
			{UID: "1", MutedUntil: fixedNow().Add(time.Hour), Reason: "migrated"},
		},
	}
	return src, mutes, lastAt
}

func TestOptionsValidation(t *testing.T) {
	if _, err := Run(context.Background(), Options{}); err == nil || !strings.Contains(err.Error(), "mongo-uri") {
		t.Fatalf("期望 mongo-uri 校验错误，实际: %v", err)
	}
	if _, err := Run(context.Background(), Options{MongoURI: "mongodb://localhost:27017"}); err == nil || !strings.Contains(err.Error(), "pg-dsn") {
		t.Fatalf("期望 pg-dsn 校验错误，实际: %v", err)
	}
}

func TestBuildConversationDocsNormalization(t *testing.T) {
	created := time.Date(2025, 5, 1, 10, 0, 0, 0, time.UTC)
	read := time.Date(2025, 5, 1, 11, 0, 0, 0, time.UTC)
	rows := []ConversationRow{
		{ID: 1, UserAID: 5, UserBID: 2, LastMessage: "hi", CreatedAt: created, UpdatedAt: created},
	}
	msgs := []MessageRow{
		{ID: 1, ConversationID: 1, SenderID: 5, Seq: 1, ReadAt: nil},   // user_b 发送，user_a 未读
		{ID: 2, ConversationID: 1, SenderID: 2, Seq: 2, ReadAt: &read}, // user_a 发送，user_b 已读
		{ID: 3, ConversationID: 1, SenderID: 5, Seq: 3, ReadAt: &read}, // user_b 发送，user_a 已读
		{ID: 4, ConversationID: 99, SenderID: 5, Seq: 9, ReadAt: nil},  // 无对应会话，忽略统计
	}
	docs := buildConversationDocs("heart", rows, msgs)
	if len(docs) != 1 {
		t.Fatalf("期望 1 个会话，实际 %d", len(docs))
	}
	d := docs[0]
	if d.UserAUID != "2" || d.UserBUID != "5" {
		t.Fatalf("pair 规范化错误: a=%s b=%s", d.UserAUID, d.UserBUID)
	}
	if d.LastSeq != 3 {
		t.Fatalf("last_seq 期望 3，实际 %d", d.LastSeq)
	}
	if d.UserALastReadSeq != 3 || d.UserAUnread != 1 {
		t.Fatalf("user_a 统计错误: read=%d unread=%d", d.UserALastReadSeq, d.UserAUnread)
	}
	if d.UserBLastReadSeq != 2 || d.UserBUnread != 0 {
		t.Fatalf("user_b 统计错误: read=%d unread=%d", d.UserBLastReadSeq, d.UserBUnread)
	}
}

func TestReportString(t *testing.T) {
	if s := (*Report)(nil).String(); !strings.Contains(s, "nil") {
		t.Fatalf("nil Report 输出异常: %q", s)
	}
	r := &Report{
		AppID:             "heart",
		Database:          "heart_im",
		Users:             2,
		Conversations:     1,
		Messages:          5,
		Blocks:            1,
		Mutes:             1,
		MaxConversationID: 10,
		MaxMessageID:      200,
		UnreadTotal:       3,
		Counters:          map[string]int64{"conversation": 10, "message": 200, "event": 0},
		Verified:          false,
		Diffs:             []string{"users 数量不一致: 源=2 mongo=1"},
		Duration:          1500 * time.Millisecond,
	}
	s := r.String()
	for _, want := range []string{
		"IM 数据迁移报告",
		"应用 ID: heart",
		"目标数据库: heart_im",
		"users: 2",
		"conversations: 1",
		"messages: 5",
		"最大会话 ID: 10",
		"最大消息 ID: 200",
		"未读总数: 3",
		"conversation=10",
		"message=200",
		"校验结果: 失败",
		"users 数量不一致: 源=2 mongo=1",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("报告缺少 %q:\n%s", want, s)
		}
	}
	r.Verified = true
	r.Diffs = nil
	if s := r.String(); !strings.Contains(s, "校验结果: 通过") {
		t.Fatalf("通过状态未输出: %s", s)
	}
}

func TestRunEmptySource(t *testing.T) {
	uri := testMongoURI(t)
	dbName := testDBName(t)
	cleanupTestDB(t, uri, dbName)
	client := connectTestClient(t, uri)

	report, err := Run(context.Background(), baseOptions(uri, dbName, &fakeSource{}))
	if err != nil {
		t.Fatalf("空源迁移失败: %v", err)
	}
	if !report.Verified || len(report.Diffs) != 0 {
		t.Fatalf("空源校验应通过: %+v", report)
	}
	if report.Users != 0 || report.Conversations != 0 || report.Messages != 0 || report.Blocks != 0 || report.Mutes != 0 {
		t.Fatalf("空源数量应为 0: %+v", report)
	}
	if report.MaxConversationID != 0 || report.MaxMessageID != 0 || report.UnreadTotal != 0 {
		t.Fatalf("空源统计应为 0: %+v", report)
	}
	for _, name := range []string{counterConversation, counterMessage, counterEvent} {
		if v, ok := report.Counters[name]; !ok || v != 0 {
			t.Fatalf("计数器 %s 期望 0，实际 %d (存在=%v)", name, v, ok)
		}
	}

	db := client.Database(dbName)
	for _, coll := range []string{collUsers, collConversations, collMessages, collBlocks, collMutes} {
		n, err := db.Collection(coll).CountDocuments(context.Background(), bson.M{})
		if err != nil {
			t.Fatalf("统计 %s 失败: %v", coll, err)
		}
		if n != 0 {
			t.Fatalf("集合 %s 期望 0 条，实际 %d", coll, n)
		}
	}
}

type streamingFakeSource struct {
	*fakeSource
	fail error
}

func (s *streamingFakeSource) StreamMessages(ctx context.Context, batchSize int, fn func([]MessageRow) error) error {
	if s.fail != nil {
		return s.fail
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	for start := 0; start < len(s.messages); start += batchSize {
		end := start + batchSize
		if end > len(s.messages) {
			end = len(s.messages)
		}
		if err := fn(s.messages[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func TestRunStreamingSourceAndFailure(t *testing.T) {
	uri := testMongoURI(t)
	dbName := testDBName(t)
	cleanupTestDB(t, uri, dbName)

	src, mutes, _ := fullTestData()
	stream := &streamingFakeSource{fakeSource: src}
	opts := baseOptions(uri, dbName, stream)
	opts.MuteSource = mutes
	opts.BatchSize = 2

	report, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("流式迁移失败: %v", err)
	}
	if !report.Verified || report.Messages != 5 || report.MaxMessageID != 200 || report.UnreadTotal != 3 {
		t.Fatalf("流式迁移结果不符: %+v", report)
	}

	// 流式读取失败应返回错误。
	streamFail := &streamingFakeSource{fakeSource: src, fail: errors.New("stream boom")}
	if _, err := Run(context.Background(), baseOptions(uri, testDBName(t), streamFail)); err == nil || !strings.Contains(err.Error(), "stream boom") {
		t.Fatalf("expected stream error, got %v", err)
	}
}

func TestRunMigrationAndIdempotency(t *testing.T) {
	uri := testMongoURI(t)
	dbName := testDBName(t)
	cleanupTestDB(t, uri, dbName)
	client := connectTestClient(t, uri)
	db := client.Database(dbName)

	src, mutes, lastAt := fullTestData()
	opts := baseOptions(uri, dbName, src)
	opts.MuteSource = mutes

	report, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	if !report.Verified || len(report.Diffs) != 0 {
		t.Fatalf("迁移校验应通过: %+v", report)
	}
	if report.Users != 2 || report.Conversations != 2 || report.Messages != 5 || report.Blocks != 1 || report.Mutes != 1 {
		t.Fatalf("迁移数量不符: %+v", report)
	}
	if report.MaxConversationID != 11 || report.MaxMessageID != 200 || report.UnreadTotal != 3 {
		t.Fatalf("迁移统计不符: %+v", report)
	}
	if report.Counters[counterConversation] != 11 || report.Counters[counterMessage] != 200 || report.Counters[counterEvent] != 0 {
		t.Fatalf("计数器不符: %+v", report.Counters)
	}

	ctx := context.Background()

	// 校验用户。
	var user userDoc
	if err := db.Collection(collUsers).FindOne(ctx, bson.M{"_id": "heart:1"}).Decode(&user); err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if user.AppID != "heart" || user.UID != "1" || user.Nickname != "alice" || user.Status != "active" {
		t.Fatalf("用户文档不符: %+v", user)
	}

	// 校验会话 10：原始 a=5,b=2 需规范为 a="2",b="5"，已读/未读语义随之交换。
	var conv10 conversationDoc
	if err := db.Collection(collConversations).FindOne(ctx, bson.M{"_id": int64(10)}).Decode(&conv10); err != nil {
		t.Fatalf("查询会话 10 失败: %v", err)
	}
	if conv10.UserAUID != "2" || conv10.UserBUID != "5" {
		t.Fatalf("会话 10 pair 未规范化: %+v", conv10)
	}
	if conv10.LastSeq != 4 || conv10.UserALastReadSeq != 3 || conv10.UserBLastReadSeq != 2 {
		t.Fatalf("会话 10 seq/已读不符: %+v", conv10)
	}
	if conv10.UserAUnread != 1 || conv10.UserBUnread != 1 {
		t.Fatalf("会话 10 未读不符: %+v", conv10)
	}
	if conv10.LastMessage != "hi" || conv10.LastMessageAt == nil || !conv10.LastMessageAt.Equal(lastAt) {
		t.Fatalf("会话 10 last_message 字段不符: %+v", conv10)
	}

	// 校验会话 11：无 last_message_at。
	var conv11 conversationDoc
	if err := db.Collection(collConversations).FindOne(ctx, bson.M{"_id": int64(11)}).Decode(&conv11); err != nil {
		t.Fatalf("查询会话 11 失败: %v", err)
	}
	if conv11.UserAUID != "1" || conv11.UserBUID != "3" || conv11.LastSeq != 1 {
		t.Fatalf("会话 11 不符: %+v", conv11)
	}
	if conv11.UserAUnread != 0 || conv11.UserBUnread != 1 || conv11.UserALastReadSeq != 0 || conv11.UserBLastReadSeq != 0 {
		t.Fatalf("会话 11 未读/已读不符: %+v", conv11)
	}
	if conv11.LastMessageAt != nil {
		t.Fatalf("会话 11 last_message_at 应为空: %v", conv11.LastMessageAt)
	}

	// 校验消息 101 的媒体字段与已读时间。
	var msg101 messageDoc
	if err := db.Collection(collMessages).FindOne(ctx, bson.M{"_id": int64(101)}).Decode(&msg101); err != nil {
		t.Fatalf("查询消息 101 失败: %v", err)
	}
	if msg101.AppID != "heart" || msg101.ConversationID != 10 || msg101.SenderUID != "2" || msg101.Seq != 2 || msg101.Type != "image" {
		t.Fatalf("消息 101 不符: %+v", msg101)
	}
	if msg101.MediaURL != "http://example.com/a.png" || msg101.MediaMeta["w"] != float64(100) || msg101.MediaMeta["h"] != float64(200) {
		t.Fatalf("消息 101 媒体字段不符: %+v", msg101)
	}
	if msg101.ReadAt == nil || !msg101.ReadAt.Equal(time.Date(2025, 5, 3, 12, 1, 0, 0, time.UTC)) {
		t.Fatalf("消息 101 read_at 不符: %v", msg101.ReadAt)
	}
	// 校验消息 100 未读且 sender_uid 为十进制字符串。
	var msg100 messageDoc
	if err := db.Collection(collMessages).FindOne(ctx, bson.M{"_id": int64(100)}).Decode(&msg100); err != nil {
		t.Fatalf("查询消息 100 失败: %v", err)
	}
	if msg100.SenderUID != "5" || msg100.ReadAt != nil {
		t.Fatalf("消息 100 不符: %+v", msg100)
	}

	// 校验拉黑。
	var block blockDoc
	if err := db.Collection(collBlocks).FindOne(ctx, bson.M{"_id": "heart:1:2"}).Decode(&block); err != nil {
		t.Fatalf("查询拉黑失败: %v", err)
	}
	if block.BlockerUID != "1" || block.BlockedUID != "2" || block.AppID != "heart" {
		t.Fatalf("拉黑文档不符: %+v", block)
	}

	// 校验禁言。
	var mute muteDoc
	if err := db.Collection(collMutes).FindOne(ctx, bson.M{"_id": "heart:1"}).Decode(&mute); err != nil {
		t.Fatalf("查询禁言失败: %v", err)
	}
	if mute.UID != "1" || mute.Reason != "migrated" || !mute.MutedUntil.Equal(fixedNow().Add(time.Hour)) {
		t.Fatalf("禁言文档不符: %+v", mute)
	}

	// 重复执行应幂等：数量不变，报告一致。
	report2, err := Run(ctx, opts)
	if err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	if !report2.Verified {
		t.Fatalf("重复迁移校验应通过: %+v", report2)
	}
	if report2.Users != 2 || report2.Conversations != 2 || report2.Messages != 5 || report2.Blocks != 1 || report2.Mutes != 1 {
		t.Fatalf("重复迁移数量变化: %+v", report2)
	}
	expectCounts := map[string]int64{collUsers: 2, collConversations: 2, collMessages: 5, collBlocks: 1, collMutes: 1}
	for coll, want := range expectCounts {
		n, err := db.Collection(coll).CountDocuments(ctx, bson.M{})
		if err != nil {
			t.Fatalf("统计 %s 失败: %v", coll, err)
		}
		if n != want {
			t.Fatalf("重复执行后集合 %s 期望 %d 条，实际 %d", coll, want, n)
		}
	}
	if report2.Counters[counterConversation] != 11 || report2.Counters[counterMessage] != 200 || report2.Counters[counterEvent] != 0 {
		t.Fatalf("重复执行后计数器变化: %+v", report2.Counters)
	}
}

func TestVerifyOnlyDetectsAndRunRepairsCounters(t *testing.T) {
	uri := testMongoURI(t)
	dbName := testDBName(t)
	cleanupTestDB(t, uri, dbName)
	client := connectTestClient(t, uri)
	db := client.Database(dbName)

	src, _, _ := fullTestData()
	opts := baseOptions(uri, dbName, src)
	if _, err := Run(context.Background(), opts); err != nil {
		t.Fatalf("初始迁移失败: %v", err)
	}

	// 篡改计数器使其小于实际最大 ID。
	if _, err := db.Collection(collCounters).UpdateOne(context.Background(),
		bson.M{"_id": counterConversation},
		bson.D{{Key: "$set", Value: bson.D{{Key: "seq", Value: int64(1)}}}},
	); err != nil {
		t.Fatalf("篡改计数器失败: %v", err)
	}

	// 只读校验应返回带差异明细的错误，且不修复计数器。
	verifyOpts := opts
	verifyOpts.VerifyOnly = true
	report, err := Run(context.Background(), verifyOpts)
	if err == nil {
		t.Fatalf("期望校验失败，实际通过")
	}
	var ve *VerifyError
	if !errors.As(err, &ve) {
		t.Fatalf("期望 *VerifyError，实际 %T: %v", err, err)
	}
	if report == nil || report.Verified || len(report.Diffs) == 0 {
		t.Fatalf("报告应包含差异明细: %+v", report)
	}
	if !strings.Contains(err.Error(), "计数器 conversation 偏小") {
		t.Fatalf("差异明细缺少计数器信息: %v", err)
	}
	var counter counterDoc
	if err := db.Collection(collCounters).FindOne(context.Background(), bson.M{"_id": counterConversation}).Decode(&counter); err != nil {
		t.Fatalf("查询计数器失败: %v", err)
	}
	if counter.Seq != 1 {
		t.Fatalf("只读校验不应修改计数器，实际 seq=%d", counter.Seq)
	}

	// 再次执行完整迁移应通过 $max 修复计数器。
	report, err = Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("修复迁移失败: %v", err)
	}
	if !report.Verified || report.Counters[counterConversation] != 11 {
		t.Fatalf("计数器未修复: %+v", report)
	}

	// 源数据与 Mongo 不一致时校验失败。
	extra := *src
	extra.users = append(append([]UserRow(nil), src.users...), UserRow{ID: 9, Nickname: "extra", Status: "active"})
	verifyOpts.Source = &extra
	report, err = Run(context.Background(), verifyOpts)
	if err == nil {
		t.Fatalf("期望源数量不一致校验失败")
	}
	if !strings.Contains(err.Error(), "users 数量不一致") {
		t.Fatalf("差异明细缺少 users 数量不一致: %v", err)
	}
	if report == nil || report.Verified {
		t.Fatalf("报告状态异常: %+v", report)
	}
}

func TestDuplicateConversationPairInSource(t *testing.T) {
	uri := testMongoURI(t)
	dbName := testDBName(t)
	cleanupTestDB(t, uri, dbName)

	created := time.Date(2025, 5, 1, 10, 0, 0, 0, time.UTC)
	src := &fakeSource{
		conversations: []ConversationRow{
			{ID: 20, UserAID: 1, UserBID: 2, CreatedAt: created, UpdatedAt: created},
			{ID: 21, UserAID: 2, UserBID: 1, CreatedAt: created, UpdatedAt: created},
		},
	}
	_, err := Run(context.Background(), baseOptions(uri, dbName, src))
	if err == nil {
		t.Fatalf("期望重复 pair 报错")
	}
	if !strings.Contains(err.Error(), "conversations") || !strings.Contains(err.Error(), "唯一索引冲突") {
		t.Fatalf("错误信息不明确: %v", err)
	}
}

func TestExistingDuplicateConversationsInMongo(t *testing.T) {
	uri := testMongoURI(t)
	dbName := testDBName(t)
	cleanupTestDB(t, uri, dbName)
	client := connectTestClient(t, uri)
	db := client.Database(dbName)

	created := time.Date(2025, 5, 1, 10, 0, 0, 0, time.UTC)
	docs := []any{
		conversationDoc{ID: 30, AppID: "heart", UserAUID: "1", UserBUID: "2", CreatedAt: created, UpdatedAt: created},
		conversationDoc{ID: 31, AppID: "heart", UserAUID: "1", UserBUID: "2", CreatedAt: created, UpdatedAt: created},
	}
	if _, err := db.Collection(collConversations).InsertMany(context.Background(), docs); err != nil {
		t.Fatalf("预置重复会话失败: %v", err)
	}

	_, err := Run(context.Background(), baseOptions(uri, dbName, &fakeSource{}))
	if err == nil {
		t.Fatalf("期望已有重复 pair 导致唯一索引冲突")
	}
	if !strings.Contains(err.Error(), "conversations") || !strings.Contains(err.Error(), "唯一索引冲突") {
		t.Fatalf("错误信息不明确: %v", err)
	}
}
