package im

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/nodegrpc/nodev1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const internalTokenMetadataKey = "x-internal-token"

const grpcHealthServicePrefix = "/grpc.health.v1.Health/"

// GRPCClientOptions 配置节点间 gRPC 客户端 TLS/mTLS。
type GRPCClientOptions struct {
	TLSCertFile   string
	TLSKeyFile    string
	TLSCAFile     string
	TLSServerName string
}

// NodeGRPCOptions 配置节点间 gRPC 服务端鉴权与 TLS/mTLS。
type NodeGRPCOptions struct {
	InternalToken string
	TLSCertFile   string
	TLSKeyFile    string
	TLSCAFile     string
}

// nodeRPCClient 维护到其他 IM 节点的 gRPC 连接池。
type nodeRPCClient struct {
	mu       sync.Mutex
	conns    map[string]*grpc.ClientConn
	creds    credentials.TransportCredentials
	dialOpts []grpc.DialOption
	initErr  error
}

func newNodeRPCClient(opts ...GRPCClientOptions) *nodeRPCClient {
	client := &nodeRPCClient{conns: make(map[string]*grpc.ClientConn)}
	var cfg GRPCClientOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	creds, err := buildClientTransportCredentials(cfg)
	if err != nil {
		client.initErr = err
		return client
	}
	client.creds = creds
	client.dialOpts = []grpc.DialOption{
		grpc.WithTransportCredentials(creds),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                30 * time.Second,
			Timeout:             10 * time.Second,
			PermitWithoutStream: true,
		}),
	}
	return client
}

func buildClientTransportCredentials(opts GRPCClientOptions) (credentials.TransportCredentials, error) {
	certFile := strings.TrimSpace(opts.TLSCertFile)
	keyFile := strings.TrimSpace(opts.TLSKeyFile)
	caFile := strings.TrimSpace(opts.TLSCAFile)
	if certFile == "" && keyFile == "" && caFile == "" {
		return insecure.NewCredentials(), nil
	}
	if (certFile == "") != (keyFile == "") {
		return nil, fmt.Errorf("grpc tls cert/key must be set together")
	}
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: strings.TrimSpace(opts.TLSServerName),
	}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read grpc tls ca: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("grpc tls ca contains no valid certificate")
		}
		tlsCfg.RootCAs = pool
	}
	if certFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load grpc tls client cert: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return credentials.NewTLS(tlsCfg), nil
}

func (c *nodeRPCClient) conn(target string) (*grpc.ClientConn, error) {
	if c.initErr != nil {
		return nil, c.initErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if conn, ok := c.conns[target]; ok {
		return conn, nil
	}
	conn, err := grpc.NewClient(target, c.dialOpts...)
	if err != nil {
		return nil, err
	}
	c.conns[target] = conn
	return conn, nil
}

// prune 关闭并移除不再属于当前集群的 target 连接。
func (c *nodeRPCClient) prune(active map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for target, conn := range c.conns {
		if _, ok := active[target]; ok {
			continue
		}
		_ = conn.Close()
		delete(c.conns, target)
	}
}

func (c *nodeRPCClient) client(target string) (nodev1.NodeServiceClient, error) {
	conn, err := c.conn(target)
	if err != nil {
		return nil, err
	}
	return nodev1.NewNodeServiceClient(conn), nil
}

func (c *nodeRPCClient) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for target, conn := range c.conns {
		_ = conn.Close()
		delete(c.conns, target)
	}
}

func outgoingInternalContext(ctx context.Context, token string) context.Context {
	if strings.TrimSpace(token) == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, internalTokenMetadataKey, strings.TrimSpace(token))
}

// nodeGRPCServer 实现节点间 gRPC 服务。
type nodeGRPCServer struct {
	nodev1.UnimplementedNodeServiceServer
	hub *Hub
}

func (s *nodeGRPCServer) Deliver(ctx context.Context, req *nodev1.DeliverRequest) (*nodev1.DeliverResponse, error) {
	if s.hub == nil {
		return nil, status.Error(codes.Unavailable, "hub not ready")
	}
	if strings.TrimSpace(req.GetAppId()) == "" || strings.TrimSpace(req.GetUid()) == "" {
		return nil, status.Error(codes.InvalidArgument, "参数无效")
	}
	return &nodev1.DeliverResponse{
		Delivered: s.hub.DeliverLocal(req.GetAppId(), req.GetUid(), req.GetData()),
	}, nil
}

func (s *nodeGRPCServer) Disconnect(ctx context.Context, req *nodev1.DisconnectRequest) (*nodev1.DisconnectResponse, error) {
	if s.hub == nil {
		return nil, status.Error(codes.Unavailable, "hub not ready")
	}
	if strings.TrimSpace(req.GetAppId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "参数无效")
	}
	switch req.GetAction() {
	case "disconnect_user":
		if strings.TrimSpace(req.GetUid()) == "" {
			return nil, status.Error(codes.InvalidArgument, "参数无效")
		}
		s.hub.disconnectLocalUser(req.GetAppId(), req.GetUid())
	case "disconnect_app":
		s.hub.disconnectLocalApp(req.GetAppId())
	default:
		return nil, status.Error(codes.InvalidArgument, "参数无效")
	}
	return &nodev1.DisconnectResponse{}, nil
}

func (s *nodeGRPCServer) GetNodeInfo(ctx context.Context, req *nodev1.GetNodeInfoRequest) (*nodev1.GetNodeInfoResponse, error) {
	if s.hub == nil {
		return nil, status.Error(codes.Unavailable, "hub not ready")
	}
	return &nodev1.GetNodeInfoResponse{Node: nodeInfoToProto(s.hub.LocalNodeInfo())}, nil
}

func (s *nodeGRPCServer) ListNodes(ctx context.Context, req *nodev1.ListNodesRequest) (*nodev1.ListNodesResponse, error) {
	if s.hub == nil {
		return nil, status.Error(codes.Unavailable, "hub not ready")
	}
	nodes := s.hub.ClusterNodes()
	out := make([]*nodev1.NodeInfo, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, clusterNodeToProto(n))
	}
	return &nodev1.ListNodesResponse{Nodes: out}, nil
}

func internalAuthInterceptor(token string) grpc.UnaryServerInterceptor {
	expected := strings.TrimSpace(token)
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if expected == "" {
			return nil, status.Error(codes.Unavailable, "内部接口未启用")
		}
		// gRPC 标准健康检查不携带内部令牌，仅返回 SERVING 状态，供探针使用。
		if info != nil && strings.HasPrefix(info.FullMethod, grpcHealthServicePrefix) {
			return handler(ctx, req)
		}
		supplied := ""
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if vals := md.Get(internalTokenMetadataKey); len(vals) > 0 {
				supplied = strings.TrimSpace(vals[0])
			}
			if supplied == "" {
				if vals := md.Get("authorization"); len(vals) > 0 {
					auth := strings.TrimSpace(vals[0])
					if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
						supplied = strings.TrimSpace(auth[len("bearer "):])
					}
				}
			}
		}
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 {
			return nil, status.Error(codes.Unauthenticated, "内部接口鉴权失败")
		}
		return handler(ctx, req)
	}
}

// NewNodeGRPCServerWithOptions 创建节点间 gRPC 服务，使用 X-Internal-Token 元数据鉴权，
// 并注册 grpc.health.v1.Health 健康检查；配置 cert/key（及可选 ca）时启用 TLS/mTLS。
func NewNodeGRPCServerWithOptions(hub *Hub, opts NodeGRPCOptions) (*grpc.Server, error) {
	serverOpts := []grpc.ServerOption{
		grpc.UnaryInterceptor(internalAuthInterceptor(opts.InternalToken)),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    30 * time.Second,
			Timeout: 10 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             10 * time.Second,
			PermitWithoutStream: true,
		}),
	}
	certFile := strings.TrimSpace(opts.TLSCertFile)
	keyFile := strings.TrimSpace(opts.TLSKeyFile)
	caFile := strings.TrimSpace(opts.TLSCAFile)
	if certFile != "" || keyFile != "" || caFile != "" {
		if certFile == "" || keyFile == "" {
			return nil, fmt.Errorf("grpc tls cert/key must be set together")
		}
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load grpc tls server cert: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		if caFile != "" {
			pem, err := os.ReadFile(caFile)
			if err != nil {
				return nil, fmt.Errorf("read grpc tls ca: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("grpc tls ca contains no valid certificate")
			}
			tlsCfg.ClientCAs = pool
			tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
		}
		serverOpts = append(serverOpts, grpc.Creds(credentials.NewTLS(tlsCfg)))
	}
	srv := grpc.NewServer(serverOpts...)
	healthpb.RegisterHealthServer(srv, health.NewServer())
	nodev1.RegisterNodeServiceServer(srv, &nodeGRPCServer{hub: hub})
	return srv, nil
}

// NewNodeGRPCServer 创建节点间 gRPC 服务，使用 X-Internal-Token 元数据鉴权。
func NewNodeGRPCServer(hub *Hub, internalToken string) *grpc.Server {
	srv, _ := NewNodeGRPCServerWithOptions(hub, NodeGRPCOptions{InternalToken: internalToken})
	return srv
}

func formatProtoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseProtoTime(value string) time.Time {
	if strings.TrimSpace(value) == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

func nodeInfoToProto(info NodeInfo) *nodev1.NodeInfo {
	return &nodev1.NodeInfo{
		InstanceId:        info.InstanceID,
		Status:            info.Status,
		StartedAt:         formatProtoTime(info.StartedAt),
		LastHeartbeat:     formatProtoTime(info.LastHeartbeat),
		OnlineConnections: int32(info.OnlineConnections),
		PublicUrl:         info.PublicURL,
		GossipAddress:     info.GossipAddress,
		Hostname:          info.Hostname,
		Local:             info.Local,
		Version:           info.Version,
		GrpcAddress:       info.GRPCAddress,
	}
}

func nodeInfoFromProto(p *nodev1.NodeInfo) NodeInfo {
	if p == nil {
		return NodeInfo{}
	}
	return NodeInfo{
		InstanceID:        p.GetInstanceId(),
		Status:            p.GetStatus(),
		StartedAt:         parseProtoTime(p.GetStartedAt()),
		LastHeartbeat:     parseProtoTime(p.GetLastHeartbeat()),
		OnlineConnections: int(p.GetOnlineConnections()),
		PublicURL:         p.GetPublicUrl(),
		GossipAddress:     p.GetGossipAddress(),
		GRPCAddress:       p.GetGrpcAddress(),
		Hostname:          p.GetHostname(),
		Local:             p.GetLocal(),
		Version:           p.GetVersion(),
	}
}

func clusterNodeToProto(n cluster.Node) *nodev1.NodeInfo {
	gossipAddress := ""
	if n.Addr != "" && n.Port > 0 {
		gossipAddress = net.JoinHostPort(n.Addr, strconv.Itoa(n.Port))
	}
	publicURL := n.PublicBaseURL
	if publicURL == "" {
		publicURL = n.InternalURL
	}
	return &nodev1.NodeInfo{
		InstanceId:    n.NodeID,
		Status:        n.Status,
		StartedAt:     formatProtoTime(n.StartedAt),
		PublicUrl:     publicURL,
		GossipAddress: gossipAddress,
		GrpcAddress:   n.GRPCAddr,
		Hostname:      n.Hostname,
		Local:         n.Local,
		Version:       n.Version,
	}
}
