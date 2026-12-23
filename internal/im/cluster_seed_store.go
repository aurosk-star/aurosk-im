package im

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const clusterSeedsInitializedID = "seeds_initialized"

// ClusterSeed 是保存在共享 MongoDB 中的集群 seed 地址。
type ClusterSeed struct {
	Address   string    `bson:"_id" json:"address"`
	CreatedBy string    `bson:"created_by" json:"created_by"`
	CreatedAt time.Time `bson:"created_at" json:"created_at"`
}

type clusterMetaDoc struct {
	ID          string    `bson:"_id"`
	Initialized bool      `bson:"initialized"`
	UpdatedAt   time.Time `bson:"updated_at"`
}

// ErrClusterSeedNotFound 表示待删除的 seed 不存在。
var ErrClusterSeedNotFound = errors.New("cluster seed not found")

// ListClusterSeeds 返回全部集群 seed，按创建时间升序。
func (s *Store) ListClusterSeeds(ctx context.Context) ([]ClusterSeed, error) {
	if s == nil || s.clusterSeeds == nil {
		return nil, nil
	}
	cursor, err := s.clusterSeeds.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	out := make([]ClusterSeed, 0)
	if err := cursor.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// AddClusterSeed 幂等新增集群 seed；已存在时保留原始创建信息。
func (s *Store) AddClusterSeed(ctx context.Context, address, createdBy string) (ClusterSeed, error) {
	if s == nil || s.clusterSeeds == nil {
		return ClusterSeed{}, errors.New("cluster seed store unavailable")
	}
	now := s.now()
	_, err := s.clusterSeeds.UpdateOne(ctx,
		bson.M{"_id": address},
		bson.D{{Key: "$setOnInsert", Value: bson.D{
			{Key: "address", Value: address},
			{Key: "created_by", Value: createdBy},
			{Key: "created_at", Value: now},
		}}},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return ClusterSeed{}, err
	}
	var seed ClusterSeed
	if err := s.clusterSeeds.FindOne(ctx, bson.M{"_id": address}).Decode(&seed); err != nil {
		return ClusterSeed{}, err
	}
	return seed, nil
}

// DeleteClusterSeed 删除指定 seed，返回是否实际删除了文档。
func (s *Store) DeleteClusterSeed(ctx context.Context, address string) (bool, error) {
	if s == nil || s.clusterSeeds == nil {
		return false, errors.New("cluster seed store unavailable")
	}
	res, err := s.clusterSeeds.DeleteOne(ctx, bson.M{"_id": address})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}

// ClusterSeedsInitialized 返回是否已把配置文件中的初始 seed 迁移到数据库。
func (s *Store) ClusterSeedsInitialized(ctx context.Context) (bool, error) {
	if s == nil || s.clusterMeta == nil {
		return false, nil
	}
	var doc clusterMetaDoc
	err := s.clusterMeta.FindOne(ctx, bson.M{"_id": clusterSeedsInitializedID}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return doc.Initialized, nil
}

// MarkClusterSeedsInitialized 标记初始 seed 已完成迁移。
func (s *Store) MarkClusterSeedsInitialized(ctx context.Context) error {
	if s == nil || s.clusterMeta == nil {
		return nil
	}
	_, err := s.clusterMeta.UpdateOne(ctx,
		bson.M{"_id": clusterSeedsInitializedID},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "initialized", Value: true},
			{Key: "updated_at", Value: s.now()},
		}}},
		options.UpdateOne().SetUpsert(true),
	)
	return err
}
