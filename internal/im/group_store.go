package im

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const conversationMigrationName = "conversations-type-direct-v2"

// migrateConversationIndexes 执行一次性的会话结构迁移：
// 1) 将缺少 type 的历史会话回填为 direct；2) 移除旧的全量单聊唯一索引。
// 通过 migrations 集合中的完成标记与分布式锁保证多实例并发启动时只执行一次，
// 后续启动仅读取完成标记，不再做破坏性索引操作。
func (s *Store) migrateConversationIndexes(ctx context.Context) error {
	if s.migrationDone(ctx, conversationMigrationName) {
		return nil
	}
	lockID := "lock:" + conversationMigrationName
	acquired := false
	deadline := time.Now().Add(15 * time.Second)
	for {
		now := s.now()
		res, err := s.migrations.UpdateOne(ctx,
			bson.M{"_id": lockID, "$or": bson.A{
				bson.M{"expires_at": bson.M{"$exists": false}},
				bson.M{"expires_at": bson.M{"$lt": now}},
			}},
			bson.D{{Key: "$set", Value: bson.D{
				{Key: "expires_at", Value: now.Add(30 * time.Second)},
				{Key: "updated_at", Value: now},
			}}},
			options.UpdateOne().SetUpsert(true),
		)
		if err != nil {
			if mongo.IsDuplicateKeyError(err) {
				if s.migrationDone(ctx, conversationMigrationName) {
					return nil
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("等待会话索引迁移锁超时")
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return fmt.Errorf("acquire conversation migration lock: %w", err)
		}
		if res.UpsertedCount > 0 || res.MatchedCount > 0 {
			acquired = true
			break
		}
	}
	if !acquired {
		return fmt.Errorf("acquire conversation migration lock failed")
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = s.migrations.DeleteOne(cleanupCtx, bson.M{"_id": lockID})
	}()
	if s.migrationDone(ctx, conversationMigrationName) {
		return nil
	}

	if _, err := s.conversations.UpdateMany(ctx,
		bson.M{"$or": bson.A{
			bson.M{"type": bson.M{"$exists": false}},
			bson.M{"type": ""},
		}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "type", Value: imapi.ConversationTypeDirect}}}},
	); err != nil {
		return fmt.Errorf("migrate legacy conversations: %w", err)
	}

	cur, err := s.conversations.Indexes().List(ctx)
	if err != nil {
		return fmt.Errorf("list conversation indexes: %w", err)
	}
	var legacyNames []string
	for cur.Next(ctx) {
		var spec struct {
			Name    string `bson:"name"`
			Key     bson.M `bson:"key"`
			Unique  bool   `bson:"unique"`
			Partial bson.M `bson:"partialFilterExpression"`
		}
		if err := cur.Decode(&spec); err != nil {
			cur.Close(ctx)
			return fmt.Errorf("decode conversation index: %w", err)
		}
		if spec.Unique && len(spec.Partial) == 0 && len(spec.Key) == 3 &&
			spec.Key["app_id"] != nil && spec.Key["user_a_uid"] != nil && spec.Key["user_b_uid"] != nil {
			legacyNames = append(legacyNames, spec.Name)
		}
	}
	if err := cur.Err(); err != nil {
		cur.Close(ctx)
		return err
	}
	cur.Close(ctx)
	for _, name := range legacyNames {
		if err := s.conversations.Indexes().DropOne(ctx, name); err != nil {
			return fmt.Errorf("drop legacy conversation index %s: %w", name, err)
		}
	}
	_, err = s.migrations.UpdateOne(ctx,
		bson.M{"_id": conversationMigrationName},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "status", Value: "done"},
			{Key: "finished_at", Value: s.now()},
		}}},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil {
		return fmt.Errorf("mark conversation migration done: %w", err)
	}
	return nil
}

func (s *Store) migrationDone(ctx context.Context, name string) bool {
	var doc bson.M
	err := s.migrations.FindOne(ctx, bson.M{"_id": name, "status": "done"}).Decode(&doc)
	return err == nil
}

// CreateGroup 创建群聊会话，创建者自动成为群主。
func (s *Store) CreateGroup(ctx context.Context, appID, name, avatar, ownerUID string, memberUIDs []string) (*Conversation, error) {
	id, err := s.nextID(ctx, counterConversation)
	if err != nil {
		return nil, err
	}
	now := s.now()
	members := make([]ConversationMember, 0, len(memberUIDs)+1)
	members = append(members, ConversationMember{
		UID:      ownerUID,
		Role:     imapi.GroupRoleOwner,
		JoinedAt: now,
	})
	for _, uid := range memberUIDs {
		members = append(members, ConversationMember{
			UID:      uid,
			Role:     imapi.GroupRoleMember,
			JoinedAt: now,
		})
	}
	conv := Conversation{
		ID:        id,
		AppID:     appID,
		Type:      imapi.ConversationTypeGroup,
		Name:      name,
		Avatar:    avatar,
		OwnerUID:  ownerUID,
		Members:   members,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := s.conversations.InsertOne(ctx, conv); err != nil {
		return nil, fmt.Errorf("create group: %w", err)
	}
	return &conv, nil
}

// FindGroups 查询用户加入的群聊，按最后消息时间倒序。
func (s *Store) FindGroups(ctx context.Context, appID, uid string) ([]*Conversation, error) {
	cur, err := s.conversations.Find(ctx,
		bson.M{"app_id": appID, "type": imapi.ConversationTypeGroup, "members.uid": uid},
		options.Find().SetSort(bson.D{{Key: "last_message_at", Value: -1}, {Key: "_id", Value: -1}}),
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

// UpdateGroupInfo 更新群名称/头像，nil 表示不修改。
func (s *Store) UpdateGroupInfo(ctx context.Context, appID string, convID int64, name, avatar *string) (*Conversation, error) {
	set := bson.D{{Key: "updated_at", Value: s.now()}}
	if name != nil {
		set = append(set, bson.E{Key: "name", Value: *name})
	}
	if avatar != nil {
		set = append(set, bson.E{Key: "avatar", Value: *avatar})
	}
	var conv Conversation
	if err := s.conversations.FindOneAndUpdate(ctx,
		bson.M{"_id": convID, "app_id": appID, "type": imapi.ConversationTypeGroup},
		bson.D{{Key: "$set", Value: set}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&conv); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrConversationNotFound
		}
		return nil, err
	}
	return &conv, nil
}

// AddGroupMembers 追加群成员；已存在的成员由调用方预先过滤。
// 过滤条件中使用 $expr 原子校验成员上限，避免并发添加超过 maxGroupMembers。
func (s *Store) AddGroupMembers(ctx context.Context, appID string, convID int64, uids []string) (*Conversation, error) {
	if len(uids) == 0 {
		return s.FindConversationByID(ctx, appID, convID)
	}
	if len(uids) > maxGroupMembers {
		return nil, badRequest("群成员数量不能超过500人")
	}
	now := s.now()
	newMembers := make([]ConversationMember, 0, len(uids))
	for _, uid := range uids {
		newMembers = append(newMembers, ConversationMember{
			UID:      uid,
			Role:     imapi.GroupRoleMember,
			JoinedAt: now,
		})
	}
	var conv Conversation
	err := s.conversations.FindOneAndUpdate(ctx,
		bson.M{
			"_id":         convID,
			"app_id":      appID,
			"type":        imapi.ConversationTypeGroup,
			"members.uid": bson.M{"$nin": uids},
			"$expr":       bson.M{"$lte": bson.A{bson.M{"$size": "$members"}, maxGroupMembers - len(uids)}},
		},
		bson.D{
			{Key: "$push", Value: bson.D{{Key: "members", Value: bson.D{{Key: "$each", Value: newMembers}}}}},
			{Key: "$set", Value: bson.D{{Key: "updated_at", Value: now}}},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&conv)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			existing, ferr := s.FindConversationByID(ctx, appID, convID)
			if ferr != nil {
				return nil, ferr
			}
			if existing.IsGroup() && len(existing.Members)+len(uids) > maxGroupMembers {
				return nil, badRequest("群成员数量不能超过500人")
			}
			return existing, nil
		}
		return nil, fmt.Errorf("add group members: %w", err)
	}
	return &conv, nil
}

// RemoveGroupMember 从群聊移除指定成员。
func (s *Store) RemoveGroupMember(ctx context.Context, appID string, convID int64, uid string) (*Conversation, error) {
	now := s.now()
	var conv Conversation
	err := s.conversations.FindOneAndUpdate(ctx,
		bson.M{"_id": convID, "app_id": appID, "type": imapi.ConversationTypeGroup, "members.uid": uid},
		bson.D{
			{Key: "$pull", Value: bson.D{{Key: "members", Value: bson.M{"uid": uid}}}},
			{Key: "$set", Value: bson.D{{Key: "updated_at", Value: now}}},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&conv)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, badRequest("成员不存在")
		}
		return nil, fmt.Errorf("remove group member: %w", err)
	}
	return &conv, nil
}

// SetGroupMemberRole 设置群成员角色（admin/member）。
func (s *Store) SetGroupMemberRole(ctx context.Context, appID string, convID int64, uid, role string) (*Conversation, error) {
	now := s.now()
	var conv Conversation
	err := s.conversations.FindOneAndUpdate(ctx,
		bson.M{"_id": convID, "app_id": appID, "type": imapi.ConversationTypeGroup, "members.uid": uid},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "members.$[m].role", Value: role},
			{Key: "updated_at", Value: now},
		}}},
		options.FindOneAndUpdate().
			SetArrayFilters([]any{bson.M{"m.uid": uid}}).
			SetReturnDocument(options.After),
	).Decode(&conv)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, badRequest("成员不存在")
		}
		return nil, fmt.Errorf("set group member role: %w", err)
	}
	return &conv, nil
}

// TransferGroupOwner 转让群主：新群主变为 owner，原群主降为 admin。
func (s *Store) TransferGroupOwner(ctx context.Context, appID string, convID int64, oldOwner, newOwner string) (*Conversation, error) {
	now := s.now()
	var out *Conversation
	err := s.withTx(ctx, func(sc context.Context) error {
		res, err := s.conversations.UpdateOne(sc,
			bson.M{
				"_id":         convID,
				"app_id":      appID,
				"type":        imapi.ConversationTypeGroup,
				"owner_uid":   oldOwner,
				"members.uid": newOwner,
			},
			bson.D{{Key: "$set", Value: bson.D{{Key: "members.$[n].role", Value: imapi.GroupRoleOwner}}}},
			options.UpdateOne().SetArrayFilters([]any{bson.M{"n.uid": newOwner}}),
		)
		if err != nil {
			return err
		}
		if res.MatchedCount == 0 {
			return forbidden("无权操作")
		}
		res, err = s.conversations.UpdateOne(sc,
			bson.M{"_id": convID, "app_id": appID, "type": imapi.ConversationTypeGroup, "owner_uid": oldOwner},
			bson.D{{Key: "$set", Value: bson.D{
				{Key: "owner_uid", Value: newOwner},
				{Key: "members.$[o].role", Value: imapi.GroupRoleAdmin},
				{Key: "updated_at", Value: now},
			}}},
			options.UpdateOne().SetArrayFilters([]any{bson.M{"o.uid": oldOwner}}),
		)
		if err != nil {
			return err
		}
		if res.MatchedCount == 0 {
			return forbidden("无权操作")
		}
		var conv Conversation
		if err := s.conversations.FindOne(sc, bson.M{"_id": convID, "app_id": appID}).Decode(&conv); err != nil {
			return err
		}
		out = &conv
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FindGroupsAdmin 分页查询群聊（管理端），支持按群名称/群主/成员 uid 搜索。
func (s *Store) FindGroupsAdmin(ctx context.Context, appID, query string, limit, offset int) ([]*Conversation, int64, error) {
	filter := bson.M{"app_id": appID, "type": imapi.ConversationTypeGroup}
	if q := strings.TrimSpace(query); q != "" {
		rx := regexp.QuoteMeta(q)
		filter["$or"] = bson.A{
			bson.M{"name": bson.M{"$regex": rx, "$options": "i"}},
			bson.M{"owner_uid": q},
			bson.M{"members.uid": q},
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

// DeleteGroup 解散群聊：先删除会话，再分批删除历史消息，避免大群消息量在单事务内长时间持锁。
func (s *Store) DeleteGroup(ctx context.Context, appID string, convID int64) error {
	var conv Conversation
	if err := s.conversations.FindOne(ctx, bson.M{
		"_id":    convID,
		"app_id": appID,
		"type":   imapi.ConversationTypeGroup,
	}).Decode(&conv); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return ErrConversationNotFound
		}
		return err
	}
	// 先清理消息再删除会话：即使中途失败，重试仍能定位会话并继续清理，避免会话已删导致消息永久残留。
	if err := s.deleteConversationMessages(ctx, appID, convID); err != nil {
		return err
	}
	res, err := s.conversations.DeleteOne(ctx, bson.M{
		"_id":    convID,
		"app_id": appID,
		"type":   imapi.ConversationTypeGroup,
	})
	if err != nil {
		return err
	}
	if res.DeletedCount == 0 {
		return ErrConversationNotFound
	}
	return nil
}

// deleteConversationMessages 按 _id 分批删除会话消息，每批独立短操作，降低大群解散时的锁竞争与事务超时风险。
func (s *Store) deleteConversationMessages(ctx context.Context, appID string, convID int64) error {
	const batchSize = 500
	for {
		cur, err := s.messages.Find(ctx,
			bson.M{"app_id": appID, "conversation_id": convID},
			options.Find().SetProjection(bson.M{"_id": 1}).SetLimit(batchSize),
		)
		if err != nil {
			return fmt.Errorf("find conversation messages for delete: %w", err)
		}
		ids := make([]any, 0, batchSize)
		for cur.Next(ctx) {
			var doc struct {
				ID any `bson:"_id"`
			}
			if err := cur.Decode(&doc); err != nil {
				cur.Close(ctx)
				return err
			}
			ids = append(ids, doc.ID)
		}
		curErr := cur.Err()
		cur.Close(ctx)
		if curErr != nil {
			return curErr
		}
		if len(ids) == 0 {
			return nil
		}
		if _, err := s.messages.DeleteMany(ctx, bson.M{"_id": bson.M{"$in": ids}}); err != nil {
			return fmt.Errorf("delete conversation messages batch: %w", err)
		}
		if len(ids) < batchSize {
			return nil
		}
	}
}

// AppendEvent 写入一条应用事件（分配事件 ID 并插入 events 集合）。
func (s *Store) AppendEvent(ctx context.Context, appID, typ string, payload map[string]any, at time.Time) error {
	if at.IsZero() {
		at = s.now()
	}
	id, err := s.nextID(ctx, counterEvent)
	if err != nil {
		return err
	}
	if payload == nil {
		payload = map[string]any{}
	}
	_, err = s.events.InsertOne(ctx, EventDoc{
		ID:        id,
		AppID:     appID,
		Type:      typ,
		Payload:   payload,
		CreatedAt: at.UTC(),
	})
	if err != nil {
		return fmt.Errorf("append event %s: %w", typ, err)
	}
	return nil
}
