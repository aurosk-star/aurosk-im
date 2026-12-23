package im

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 65536

	defaultWorkers  = 8
	defaultQueueLen = 1024
	presenceTTL     = 60 * time.Second
	presenceRefresh = 20 * time.Second
)

// MessageHandler 处理客户端 WS 入站消息。
type MessageHandler func(ctx context.Context, appID, uid string, msg *imapi.WSMessage)

// Cluster 是 Hub 依赖的去中心化成员发现接口，*cluster.Manager 实现了该接口。
type Cluster interface {
	NodeID() string
	Nodes() []cluster.Node
	Node(nodeID string) (cluster.Node, bool)
}

// PresenceStore 是 Hub 依赖的在线状态存储窄接口，*Store 实现了该接口。
type PresenceStore interface {
	PresenceOnline(ctx context.Context, appID, uid, nodeID string) error
	PresenceOffline(ctx context.Context, appID, uid, nodeID string) error
	PresenceRefreshBatch(ctx context.Context, entries []PresenceEntry) error
	PresenceNodes(ctx context.Context, appID, uid string) ([]string, error)
	PresenceOnlineMap(ctx context.Context, appID string, uids []string) (map[string]bool, error)
	PresenceOnlineUsers(ctx context.Context, appID string) ([]PresenceEntry, error)
}

// HubOptions 配置 Hub。
type HubOptions struct {
	Presence    PresenceStore
	Cluster     Cluster
	InstanceID  string
	Workers     int
	QueueSize   int
	PublicURL   string
	PublicWSURL string
	Version     string
	// GRPCAddr 是本节点 gRPC 服务的对外宣告地址（host:port）。
	GRPCAddr          string
	InternalToken     string
	GRPCTLSCertFile   string
	GRPCTLSKeyFile    string
	GRPCTLSCAFile     string
	GRPCTLSServerName string
}

type incomingJob struct {
	appID string
	uid   string
	msg   *imapi.WSMessage
}

// Hub 管理本实例 WebSocket 连接、在线状态与集群内跨节点投递。
type Hub struct {
	mu       sync.RWMutex
	clients  map[string]*Client
	presence PresenceStore
	cluster  Cluster
	instance string
	metrics  *Metrics

	startedAt     time.Time
	publicURL     string
	publicWSURL   string
	version       string
	hostname      string
	grpcAddr      string
	internalToken string
	rpc           *nodeRPCClient

	jobs      chan incomingJob
	handlerMu sync.RWMutex
	handler   MessageHandler

	ctx       context.Context
	cancel    context.CancelFunc
	startOnce sync.Once
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewHub 创建 Hub。
func NewHub(opts HubOptions) *Hub {
	workers := opts.Workers
	if workers <= 0 {
		workers = defaultWorkers
	}
	queue := opts.QueueSize
	if queue <= 0 {
		queue = defaultQueueLen
	}
	instance := opts.InstanceID
	if opts.Cluster != nil {
		if id := strings.TrimSpace(opts.Cluster.NodeID()); id != "" {
			instance = id
		}
	}
	if instance == "" {
		instance = defaultInstanceID()
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "unknown"
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{
		clients:       make(map[string]*Client),
		presence:      opts.Presence,
		cluster:       opts.Cluster,
		instance:      instance,
		startedAt:     time.Now().UTC(),
		publicURL:     opts.PublicURL,
		publicWSURL:   opts.PublicWSURL,
		version:       version,
		hostname:      hostname,
		grpcAddr:      strings.TrimSpace(opts.GRPCAddr),
		internalToken: strings.TrimSpace(opts.InternalToken),
		rpc: newNodeRPCClient(GRPCClientOptions{
			TLSCertFile:   opts.GRPCTLSCertFile,
			TLSKeyFile:    opts.GRPCTLSKeyFile,
			TLSCAFile:     opts.GRPCTLSCAFile,
			TLSServerName: opts.GRPCTLSServerName,
		}),
		jobs:   make(chan incomingJob, queue),
		ctx:    ctx,
		cancel: cancel,
	}
}

// StartedAt 返回实例启动时间。
func (h *Hub) StartedAt() time.Time { return h.startedAt }

// Version 返回实例版本标识。
func (h *Hub) Version() string { return h.version }

// PublicURL 返回实例对外地址。
func (h *Hub) PublicURL() string { return h.publicURL }

// SetMetrics 注入监控指标收集器。
func (h *Hub) SetMetrics(m *Metrics) { h.metrics = m }

func defaultInstanceID() string {
	host, _ := os.Hostname()
	var b [4]byte
	_, _ = rand.Read(b[:])
	if host == "" {
		host = "im"
	}
	return host + "-" + hex.EncodeToString(b[:])
}

// InstanceID 返回当前实例标识。
func (h *Hub) InstanceID() string { return h.instance }

// SetMessageHandler 设置 WS 入站消息处理器。
func (h *Hub) SetMessageHandler(fn MessageHandler) {
	h.handlerMu.Lock()
	h.handler = fn
	h.handlerMu.Unlock()
}

// Start 启动有界 worker 池与在线状态刷新协程。
func (h *Hub) Start(ctx context.Context) {
	h.startOnce.Do(func() {
		if ctx != nil {
			// 将外部 ctx 的取消传递到 Hub。
			go func() {
				defer recoverGoroutine("hub.ctxForwarder")
				select {
				case <-ctx.Done():
					h.cancel()
				case <-h.ctx.Done():
				}
			}()
		}
		workers := cap(h.jobs) / 128
		if workers < 1 {
			workers = 1
		}
		if workers > defaultWorkers {
			workers = defaultWorkers
		}
		for i := 0; i < workers; i++ {
			h.wg.Add(1)
			go h.worker()
		}
		if h.cluster != nil && h.presence != nil {
			h.wg.Add(1)
			go h.refreshPresenceLoop()
		}
		if h.cluster != nil {
			h.wg.Add(1)
			go h.pruneRPCConnsLoop()
		}
	})
}

func (h *Hub) worker() {
	defer h.wg.Done()
	for {
		select {
		case <-h.ctx.Done():
			return
		case job := <-h.jobs:
			h.handlerMu.RLock()
			fn := h.handler
			h.handlerMu.RUnlock()
			if fn == nil {
				continue
			}
			runSafely("hub.worker", func() {
				fn(h.ctx, job.appID, job.uid, job.msg)
			})
		}
	}
}

// HandleIncoming 将入站消息投递到有界队列，由 worker 池处理。
func (h *Hub) HandleIncoming(appID, uid string, msg *imapi.WSMessage) {
	select {
	case h.jobs <- incomingJob{appID: appID, uid: uid, msg: msg}:
	default:
		if frame, err := imapi.MarshalFrame(imapi.WSTypeError, imapi.ErrorPayload{Message: "服务器繁忙，请稍后重试"}); err == nil {
			h.sendToLocal(appID, uid, frame)
		}
	}
}

// Register 注册客户端；同一用户的新连接会替换并关闭旧连接。
func (h *Hub) Register(c *Client) {
	if c == nil {
		return
	}
	key := userKey(c.appID, c.uid)
	h.mu.Lock()
	if old, ok := h.clients[key]; ok && old != c {
		old.Close()
	}
	h.clients[key] = c
	h.mu.Unlock()

	if h.cluster != nil && h.presence != nil {
		h.presenceStoreOnline(c.appID, c.uid)
	}
	if h.metrics != nil {
		h.metrics.wsConnected()
	}
}

// Unregister 仅在当前连接仍是该用户的最新连接时清理在线状态与订阅。
func (h *Hub) Unregister(c *Client) {
	if c == nil {
		return
	}
	key := userKey(c.appID, c.uid)
	h.mu.Lock()
	cur, ok := h.clients[key]
	if !ok || cur != c {
		h.mu.Unlock()
		return
	}
	delete(h.clients, key)
	h.mu.Unlock()

	if h.cluster != nil && h.presence != nil {
		h.presenceStoreOffline(c.appID, c.uid)
	}
	if h.metrics != nil {
		h.metrics.wsDisconnected()
	}
}

func (h *Hub) sendToLocal(appID, uid string, data []byte) bool {
	key := userKey(appID, uid)
	h.mu.RLock()
	c := h.clients[key]
	h.mu.RUnlock()
	if c == nil {
		return false
	}
	return c.Enqueue(data)
}

func (h *Hub) disconnectLocalUser(appID, uid string) {
	h.mu.RLock()
	c := h.clients[userKey(appID, uid)]
	h.mu.RUnlock()
	if c != nil {
		c.Close()
	}
}

func (h *Hub) disconnectLocalApp(appID string) {
	h.mu.RLock()
	list := make([]*Client, 0)
	for _, c := range h.clients {
		if c.appID == appID {
			list = append(list, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range list {
		c.Close()
	}
}

// OnlineCount 返回本实例在线连接数。
func (h *Hub) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// LocalClient 返回本实例上该用户的当前连接（用于测试与同步帧发送）。
func (h *Hub) LocalClient(appID, uid string) *Client {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.clients[userKey(appID, uid)]
}

// Close 关闭所有连接、worker、订阅并等待退出。
func (h *Hub) Close() {
	h.closeOnce.Do(func() {
		h.cancel()
		h.mu.Lock()
		clients := make([]*Client, 0, len(h.clients))
		for _, c := range h.clients {
			clients = append(clients, c)
		}
		h.clients = make(map[string]*Client)
		h.mu.Unlock()
		for _, c := range clients {
			c.Close()
		}
		if h.rpc != nil {
			h.rpc.close()
		}
		h.wg.Wait()
	})
}

func userKey(appID, uid string) string {
	return appID + "\x00" + uid
}

// recoverGoroutine 捕获长生命周期协程的 panic，避免单次异常导致进程崩溃。
func recoverGoroutine(name string) {
	if r := recover(); r != nil {
		slog.Error("im goroutine panic recovered", "goroutine", name, "panic", r, "stack", string(debug.Stack()))
	}
}

// runSafely 执行单次循环迭代并捕获 panic，保证长生命周期协程不会因单次异常永久退出。
func runSafely(name string, fn func()) {
	defer recoverGoroutine(name)
	fn()
}

// DeliverLocal 仅向本节点上的连接投递，不继续转发，避免跨节点循环。
func (h *Hub) DeliverLocal(appID, uid string, data []byte) bool {
	return h.sendToLocal(appID, uid, data)
}
