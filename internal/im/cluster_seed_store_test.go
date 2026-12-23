package im

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestClusterSeedStoreLifecycle(t *testing.T) {
	uri := requireMongoURI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("connect mongo: %v", err)
	}
	dbName := fmt.Sprintf("im_seed_test_%d", time.Now().UnixNano())
	store := newStore(client, dbName)
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dropCancel()
		_ = client.Database(dbName).Drop(dropCtx)
		_ = client.Disconnect(dropCtx)
	})
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatalf("ensure indexes: %v", err)
	}

	initialized, err := store.ClusterSeedsInitialized(ctx)
	if err != nil {
		t.Fatalf("initialized check: %v", err)
	}
	if initialized {
		t.Fatal("expected seeds not initialized initially")
	}
	if err := store.MarkClusterSeedsInitialized(ctx); err != nil {
		t.Fatalf("mark initialized: %v", err)
	}
	initialized, err = store.ClusterSeedsInitialized(ctx)
	if err != nil || !initialized {
		t.Fatalf("initialized = %v, err = %v, want true", initialized, err)
	}

	seed, err := store.AddClusterSeed(ctx, "192.168.1.21:17946", "admin")
	if err != nil {
		t.Fatalf("add seed: %v", err)
	}
	if seed.Address != "192.168.1.21:17946" || seed.CreatedBy != "admin" || seed.CreatedAt.IsZero() {
		t.Fatalf("unexpected seed: %+v", seed)
	}
	// 幂等新增应保留首次创建信息。
	dup, err := store.AddClusterSeed(ctx, "192.168.1.21:17946", "other")
	if err != nil {
		t.Fatalf("duplicate add: %v", err)
	}
	if dup.CreatedBy != "admin" {
		t.Fatalf("duplicate seed created_by = %q, want admin", dup.CreatedBy)
	}
	list, err := store.ListClusterSeeds(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list seeds = %+v, err = %v", list, err)
	}
	deleted, err := store.DeleteClusterSeed(ctx, "192.168.1.21:17946")
	if err != nil || !deleted {
		t.Fatalf("delete seed = %v, err = %v", deleted, err)
	}
	deleted, err = store.DeleteClusterSeed(ctx, "192.168.1.21:17946")
	if err != nil || deleted {
		t.Fatalf("delete missing seed = %v, err = %v", deleted, err)
	}
}
