package im

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const (
	authCacheTTL        = 2 * time.Second
	maxAuthCacheEntries = 1024
)

type appAuthCacheEntry struct {
	app     App
	expires time.Time
}

type userAuthCacheEntry struct {
	user    User
	expires time.Time
}

// Store 封装 IM 独立 MongoDB 的全部数据访问。
type Store struct {
	client        *mongo.Client
	db            *mongo.Database
	apps          *mongo.Collection
	users         *mongo.Collection
	conversations *mongo.Collection
	messages      *mongo.Collection
	blocks        *mongo.Collection
	mutes         *mongo.Collection
	events        *mongo.Collection
	counters      *mongo.Collection
	migrations    *mongo.Collection
	presence      *mongo.Collection
	clusterSeeds  *mongo.Collection
	clusterMeta   *mongo.Collection
	rateCounters  *mongo.Collection
	loginGuards   *mongo.Collection
	now           func() time.Time

	authCacheMu sync.Mutex
	appCache    map[string]appAuthCacheEntry
	userCache   map[string]userAuthCacheEntry
}

// Connect 连接 MongoDB，校验连通性与副本集，返回 Store。
func Connect(ctx context.Context, uri, database string) (*Store, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("connect mongo: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("ping mongo: %w", err)
	}
	if err := checkReplicaSet(ctx, client); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	return newStore(client, database), nil
}

func newStore(client *mongo.Client, database string) *Store {
	db := client.Database(database)
	return &Store{
		client:        client,
		db:            db,
		apps:          db.Collection(collApps),
		users:         db.Collection(collUsers),
		conversations: db.Collection(collConversations),
		messages:      db.Collection(collMessages),
		blocks:        db.Collection(collBlocks),
		mutes:         db.Collection(collMutes),
		events:        db.Collection(collEvents),
		counters:      db.Collection(collCounters),
		migrations:    db.Collection(collMigrations),
		presence:      db.Collection(collPresence),
		clusterSeeds:  db.Collection(collClusterSeeds),
		clusterMeta:   db.Collection(collClusterMeta),
		rateCounters:  db.Collection(collRateLimitCounters),
		loginGuards:   db.Collection(collLoginGuards),
		now:           func() time.Time { return time.Now().UTC() },
		appCache:      make(map[string]appAuthCacheEntry),
		userCache:     make(map[string]userAuthCacheEntry),
	}
}

// invalidateAppAuthCache 清除指定应用的鉴权缓存（应用状态/密钥变更后调用）。
func (s *Store) invalidateAppAuthCache(appID string) {
	s.authCacheMu.Lock()
	delete(s.appCache, appID)
	s.authCacheMu.Unlock()
}

// invalidateUserAuthCache 清除指定用户的鉴权缓存（状态/token_version 变更后调用）。
func (s *Store) invalidateUserAuthCache(appID, uid string) {
	s.authCacheMu.Lock()
	delete(s.userCache, userDocID(appID, uid))
	s.authCacheMu.Unlock()
}

func (s *Store) pruneAppAuthCacheLocked(now time.Time) {
	if len(s.appCache) < maxAuthCacheEntries {
		return
	}
	for k, entry := range s.appCache {
		if !now.Before(entry.expires) {
			delete(s.appCache, k)
		}
	}
	if len(s.appCache) >= maxAuthCacheEntries*2 {
		clear(s.appCache)
	}
}

func (s *Store) pruneUserAuthCacheLocked(now time.Time) {
	if len(s.userCache) < maxAuthCacheEntries {
		return
	}
	for k, entry := range s.userCache {
		if !now.Before(entry.expires) {
			delete(s.userCache, k)
		}
	}
	if len(s.userCache) >= maxAuthCacheEntries*2 {
		clear(s.userCache)
	}
}

// invalidateAuthCache 清除指定应用及其全部用户的鉴权缓存（测试或运维直接改库后使用）。
func (s *Store) invalidateAuthCache(appID string) {
	prefix := appID + ":"
	s.authCacheMu.Lock()
	delete(s.appCache, appID)
	for k := range s.userCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.userCache, k)
		}
	}
	s.authCacheMu.Unlock()
}

func checkReplicaSet(ctx context.Context, client *mongo.Client) error {
	var hello struct {
		SetName string `bson:"setName"`
	}
	if err := client.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return fmt.Errorf("check mongo replica set: %w", err)
	}
	if hello.SetName == "" {
		return fmt.Errorf("mongo must run as a replica set (transactions required)")
	}
	return nil
}

// Close 关闭 MongoDB 连接。
func (s *Store) Close(ctx context.Context) error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Disconnect(ctx)
}

// Ping 检查 MongoDB 可用性。
func (s *Store) Ping(ctx context.Context) error {
	return s.client.Ping(ctx, nil)
}

// EnsureIndexes 幂等创建全部集合索引与计数器文档。
func (s *Store) EnsureIndexes(ctx context.Context) error {
	// 先迁移历史会话类型并移除旧的单聊唯一索引，避免群聊文档缺少 user_a/user_b 时触发唯一冲突。
	if err := s.migrateConversationIndexes(ctx); err != nil {
		return err
	}
	indexes := []struct {
		coll   *mongo.Collection
		models []mongo.IndexModel
	}{
		{
			coll: s.users,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "uid", Value: 1}}, Options: options.Index().SetUnique(true)},
			},
		},
		{
			coll: s.conversations,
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
				{
					Keys:    bson.D{{Key: "app_id", Value: 1}, {Key: "type", Value: 1}, {Key: "last_message_at", Value: -1}},
					Options: options.Index().SetName("idx_conversations_type_last_message"),
				},
			},
		},
		{
			coll: s.messages,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "conversation_id", Value: 1}, {Key: "seq", Value: 1}}, Options: options.Index().SetUnique(true)},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "conversation_id", Value: 1}, {Key: "created_at", Value: 1}}},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "sender_uid", Value: 1}}},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "created_at", Value: 1}}, Options: options.Index().SetName("idx_messages_app_created")},
				{
					Keys:    bson.D{{Key: "app_id", Value: 1}, {Key: "sender_uid", Value: 1}, {Key: "client_msg_id", Value: 1}},
					Options: options.Index().SetName("uniq_client_msg").SetUnique(true).SetPartialFilterExpression(bson.M{"client_msg_id": bson.M{"$type": "string"}}),
				},
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "idempotency_key", Value: 1}}, Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.M{"idempotency_key": bson.M{"$type": "string"}})},
			},
		},
		{
			coll: s.blocks,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "blocker_uid", Value: 1}, {Key: "blocked_uid", Value: 1}}, Options: options.Index().SetUnique(true)},
			},
		},
		{
			coll: s.mutes,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "uid", Value: 1}}, Options: options.Index().SetUnique(true)},
			},
		},
		{
			coll: s.events,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "_id", Value: 1}}},
				{Keys: bson.D{{Key: "created_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(7 * 24 * 3600)},
			},
		},
		{
			coll: s.presence,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "app_id", Value: 1}, {Key: "uid", Value: 1}, {Key: "node_id", Value: 1}}, Options: options.Index().SetUnique(true)},
				{Keys: bson.D{{Key: "updated_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(int32(presenceTTL / time.Second))},
			},
		},
		{
			coll: s.clusterSeeds,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "created_at", Value: 1}}},
			},
		},
		{
			coll: s.rateCounters,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
			},
		},
		{
			coll: s.loginGuards,
			models: []mongo.IndexModel{
				{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
			},
		},
	}
	for _, item := range indexes {
		if len(item.models) == 0 {
			continue
		}
		if _, err := item.coll.Indexes().CreateMany(ctx, item.models); err != nil {
			return fmt.Errorf("ensure indexes on %s: %w", item.coll.Name(), err)
		}
	}
	for _, name := range []string{counterConversation, counterMessage, counterEvent} {
		_, err := s.counters.UpdateOne(ctx,
			bson.M{"_id": name},
			bson.D{{Key: "$setOnInsert", Value: bson.D{{Key: "seq", Value: int64(0)}}}},
			options.UpdateOne().SetUpsert(true),
		)
		if err != nil && !mongo.IsDuplicateKeyError(err) {
			return fmt.Errorf("init counter %s: %w", name, err)
		}
	}
	return nil
}

// BootstrapApp 幂等创建应用；已存在时不覆盖已有密钥。
func (s *Store) BootstrapApp(ctx context.Context, appID, name, appKey string) error {
	if strings.TrimSpace(appID) == "" || strings.TrimSpace(appKey) == "" {
		return fmt.Errorf("bootstrap app_id and app_key are required")
	}
	if strings.TrimSpace(name) == "" {
		name = appID
	}
	now := s.now()
	_, err := s.apps.InsertOne(ctx, App{
		ID:         appID,
		Name:       name,
		APIKeyHash: HashAppKey(appKey),
		Disabled:   false,
		CreatedAt:  now,
		UpdatedAt:  now,
	})
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("bootstrap app: %w", err)
	}
	return nil
}

// GetApp 查询应用。
func (s *Store) GetApp(ctx context.Context, appID string) (*App, error) {
	now := s.now()
	s.authCacheMu.Lock()
	if entry, ok := s.appCache[appID]; ok {
		if now.Before(entry.expires) {
			app := entry.app
			s.authCacheMu.Unlock()
			return &app, nil
		}
		delete(s.appCache, appID)
	}
	s.authCacheMu.Unlock()
	var app App
	if err := s.apps.FindOne(ctx, bson.M{"_id": appID}).Decode(&app); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrAppNotFound
		}
		return nil, err
	}
	s.authCacheMu.Lock()
	if s.appCache == nil {
		s.appCache = make(map[string]appAuthCacheEntry)
	}
	s.pruneAppAuthCacheLocked(now)
	s.appCache[appID] = appAuthCacheEntry{app: app, expires: now.Add(authCacheTTL)}
	s.authCacheMu.Unlock()
	return &app, nil
}

// UpdateRateLimit 持久化应用的聊天限流配置。
func (s *Store) UpdateRateLimit(ctx context.Context, appID string, cfg imapi.RateLimitConfig) error {
	defer s.invalidateAppAuthCache(appID)
	res, err := s.apps.UpdateOne(ctx,
		bson.M{"_id": appID},
		bson.D{{Key: "$set", Value: bson.D{{Key: "rate_limit", Value: cfg}, {Key: "updated_at", Value: s.now()}}}},
	)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrAppNotFound
	}
	return nil
}

// UpsertUser 创建或更新用户资料。
func (s *Store) UpsertUser(ctx context.Context, appID, uid string, p imapi.UserProfile) (*User, error) {
	if strings.TrimSpace(uid) == "" {
		return nil, badRequest("用户ID无效")
	}
	defer s.invalidateUserAuthCache(appID, uid)
	now := s.now()
	if p.Status == "" {
		p.Status = "active"
	}
	var user User
	err := s.users.FindOneAndUpdate(ctx,
		bson.M{"_id": userDocID(appID, uid)},
		bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "app_id", Value: appID},
				{Key: "uid", Value: uid},
				{Key: "nickname", Value: p.Nickname},
				{Key: "avatar", Value: p.Avatar},
				{Key: "status", Value: p.Status},
				{Key: "updated_at", Value: now},
			}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "created_at", Value: now}}},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&user)
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			// 并发 upsert 冲突时重试一次查询。
			if err2 := s.users.FindOne(ctx, bson.M{"_id": userDocID(appID, uid)}).Decode(&user); err2 == nil {
				return &user, nil
			}
		}
		return nil, fmt.Errorf("upsert user: %w", err)
	}
	return &user, nil
}

// EnsureUser 仅在用户不存在时创建最小记录。
func (s *Store) EnsureUser(ctx context.Context, appID, uid string) error {
	if strings.TrimSpace(uid) == "" {
		return badRequest("用户ID无效")
	}
	defer s.invalidateUserAuthCache(appID, uid)
	now := s.now()
	_, err := s.users.UpdateOne(ctx,
		bson.M{"_id": userDocID(appID, uid)},
		bson.D{{Key: "$setOnInsert", Value: bson.D{
			{Key: "app_id", Value: appID},
			{Key: "uid", Value: uid},
			{Key: "nickname", Value: ""},
			{Key: "avatar", Value: ""},
			{Key: "status", Value: "active"},
			{Key: "created_at", Value: now},
			{Key: "updated_at", Value: now},
		}}},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("ensure user: %w", err)
	}
	return nil
}

// GetUser 查询单个用户。
func (s *Store) GetUser(ctx context.Context, appID, uid string) (*User, error) {
	key := userDocID(appID, uid)
	now := s.now()
	s.authCacheMu.Lock()
	if entry, ok := s.userCache[key]; ok {
		if now.Before(entry.expires) {
			user := entry.user
			s.authCacheMu.Unlock()
			return &user, nil
		}
		delete(s.userCache, key)
	}
	s.authCacheMu.Unlock()
	var user User
	if err := s.users.FindOne(ctx, bson.M{"_id": key}).Decode(&user); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	s.authCacheMu.Lock()
	if s.userCache == nil {
		s.userCache = make(map[string]userAuthCacheEntry)
	}
	s.pruneUserAuthCacheLocked(now)
	s.userCache[key] = userAuthCacheEntry{user: user, expires: now.Add(authCacheTTL)}
	s.authCacheMu.Unlock()
	return &user, nil
}

// RevokeUserTokens 递增用户 token_version，使已签发 token 立即失效。
func (s *Store) RevokeUserTokens(ctx context.Context, appID, uid string) (*User, error) {
	defer s.invalidateUserAuthCache(appID, uid)
	var user User
	if err := s.users.FindOneAndUpdate(ctx,
		bson.M{"_id": userDocID(appID, uid)},
		bson.D{
			{Key: "$inc", Value: bson.D{{Key: "token_version", Value: int64(1)}}},
			{Key: "$set", Value: bson.D{{Key: "updated_at", Value: s.now()}}},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&user); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// GetUsers 批量查询用户资料。
func (s *Store) GetUsers(ctx context.Context, appID string, uids []string) (map[string]*User, error) {
	out := make(map[string]*User, len(uids))
	if len(uids) == 0 {
		return out, nil
	}
	cur, err := s.users.Find(ctx, bson.M{"app_id": appID, "uid": bson.M{"$in": uids}})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var u User
		if err := cur.Decode(&u); err != nil {
			return nil, err
		}
		out[u.UID] = &u
	}
	return out, cur.Err()
}

func normalizePair(a, b string) (string, string) {
	if a > b {
		return b, a
	}
	return a, b
}

// GetOrCreateConversation 获取或创建两人会话。
func (s *Store) GetOrCreateConversation(ctx context.Context, appID, uidA, uidB string) (*Conversation, error) {
	if uidA == uidB {
		return nil, badRequest("不能创建自聊会话")
	}
	a, b := normalizePair(uidA, uidB)
	filter := bson.M{
		"app_id":     appID,
		"user_a_uid": a,
		"user_b_uid": b,
		"type":       bson.M{"$ne": imapi.ConversationTypeGroup},
	}
	var conv Conversation
	err := s.conversations.FindOne(ctx, filter).Decode(&conv)
	if err == nil {
		return &conv, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, err
	}
	id, err := s.nextID(ctx, counterConversation)
	if err != nil {
		return nil, err
	}
	now := s.now()
	conv = Conversation{
		ID:        id,
		AppID:     appID,
		Type:      imapi.ConversationTypeDirect,
		UserAUID:  a,
		UserBUID:  b,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := s.conversations.InsertOne(ctx, conv); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			var existing Conversation
			if err2 := s.conversations.FindOne(ctx, filter).Decode(&existing); err2 == nil {
				return &existing, nil
			}
		}
		return nil, fmt.Errorf("create conversation: %w", err)
	}
	return &conv, nil
}

// FindConversationByID 按 ID 查询会话（限定 app_id）。
func (s *Store) FindConversationByID(ctx context.Context, appID string, convID int64) (*Conversation, error) {
	var conv Conversation
	if err := s.conversations.FindOne(ctx, bson.M{"_id": convID, "app_id": appID}).Decode(&conv); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrConversationNotFound
		}
		return nil, err
	}
	return &conv, nil
}

// FindConversations 查询用户参与的单聊与群聊会话，按最后消息时间倒序（无消息会话排后）。
func (s *Store) FindConversations(ctx context.Context, appID, uid string) ([]*Conversation, error) {
	cur, err := s.conversations.Find(ctx,
		bson.M{"app_id": appID, "$or": bson.A{
			bson.M{"user_a_uid": uid},
			bson.M{"user_b_uid": uid},
			bson.M{"type": imapi.ConversationTypeGroup, "members.uid": uid},
		}},
		options.Find().SetSort(bson.D{{Key: "last_message_at", Value: -1}, {Key: "_id", Value: -1}}),
	)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*Conversation
	for cur.Next(ctx) {
		var conv Conversation
		if err := cur.Decode(&conv); err != nil {
			return nil, err
		}
		out = append(out, &conv)
	}
	return out, cur.Err()
}

// FindConversationsPage 分页查询用户参与的会话，按最后消息时间倒序。
func (s *Store) FindConversationsPage(ctx context.Context, appID, uid string, limit, offset int) ([]*Conversation, error) {
	findOpts := options.Find().SetSort(bson.D{{Key: "last_message_at", Value: -1}, {Key: "_id", Value: -1}})
	if limit > 0 {
		findOpts = findOpts.SetLimit(int64(limit))
	}
	if offset > 0 {
		findOpts = findOpts.SetSkip(int64(offset))
	}
	cur, err := s.conversations.Find(ctx,
		bson.M{"app_id": appID, "$or": bson.A{
			bson.M{"user_a_uid": uid},
			bson.M{"user_b_uid": uid},
			bson.M{"type": imapi.ConversationTypeGroup, "members.uid": uid},
		}},
		findOpts,
	)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]*Conversation, 0)
	for cur.Next(ctx) {
		var conv Conversation
		if err := cur.Decode(&conv); err != nil {
			return nil, err
		}
		out = append(out, &conv)
	}
	return out, cur.Err()
}

// FindUnreadConversations 仅查询存在未读的会话，用于 WS 建连同步帧，避免扫描全部会话。
func (s *Store) FindUnreadConversations(ctx context.Context, appID, uid string, limit int) ([]*Conversation, error) {
	findOpts := options.Find().SetSort(bson.D{{Key: "last_message_at", Value: -1}, {Key: "_id", Value: -1}})
	if limit > 0 {
		findOpts = findOpts.SetLimit(int64(limit))
	}
	cur, err := s.conversations.Find(ctx,
		bson.M{"app_id": appID, "$or": bson.A{
			bson.M{"user_a_uid": uid, "user_a_unread": bson.M{"$gt": 0}},
			bson.M{"user_b_uid": uid, "user_b_unread": bson.M{"$gt": 0}},
			bson.M{"type": imapi.ConversationTypeGroup, "members": bson.M{"$elemMatch": bson.M{"uid": uid, "unread": bson.M{"$gt": 0}}}},
		}},
		findOpts,
	)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]*Conversation, 0)
	for cur.Next(ctx) {
		var conv Conversation
		if err := cur.Decode(&conv); err != nil {
			return nil, err
		}
		out = append(out, &conv)
	}
	return out, cur.Err()
}

// nextID 原子分配全局自增 ID。
func (s *Store) nextID(ctx context.Context, name string) (int64, error) {
	var counter Counter
	err := s.counters.FindOneAndUpdate(ctx,
		bson.M{"_id": name},
		bson.D{{Key: "$inc", Value: bson.D{{Key: "seq", Value: int64(1)}}}},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&counter)
	if err != nil {
		return 0, fmt.Errorf("allocate %s id: %w", name, err)
	}
	return counter.Seq, nil
}

// withTx 在 MongoDB 多文档事务中执行 fn，自动重试瞬时冲突。
func (s *Store) withTx(ctx context.Context, fn func(sc context.Context) error) error {
	session, err := s.client.StartSession()
	if err != nil {
		return fmt.Errorf("start session: %w", err)
	}
	defer session.EndSession(ctx)
	_, err = session.WithTransaction(ctx, func(sc context.Context) (any, error) {
		return nil, fn(sc)
	})
	return err
}

// SendMessageInput 是写入消息事务的输入。
type SendMessageInput struct {
	AppID          string
	ConversationID int64
	FromUID        string
	ToUID          string
	Type           string
	Content        string
	MediaURL       string
	MediaMeta      map[string]any
	ClientMsgID    string
	IdempotencyKey string
	Now            time.Time
}

// FindMessageByIdempotencyKey 按幂等键查询已存在的消息，不存在时返回 nil。
func (s *Store) FindMessageByIdempotencyKey(ctx context.Context, appID, key string) (*Message, error) {
	var msg Message
	if err := s.messages.FindOne(ctx, bson.M{"app_id": appID, "idempotency_key": key}).Decode(&msg); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}
		return nil, err
	}
	return &msg, nil
}

// FindMessageByClientMsgID 按 (app_id, sender_uid, client_msg_id) 查询已存在的客户端消息。
func (s *Store) FindMessageByClientMsgID(ctx context.Context, appID, senderUID, clientMsgID string) (*Message, error) {
	if clientMsgID == "" {
		return nil, nil
	}
	var msg Message
	if err := s.messages.FindOne(ctx, bson.M{
		"app_id":        appID,
		"sender_uid":    senderUID,
		"client_msg_id": clientMsgID,
	}).Decode(&msg); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}
		return nil, err
	}
	return &msg, nil
}

// SendMessage 在事务内分配 seq、递增未读、写入消息与 message.created 事件。
// 消息/事件 ID 在事务外预先分配（允许空洞），避免全局计数器成为跨会话事务写冲突热点。
// 支持 idempotency_key（系统消息）与 client_msg_id（客户端消息）幂等。
func (s *Store) SendMessage(ctx context.Context, in SendMessageInput) (*Message, *Conversation, error) {
	msg, conv, _, err := s.sendMessage(ctx, in)
	return msg, conv, err
}

func (s *Store) sendMessage(ctx context.Context, in SendMessageInput) (*Message, *Conversation, bool, error) {
	if in.IdempotencyKey != "" {
		if existing, err := s.FindMessageByIdempotencyKey(ctx, in.AppID, in.IdempotencyKey); err != nil {
			return nil, nil, false, err
		} else if existing != nil {
			conv, cerr := s.FindConversationByID(ctx, in.AppID, existing.ConversationID)
			if cerr != nil {
				conv = nil
			}
			return existing, conv, false, nil
		}
	}
	if in.ClientMsgID != "" {
		if existing, err := s.FindMessageByClientMsgID(ctx, in.AppID, in.FromUID, in.ClientMsgID); err != nil {
			return nil, nil, false, err
		} else if existing != nil {
			conv, cerr := s.FindConversationByID(ctx, in.AppID, existing.ConversationID)
			if cerr != nil {
				conv = nil
			}
			return existing, conv, false, nil
		}
	}

	now := in.Now.UTC()
	if now.IsZero() {
		now = s.now()
	}
	// 在事务外分配全局 ID，避免事务内竞争 counters 单文档。
	msgID, err := s.nextID(ctx, counterMessage)
	if err != nil {
		return nil, nil, false, err
	}
	eventID, err := s.nextID(ctx, counterEvent)
	if err != nil {
		return nil, nil, false, err
	}

	var outMsg *Message
	var outConv *Conversation
	err = s.withTx(ctx, func(sc context.Context) error {
		var conv Conversation
		if err := s.conversations.FindOne(sc, bson.M{"_id": in.ConversationID, "app_id": in.AppID}).Decode(&conv); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return ErrConversationNotFound
			}
			return err
		}
		if !conv.IsParticipant(in.FromUID) {
			return forbidden("无权访问")
		}
		var update bson.D
		findOpts := options.FindOneAndUpdate().SetReturnDocument(options.After)
		if conv.IsGroup() {
			// 群聊：last_seq 自增，除发送者外全部成员的未读数 +1。
			update = bson.D{
				{Key: "$inc", Value: bson.D{
					{Key: "last_seq", Value: int64(1)},
					{Key: "members.$[m].unread", Value: 1},
				}},
				{Key: "$set", Value: bson.D{
					{Key: "last_message", Value: makeLastMsgPreview(in.Type, in.Content)},
					{Key: "last_message_at", Value: now},
					{Key: "updated_at", Value: now},
				}},
			}
			findOpts = findOpts.SetArrayFilters([]any{bson.M{"m.uid": bson.M{"$ne": in.FromUID}}})
		} else {
			unreadField := "user_a_unread"
			if in.FromUID == conv.UserAUID {
				unreadField = "user_b_unread"
			}
			update = bson.D{
				{Key: "$inc", Value: bson.D{{Key: "last_seq", Value: int64(1)}, {Key: unreadField, Value: 1}}},
				{Key: "$set", Value: bson.D{
					{Key: "last_message", Value: makeLastMsgPreview(in.Type, in.Content)},
					{Key: "last_message_at", Value: now},
					{Key: "updated_at", Value: now},
				}},
			}
		}
		var convAfter Conversation
		if err := s.conversations.FindOneAndUpdate(sc,
			bson.M{"_id": in.ConversationID, "app_id": in.AppID},
			update,
			findOpts,
		).Decode(&convAfter); err != nil {
			return err
		}
		msg := &Message{
			ID:             msgID,
			AppID:          in.AppID,
			ConversationID: in.ConversationID,
			SenderUID:      in.FromUID,
			Seq:            convAfter.LastSeq,
			Type:           in.Type,
			Content:        in.Content,
			MediaURL:       in.MediaURL,
			MediaMeta:      in.MediaMeta,
			CreatedAt:      now,
			ClientMsgID:    in.ClientMsgID,
			IdempotencyKey: in.IdempotencyKey,
		}
		if _, err := s.messages.InsertOne(sc, msg); err != nil {
			return err
		}
		eventPayload := map[string]any{
			"conversation_id": in.ConversationID,
			"message_id":      msgID,
			"from_uid":        in.FromUID,
			"created_at":      formatTime(now),
		}
		if convAfter.IsGroup() {
			eventPayload["group_id"] = in.ConversationID
			eventPayload["member_count"] = len(convAfter.Members)
		} else {
			eventPayload["to_uid"] = in.ToUID
		}
		event := EventDoc{
			ID:        eventID,
			AppID:     in.AppID,
			Type:      imapi.EventMessageCreated,
			Payload:   eventPayload,
			CreatedAt: now,
		}
		if _, err := s.events.InsertOne(sc, event); err != nil {
			return err
		}
		outMsg = msg
		outConv = &convAfter
		return nil
	})
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			if in.IdempotencyKey != "" {
				if existing, ferr := s.FindMessageByIdempotencyKey(ctx, in.AppID, in.IdempotencyKey); ferr == nil && existing != nil {
					conv, cerr := s.FindConversationByID(ctx, in.AppID, existing.ConversationID)
					if cerr != nil {
						conv = nil
					}
					return existing, conv, false, nil
				}
			}
			if in.ClientMsgID != "" {
				if existing, ferr := s.FindMessageByClientMsgID(ctx, in.AppID, in.FromUID, in.ClientMsgID); ferr == nil && existing != nil {
					conv, cerr := s.FindConversationByID(ctx, in.AppID, existing.ConversationID)
					if cerr != nil {
						conv = nil
					}
					return existing, conv, false, nil
				}
			}
		}
		return nil, nil, false, err
	}
	return outMsg, outConv, true, nil
}

// MarkRead 在事务内标记对端消息已读、清零未读并推进 last_read_seq。
func (s *Store) MarkRead(ctx context.Context, appID string, convID int64, uid string) (int64, *Conversation, error) {
	var lastRead int64
	var convAfter *Conversation
	err := s.withTx(ctx, func(sc context.Context) error {
		var conv Conversation
		if err := s.conversations.FindOne(sc, bson.M{"_id": convID, "app_id": appID}).Decode(&conv); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return ErrConversationNotFound
			}
			return err
		}
		if !conv.IsParticipant(uid) {
			return forbidden("无权访问")
		}
		now := s.now()
		if conv.IsGroup() {
			// 群聊：仅清零当前成员的未读数并推进其 last_read_seq，不写全局消息 read_at。
			member := conv.Member(uid)
			if member == nil {
				return forbidden("无权访问")
			}
			newLast := member.LastReadSeq
			if conv.LastSeq > newLast {
				newLast = conv.LastSeq
			}
			var updated Conversation
			if err := s.conversations.FindOneAndUpdate(sc,
				bson.M{"_id": convID, "app_id": appID, "type": imapi.ConversationTypeGroup, "members.uid": uid},
				bson.D{{Key: "$set", Value: bson.D{
					{Key: "members.$[m].unread", Value: 0},
					{Key: "members.$[m].last_read_seq", Value: newLast},
					{Key: "updated_at", Value: now},
				}}},
				options.FindOneAndUpdate().
					SetArrayFilters([]any{bson.M{"m.uid": uid}}).
					SetReturnDocument(options.After),
			).Decode(&updated); err != nil {
				if errors.Is(err, mongo.ErrNoDocuments) {
					return forbidden("无权访问")
				}
				return err
			}
			lastRead = newLast
			convAfter = &updated
			return nil
		}
		peer := conv.Peer(uid)

		var maxMsg struct {
			Seq int64 `bson:"seq"`
		}
		err := s.messages.FindOne(sc,
			bson.M{"app_id": appID, "conversation_id": convID, "sender_uid": peer},
			options.FindOne().SetSort(bson.D{{Key: "seq", Value: -1}}).SetProjection(bson.D{{Key: "seq", Value: 1}}),
		).Decode(&maxMsg)
		if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
			return err
		}
		if maxMsg.Seq > 0 {
			if _, err := s.messages.UpdateMany(sc,
				bson.M{"app_id": appID, "conversation_id": convID, "sender_uid": peer, "read_at": nil},
				bson.D{{Key: "$set", Value: bson.D{{Key: "read_at", Value: now}}}},
			); err != nil {
				return err
			}
		}
		unreadField := "user_a_unread"
		readField := "user_a_last_read_seq"
		if uid != conv.UserAUID {
			unreadField = "user_b_unread"
			readField = "user_b_last_read_seq"
		}
		pipeline := bson.A{
			bson.D{{Key: "$set", Value: bson.D{
				{Key: unreadField, Value: 0},
				{Key: readField, Value: bson.D{{Key: "$max", Value: bson.A{"$" + readField, maxMsg.Seq}}}},
				{Key: "updated_at", Value: now},
			}}},
		}
		var updated Conversation
		if err := s.conversations.FindOneAndUpdate(sc,
			bson.M{"_id": convID, "app_id": appID},
			pipeline,
			options.FindOneAndUpdate().SetReturnDocument(options.After),
		).Decode(&updated); err != nil {
			return err
		}
		lastRead = maxMsg.Seq
		convAfter = &updated
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return lastRead, convAfter, nil
}

// GetMessages 按 seq 倒序游标分页查询消息。
func (s *Store) GetMessages(ctx context.Context, appID string, convID, cursor int64, pageSize int) ([]*Message, bool, error) {
	filter := bson.M{"app_id": appID, "conversation_id": convID}
	if cursor > 0 {
		filter["seq"] = bson.M{"$lt": cursor}
	}
	return s.findMessages(ctx, filter, pageSize)
}

// SearchMessages 使用转义后的正则做中文子串搜索，过滤已撤回消息。
func (s *Store) SearchMessages(ctx context.Context, appID string, convID int64, query string, cursor int64, pageSize int) ([]*Message, bool, error) {
	filter := bson.M{
		"app_id":          appID,
		"conversation_id": convID,
		"content":         bson.M{"$regex": regexp.QuoteMeta(query), "$options": "i"},
		"recalled_at":     nil,
	}
	if cursor > 0 {
		filter["seq"] = bson.M{"$lt": cursor}
	}
	return s.findMessages(ctx, filter, pageSize)
}

func (s *Store) findMessages(ctx context.Context, filter bson.M, pageSize int) ([]*Message, bool, error) {
	cur, err := s.messages.Find(ctx, filter,
		options.Find().SetSort(bson.D{{Key: "seq", Value: -1}}).SetLimit(int64(pageSize+1)),
	)
	if err != nil {
		return nil, false, err
	}
	defer cur.Close(ctx)
	out := make([]*Message, 0, pageSize)
	for cur.Next(ctx) {
		var m Message
		if err := cur.Decode(&m); err != nil {
			return nil, false, err
		}
		out = append(out, &m)
	}
	if err := cur.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > pageSize
	if hasMore {
		out = out[:pageSize]
	}
	return out, hasMore, nil
}

// RecallMessage 在事务内撤回消息（仅发送者、2 分钟内），并同步会话最新消息预览。
func (s *Store) RecallMessage(ctx context.Context, appID string, convID, msgID int64, uid string) (*Message, *Conversation, error) {
	var outMsg *Message
	var outConv *Conversation
	err := s.withTx(ctx, func(sc context.Context) error {
		var msg Message
		err := s.messages.FindOne(sc, bson.M{
			"_id":             msgID,
			"app_id":          appID,
			"conversation_id": convID,
			"sender_uid":      uid,
			"recalled_at":     nil,
		}).Decode(&msg)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return badRequest("消息不存在或无权撤回")
			}
			return err
		}
		now := s.now()
		if now.Sub(msg.CreatedAt) > 2*time.Minute {
			return badRequest("超过2分钟无法撤回")
		}
		res, err := s.messages.UpdateOne(sc,
			bson.M{"_id": msgID, "app_id": appID, "conversation_id": convID, "recalled_at": nil},
			bson.D{{Key: "$set", Value: bson.D{{Key: "recalled_at", Value: now}}}},
		)
		if err != nil {
			return err
		}
		if res.MatchedCount == 0 {
			return badRequest("消息不存在或无权撤回")
		}
		msg.RecalledAt = &now

		var latest Message
		if err := s.messages.FindOne(sc,
			bson.M{"app_id": appID, "conversation_id": convID},
			options.FindOne().SetSort(bson.D{{Key: "seq", Value: -1}}),
		).Decode(&latest); err == nil && latest.ID == msgID {
			// 在事务内更新会话，与并发 SendMessage 竞争时会触发写冲突重试，避免覆盖更新的预览。
			if _, err := s.conversations.UpdateOne(sc,
				bson.M{"_id": convID, "app_id": appID},
				bson.D{{Key: "$set", Value: bson.D{
					{Key: "last_message", Value: "[消息已撤回]"},
					{Key: "last_message_at", Value: now},
					{Key: "updated_at", Value: now},
				}}},
			); err != nil {
				return err
			}
		}
		var conv Conversation
		if err := s.conversations.FindOne(sc, bson.M{"_id": convID, "app_id": appID}).Decode(&conv); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return ErrConversationNotFound
			}
			return err
		}
		outMsg = &msg
		outConv = &conv
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return outMsg, outConv, nil
}

// SetBlock 幂等写入拉黑关系。
func (s *Store) SetBlock(ctx context.Context, appID, blocker, blocked string) error {
	now := s.now()
	_, err := s.blocks.UpdateOne(ctx,
		bson.M{"_id": blockDocID(appID, blocker, blocked)},
		bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "app_id", Value: appID},
				{Key: "blocker_uid", Value: blocker},
				{Key: "blocked_uid", Value: blocked},
			}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "created_at", Value: now}}},
		},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("set block: %w", err)
	}
	return nil
}

// DeleteBlock 幂等删除拉黑关系。
func (s *Store) DeleteBlock(ctx context.Context, appID, blocker, blocked string) error {
	_, err := s.blocks.DeleteOne(ctx, bson.M{"_id": blockDocID(appID, blocker, blocked)})
	return err
}

// IsBlocked 查询 blocker 是否拉黑 blocked。
func (s *Store) IsBlocked(ctx context.Context, appID, blocker, blocked string) (bool, error) {
	n, err := s.blocks.CountDocuments(ctx, bson.M{
		"app_id":      appID,
		"blocker_uid": blocker,
		"blocked_uid": blocked,
	})
	return n > 0, err
}

// SetMute 幂等写入禁言记录。
func (s *Store) SetMute(ctx context.Context, appID, uid string, until time.Time, reason string) error {
	now := s.now()
	_, err := s.mutes.UpdateOne(ctx,
		bson.M{"_id": muteDocID(appID, uid)},
		bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "app_id", Value: appID},
				{Key: "uid", Value: uid},
				{Key: "muted_until", Value: until.UTC()},
				{Key: "reason", Value: reason},
				{Key: "updated_at", Value: now},
			}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "created_at", Value: now}}},
		},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("set mute: %w", err)
	}
	return nil
}

// DeleteMute 幂等删除禁言记录。
func (s *Store) DeleteMute(ctx context.Context, appID, uid string) error {
	_, err := s.mutes.DeleteOne(ctx, bson.M{"_id": muteDocID(appID, uid)})
	return err
}

// IsMuted 判断用户当前是否处于禁言期。
func (s *Store) IsMuted(ctx context.Context, appID, uid string) (bool, error) {
	var m Mute
	err := s.mutes.FindOne(ctx, bson.M{"_id": muteDocID(appID, uid)}).Decode(&m)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return false, nil
		}
		return false, err
	}
	return m.MutedUntil.After(s.now()), nil
}

// ListEvents 按事件 ID 游标拉取事件。
func (s *Store) ListEvents(ctx context.Context, appID string, after int64, limit int) ([]EventDoc, bool, error) {
	cur, err := s.events.Find(ctx,
		bson.M{"app_id": appID, "_id": bson.M{"$gt": after}},
		options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(int64(limit+1)),
	)
	if err != nil {
		return nil, false, err
	}
	defer cur.Close(ctx)
	out := make([]EventDoc, 0, limit)
	for cur.Next(ctx) {
		var ev EventDoc
		if err := cur.Decode(&ev); err != nil {
			return nil, false, err
		}
		out = append(out, ev)
	}
	if err := cur.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}

func truncateStr(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func makeLastMsgPreview(msgType, content string) string {
	switch msgType {
	case imapi.MessageTypeImage:
		return "[图片]"
	case imapi.MessageTypeVoice:
		return "[语音]"
	case imapi.MessageTypeVideo:
		return "[视频]"
	case imapi.MessageTypeNote:
		return "[推文]"
	default:
		return truncateStr(content, 50)
	}
}

// DayCount 是监控趋势中的单日消息数量。
type DayCount struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

// CountUsers 统计应用用户总数。
func (s *Store) CountUsers(ctx context.Context, appID string) (int64, error) {
	return s.users.CountDocuments(ctx, bson.M{"app_id": appID})
}

// CountConversations 统计应用会话总数。
func (s *Store) CountConversations(ctx context.Context, appID string) (int64, error) {
	return s.conversations.CountDocuments(ctx, bson.M{"app_id": appID})
}

// CountMessages 统计应用消息总数。
func (s *Store) CountMessages(ctx context.Context, appID string) (int64, error) {
	return s.messages.CountDocuments(ctx, bson.M{"app_id": appID})
}

// CountMessagesSince 统计指定时间之后创建的消息数量。
func (s *Store) CountMessagesSince(ctx context.Context, appID string, since time.Time) (int64, error) {
	return s.messages.CountDocuments(ctx, bson.M{
		"app_id":     appID,
		"created_at": bson.M{"$gte": since.UTC()},
	})
}

// MessageTrend 按天聚合消息数量，返回指定时间之后有数据的日期计数。
func (s *Store) MessageTrend(ctx context.Context, appID string, since time.Time, loc *time.Location) ([]DayCount, error) {
	tz := "UTC"
	if loc != nil {
		tz = loc.String()
	}
	match := bson.D{{Key: "$match", Value: bson.M{
		"app_id":     appID,
		"created_at": bson.M{"$gte": since.UTC()},
	}}}
	group := bson.D{{Key: "$group", Value: bson.D{
		{Key: "_id", Value: bson.D{{Key: "$dateToString", Value: bson.D{
			{Key: "format", Value: "%Y-%m-%d"},
			{Key: "date", Value: "$created_at"},
			{Key: "timezone", Value: tz},
		}}}},
		{Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}},
	}}}
	cur, err := s.messages.Aggregate(ctx, mongo.Pipeline{match, group})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []DayCount
	for cur.Next(ctx) {
		var row struct {
			Date  string `bson:"_id"`
			Count int64  `bson:"count"`
		}
		if err := cur.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, DayCount{Date: row.Date, Count: row.Count})
	}
	return out, cur.Err()
}

// ListUsers 分页查询应用用户，支持按 uid 或昵称子串搜索。
func (s *Store) ListUsers(ctx context.Context, appID, query string, limit, offset int) ([]*User, int64, error) {
	filter := bson.M{"app_id": appID}
	if q := strings.TrimSpace(query); q != "" {
		rx := regexp.QuoteMeta(q)
		filter["$or"] = bson.A{
			bson.M{"uid": bson.M{"$regex": rx, "$options": "i"}},
			bson.M{"nickname": bson.M{"$regex": rx, "$options": "i"}},
		}
	}
	total, err := s.users.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, err
	}
	cur, err := s.users.Find(ctx, filter,
		options.Find().
			SetSort(bson.D{{Key: "updated_at", Value: -1}, {Key: "uid", Value: 1}}).
			SetSkip(int64(offset)).
			SetLimit(int64(limit)),
	)
	if err != nil {
		return nil, 0, err
	}
	defer cur.Close(ctx)
	out := make([]*User, 0, limit)
	for cur.Next(ctx) {
		var u User
		if err := cur.Decode(&u); err != nil {
			return nil, 0, err
		}
		out = append(out, &u)
	}
	return out, total, cur.Err()
}

// ListConversationsAdmin 分页查询应用会话（管理端），可按参与用户筛选。
func (s *Store) ListConversationsAdmin(ctx context.Context, appID, uid string, limit, offset int) ([]*Conversation, int64, error) {
	filter := bson.M{"app_id": appID}
	if uid = strings.TrimSpace(uid); uid != "" {
		filter["$or"] = bson.A{
			bson.M{"user_a_uid": uid},
			bson.M{"user_b_uid": uid},
			bson.M{"type": imapi.ConversationTypeGroup, "members.uid": uid},
		}
	}
	total, err := s.conversations.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, err
	}
	cur, err := s.conversations.Find(ctx, filter,
		options.Find().
			SetSort(bson.D{{Key: "last_message_at", Value: -1}, {Key: "_id", Value: -1}}).
			SetSkip(int64(offset)).
			SetLimit(int64(limit)),
	)
	if err != nil {
		return nil, 0, err
	}
	defer cur.Close(ctx)
	out := make([]*Conversation, 0, limit)
	for cur.Next(ctx) {
		var c Conversation
		if err := cur.Decode(&c); err != nil {
			return nil, 0, err
		}
		out = append(out, &c)
	}
	return out, total, cur.Err()
}

// ListRecentEvents 返回应用最近的事件（按事件 ID 倒序）。
func (s *Store) ListRecentEvents(ctx context.Context, appID string, limit int) ([]EventDoc, error) {
	cur, err := s.events.Find(ctx, bson.M{"app_id": appID},
		options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(int64(limit)),
	)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]EventDoc, 0, limit)
	for cur.Next(ctx) {
		var ev EventDoc
		if err := cur.Decode(&ev); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, cur.Err()
}

// ListApps 返回所有应用。
func (s *Store) ListApps(ctx context.Context) ([]*App, error) {
	cur, err := s.apps.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*App
	for cur.Next(ctx) {
		var app App
		if err := cur.Decode(&app); err != nil {
			return nil, err
		}
		out = append(out, &app)
	}
	return out, cur.Err()
}

// 供迁移工具与测试使用的小工具。
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func formatTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
