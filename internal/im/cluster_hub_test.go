package im

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/nodegrpc/nodev1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testInternalToken = "internal-token-0123456789"

type fakeCluster struct {
	self  string
	nodes []cluster.Node
}

func (f *fakeCluster) NodeID() string { return f.self }

func (f *fakeCluster) Nodes() []cluster.Node { return f.nodes }

func (f *fakeCluster) Node(nodeID string) (cluster.Node, bool) {
	for _, n := range f.nodes {
		if n.NodeID == nodeID {
			return n, true
		}
	}
	return cluster.Node{}, false
}

type fakeNodeService struct {
	nodev1.UnimplementedNodeServiceServer
	mu          sync.Mutex
	delivered   []*nodev1.DeliverRequest
	disconnects []*nodev1.DisconnectRequest
	nodeInfo    *nodev1.NodeInfo
	listNodes   []*nodev1.NodeInfo
	deliverErr  error
}

func (f *fakeNodeService) Deliver(ctx context.Context, req *nodev1.DeliverRequest) (*nodev1.DeliverResponse, error) {
	if f.deliverErr != nil {
		return nil, f.deliverErr
	}
	f.mu.Lock()
	f.delivered = append(f.delivered, req)
	f.mu.Unlock()
	return &nodev1.DeliverResponse{Delivered: req.GetUid() != "offline"}, nil
}

func (f *fakeNodeService) Disconnect(ctx context.Context, req *nodev1.DisconnectRequest) (*nodev1.DisconnectResponse, error) {
	f.mu.Lock()
	f.disconnects = append(f.disconnects, req)
	f.mu.Unlock()
	return &nodev1.DisconnectResponse{}, nil
}

func (f *fakeNodeService) GetNodeInfo(ctx context.Context, req *nodev1.GetNodeInfoRequest) (*nodev1.GetNodeInfoResponse, error) {
	return &nodev1.GetNodeInfoResponse{Node: f.nodeInfo}, nil
}

func (f *fakeNodeService) ListNodes(ctx context.Context, req *nodev1.ListNodesRequest) (*nodev1.ListNodesResponse, error) {
	return &nodev1.ListNodesResponse{Nodes: f.listNodes}, nil
}

func startNodeGRPCServer(t *testing.T, svc nodev1.NodeServiceServer, token string) (string, func()) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer(grpc.UnaryInterceptor(internalAuthInterceptor(token)))
	nodev1.RegisterNodeServiceServer(srv, svc)
	go func() { _ = srv.Serve(lis) }()
	return lis.Addr().String(), srv.Stop
}

func internalTokenCtx(token string) context.Context {
	if token == "" {
		return context.Background()
	}
	return metadata.AppendToOutgoingContext(context.Background(), internalTokenMetadataKey, token)
}

func TestHubClusterDeliveryNodesAndBroadcast(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()

	remoteStartedAt := time.Date(2026, 12, 23, 7, 0, 0, 0, time.UTC)
	remoteHeartbeat := time.Date(2026, 12, 23, 7, 1, 0, 0, time.UTC)
	svc := &fakeNodeService{
		nodeInfo: &nodev1.NodeInfo{
			InstanceId:        "node-b",
			Status:            "alive",
			StartedAt:         remoteStartedAt.Format(time.RFC3339Nano),
			LastHeartbeat:     remoteHeartbeat.Format(time.RFC3339Nano),
			OnlineConnections: 3,
			Hostname:          "node-b-host",
			Version:           "v2",
			Local:             true,
		},
	}
	grpcAddr, stop := startNodeGRPCServer(t, svc, testInternalToken)
	defer stop()

	fc := &fakeCluster{
		self: "node-a",
		nodes: []cluster.Node{
			{NodeID: "node-a", GRPCAddr: "127.0.0.1:19001", PublicBaseURL: "http://node-a:8081", PublicWSURL: "ws://node-a/ws", Status: "alive", Local: true},
			{NodeID: "node-b", GRPCAddr: grpcAddr, PublicBaseURL: "http://node-b:8081", PublicWSURL: "ws://node-b/ws", Status: "alive", Local: false},
		},
	}
	hub := NewHub(HubOptions{
		Presence:      env.store,
		Cluster:       fc,
		PublicURL:     "http://node-a:8081",
		PublicWSURL:   "ws://node-a/ws",
		Version:       "test",
		GRPCAddr:      "127.0.0.1:19001",
		InternalToken: testInternalToken,
	})
	hub.Start(ctx)
	defer hub.Close()

	if hub.InstanceID() != "node-a" {
		t.Fatalf("instance id = %q", hub.InstanceID())
	}
	if hub.InternalToken() != testInternalToken {
		t.Fatalf("internal token mismatch")
	}
	nodes := hub.Nodes(ctx)
	if len(nodes) != 2 || !nodes[0].Local || nodes[0].InstanceID != "node-a" || nodes[1].InstanceID != "node-b" {
		t.Fatalf("unexpected cluster nodes: %+v", nodes)
	}
	if nodes[0].StartedAt.IsZero() || nodes[0].LastHeartbeat.IsZero() {
		t.Errorf("local node times should be populated: %+v", nodes[0])
	}
	if nodes[0].GRPCAddress != "127.0.0.1:19001" {
		t.Errorf("local node grpc address = %q", nodes[0].GRPCAddress)
	}
	remote := nodes[1]
	if remote.Local || !remote.StartedAt.Equal(remoteStartedAt) || !remote.LastHeartbeat.Equal(remoteHeartbeat) ||
		remote.OnlineConnections != 3 || remote.Hostname != "node-b-host" || remote.Version != "v2" || remote.GRPCAddress != grpcAddr {
		t.Errorf("remote node should be enriched from node info grpc: %+v", remote)
	}
	cn := hub.ClusterNodes()
	if len(cn) != 2 || cn[1].GRPCAddr != grpcAddr {
		t.Fatalf("unexpected cluster nodes api: %+v", cn)
	}

	if err := env.store.PresenceOnline(ctx, testAppID, "peer", "node-b"); err != nil {
		t.Fatalf("presence online: %v", err)
	}
	if !hub.SendToUser(testAppID, "peer", []byte(`{"type":"message"}`)) {
		t.Fatal("expected cross-node delivery success")
	}
	svc.mu.Lock()
	if len(svc.delivered) != 1 || svc.delivered[0].GetUid() != "peer" || svc.delivered[0].GetAppId() != testAppID || len(svc.delivered[0].GetData()) == 0 {
		t.Fatalf("unexpected delivered request: %+v", svc.delivered)
	}
	svc.mu.Unlock()

	// 目标节点返回 delivered=false 时，发送端应视为未投递。
	if err := env.store.PresenceOnline(ctx, testAppID, "offline", "node-b"); err != nil {
		t.Fatalf("presence online offline: %v", err)
	}
	if hub.SendToUser(testAppID, "offline", []byte(`{}`)) {
		t.Fatal("expected delivered=false to be false")
	}

	// 在线状态与在线用户来自 MongoDB presence。
	status := hub.OnlineStatus(testAppID, []string{"peer", "nobody"})
	if !status["peer"] || status["nobody"] {
		t.Fatalf("unexpected online status: %+v", status)
	}
	if !hub.IsOnline(testAppID, "peer") || hub.IsOnline(testAppID, "nobody") {
		t.Fatalf("unexpected IsOnline result")
	}
	onlineUsers := hub.OnlineUsers(ctx, testAppID)
	if len(onlineUsers) != 2 {
		t.Fatalf("unexpected online users: %+v", onlineUsers)
	}

	hub.DisconnectUser(testAppID, "peer")
	hub.DisconnectApp(testAppID)
	svc.mu.Lock()
	if len(svc.disconnects) != 2 || svc.disconnects[0].GetAction() != "disconnect_user" || svc.disconnects[0].GetUid() != "peer" || svc.disconnects[1].GetAction() != "disconnect_app" {
		t.Fatalf("unexpected disconnects: %+v", svc.disconnects)
	}
	svc.mu.Unlock()
}

func TestHubLocalNodeUsesPublicURL(t *testing.T) {
	fc := &fakeCluster{self: "node-a", nodes: []cluster.Node{
		{NodeID: "node-a", GRPCAddr: "127.0.0.1:19001", InternalURL: "http://internal-node-a:8081", Status: "alive", Local: true},
	}}
	hub := NewHub(HubOptions{
		Cluster:   fc,
		PublicURL: "http://public-node-a:8081",
		GRPCAddr:  "127.0.0.1:19001",
	})
	defer hub.Close()
	nodes := hub.Nodes(context.Background())
	if len(nodes) != 1 {
		t.Fatalf("nodes len = %d, want 1", len(nodes))
	}
	if nodes[0].PublicURL != "http://public-node-a:8081" {
		t.Fatalf("local PublicURL = %q, want public URL", nodes[0].PublicURL)
	}
	// PublicURL 未配置时回退到 InternalURL。
	hubFallback := NewHub(HubOptions{Cluster: fc})
	defer hubFallback.Close()
	fallbackNodes := hubFallback.Nodes(context.Background())
	if len(fallbackNodes) != 1 || fallbackNodes[0].PublicURL != "http://internal-node-a:8081" {
		t.Fatalf("fallback PublicURL = %+v", fallbackNodes)
	}
}

func TestHubClusterDeliveryFailurePaths(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	svc := &fakeNodeService{deliverErr: status.Error(codes.Internal, "boom")}
	grpcAddr, stop := startNodeGRPCServer(t, svc, testInternalToken)
	defer stop()
	fc := &fakeCluster{self: "node-a", nodes: []cluster.Node{
		{NodeID: "node-a", Local: true, Status: "alive"},
		{NodeID: "node-b", GRPCAddr: grpcAddr, Status: "alive"},
	}}
	hub := NewHub(HubOptions{
		Presence:      env.store,
		Cluster:       fc,
		InternalToken: testInternalToken,
	})
	defer hub.Close()
	if err := env.store.PresenceOnline(ctx, testAppID, "u1", "node-b"); err != nil {
		t.Fatalf("presence online: %v", err)
	}
	if hub.SendToUser(testAppID, "u1", []byte(`{}`)) {
		t.Fatal("expected failure for grpc error")
	}
	// 未启用 store 的集群模式直接失败。
	hub2 := NewHub(HubOptions{Cluster: fc})
	defer hub2.Close()
	if hub2.SendToUser(testAppID, "u1", []byte(`{}`)) {
		t.Fatal("expected failure without store")
	}
}

func TestInternalClusterNodesHTTP(t *testing.T) {
	hub := NewHub(HubOptions{
		PublicURL:     "http://node-a:8081",
		PublicWSURL:   "ws://node-a/ws",
		Version:       "test",
		GRPCAddr:      "127.0.0.1:19001",
		InternalToken: testInternalToken,
	})
	defer hub.Close()
	router := NewRouter(HTTPDeps{Hub: hub, InternalToken: testInternalToken})

	// 无令牌 401
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/internal/v1/cluster/nodes", nil)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d", w.Code)
	}

	// 正确令牌返回本节点
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/internal/v1/cluster/nodes", nil)
	req.Header.Set("X-Internal-Token", testInternalToken)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("nodes status = %d body=%s", w.Code, w.Body.String())
	}
	var nodesResp struct {
		Code int `json:"code"`
		Data struct {
			Nodes []cluster.Node `json:"nodes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &nodesResp); err != nil || nodesResp.Code != 0 || len(nodesResp.Data.Nodes) != 1 || nodesResp.Data.Nodes[0].GRPCAddr != "127.0.0.1:19001" {
		t.Fatalf("unexpected nodes response: %s", w.Body.String())
	}

	// 旧的 HTTP 内部投递/断开/节点信息接口已移除
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/internal/v1/deliver"},
		{http.MethodPost, "/internal/v1/disconnect"},
		{http.MethodGet, "/internal/v1/node/info"},
	} {
		w = httptest.NewRecorder()
		req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		req.Header.Set("X-Internal-Token", testInternalToken)
		router.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404", tc.method, tc.path, w.Code)
		}
	}

	// hub 为空时返回空节点列表
	emptyRouter := NewRouter(HTTPDeps{InternalToken: testInternalToken})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/internal/v1/cluster/nodes", nil)
	req.Header.Set("X-Internal-Token", testInternalToken)
	emptyRouter.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"nodes":[]`) {
		t.Fatalf("empty nodes response: %d %s", w.Code, w.Body.String())
	}
}

func TestInternalAuthDisabledWhenTokenEmpty(t *testing.T) {
	hub := NewHub(HubOptions{PublicURL: "http://node-a:8081", PublicWSURL: "ws://node-a/ws"})
	defer hub.Close()
	router := NewRouter(HTTPDeps{Hub: hub})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/internal/v1/cluster/nodes", nil)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nodes status = %d, want 503", w.Code)
	}
}

func TestNodeGRPCService(t *testing.T) {
	fc := &fakeCluster{self: "node-a", nodes: []cluster.Node{
		{NodeID: "node-a", GRPCAddr: "127.0.0.1:19001", PublicBaseURL: "http://node-a:8081", Status: "alive", Local: true},
		{NodeID: "node-b", GRPCAddr: "127.0.0.1:19002", PublicBaseURL: "http://node-b:8081", Status: "alive"},
	}}
	hub := NewHub(HubOptions{
		Cluster:       fc,
		PublicURL:     "http://node-a:8081",
		PublicWSURL:   "ws://node-a/ws",
		Version:       "test",
		GRPCAddr:      "127.0.0.1:19001",
		InternalToken: testInternalToken,
	})
	defer hub.Close()
	srv := NewNodeGRPCServer(hub, testInternalToken)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	client := nodev1.NewNodeServiceClient(conn)

	// 缺少令牌 -> Unauthenticated
	if _, err := client.Deliver(context.Background(), &nodev1.DeliverRequest{AppId: "heart", Uid: "u1"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no token err = %v, want Unauthenticated", err)
	}
	// 错误令牌 -> Unauthenticated
	if _, err := client.Deliver(internalTokenCtx("wrong-token"), &nodev1.DeliverRequest{AppId: "heart", Uid: "u1"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("wrong token err = %v, want Unauthenticated", err)
	}

	// Deliver 参数校验与本地无连接返回 false
	if _, err := client.Deliver(internalTokenCtx(testInternalToken), &nodev1.DeliverRequest{Uid: "u1"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid deliver err = %v, want InvalidArgument", err)
	}
	res, err := client.Deliver(internalTokenCtx(testInternalToken), &nodev1.DeliverRequest{AppId: "heart", Uid: "u1", Data: []byte(`{}`)})
	if err != nil || res.GetDelivered() {
		t.Fatalf("deliver res=%v err=%v", res, err)
	}

	// Disconnect 校验与成功分支
	if _, err := client.Disconnect(internalTokenCtx(testInternalToken), &nodev1.DisconnectRequest{Action: "disconnect_user", AppId: "heart"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid disconnect err = %v, want InvalidArgument", err)
	}
	if _, err := client.Disconnect(internalTokenCtx(testInternalToken), &nodev1.DisconnectRequest{Action: "unknown", AppId: "heart"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unknown action err = %v, want InvalidArgument", err)
	}
	if _, err := client.Disconnect(internalTokenCtx(testInternalToken), &nodev1.DisconnectRequest{Action: "disconnect_user", AppId: "heart", Uid: "u1"}); err != nil {
		t.Fatalf("disconnect user: %v", err)
	}
	if _, err := client.Disconnect(internalTokenCtx(testInternalToken), &nodev1.DisconnectRequest{Action: "disconnect_app", AppId: "heart"}); err != nil {
		t.Fatalf("disconnect app: %v", err)
	}

	// GetNodeInfo 返回本节点信息
	infoRes, err := client.GetNodeInfo(internalTokenCtx(testInternalToken), &nodev1.GetNodeInfoRequest{})
	if err != nil || infoRes.GetNode().GetInstanceId() != "node-a" || infoRes.GetNode().GetGrpcAddress() != "127.0.0.1:19001" {
		t.Fatalf("get node info res=%v err=%v", infoRes, err)
	}

	// ListNodes 返回集群节点
	listRes, err := client.ListNodes(internalTokenCtx(testInternalToken), &nodev1.ListNodesRequest{})
	if err != nil || len(listRes.GetNodes()) != 2 || listRes.GetNodes()[1].GetInstanceId() != "node-b" {
		t.Fatalf("list nodes res=%v err=%v", listRes, err)
	}
}

func TestNodeGRPCServiceEmptyTokenAndNilHub(t *testing.T) {
	// 未配置令牌时拒绝服务
	hub := NewHub(HubOptions{PublicURL: "http://node-a:8081"})
	defer hub.Close()
	srv := NewNodeGRPCServer(hub, "")
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	client := nodev1.NewNodeServiceClient(conn)
	if _, err := client.GetNodeInfo(context.Background(), &nodev1.GetNodeInfoRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("empty token err = %v, want Unavailable", err)
	}

	// hub 为空时返回 Unavailable
	srv2 := grpc.NewServer(grpc.UnaryInterceptor(internalAuthInterceptor(testInternalToken)))
	nodev1.RegisterNodeServiceServer(srv2, &nodeGRPCServer{})
	lis2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv2.Serve(lis2) }()
	defer srv2.Stop()
	conn2, err := grpc.NewClient(lis2.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn2.Close()
	client2 := nodev1.NewNodeServiceClient(conn2)
	for _, call := range []func() error{
		func() error {
			_, err := client2.Deliver(internalTokenCtx(testInternalToken), &nodev1.DeliverRequest{AppId: "a", Uid: "u"})
			return err
		},
		func() error {
			_, err := client2.Disconnect(internalTokenCtx(testInternalToken), &nodev1.DisconnectRequest{Action: "disconnect_app", AppId: "a"})
			return err
		},
		func() error {
			_, err := client2.GetNodeInfo(internalTokenCtx(testInternalToken), &nodev1.GetNodeInfoRequest{})
			return err
		},
		func() error {
			_, err := client2.ListNodes(internalTokenCtx(testInternalToken), &nodev1.ListNodesRequest{})
			return err
		},
	} {
		if err := call(); status.Code(err) != codes.Unavailable {
			t.Fatalf("nil hub err = %v, want Unavailable", err)
		}
	}
}
