package im

import (
	"context"
	"testing"
	"time"
)

func TestHubNodesAndOnlineUsersWithoutRedis(t *testing.T) {
	hub := NewHub(HubOptions{InstanceID: "inst-a", PublicURL: "http://im.local", Version: "9.9.9"})
	hub.Start(context.Background())
	t.Cleanup(hub.Close)

	if hub.InstanceID() != "inst-a" || hub.PublicURL() != "http://im.local" || hub.Version() != "9.9.9" {
		t.Fatalf("unexpected hub metadata: id=%s url=%s ver=%s", hub.InstanceID(), hub.PublicURL(), hub.Version())
	}
	if hub.StartedAt().IsZero() {
		t.Error("StartedAt should be set")
	}

	c := NewClient(testAppID, "u1", hub, nil)
	hub.Register(c)
	t.Cleanup(func() { hub.Unregister(c); c.Close() })
	other := NewClient("other-app", "u2", hub, nil)
	hub.Register(other)
	t.Cleanup(func() { hub.Unregister(other); other.Close() })

	nodes := hub.Nodes(context.Background())
	if len(nodes) != 1 {
		t.Fatalf("expected 1 local node, got %d", len(nodes))
	}
	n := nodes[0]
	if n.InstanceID != "inst-a" || n.Status != "alive" || !n.Local || n.OnlineConnections != 2 || n.Hostname == "" {
		t.Errorf("unexpected local node: %+v", n)
	}

	users := hub.OnlineUsers(context.Background(), testAppID)
	if len(users) != 1 || users[0].UID != "u1" || !users[0].Local {
		t.Fatalf("unexpected online users: %+v", users)
	}
	if len(users[0].Instances) != 1 || users[0].Instances[0] != "inst-a" {
		t.Errorf("unexpected instances: %+v", users[0].Instances)
	}

}

func TestHubNodesStaleFiltering(t *testing.T) {
	// 未启用集群时仅返回本地节点。
	hub := NewHub(HubOptions{InstanceID: "local"})
	hub.Start(context.Background())
	t.Cleanup(hub.Close)
	nodes := hub.Nodes(context.Background())
	if len(nodes) != 1 || !nodes[0].Local || nodes[0].StartedAt.IsZero() || nodes[0].LastHeartbeat.IsZero() {
		t.Fatalf("unexpected nodes: %+v", nodes)
	}
	if time.Since(nodes[0].LastHeartbeat) > time.Minute {
		t.Errorf("last heartbeat too old: %v", nodes[0].LastHeartbeat)
	}
}
