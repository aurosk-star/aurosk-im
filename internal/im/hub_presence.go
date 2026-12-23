package im

import (
	"context"
	"log/slog"
	"sort"
	"time"
)

// NodeInfo 是集群节点监控信息。
type NodeInfo struct {
	InstanceID        string    `json:"instance_id"`
	Status            string    `json:"status"`
	StartedAt         time.Time `json:"started_at"`
	LastHeartbeat     time.Time `json:"last_heartbeat"`
	OnlineConnections int       `json:"online_connections"`
	PublicURL         string    `json:"public_url"`
	GossipAddress     string    `json:"gossip_address,omitempty"`
	GRPCAddress       string    `json:"grpc_address,omitempty"`
	Hostname          string    `json:"hostname"`
	Local             bool      `json:"local"`
	Version           string    `json:"version"`
}

// OnlineUser 是在线用户监控信息。
type OnlineUser struct {
	AppID     string   `json:"app_id"`
	UID       string   `json:"uid"`
	Instances []string `json:"instances"`
	Local     bool     `json:"local"`
}

// OnlineStatus 批量查询一组用户的在线状态（本地连接 + 集群 MongoDB presence）。
func (h *Hub) OnlineStatus(appID string, uids []string) map[string]bool {
	out := make(map[string]bool, len(uids))
	missing := make([]string, 0)
	h.mu.RLock()
	for _, uid := range uids {
		if _, ok := h.clients[userKey(appID, uid)]; ok {
			out[uid] = true
		} else {
			missing = append(missing, uid)
		}
	}
	h.mu.RUnlock()
	if len(missing) == 0 {
		return out
	}
	if h.cluster != nil && h.presence != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		remote, err := h.presence.PresenceOnlineMap(ctx, appID, missing)
		if err != nil {
			slog.Warn("im presence batch lookup failed", "app_id", appID, "error", err)
			return out
		}
		for uid, online := range remote {
			if online {
				out[uid] = true
			}
		}
		return out
	}
	return out
}

// IsOnline 判断用户是否在线（本实例或集群内其他节点）。
func (h *Hub) IsOnline(appID, uid string) bool {
	key := userKey(appID, uid)
	h.mu.RLock()
	_, ok := h.clients[key]
	h.mu.RUnlock()
	if ok {
		return true
	}
	if h.cluster != nil && h.presence != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		nodes, err := h.presence.PresenceNodes(ctx, appID, uid)
		return err == nil && len(nodes) > 0
	}
	return false
}

func (h *Hub) presenceStoreOnline(appID, uid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.presence.PresenceOnline(ctx, appID, uid, h.instance); err != nil {
		slog.Warn("im presence online failed", "app_id", appID, "uid", uid, "error", err)
	}
}

func (h *Hub) presenceStoreOffline(appID, uid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.presence.PresenceOffline(ctx, appID, uid, h.instance); err != nil {
		slog.Warn("im presence offline failed", "app_id", appID, "uid", uid, "error", err)
	}
}

func (h *Hub) refreshPresenceLoop() {
	defer h.wg.Done()
	ticker := time.NewTicker(presenceRefresh)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
			runSafely("hub.refreshPresenceLoop", h.refreshPresenceOnce)
		}
	}
}

func (h *Hub) refreshPresenceOnce() {
	if h.cluster == nil || h.presence == nil {
		return
	}
	h.mu.RLock()
	type pair struct{ appID, uid string }
	list := make([]pair, 0, len(h.clients))
	for _, c := range h.clients {
		list = append(list, pair{c.appID, c.uid})
	}
	h.mu.RUnlock()
	if len(list) == 0 {
		return
	}
	entries := make([]PresenceEntry, 0, len(list))
	for _, p := range list {
		entries = append(entries, PresenceEntry{AppID: p.appID, UID: p.uid, NodeID: h.instance})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := h.presence.PresenceRefreshBatch(ctx, entries); err != nil {
		slog.Warn("im presence batch refresh failed", "error", err)
	}
}

func (h *Hub) localNode(now time.Time) NodeInfo {
	return NodeInfo{
		InstanceID:        h.instance,
		Status:            "alive",
		StartedAt:         h.startedAt,
		LastHeartbeat:     now,
		OnlineConnections: h.OnlineCount(),
		PublicURL:         h.publicURL,
		GRPCAddress:       h.grpcAddr,
		Hostname:          h.hostname,
		Local:             true,
		Version:           h.version,
	}
}

// Nodes 返回集群节点列表；未启用集群时仅返回本机节点。
func (h *Hub) Nodes(ctx context.Context) []NodeInfo {
	if h.cluster != nil {
		return h.clusterNodeInfos(ctx)
	}
	now := time.Now().UTC()
	return []NodeInfo{h.localNode(now)}
}

// OnlineUsers 返回指定应用当前在线用户（多实例时从 MongoDB presence 与本地连接表汇总）。
func (h *Hub) OnlineUsers(ctx context.Context, appID string) []OnlineUser {
	seen := make(map[string]*OnlineUser)
	if h.cluster != nil && h.presence != nil {
		entries, err := h.presence.PresenceOnlineUsers(ctx, appID)
		if err != nil {
			slog.Warn("im presence online users query failed", "app_id", appID, "error", err)
		} else {
			for _, e := range entries {
				if e.UID == "" || e.NodeID == "" {
					continue
				}
				u := seen[e.UID]
				if u == nil {
					u = &OnlineUser{AppID: appID, UID: e.UID}
					seen[e.UID] = u
				}
				if !containsString(u.Instances, e.NodeID) {
					u.Instances = append(u.Instances, e.NodeID)
				}
			}
			for _, u := range seen {
				sort.Strings(u.Instances)
			}
		}
	}
	h.mu.RLock()
	for _, c := range h.clients {
		if c.appID != appID {
			continue
		}
		u := seen[c.uid]
		if u == nil {
			u = &OnlineUser{AppID: appID, UID: c.uid}
			seen[c.uid] = u
		}
		u.Local = true
		if !containsString(u.Instances, h.instance) {
			u.Instances = append(u.Instances, h.instance)
			sort.Strings(u.Instances)
		}
	}
	h.mu.RUnlock()
	out := make([]OnlineUser, 0, len(seen))
	for _, u := range seen {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

// LocalNodeInfo 返回当前节点的监控信息，供其他节点查询。
func (h *Hub) LocalNodeInfo() NodeInfo {
	return h.localNode(time.Now().UTC())
}

func containsString(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}
