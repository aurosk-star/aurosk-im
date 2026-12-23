package cluster

import (
	"errors"
	"fmt"
	"io"
	"log"
	"reflect"
	"testing"
	"time"
)

func TestNormalizeSeeds(t *testing.T) {
	got := normalizeSeeds([]string{" a:1 ", "", "a:1", "b:2"})
	want := []string{"a:1", "b:2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeSeeds = %v, want %v", got, want)
	}
}

func TestSeedReachable(t *testing.T) {
	alive := map[string]struct{}{"127.0.0.1:7946": {}}
	if !seedReachable("127.0.0.1:7946", alive) {
		t.Fatal("expected reachable seed to match alive member")
	}
	if seedReachable("127.0.0.1:7947", alive) {
		t.Fatal("expected different port to be unreachable")
	}
	if seedReachable("bad-address", alive) {
		t.Fatal("expected malformed seed to be unreachable")
	}
}

func TestSeedReachableHostname(t *testing.T) {
	alive := map[string]struct{}{"127.0.0.1:7946": {}, "127.0.0.1:7948": {}}
	if !seedReachable("localhost:7946", alive) {
		t.Fatal("expected localhost seed to resolve and match alive member")
	}
	if seedReachable("localhost:7947", alive) {
		t.Fatal("expected unresolved port to be unreachable")
	}
}

func TestTryJoinWithTimeoutEdgeCases(t *testing.T) {
	var nilMgr *Manager
	if n, err := nilMgr.tryJoinWithTimeout([]string{"127.0.0.1:1"}, time.Second); n != 0 || err != nil {
		t.Fatalf("nil manager tryJoinWithTimeout = (%d, %v), want (0, nil)", n, err)
	}
	p := freePort(t)
	mgr, err := New(Options{
		NodeID:        "join-edge",
		BindAddr:      "127.0.0.1",
		BindPort:      p,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p,
		GRPCAddr:      "127.0.0.1:19009",
		InternalURL:   "http://127.0.0.1:18089",
		Logger:        log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatalf("create manager: %v", err)
	}
	defer mgr.Leave()
	if n, err := mgr.tryJoinWithTimeout(nil, time.Second); n != 0 || err != nil {
		t.Fatalf("empty seeds tryJoinWithTimeout = (%d, %v), want (0, nil)", n, err)
	}
	mgr.joining.Store(true)
	if _, err := mgr.tryJoinWithTimeout([]string{"127.0.0.1:1"}, time.Second); !errors.Is(err, errJoinInProgress) {
		t.Fatalf("concurrent join err = %v, want errJoinInProgress", err)
	}
}

func TestManagerSeedsLifecycle(t *testing.T) {
	var nilMgr *Manager
	if nilMgr.Seeds() != nil {
		t.Fatal("nil manager Seeds should be nil")
	}
	nilMgr.SyncSeeds([]string{"127.0.0.1:1"})

	p1 := freePort(t)
	p2 := freePort(t)
	logger := log.New(io.Discard, "", 0)
	n1, err := New(Options{
		NodeID:        "seed-1",
		BindAddr:      "127.0.0.1",
		BindPort:      p1,
		AdvertiseAddr: "127.0.0.1",
		AdvertisePort: p1,
		GRPCAddr:      "127.0.0.1:19001",
		InternalURL:   "http://127.0.0.1:18081",
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("create n1: %v", err)
	}
	defer n1.Leave()
	n2, err := New(Options{
		NodeID:        "seed-2",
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

	if got := n2.Seeds(); len(got) != 0 {
		t.Fatalf("initial seeds = %v, want empty", got)
	}
	seedAddr := fmt.Sprintf("127.0.0.1:%d", p1)
	n2.SyncSeeds([]string{" " + seedAddr + " ", seedAddr, ""})
	got := n2.Seeds()
	if !reflect.DeepEqual(got, []string{seedAddr}) {
		t.Fatalf("Seeds = %v, want [%s]", got, seedAddr)
	}
	// 副本语义：修改返回值不应影响内部状态。
	got[0] = "changed:1"
	if again := n2.Seeds(); len(again) != 1 || again[0] != seedAddr {
		t.Fatalf("Seeds should return a copy, got %v", again)
	}
	waitFor(t, 5*time.Second, func() bool {
		return len(n1.Nodes()) == 2 && len(n2.Nodes()) == 2
	})
	// 重复同步相同 seed 幂等。
	n2.SyncSeeds([]string{seedAddr})
	if got := n2.Seeds(); len(got) != 1 || got[0] != seedAddr {
		t.Fatalf("seeds after idempotent sync = %v", got)
	}
	// 移除 seed 后不再保留。
	n2.SyncSeeds([]string{"127.0.0.1:1"})
	if got := n2.Seeds(); len(got) != 1 || got[0] != "127.0.0.1:1" {
		t.Fatalf("seeds after replace = %v", got)
	}
	if err := n2.Leave(); err != nil {
		t.Fatalf("leave n2: %v", err)
	}
	n2.SyncSeeds([]string{"127.0.0.1:2"})
	if got := n2.Seeds(); len(got) != 1 || got[0] != "127.0.0.1:1" {
		t.Fatalf("closed manager should ignore SyncSeeds, got %v", got)
	}
}
