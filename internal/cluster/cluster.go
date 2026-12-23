// Package cluster 封装基于 memberlist（SWIM）的去中心化节点发现。
// 每个 IM 节点都是对等成员，任意节点都能返回当前存活的完整节点列表。
package cluster

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/memberlist"
)

const joinTimeout = 5 * time.Second

var errJoinInProgress = errors.New("cluster join already in progress")

// NodeMeta 通过 memberlist 元数据在节点间传播，需保持较小（默认上限 512 字节）。
type NodeMeta struct {
	NodeID        string `json:"node_id"`
	GRPCAddr      string `json:"grpc_addr,omitempty"`
	InternalURL   string `json:"internal_url,omitempty"`
	PublicBaseURL string `json:"public_base_url,omitempty"`
	PublicWSURL   string `json:"public_ws_url,omitempty"`
	Version       string `json:"version,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
	Hostname      string `json:"hostname,omitempty"`
}

// Node 是对外暴露的集群节点信息。
type Node struct {
	NodeID        string    `json:"node_id"`
	GRPCAddr      string    `json:"grpc_addr,omitempty"`
	InternalURL   string    `json:"internal_url,omitempty"`
	PublicBaseURL string    `json:"public_base_url,omitempty"`
	PublicWSURL   string    `json:"public_ws_url,omitempty"`
	Version       string    `json:"version,omitempty"`
	StartedAt     time.Time `json:"started_at,omitempty"`
	Hostname      string    `json:"hostname,omitempty"`
	Status        string    `json:"status"`
	Addr          string    `json:"addr,omitempty"`
	Port          int       `json:"port,omitempty"`
	Local         bool      `json:"local"`
}

// Options 配置集群成员发现。
type Options struct {
	NodeID        string
	BindAddr      string
	BindPort      int
	AdvertiseAddr string
	AdvertisePort int
	// GRPCAddr 是节点间 gRPC 服务的对外宣告地址（host:port），集群模式下必填。
	GRPCAddr      string
	InternalURL   string
	PublicBaseURL string
	PublicWSURL   string
	Version       string
	StartedAt     time.Time
	Hostname      string
	Seeds         []string
	SecretKey     string
	Logger        *log.Logger
}

// Manager 管理本节点的 memberlist 实例与成员列表。
type Manager struct {
	ml        *memberlist.Memberlist
	meta      NodeMeta
	seedsMu   sync.Mutex
	seeds     []string
	joinMu    sync.Mutex
	joining   atomic.Bool
	logger    *log.Logger
	stopCh    chan struct{}
	wg        sync.WaitGroup
	closed    atomic.Bool
	leaveOnce sync.Once
	leaveErr  error
}

// New 创建并加入集群；Seeds 为空时作为首个节点启动。
func New(opts Options) (*Manager, error) {
	if strings.TrimSpace(opts.NodeID) == "" {
		return nil, fmt.Errorf("cluster node_id is required")
	}
	if strings.TrimSpace(opts.GRPCAddr) == "" {
		return nil, fmt.Errorf("cluster grpc_addr is required")
	}
	startedAt := opts.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	hostname := strings.TrimSpace(opts.Hostname)
	if hostname == "" {
		hostname, _ = os.Hostname()
	}
	meta := NodeMeta{
		NodeID:        strings.TrimSpace(opts.NodeID),
		GRPCAddr:      strings.TrimSpace(opts.GRPCAddr),
		InternalURL:   strings.TrimRight(strings.TrimSpace(opts.InternalURL), "/"),
		PublicBaseURL: strings.TrimRight(strings.TrimSpace(opts.PublicBaseURL), "/"),
		PublicWSURL:   strings.TrimSpace(opts.PublicWSURL),
		Version:       strings.TrimSpace(opts.Version),
		StartedAt:     startedAt.UTC().Format(time.RFC3339),
		Hostname:      hostname,
	}
	cfg := memberlist.DefaultLANConfig()
	cfg.Name = meta.NodeID
	if strings.TrimSpace(opts.BindAddr) != "" {
		cfg.BindAddr = strings.TrimSpace(opts.BindAddr)
	}
	if opts.BindPort > 0 {
		cfg.BindPort = opts.BindPort
	}
	adv := strings.TrimSpace(opts.AdvertiseAddr)
	if adv != "" && !strings.EqualFold(adv, "auto") {
		cfg.AdvertiseAddr = adv
	} else if auto := resolveAdvertiseAddr(cfg.BindAddr); auto != "" {
		cfg.AdvertiseAddr = auto
	}
	if opts.AdvertisePort > 0 {
		cfg.AdvertisePort = opts.AdvertisePort
	}
	if key := strings.TrimSpace(opts.SecretKey); key != "" {
		cfg.SecretKey = []byte(key)
	}
	if opts.Logger != nil {
		cfg.Logger = opts.Logger
	}
	cfg.Delegate = &delegate{meta: meta}

	ml, err := memberlist.Create(cfg)
	if err != nil {
		return nil, fmt.Errorf("create memberlist: %w", err)
	}
	m := &Manager{
		ml:     ml,
		meta:   meta,
		seeds:  normalizeSeeds(opts.Seeds),
		logger: opts.Logger,
		stopCh: make(chan struct{}),
	}
	if len(m.seeds) > 0 {
		// 多节点同时启动时种子可能尚未就绪，后台持续重试直到加入成功或节点退出。
		if joined, err := m.tryJoinWithTimeout(m.seeds, joinTimeout); err != nil {
			if opts.Logger != nil && !errors.Is(err, errJoinInProgress) {
				opts.Logger.Printf("cluster join seeds %v failed: %v", m.seeds, err)
			}
		} else if opts.Logger != nil {
			opts.Logger.Printf("cluster join seeds %v succeeded: joined=%d", m.seeds, joined)
		}
	}
	m.wg.Add(1)
	go m.retryJoin()
	return m, nil
}

// resolveAdvertiseAddr 在未显式配置 advertise_addr 且监听通配地址时，
// 自动选择首个非回环 IPv4，避免 memberlist 在容器网络中选择 127.0.0.1。
func resolveAdvertiseAddr(bindAddr string) string {
	bindAddr = strings.TrimSpace(bindAddr)
	if bindAddr != "" && bindAddr != "0.0.0.0" && bindAddr != "::" {
		return ""
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var candidates []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			switch v := addr.(type) {
			case *net.IPNet:
				candidates = append(candidates, v.IP)
			case *net.IPAddr:
				candidates = append(candidates, v.IP)
			}
		}
	}
	return chooseAdvertiseIPv4(candidates)
}

func chooseAdvertiseIPv4(ips []net.IP) string {
	fallback := ""
	for _, ip := range ips {
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() {
			continue
		}
		if ip4.IsPrivate() {
			return ip4.String()
		}
		if fallback == "" {
			fallback = ip4.String()
		}
	}
	return fallback
}

func normalizeSeeds(seeds []string) []string {
	out := make([]string, 0, len(seeds))
	seen := make(map[string]struct{}, len(seeds))
	for _, seed := range seeds {
		seed = strings.TrimSpace(seed)
		if seed == "" {
			continue
		}
		if _, ok := seen[seed]; ok {
			continue
		}
		seen[seed] = struct{}{}
		out = append(out, seed)
	}
	return out
}

func (m *Manager) tryJoin(seeds []string) (int, error) {
	if m == nil || m.ml == nil || len(seeds) == 0 {
		return 0, nil
	}
	m.joinMu.Lock()
	defer m.joinMu.Unlock()
	return m.ml.Join(seeds)
}

// tryJoinWithTimeout 限制单次 Join 的等待时间，并避免并发重复 join 堆积。
func (m *Manager) tryJoinWithTimeout(seeds []string, timeout time.Duration) (int, error) {
	if m == nil || m.ml == nil || len(seeds) == 0 {
		return 0, nil
	}
	if !m.joining.CompareAndSwap(false, true) {
		return 0, errJoinInProgress
	}
	type joinResult struct {
		joined int
		err    error
	}
	ch := make(chan joinResult, 1)
	go func() {
		defer m.joining.Store(false)
		joined, err := m.tryJoin(seeds)
		ch <- joinResult{joined: joined, err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.joined, res.err
	case <-timer.C:
		return 0, fmt.Errorf("join %v timed out after %s", seeds, timeout)
	}
}

// SyncSeeds 更新集群 seed 列表；新增的 seed 会立即尝试加入，移除的 seed 不再重试。
func (m *Manager) SyncSeeds(seeds []string) {
	if m == nil || m.closed.Load() {
		return
	}
	next := normalizeSeeds(seeds)
	m.seedsMu.Lock()
	prev := m.seeds
	m.seeds = next
	m.seedsMu.Unlock()
	prevSet := make(map[string]struct{}, len(prev))
	for _, seed := range prev {
		prevSet[seed] = struct{}{}
	}
	var added []string
	for _, seed := range next {
		if _, ok := prevSet[seed]; !ok {
			added = append(added, seed)
		}
	}
	if len(added) == 0 {
		return
	}
	go func(added []string) {
		joined, err := m.tryJoinWithTimeout(added, joinTimeout)
		if m.logger == nil {
			return
		}
		if err != nil {
			if !errors.Is(err, errJoinInProgress) {
				m.logger.Printf("cluster join new seeds %v failed: %v", added, err)
			}
			return
		}
		m.logger.Printf("cluster join new seeds %v succeeded: joined=%d", added, joined)
	}(added)
}

// Seeds 返回当前配置的 seed 列表副本。
func (m *Manager) Seeds() []string {
	if m == nil {
		return nil
	}
	m.seedsMu.Lock()
	defer m.seedsMu.Unlock()
	return append([]string(nil), m.seeds...)
}

func (m *Manager) pendingSeeds() []string {
	m.seedsMu.Lock()
	seeds := append([]string(nil), m.seeds...)
	m.seedsMu.Unlock()
	if len(seeds) == 0 || m.ml == nil {
		return nil
	}
	alive := make(map[string]struct{})
	for _, member := range m.ml.Members() {
		if member == nil || member.State != memberlist.StateAlive {
			continue
		}
		alive[net.JoinHostPort(member.Addr.String(), strconv.Itoa(int(member.Port)))] = struct{}{}
	}
	var pending []string
	for _, seed := range seeds {
		if seedReachable(seed, alive) {
			continue
		}
		pending = append(pending, seed)
	}
	return pending
}

func seedReachable(seed string, alive map[string]struct{}) bool {
	host, port, err := net.SplitHostPort(seed)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		_, ok := alive[net.JoinHostPort(ip.String(), port)]
		return ok
	}
	ips, err := net.LookupHost(host)
	if err != nil {
		return false
	}
	for _, raw := range ips {
		ip := net.ParseIP(raw)
		if ip == nil {
			continue
		}
		if _, ok := alive[net.JoinHostPort(ip.String(), port)]; ok {
			return true
		}
	}
	return false
}

func (m *Manager) retryJoin() {
	defer m.wg.Done()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			if m.closed.Load() {
				return
			}
			pending := m.pendingSeeds()
			if len(pending) == 0 {
				continue
			}
			joined, err := m.tryJoinWithTimeout(pending, joinTimeout)
			if err != nil {
				if m.logger != nil && !errors.Is(err, errJoinInProgress) {
					m.logger.Printf("cluster retry join seeds %v failed: %v", pending, err)
				}
				continue
			}
			if m.logger != nil {
				m.logger.Printf("cluster retry join seeds %v succeeded: joined=%d", pending, joined)
			}
		}
	}
}

// NodeID 返回本节点 ID。
func (m *Manager) NodeID() string {
	if m == nil {
		return ""
	}
	return m.meta.NodeID
}

// Nodes 返回当前存活的全部节点（包含本节点）。
func (m *Manager) Nodes() []Node {
	if m == nil || m.ml == nil || m.closed.Load() {
		return nil
	}
	members := m.ml.Members()
	out := make([]Node, 0, len(members))
	for _, member := range members {
		if member == nil || member.State != memberlist.StateAlive {
			continue
		}
		var meta NodeMeta
		if len(member.Meta) > 0 {
			_ = json.Unmarshal(member.Meta, &meta)
		}
		if meta.NodeID == "" {
			meta.NodeID = member.Name
		}
		var startedAt time.Time
		if meta.StartedAt != "" {
			startedAt, _ = time.Parse(time.RFC3339, meta.StartedAt)
		}
		out = append(out, Node{
			NodeID:        meta.NodeID,
			GRPCAddr:      meta.GRPCAddr,
			InternalURL:   strings.TrimRight(meta.InternalURL, "/"),
			PublicBaseURL: strings.TrimRight(meta.PublicBaseURL, "/"),
			PublicWSURL:   meta.PublicWSURL,
			Version:       meta.Version,
			StartedAt:     startedAt,
			Hostname:      meta.Hostname,
			Status:        "alive",
			Addr:          member.Addr.String(),
			Port:          int(member.Port),
			Local:         meta.NodeID == m.meta.NodeID,
		})
	}
	return out
}

// Node 按节点 ID 查找存活节点。
func (m *Manager) Node(nodeID string) (Node, bool) {
	for _, n := range m.Nodes() {
		if n.NodeID == nodeID {
			return n, true
		}
	}
	return Node{}, false
}

// Leave 优雅退出集群并关闭 memberlist。
func (m *Manager) Leave() error {
	if m == nil {
		return nil
	}
	m.leaveOnce.Do(func() {
		close(m.stopCh)
		m.wg.Wait()
		if m.ml == nil {
			m.closed.Store(true)
			return
		}
		if err := m.ml.Leave(5 * time.Second); err != nil {
			m.leaveErr = err
		}
		if err := m.ml.Shutdown(); err != nil && m.leaveErr == nil {
			m.leaveErr = err
		}
		m.closed.Store(true)
	})
	return m.leaveErr
}

type delegate struct {
	meta NodeMeta
}

func (d *delegate) NodeMeta(limit int) []byte {
	raw, err := json.Marshal(d.meta)
	if err != nil || (limit > 0 && len(raw) > limit) {
		return nil
	}
	return raw
}

func (d *delegate) NotifyMsg([]byte) {}

func (d *delegate) GetBroadcasts(overhead, limit int) [][]byte { return nil }

func (d *delegate) LocalState(join bool) []byte { return nil }

func (d *delegate) MergeRemoteState(buf []byte, join bool) {}
