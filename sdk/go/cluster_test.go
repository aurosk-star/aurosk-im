package imclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestClusterDirectoryNodes(t *testing.T) {
	var hits atomic.Int32
	var gotToken atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotToken.Store(r.Header.Get("X-Internal-Token"))
		if r.URL.Path != "/internal/v1/cluster/nodes" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"nodes":[
			{"node_id":"node-b","internal_url":"http://10.0.0.12:8081","public_base_url":"https://im2.example.com","public_ws_url":"wss://im2.example.com/ws","status":"alive"},
			{"node_id":"node-a","internal_url":"http://10.0.0.11:8081","public_base_url":"https://im1.example.com","public_ws_url":"wss://im1.example.com/ws","status":"alive"},
			{"node_id":"node-dead","status":"dead"},
			{"node_id":""}
		]}}`))
	}))
	defer server.Close()

	dir := NewClusterDirectory([]string{server.URL + "/"}, "internal-token-0123456789")
	nodes, err := dir.Nodes(context.Background())
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	if len(nodes) != 2 || nodes[0].NodeID != "node-a" || nodes[1].NodeID != "node-b" {
		t.Fatalf("unexpected nodes: %+v", nodes)
	}
	if gotToken.Load() != "internal-token-0123456789" {
		t.Fatalf("internal token header = %v", gotToken.Load())
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d", hits.Load())
	}
	// 第二次应命中缓存
	if _, err := dir.Nodes(context.Background()); err != nil {
		t.Fatalf("cached Nodes: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit, hits = %d", hits.Load())
	}
}

func TestClusterDirectoryFallbackAndErrors(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"nodes":[]}}`))
	}))
	defer empty.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"nodes":[{"node_id":"node-a","status":"alive"}]}}`))
	}))
	defer good.Close()

	dir := NewClusterDirectory([]string{bad.URL, empty.URL, good.URL}, "token")
	nodes, err := dir.Nodes(context.Background())
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != "node-a" {
		t.Fatalf("fallback Nodes = %+v, %v", nodes, err)
	}

	allBad := NewClusterDirectory([]string{bad.URL}, "token")
	if _, err := allBad.Nodes(context.Background()); err == nil {
		t.Fatal("expected error for bad seed")
	}
	allEmpty := NewClusterDirectory([]string{empty.URL}, "token")
	if _, err := allEmpty.Nodes(context.Background()); err == nil {
		t.Fatal("expected error for empty nodes")
	}
	if _, err := (*ClusterDirectory)(nil).Nodes(context.Background()); err == nil {
		t.Fatal("expected error for nil directory")
	}
	noSeeds := NewClusterDirectory(nil, "")
	if _, err := noSeeds.Nodes(context.Background()); err == nil {
		t.Fatal("expected error for empty seeds")
	}
}
