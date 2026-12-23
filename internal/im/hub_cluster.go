package im

import (
	"context"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/nodegrpc/nodev1"
)

// SendToUser 向用户投递原始 WS 帧；返回是否已成功入队或转发到目标节点。
func (h *Hub) SendToUser(appID, uid string, data []byte) bool {
	if h.sendToLocal(appID, uid, data) {
		return true
	}
	if h.cluster != nil {
		return h.sendToUserCluster(appID, uid, data)
	}
	if h.metrics != nil {
		h.metrics.deliveryFailure()
	}
	return false
}

func (h *Hub) sendToUserCluster(appID, uid string, data []byte) bool {
	if h.presence == nil {
		if h.metrics != nil {
			h.metrics.deliveryFailure()
		}
		return false
	}
	lookupCtx, cancelLookup := context.WithTimeout(context.Background(), 2*time.Second)
	nodes, err := h.presence.PresenceNodes(lookupCtx, appID, uid)
	cancelLookup()
	if err != nil {
		slog.Warn("im presence lookup failed", "app_id", appID, "uid", uid, "error", err)
		if h.metrics != nil {
			h.metrics.deliveryFailure()
		}
		return false
	}
	var targets []string
	for _, nodeID := range nodes {
		if nodeID == h.instance {
			continue
		}
		target, ok := h.cluster.Node(nodeID)
		if !ok || target.GRPCAddr == "" {
			continue
		}
		targets = append(targets, target.GRPCAddr)
	}
	if len(targets) == 0 {
		if h.metrics != nil {
			h.metrics.deliveryFailure()
		}
		return false
	}
	// 并发投递，每个目标共享同一 2 秒窗口，避免多节点顺序等待导致超时。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		delivered bool
	)
	for _, target := range targets {
		wg.Add(1)
		go func(grpcAddr string) {
			defer wg.Done()
			if h.deliverRemote(ctx, grpcAddr, appID, uid, data) {
				mu.Lock()
				delivered = true
				mu.Unlock()
			}
		}(target)
	}
	wg.Wait()
	if !delivered && h.metrics != nil {
		h.metrics.deliveryFailure()
	}
	return delivered
}

func (h *Hub) deliverRemote(ctx context.Context, target, appID, uid string, data []byte) bool {
	client, err := h.rpc.client(target)
	if err != nil {
		slog.Warn("im internal deliver dial failed", "app_id", appID, "uid", uid, "target", target, "error", err)
		return false
	}
	callCtx := outgoingInternalContext(ctx, h.internalToken)
	res, err := client.Deliver(callCtx, &nodev1.DeliverRequest{
		AppId: appID,
		Uid:   uid,
		Data:  data,
	})
	if err != nil {
		slog.Warn("im internal deliver failed", "app_id", appID, "uid", uid, "target", target, "error", err)
		return false
	}
	return res.GetDelivered()
}

// DisconnectUser 强制断开指定用户在全部实例上的 WS 连接（管理端强制下线）。
func (h *Hub) DisconnectUser(appID, uid string) {
	h.disconnectLocalUser(appID, uid)
	if h.cluster != nil {
		h.broadcastCluster(&nodev1.DisconnectRequest{Action: "disconnect_user", AppId: appID, Uid: uid})
	}
}

// DisconnectApp 强制断开指定应用在全部实例上的 WS 连接（应用禁用）。
func (h *Hub) DisconnectApp(appID string) {
	h.disconnectLocalApp(appID)
	if h.cluster != nil {
		h.broadcastCluster(&nodev1.DisconnectRequest{Action: "disconnect_app", AppId: appID})
	}
}

func (h *Hub) broadcastCluster(req *nodev1.DisconnectRequest) {
	h.pruneRPCConns()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, node := range h.cluster.Nodes() {
		if node.Local || node.NodeID == h.instance || node.GRPCAddr == "" {
			continue
		}
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			client, err := h.rpc.client(target)
			if err != nil {
				slog.Warn("im internal disconnect dial failed", "action", req.GetAction(), "app_id", req.GetAppId(), "target", target, "error", err)
				return
			}
			callCtx := outgoingInternalContext(ctx, h.internalToken)
			if _, err := client.Disconnect(callCtx, req); err != nil {
				slog.Warn("im internal disconnect failed", "action", req.GetAction(), "app_id", req.GetAppId(), "target", target, "error", err)
			}
		}(node.GRPCAddr)
	}
	wg.Wait()
}

func (h *Hub) pruneRPCConnsLoop() {
	defer h.wg.Done()
	defer recoverGoroutine("hub.pruneRPCConnsLoop")
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
			h.pruneRPCConns()
		}
	}
}

// pruneRPCConns 清理已离开集群节点的 gRPC 连接，避免连接池无限增长。
func (h *Hub) pruneRPCConns() {
	if h == nil || h.cluster == nil || h.rpc == nil {
		return
	}
	nodes := h.cluster.Nodes()
	active := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if addr := strings.TrimSpace(n.GRPCAddr); addr != "" {
			active[addr] = struct{}{}
		}
	}
	h.rpc.prune(active)
}

// InternalToken 返回内部接口鉴权令牌。
func (h *Hub) InternalToken() string { return h.internalToken }

// ClusterNodes 返回当前存活节点列表；未启用集群时返回本节点。
func (h *Hub) ClusterNodes() []cluster.Node {
	if h.cluster != nil {
		return h.cluster.Nodes()
	}
	return []cluster.Node{{
		NodeID:        h.instance,
		GRPCAddr:      h.grpcAddr,
		InternalURL:   h.publicURL,
		PublicBaseURL: h.publicURL,
		PublicWSURL:   h.publicWSURL,
		Version:       h.version,
		Status:        "alive",
		Local:         true,
	}}
}

func (h *Hub) clusterNodeInfos(ctx context.Context) []NodeInfo {
	h.pruneRPCConns()
	nodes := h.cluster.Nodes()
	now := time.Now().UTC()
	out := make([]NodeInfo, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		gossipAddress := ""
		if n.Addr != "" && n.Port > 0 {
			gossipAddress = net.JoinHostPort(n.Addr, strconv.Itoa(n.Port))
		}
		local := n.Local || n.NodeID == h.instance
		if local {
			info := h.localNode(now)
			info.InstanceID = n.NodeID
			if info.PublicURL == "" {
				info.PublicURL = n.InternalURL
			}
			info.GossipAddress = gossipAddress
			if info.GRPCAddress == "" {
				info.GRPCAddress = n.GRPCAddr
			}
			info.Local = true
			out[i] = info
			continue
		}
		publicURL := n.PublicBaseURL
		if publicURL == "" {
			publicURL = n.InternalURL
		}
		info := NodeInfo{
			InstanceID:    n.NodeID,
			Status:        n.Status,
			PublicURL:     publicURL,
			GossipAddress: gossipAddress,
			GRPCAddress:   n.GRPCAddr,
			Version:       n.Version,
			Hostname:      n.Hostname,
			StartedAt:     n.StartedAt,
			LastHeartbeat: now,
			Local:         false,
		}
		out[i] = info
		if n.GRPCAddr != "" {
			wg.Add(1)
			go func(idx int, nodeID, grpcAddr string) {
				defer wg.Done()
				remote, ok := h.fetchRemoteNodeInfo(ctx, grpcAddr)
				if !ok {
					return
				}
				fallback := out[idx]
				remote.InstanceID = nodeID
				remote.Local = false
				remote.Status = fallback.Status
				if remote.Version == "" {
					remote.Version = fallback.Version
				}
				if remote.PublicURL == "" {
					remote.PublicURL = fallback.PublicURL
				}
				if remote.GossipAddress == "" {
					remote.GossipAddress = fallback.GossipAddress
				}
				if remote.GRPCAddress == "" {
					remote.GRPCAddress = fallback.GRPCAddress
				}
				if remote.StartedAt.IsZero() {
					remote.StartedAt = fallback.StartedAt
				}
				if remote.LastHeartbeat.IsZero() {
					remote.LastHeartbeat = now
				}
				if remote.Hostname == "" {
					remote.Hostname = fallback.Hostname
				}
				out[idx] = remote
			}(i, n.NodeID, n.GRPCAddr)
		}
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Local != out[j].Local {
			return out[i].Local
		}
		return out[i].InstanceID < out[j].InstanceID
	})
	return out
}

func (h *Hub) fetchRemoteNodeInfo(ctx context.Context, target string) (NodeInfo, bool) {
	callCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	client, err := h.rpc.client(target)
	if err != nil {
		return NodeInfo{}, false
	}
	callCtx = outgoingInternalContext(callCtx, h.internalToken)
	res, err := client.GetNodeInfo(callCtx, &nodev1.GetNodeInfoRequest{})
	if err != nil || res.GetNode() == nil {
		return NodeInfo{}, false
	}
	return nodeInfoFromProto(res.GetNode()), true
}

// SyncClusterSeeds 把后台配置的 seed 列表同步到本节点 memberlist。
func (h *Hub) SyncClusterSeeds(seeds []string) {
	if h == nil || h.cluster == nil {
		return
	}
	if mgr, ok := h.cluster.(interface{ SyncSeeds([]string) }); ok {
		mgr.SyncSeeds(seeds)
	}
}
