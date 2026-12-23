package cluster

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"testing"
	"time"
)

func TestDelegateMeta(t *testing.T) {
	d := &delegate{meta: NodeMeta{NodeID: "n1", GRPCAddr: "127.0.0.1:9090", InternalURL: "http://127.0.0.1:8081", PublicWSURL: "ws://127.0.0.1:8081/ws", Version: "v1"}}
	raw := d.NodeMeta(512)
	if len(raw) == 0 {
		t.Fatal("NodeMeta should encode metadata")
	}
	var got NodeMeta
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	if got.NodeID != "n1" || got.GRPCAddr != "127.0.0.1:9090" || got.InternalURL != "http://127.0.0.1:8081" {
		t.Fatalf("unexpected meta: %+v", got)
	}
	if d.NodeMeta(1) != nil {
		t.Fatal("NodeMeta should return nil when limit exceeded")
	}
	d.NotifyMsg([]byte("x"))
	if d.GetBroadcasts(0, 0) != nil {
		t.Fatal("GetBroadcasts should be nil")
	}
	if d.LocalState(true) != nil || d.LocalState(false) != nil {
		t.Fatal("LocalState should be nil")
	}
	d.MergeRemoteState([]byte("x"), true)
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("missing node_id should error")
	}
	if _, err := New(Options{NodeID: "n1"}); err == nil {
		t.Fatal("missing grpc_addr should error")
	}
	if _, err := New(Options{NodeID: "n1", GRPCAddr: "127.0.0.1:9090", SecretKey: "bad"}); err == nil {
		t.Fatal("invalid secret key length should error")
	}
	var m *Manager
	if m.NodeID() != "" {
		t.Fatal("nil manager NodeID should be empty")
	}
	if m.Nodes() != nil {
		t.Fatal("nil manager Nodes should be nil")
	}
	if _, ok := m.Node("x"); ok {
		t.Fatal("nil manager Node should not find")
	}
	if err := m.Leave(); err != nil {
		t.Fatalf("nil manager Leave should be nil: %v", err)
	}
}

func TestManagerDiscoveryAndLeave(t *testing.T) {
	p1 := freePort(t)
	p2 := freePort(t)
	logger := log.New(io.Discard, "", 0)

	n1, err := New(Options{
		NodeID:        "node-1",
		BindAddr:      "127.0.0.1",
		BindPort:      p1,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p1,
		GRPCAddr:      "127.0.0.1:19001",
		InternalURL:   "http://127.0.0.1:18081/",
		PublicBaseURL: "https://im1.example.com",
		PublicWSURL:   "ws://127.0.0.1:18081/ws",
		Version:       "v1",
		Hostname:      "host-1",
		StartedAt:     time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC),
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("create node1: %v", err)
	}
	defer n1.Leave()

	n2, err := New(Options{
		NodeID:        "node-2",
		BindAddr:      "127.0.0.1",
		BindPort:      p2,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p2,
		GRPCAddr:      "127.0.0.1:19002",
		InternalURL:   "http://127.0.0.1:18082",
		PublicBaseURL: "https://im2.example.com",
		PublicWSURL:   "ws://127.0.0.1:18082/ws",
		Version:       "v1",
		Seeds:         []string{fmt.Sprintf("127.0.0.1:%d", p1)},
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("create node2: %v", err)
	}
	defer n2.Leave()

	waitFor(t, 5*time.Second, func() bool {
		return len(n2.Nodes()) == 2 && len(n1.Nodes()) == 2
	})
	nodes := n2.Nodes()
	byID := make(map[string]Node, len(nodes))
	for _, n := range nodes {
		byID[n.NodeID] = n
	}
	self, ok := byID["node-2"]
	if !ok || !self.Local || self.Status != "alive" || self.GRPCAddr != "127.0.0.1:19002" || self.InternalURL != "http://127.0.0.1:18082" || self.PublicBaseURL != "https://im2.example.com" {
		t.Fatalf("unexpected self node: %+v", self)
	}
	peer, ok := byID["node-1"]
	if !ok || peer.Local || peer.GRPCAddr != "127.0.0.1:19001" || peer.InternalURL != "http://127.0.0.1:18081" || peer.PublicWSURL != "ws://127.0.0.1:18081/ws" || peer.PublicBaseURL != "https://im1.example.com" {
		t.Fatalf("unexpected peer node: %+v", peer)
	}
	if peer.Hostname != "host-1" || peer.StartedAt.IsZero() {
		t.Fatalf("peer metadata should include hostname and started_at: %+v", peer)
	}
	if got, ok := n2.Node("node-1"); !ok || got.NodeID != "node-1" {
		t.Fatalf("Node lookup failed: %+v %v", got, ok)
	}
	if n2.NodeID() != "node-2" {
		t.Fatalf("NodeID = %q", n2.NodeID())
	}

	if err := n2.Leave(); err != nil {
		t.Fatalf("leave node2: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		return len(n1.Nodes()) == 1
	})
}

func TestRetryJoinWhenSeedStartsLater(t *testing.T) {
	p1 := freePort(t)
	p2 := freePort(t)
	logger := log.New(io.Discard, "", 0)
	// node-1 先启动，种子 node-2 尚未启动，应后台重试并最终发现彼此。
	n1, err := New(Options{
		NodeID:        "retry-1",
		BindAddr:      "127.0.0.1",
		BindPort:      p1,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p1,
		GRPCAddr:      "127.0.0.1:19001",
		InternalURL:   "http://127.0.0.1:18081",
		Seeds:         []string{fmt.Sprintf("127.0.0.1:%d", p2)},
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("create n1: %v", err)
	}
	defer n1.Leave()
	time.Sleep(150 * time.Millisecond)
	n2, err := New(Options{
		NodeID:        "retry-2",
		BindAddr:      "127.0.0.1",
		BindPort:      p2,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p2,
		GRPCAddr:      "127.0.0.1:19002",
		InternalURL:   "http://127.0.0.1:18082",
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("create n2: %v", err)
	}
	defer n2.Leave()
	waitFor(t, 6*time.Second, func() bool {
		return len(n1.Nodes()) == 2 && len(n2.Nodes()) == 2
	})
}

func TestNewJoinSeedUnreachableDoesNotFail(t *testing.T) {
	p := freePort(t)
	n, err := New(Options{
		NodeID:        "solo",
		BindAddr:      "127.0.0.1",
		BindPort:      p,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p,
		GRPCAddr:      "127.0.0.1:19001",
		InternalURL:   "http://127.0.0.1:18081",
		Seeds:         []string{"127.0.0.1:1"},
		Logger:        log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatalf("unreachable seed should not fail startup: %v", err)
	}
	defer n.Leave()
	if len(n.Nodes()) != 1 {
		t.Fatalf("nodes = %d, want 1", len(n.Nodes()))
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 50; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := ln.Addr().(*net.TCPAddr).Port
		udp, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			_ = ln.Close()
			continue
		}
		_ = udp.Close()
		_ = ln.Close()
		return port
	}
	t.Fatal("failed to allocate free tcp/udp port")
	return 0
}

func TestChooseAdvertiseIPv4(t *testing.T) {
	ip := func(s string) net.IP { return net.ParseIP(s) }
	cases := []struct {
		name string
		ips  []net.IP
		want string
	}{
		{name: "skip loopback and pick private", ips: []net.IP{ip("127.0.0.1"), ip("172.22.0.7")}, want: "172.22.0.7"},
		{name: "skip link-local", ips: []net.IP{ip("169.254.1.2"), ip("10.0.0.5")}, want: "10.0.0.5"},
		{name: "fallback to public", ips: []net.IP{ip("127.0.0.1"), ip("8.8.8.8")}, want: "8.8.8.8"},
		{name: "only loopback", ips: []net.IP{ip("127.0.0.1"), ip("::1")}, want: ""},
		{name: "empty", ips: nil, want: ""},
	}
	for _, tc := range cases {
		if got := chooseAdvertiseIPv4(tc.ips); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	if got := resolveAdvertiseAddr("127.0.0.1"); got != "" {
		t.Fatalf("explicit bind address should not auto-detect, got %q", got)
	}
	autoMgr, err := New(Options{NodeID: "auto-node", BindAddr: "127.0.0.1", BindPort: freePort(t), AdvertiseAddr: "auto", GRPCAddr: "127.0.0.1:19090"})
	if err != nil {
		t.Fatalf("auto advertise should fall back to bind address: %v", err)
	}
	defer autoMgr.Leave()
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
