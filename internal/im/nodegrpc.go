package im

import (
	"context"
	"crypto/subtle"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/nodegrpc/nodev1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const internalTokenMetadataKey = "x-internal-token"

// nodeRPCClient 维护到其他 IM 节点的 gRPC 连接池。
type nodeRPCClient struct {
	mu    sync.Mutex
	conns map[string]*grpc.ClientConn
}

func newNodeRPCClient() *nodeRPCClient {
	return &nodeRPCClient{conns: make(map[string]*grpc.ClientConn)}
}

func (c *nodeRPCClient) conn(target string) (*grpc.ClientConn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if conn, ok := c.conns[target]; ok {
		return conn, nil
	}
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	c.conns[target] = conn
	return conn, nil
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

// NewNodeGRPCServer 创建节点间 gRPC 服务，使用 X-Internal-Token 元数据鉴权。
func NewNodeGRPCServer(hub *Hub, internalToken string) *grpc.Server {
	srv := grpc.NewServer(grpc.UnaryInterceptor(internalAuthInterceptor(internalToken)))
	nodev1.RegisterNodeServiceServer(srv, &nodeGRPCServer{hub: hub})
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
