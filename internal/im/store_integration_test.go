package im

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func TestStoreEnsureIndexesAndApps(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	if err := env.store.EnsureIndexes(ctx); err != nil {
		t.Fatalf("second EnsureIndexes: %v", err)
	}
	app, err := env.store.GetApp(ctx, testAppID)
	if err != nil {
		t.Fatalf("get app: %v", err)
	}
	if app.APIKeyHash != HashAppKey(testAppKey) {
		t.Fatalf("unexpected app key hash")
	}
	if !VerifyAppKey(app.APIKeyHash, testAppKey) || VerifyAppKey(app.APIKeyHash, "wrong") {
		t.Fatalf("verify app key failed")
	}
	if _, err := env.store.GetApp(ctx, "missing"); !errors.Is(err, ErrAppNotFound) {
		t.Fatalf("expected ErrAppNotFound, got %v", err)
	}
	// 再次 bootstrap 不覆盖已有密钥。
	if err := env.store.BootstrapApp(ctx, testAppID, "Other", "another-key"); err != nil {
		t.Fatalf("bootstrap again: %v", err)
	}
	app2, _ := env.store.GetApp(ctx, testAppID)
	if app2.APIKeyHash != app.APIKeyHash {
		t.Fatalf("bootstrap overwrote existing key")
	}

	if err := env.store.UpdateRateLimit(ctx, testAppID, imapi.RateLimitConfig{PerMinute: 5, PerDay: 50}); err != nil {
		t.Fatalf("update rate limit: %v", err)
	}
	app3, _ := env.store.GetApp(ctx, testAppID)
	if app3.RateLimit == nil || app3.RateLimit.PerMinute != 5 || app3.RateLimit.PerDay != 50 {
		t.Fatalf("rate limit not persisted: %+v", app3.RateLimit)
	}
	if err := env.store.UpdateRateLimit(ctx, "missing", imapi.RateLimitConfig{PerMinute: 1}); !errors.Is(err, ErrAppNotFound) {
		t.Fatalf("expected ErrAppNotFound, got %v", err)
	}
}

func TestStoreUsersAndMutesAndBlocks(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "小明")
	u, err := env.store.GetUser(ctx, testAppID, "1")
	if err != nil || u.Nickname != "小明" || u.Status != "active" {
		t.Fatalf("get user: %+v err=%v", u, err)
	}
	// EnsureUser 不覆盖已有资料。
	if err := env.store.EnsureUser(ctx, testAppID, "1"); err != nil {
		t.Fatalf("ensure existing user: %v", err)
	}
	u, _ = env.store.GetUser(ctx, testAppID, "1")
	if u.Nickname != "小明" {
		t.Fatalf("EnsureUser overwrote nickname: %q", u.Nickname)
	}
	if err := env.store.EnsureUser(ctx, testAppID, "2"); err != nil {
		t.Fatalf("ensure new user: %v", err)
	}
	users, err := env.store.GetUsers(ctx, testAppID, []string{"1", "2", "3"})
	if err != nil || len(users) != 2 {
		t.Fatalf("get users: %+v err=%v", users, err)
	}
	empty, err := env.store.GetUsers(ctx, testAppID, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("get empty users: %v %v", empty, err)
	}
	if _, err := env.store.GetUser(ctx, testAppID, "missing"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
	}

	// 拉黑关系幂等与隔离。
	if err := env.store.SetBlock(ctx, testAppID, "1", "2"); err != nil {
		t.Fatalf("set block: %v", err)
	}
	if err := env.store.SetBlock(ctx, testAppID, "1", "2"); err != nil {
		t.Fatalf("set block twice: %v", err)
	}
	if ok, _ := env.store.IsBlocked(ctx, testAppID, "1", "2"); !ok {
		t.Fatalf("expected blocked")
	}
	if ok, _ := env.store.IsBlocked(ctx, testAppID, "2", "1"); ok {
		t.Fatalf("reverse block should be false")
	}
	if ok, _ := env.store.IsBlocked(ctx, "other", "1", "2"); ok {
		t.Fatalf("cross-app block leaked")
	}
	if err := env.store.DeleteBlock(ctx, testAppID, "1", "2"); err != nil {
		t.Fatalf("delete block: %v", err)
	}
	if err := env.store.DeleteBlock(ctx, testAppID, "1", "2"); err != nil {
		t.Fatalf("delete block twice: %v", err)
	}
	if ok, _ := env.store.IsBlocked(ctx, testAppID, "1", "2"); ok {
		t.Fatalf("block not deleted")
	}

	// 禁言。
	future := time.Now().Add(time.Hour).UTC()
	if err := env.store.SetMute(ctx, testAppID, "1", future, "违规"); err != nil {
		t.Fatalf("set mute: %v", err)
	}
	if muted, _ := env.store.IsMuted(ctx, testAppID, "1"); !muted {
		t.Fatalf("expected muted")
	}
	if muted, _ := env.store.IsMuted(ctx, "other", "1"); muted {
		t.Fatalf("cross-app mute leaked")
	}
	past := time.Now().Add(-time.Hour).UTC()
	if err := env.store.SetMute(ctx, testAppID, "1", past, "过期"); err != nil {
		t.Fatalf("set expired mute: %v", err)
	}
	if muted, _ := env.store.IsMuted(ctx, testAppID, "1"); muted {
		t.Fatalf("expired mute should not be active")
	}
	if err := env.store.DeleteMute(ctx, testAppID, "1"); err != nil {
		t.Fatalf("delete mute: %v", err)
	}
	if muted, _ := env.store.IsMuted(ctx, testAppID, "1"); muted {
		t.Fatalf("mute not deleted")
	}
}

func TestStoreConversationOrderAndMessagesPagination(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	seedUser(t, env, "3", "C")

	c12 := seedConversation(t, env, "1", "2")
	c13 := seedConversation(t, env, "1", "3")
	// 无消息会话应排在最后。
	list, err := env.store.FindConversations(ctx, testAppID, "1")
	if err != nil || len(list) != 2 {
		t.Fatalf("list conversations: %v err=%v", list, err)
	}
	if list[0].ID != c12.ID && list[0].ID != c13.ID {
		t.Fatalf("unexpected first conversation")
	}
	base := time.Now().UTC()
	for i := 1; i < 6; i++ {
		if _, _, err := env.store.SendMessage(ctx, SendMessageInput{
			AppID: testAppID, ConversationID: c12.ID, FromUID: "1", ToUID: "2",
			Type: imapi.MessageTypeText, Content: "hi", Now: base.Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if _, _, err := env.store.SendMessage(ctx, SendMessageInput{
		AppID: testAppID, ConversationID: c13.ID, FromUID: "1", ToUID: "3",
		Type: imapi.MessageTypeText, Content: "newer", Now: base.Add(10 * time.Millisecond),
	}); err != nil {
		t.Fatalf("send c13: %v", err)
	}
	list, _ = env.store.FindConversations(ctx, testAppID, "1")
	if list[0].ID != c13.ID || list[1].ID != c12.ID {
		t.Fatalf("conversations not sorted by last_message_at desc: %+v", []int64{list[0].ID, list[1].ID})
	}
	if list[1].LastSeq != 5 || list[1].UserBUnread != 5 {
		t.Fatalf("unexpected conv state: %+v", list[1])
	}

	// 分页：pageSize=2，游标向后翻。
	page1, hasMore, err := env.store.GetMessages(ctx, testAppID, c12.ID, 0, 2)
	if err != nil || !hasMore || len(page1) != 2 || page1[0].Seq != 5 || page1[1].Seq != 4 {
		t.Fatalf("page1: %+v hasMore=%v err=%v", page1, hasMore, err)
	}
	page2, hasMore, _ := env.store.GetMessages(ctx, testAppID, c12.ID, 4, 2)
	if !hasMore || len(page2) != 2 || page2[0].Seq != 3 || page2[1].Seq != 2 {
		t.Fatalf("page2: %+v hasMore=%v", page2, hasMore)
	}
	page3, hasMore, _ := env.store.GetMessages(ctx, testAppID, c12.ID, 2, 2)
	if hasMore || len(page3) != 1 || page3[0].Seq != 1 {
		t.Fatalf("page3: %+v hasMore=%v", page3, hasMore)
	}
	// 跨租户查询为空。
	if msgs, _, _ := env.store.GetMessages(ctx, "other", c12.ID, 0, 10); len(msgs) != 0 {
		t.Fatalf("cross-app messages leaked")
	}
}

func TestStoreConcurrentSendAndIdempotency(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	conv := seedConversation(t, env, "1", "2")

	const total = 15
	var wg sync.WaitGroup
	errs := make(chan error, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := env.store.SendMessage(ctx, SendMessageInput{
				AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
				Type: imapi.MessageTypeText, Content: "并发消息",
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent send failed: %v", err)
	}
	msgs, _, err := env.store.GetMessages(ctx, testAppID, conv.ID, 0, 100)
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	if len(msgs) != total {
		t.Fatalf("expected %d messages, got %d", total, len(msgs))
	}
	seqs := make([]int64, 0, len(msgs))
	ids := make(map[int64]bool)
	for _, m := range msgs {
		seqs = append(seqs, m.Seq)
		if ids[m.ID] {
			t.Fatalf("duplicate message id %d", m.ID)
		}
		ids[m.ID] = true
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("seq not contiguous: %v", seqs)
		}
	}
	convAfter, err := env.store.FindConversationByID(ctx, testAppID, conv.ID)
	if err != nil {
		t.Fatalf("find conv: %v", err)
	}
	if convAfter.LastSeq != total || convAfter.UserBUnread != total {
		t.Fatalf("unexpected conv after sends: last_seq=%d unread=%d", convAfter.LastSeq, convAfter.UserBUnread)
	}
	events, _, err := env.store.ListEvents(ctx, testAppID, 0, 100)
	if err != nil || len(events) != total {
		t.Fatalf("expected %d events, got %d err=%v", total, len(events), err)
	}

	// 幂等键：相同 key 不重复写入。
	in := SendMessageInput{
		AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
		Type: imapi.MessageTypeText, Content: "幂等消息", IdempotencyKey: "idem-1",
	}
	m1, _, err := env.store.SendMessage(ctx, in)
	if err != nil {
		t.Fatalf("idempotent send 1: %v", err)
	}
	m2, _, err := env.store.SendMessage(ctx, in)
	if err != nil {
		t.Fatalf("idempotent send 2: %v", err)
	}
	if m1.ID != m2.ID || m1.Seq != m2.Seq {
		t.Fatalf("idempotent send created duplicate: %+v vs %+v", m1, m2)
	}
	events2, _, _ := env.store.ListEvents(ctx, testAppID, 0, 1000)
	if len(events2) != total+1 {
		t.Fatalf("idempotent send wrote extra event: %d", len(events2))
	}
	// 并发同 key 只产生一条。
	var wg2 sync.WaitGroup
	idsCh := make(chan int64, 8)
	for i := 0; i < 8; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			msg, _, err := env.store.SendMessage(ctx, SendMessageInput{
				AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
				Type: imapi.MessageTypeText, Content: "并发幂等", IdempotencyKey: "idem-concurrent",
			})
			if err != nil {
				t.Errorf("concurrent idempotent send: %v", err)
				return
			}
			idsCh <- msg.ID
		}()
	}
	wg2.Wait()
	close(idsCh)
	var first int64
	for id := range idsCh {
		if first == 0 {
			first = id
		} else if id != first {
			t.Fatalf("concurrent idempotent created multiple messages: %d vs %d", first, id)
		}
	}
}

func TestStoreMarkReadAndConcurrentConsistency(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	conv := seedConversation(t, env, "1", "2")

	for i := 0; i < 3; i++ {
		if _, _, err := env.store.SendMessage(ctx, SendMessageInput{
			AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
			Type: imapi.MessageTypeText, Content: "初始",
		}); err != nil {
			t.Fatalf("seed send: %v", err)
		}
	}
	// B 也发一条，B 的已读不应标记自己发送的消息。
	if _, _, err := env.store.SendMessage(ctx, SendMessageInput{
		AppID: testAppID, ConversationID: conv.ID, FromUID: "2", ToUID: "1",
		Type: imapi.MessageTypeText, Content: "B 发",
	}); err != nil {
		t.Fatalf("seed send B: %v", err)
	}

	// 并发发送与已读。
	var wg sync.WaitGroup
	sendErr := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := env.store.SendMessage(ctx, SendMessageInput{
				AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
				Type: imapi.MessageTypeText, Content: "并发",
			}); err != nil {
				sendErr <- err
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := env.store.MarkRead(ctx, testAppID, conv.ID, "2"); err != nil {
				sendErr <- err
			}
		}()
	}
	wg.Wait()
	close(sendErr)
	for err := range sendErr {
		t.Fatalf("concurrent send/read failed: %v", err)
	}

	// 一致性：会话未读数应等于对方发送且未读的消息数。
	convNow, err := env.store.FindConversationByID(ctx, testAppID, conv.ID)
	if err != nil {
		t.Fatalf("find conv: %v", err)
	}
	unreadCount, err := env.store.messages.CountDocuments(ctx, bson.M{
		"app_id": testAppID, "conversation_id": conv.ID, "sender_uid": "1", "read_at": nil,
	})
	if err != nil {
		t.Fatalf("count unread: %v", err)
	}
	if int64(convNow.UserBUnread) != unreadCount {
		t.Fatalf("unread mismatch: conv=%d messages=%d", convNow.UserBUnread, unreadCount)
	}

	lastRead, convAfter, err := env.store.MarkRead(ctx, testAppID, conv.ID, "2")
	if err != nil {
		t.Fatalf("mark read: %v", err)
	}
	allMsgsForSeq, _, _ := env.store.GetMessages(ctx, testAppID, conv.ID, 0, 100)
	var maxPeerSeq int64
	for _, m := range allMsgsForSeq {
		if m.SenderUID == "1" && m.Seq > maxPeerSeq {
			maxPeerSeq = m.Seq
		}
	}
	if lastRead != maxPeerSeq {
		t.Fatalf("expected lastRead = max seq from A (%d), got %d", maxPeerSeq, lastRead)
	}
	if convAfter.UserBUnread != 0 || convAfter.UserBLastReadSeq != lastRead {
		t.Fatalf("unexpected conv after read: unread=%d last_read=%d", convAfter.UserBUnread, convAfter.UserBLastReadSeq)
	}
	// 再次读取幂等。
	lastRead2, convAfter2, err := env.store.MarkRead(ctx, testAppID, conv.ID, "2")
	if err != nil || lastRead2 != lastRead || convAfter2.UserBUnread != 0 {
		t.Fatalf("second mark read: %d %+v err=%v", lastRead2, convAfter2, err)
	}
	// B 自己发的消息未被标记已读。
	msgs, _, _ := env.store.GetMessages(ctx, testAppID, conv.ID, 0, 100)
	for _, m := range msgs {
		if m.SenderUID == "2" && m.ReadAt != nil {
			t.Fatalf("B's own message marked read by B")
		}
		if m.SenderUID == "1" && m.ReadAt == nil {
			t.Fatalf("A's message not marked read")
		}
	}
	// 非参与者不能标记已读。
	if _, _, err := env.store.MarkRead(ctx, testAppID, conv.ID, "999"); err == nil {
		t.Fatalf("expected forbidden for non participant")
	}
}

func TestStoreSearchRecallAndMultiTenant(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	conv := seedConversation(t, env, "1", "2")

	send := func(content string) *Message {
		t.Helper()
		m, _, err := env.store.SendMessage(ctx, SendMessageInput{
			AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
			Type: imapi.MessageTypeText, Content: content,
		})
		if err != nil {
			t.Fatalf("send %q: %v", content, err)
		}
		return m
	}
	send("你好世界")
	send("hello world")
	send("a.*b+c?^${}()|[]\\")
	recalled := send("你好已撤回")

	msgs, hasMore, err := env.store.SearchMessages(ctx, testAppID, conv.ID, "你好", 0, 20)
	if err != nil || len(msgs) != 2 || hasMore {
		t.Fatalf("search 你好: %+v hasMore=%v err=%v", msgs, hasMore, err)
	}
	// 搜索元字符应作为普通字符。
	msgs, _, err = env.store.SearchMessages(ctx, testAppID, conv.ID, ".*", 0, 20)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "a.*b+c?^${}()|[]\\" {
		t.Fatalf("regex escape search: %+v err=%v", msgs, err)
	}
	msgs, _, err = env.store.SearchMessages(ctx, testAppID, conv.ID, "[", 0, 20)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("bracket search: %+v err=%v", msgs, err)
	}

	// 撤回后搜索不到，且非发送者不能撤回。
	if _, _, err := env.store.RecallMessage(ctx, testAppID, conv.ID, recalled.ID, "2"); err == nil {
		t.Fatalf("non-sender recall should fail")
	}
	if _, _, err := env.store.RecallMessage(ctx, testAppID, conv.ID, recalled.ID, "1"); err != nil {
		t.Fatalf("recall: %v", err)
	}
	msgs, _, err = env.store.SearchMessages(ctx, testAppID, conv.ID, "你好", 0, 20)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("recalled message should be filtered: %+v err=%v", msgs, err)
	}
	// 超过 2 分钟不能撤回。
	old, _, err := env.store.SendMessage(ctx, SendMessageInput{
		AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
		Type: imapi.MessageTypeText, Content: "旧消息", Now: time.Now().UTC().Add(-3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("send old: %v", err)
	}
	if _, _, err := env.store.RecallMessage(ctx, testAppID, conv.ID, old.ID, "1"); err == nil {
		t.Fatalf("expected recall expired error")
	}

	// 多租户隔离：另一个 app 相同 uid 看不到会话与消息。
	convOther, err := env.store.GetOrCreateConversation(ctx, "other", "1", "2")
	if err != nil {
		t.Fatalf("create other app conv: %v", err)
	}
	if convOther.ID == conv.ID {
		t.Fatalf("other app reused conversation id")
	}
	otherList, _ := env.store.FindConversations(ctx, "other", "1")
	if len(otherList) != 1 || otherList[0].ID != convOther.ID {
		t.Fatalf("multi-tenant conversations leaked: %+v", otherList)
	}
	if msgs, _, _ := env.store.GetMessages(ctx, "other", conv.ID, 0, 10); len(msgs) != 0 {
		t.Fatalf("multi-tenant messages leaked")
	}
}

func TestStoreEventsAndRecallLastMessage(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	conv := seedConversation(t, env, "1", "2")

	m1, _, _ := env.store.SendMessage(ctx, SendMessageInput{
		AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
		Type: imapi.MessageTypeText, Content: "第一条",
	})
	m2, _, _ := env.store.SendMessage(ctx, SendMessageInput{
		AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
		Type: imapi.MessageTypeImage, Content: "第二条", MediaURL: "https://example.com/a.jpg",
	})
	events, hasMore, err := env.store.ListEvents(ctx, testAppID, 0, 1)
	if err != nil || len(events) != 1 || !hasMore || events[0].ID <= 0 {
		t.Fatalf("events page1: %+v hasMore=%v err=%v", events, hasMore, err)
	}
	if events[0].Payload["from_uid"] != "1" || events[0].Payload["to_uid"] != "2" {
		t.Fatalf("unexpected event payload: %+v", events[0].Payload)
	}
	events2, hasMore2, err := env.store.ListEvents(ctx, testAppID, events[0].ID, 100)
	if err != nil || len(events2) != 1 || hasMore2 || events2[0].ID <= events[0].ID {
		t.Fatalf("events page2: %+v hasMore=%v err=%v", events2, hasMore2, err)
	}
	if evs, _, _ := env.store.ListEvents(ctx, "other", 0, 100); len(evs) != 0 {
		t.Fatalf("cross-app events leaked")
	}

	// 撤回最后一条消息应更新 last_message 预览。
	if _, _, err := env.store.RecallMessage(ctx, testAppID, conv.ID, m2.ID, "1"); err != nil {
		t.Fatalf("recall latest: %v", err)
	}
	convAfter, _ := env.store.FindConversationByID(ctx, testAppID, conv.ID)
	if convAfter.LastMessage != "[消息已撤回]" {
		t.Fatalf("last message not updated: %q", convAfter.LastMessage)
	}
	// 撤回非最后一条不应覆盖 last_message。
	_, _, _ = env.store.SendMessage(ctx, SendMessageInput{
		AppID: testAppID, ConversationID: conv.ID, FromUID: "1", ToUID: "2",
		Type: imapi.MessageTypeText, Content: "第三条",
	})
	if _, _, err := env.store.RecallMessage(ctx, testAppID, conv.ID, m1.ID, "1"); err != nil {
		t.Fatalf("recall older: %v", err)
	}
	convAfter, _ = env.store.FindConversationByID(ctx, testAppID, conv.ID)
	if convAfter.LastMessage != "第三条" {
		t.Fatalf("last message overwritten by older recall: %q", convAfter.LastMessage)
	}
}
