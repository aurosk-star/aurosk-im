package im

import (
	"context"
	"testing"
)

func TestPresenceStoreIntegration(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	store := env.store

	if err := store.PresenceOnline(ctx, testAppID, "u1", "node-a"); err != nil {
		t.Fatalf("online u1 node-a: %v", err)
	}
	if err := store.PresenceOnline(ctx, testAppID, "u1", "node-b"); err != nil {
		t.Fatalf("online u1 node-b: %v", err)
	}
	// 幂等 upsert
	if err := store.PresenceOnline(ctx, testAppID, "u1", "node-a"); err != nil {
		t.Fatalf("online u1 node-a again: %v", err)
	}
	if err := store.PresenceOnline(ctx, testAppID, "u2", "node-a"); err != nil {
		t.Fatalf("online u2: %v", err)
	}

	nodes, err := store.PresenceNodes(ctx, testAppID, "u1")
	if err != nil || len(nodes) != 2 {
		t.Fatalf("PresenceNodes = %v, %v", nodes, err)
	}
	online, err := store.PresenceOnlineMap(ctx, testAppID, []string{"u1", "u2", "u3"})
	if err != nil || !online["u1"] || !online["u2"] || online["u3"] {
		t.Fatalf("PresenceOnlineMap = %+v, %v", online, err)
	}
	users, err := store.PresenceOnlineUsers(ctx, testAppID)
	if err != nil || len(users) != 3 {
		t.Fatalf("PresenceOnlineUsers len = %d, err = %v", len(users), err)
	}

	if err := store.PresenceRefreshBatch(ctx, []PresenceEntry{{AppID: testAppID, UID: "u1", NodeID: "node-a"}}); err != nil {
		t.Fatalf("refresh batch: %v", err)
	}
	if err := store.PresenceOffline(ctx, testAppID, "u1", "node-b"); err != nil {
		t.Fatalf("offline u1 node-b: %v", err)
	}
	nodes, err = store.PresenceNodes(ctx, testAppID, "u1")
	if err != nil || len(nodes) != 1 || nodes[0] != "node-a" {
		t.Fatalf("PresenceNodes after offline = %v, %v", nodes, err)
	}

	// 空输入与 nil store 路径
	if m, err := store.PresenceOnlineMap(ctx, testAppID, nil); err != nil || len(m) != 0 {
		t.Fatalf("empty map = %v, %v", m, err)
	}
	if err := store.PresenceRefreshBatch(ctx, nil); err != nil {
		t.Fatalf("empty refresh: %v", err)
	}
	var nilStore *Store
	if err := nilStore.PresenceOnline(ctx, testAppID, "u1", "node-a"); err != nil {
		t.Fatalf("nil store online: %v", err)
	}
	if nodes, err := nilStore.PresenceNodes(ctx, testAppID, "u1"); err != nil || nodes != nil {
		t.Fatalf("nil store nodes: %v, %v", nodes, err)
	}
}
