package im

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// PresenceEntry 表示用户在某个 IM 节点上的在线记录。
type PresenceEntry struct {
	AppID     string    `bson:"app_id"`
	UID       string    `bson:"uid"`
	NodeID    string    `bson:"node_id"`
	UpdatedAt time.Time `bson:"updated_at"`
}

func (s *Store) presenceCutoff() time.Time {
	return s.now().Add(-presenceTTL)
}

// PresenceOnline 注册用户在指定节点在线（幂等 upsert）。
func (s *Store) PresenceOnline(ctx context.Context, appID, uid, nodeID string) error {
	if s == nil || s.presence == nil {
		return nil
	}
	_, err := s.presence.UpdateOne(ctx,
		bson.M{"app_id": appID, "uid": uid, "node_id": nodeID},
		bson.D{{Key: "$set", Value: bson.D{{Key: "app_id", Value: appID}, {Key: "uid", Value: uid}, {Key: "node_id", Value: nodeID}, {Key: "updated_at", Value: s.now()}}}},
		options.UpdateOne().SetUpsert(true),
	)
	return err
}

// PresenceOffline 移除用户在指定节点的在线记录。
func (s *Store) PresenceOffline(ctx context.Context, appID, uid, nodeID string) error {
	if s == nil || s.presence == nil {
		return nil
	}
	_, err := s.presence.DeleteOne(ctx, bson.M{"app_id": appID, "uid": uid, "node_id": nodeID})
	return err
}

// PresenceRefreshBatch 批量刷新本节点在线用户的心跳时间。
func (s *Store) PresenceRefreshBatch(ctx context.Context, entries []PresenceEntry) error {
	if s == nil || s.presence == nil || len(entries) == 0 {
		return nil
	}
	now := s.now()
	models := make([]mongo.WriteModel, 0, len(entries))
	for _, e := range entries {
		models = append(models, mongo.NewUpdateOneModel().
			SetFilter(bson.M{"app_id": e.AppID, "uid": e.UID, "node_id": e.NodeID}).
			SetUpdate(bson.D{{Key: "$set", Value: bson.D{
				{Key: "app_id", Value: e.AppID},
				{Key: "uid", Value: e.UID},
				{Key: "node_id", Value: e.NodeID},
				{Key: "updated_at", Value: now},
			}}}).
			SetUpsert(true))
	}
	_, err := s.presence.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false))
	return err
}

// PresenceNodes 返回用户当前在线的节点 ID 列表（过滤已超过 TTL 的过期记录）。
func (s *Store) PresenceNodes(ctx context.Context, appID, uid string) ([]string, error) {
	if s == nil || s.presence == nil {
		return nil, nil
	}
	res := s.presence.Distinct(ctx, "node_id", bson.M{
		"app_id":     appID,
		"uid":        uid,
		"updated_at": bson.M{"$gte": s.presenceCutoff()},
	})
	if err := res.Err(); err != nil {
		return nil, err
	}
	var nodes []string
	if err := res.Decode(&nodes); err != nil {
		return nil, err
	}
	return nodes, nil
}

// PresenceOnlineMap 批量判断一组用户是否在线（任意节点上有未过期记录即在线）。
func (s *Store) PresenceOnlineMap(ctx context.Context, appID string, uids []string) (map[string]bool, error) {
	out := make(map[string]bool, len(uids))
	if s == nil || s.presence == nil || len(uids) == 0 {
		return out, nil
	}
	cur, err := s.presence.Find(ctx, bson.M{
		"app_id":     appID,
		"uid":        bson.M{"$in": uids},
		"updated_at": bson.M{"$gte": s.presenceCutoff()},
	}, options.Find().SetProjection(bson.M{"uid": 1}))
	if err != nil {
		return out, err
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var doc struct {
			UID string `bson:"uid"`
		}
		if err := cur.Decode(&doc); err == nil && doc.UID != "" {
			out[doc.UID] = true
		}
	}
	return out, cur.Err()
}

// PresenceOnlineUsers 返回应用当前全部在线记录（按 uid、node_id 排序由调用方处理）。
func (s *Store) PresenceOnlineUsers(ctx context.Context, appID string) ([]PresenceEntry, error) {
	if s == nil || s.presence == nil {
		return nil, nil
	}
	cur, err := s.presence.Find(ctx, bson.M{
		"app_id":     appID,
		"updated_at": bson.M{"$gte": s.presenceCutoff()},
	})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []PresenceEntry
	for cur.Next(ctx) {
		var e PresenceEntry
		if err := cur.Decode(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, cur.Err()
}
