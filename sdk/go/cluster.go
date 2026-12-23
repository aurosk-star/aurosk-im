package imclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// ClusterNode 是 IM 节点返回的集群成员信息。
type ClusterNode struct {
	NodeID        string `json:"node_id"`
	GRPCAddr      string `json:"grpc_addr,omitempty"`
	InternalURL   string `json:"internal_url,omitempty"`
	PublicBaseURL string `json:"public_base_url"`
	PublicWSURL   string `json:"public_ws_url"`
	Version       string `json:"version"`
	Status        string `json:"status"`
	Local         bool   `json:"local"`
}

// ClusterDirectory 通过任意一个 IM 节点的内部接口获取完整节点列表，并做短缓存。
type ClusterDirectory struct {
	seeds       []string
	internalKey string
	httpClient  *http.Client
	timeout     time.Duration
	ttl         time.Duration

	mu        sync.RWMutex
	nodes     []ClusterNode
	fetchedAt time.Time
}

// NewClusterDirectory 创建 IM 集群节点目录客户端。
func NewClusterDirectory(seeds []string, internalToken string) *ClusterDirectory {
	cleaned := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		if s := strings.TrimRight(strings.TrimSpace(seed), "/"); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	return &ClusterDirectory{
		seeds:       cleaned,
		internalKey: strings.TrimSpace(internalToken),
		httpClient:  &http.Client{},
		timeout:     2 * time.Second,
		ttl:         5 * time.Second,
	}
}

// Nodes 返回当前存活的 IM 节点列表；优先使用 5 秒内的缓存，失败时依次尝试其他 seed。
func (d *ClusterDirectory) Nodes(ctx context.Context) ([]ClusterNode, error) {
	if d == nil || len(d.seeds) == 0 {
		return nil, fmt.Errorf("imclient: cluster seeds 未配置")
	}
	now := time.Now()
	d.mu.RLock()
	if len(d.nodes) > 0 && now.Sub(d.fetchedAt) < d.ttl {
		out := append([]ClusterNode(nil), d.nodes...)
		d.mu.RUnlock()
		return out, nil
	}
	d.mu.RUnlock()

	var lastErr error
	for _, seed := range d.seeds {
		nodes, err := d.fetch(ctx, seed)
		if err != nil {
			lastErr = err
			continue
		}
		if len(nodes) == 0 {
			lastErr = fmt.Errorf("imclient: 节点 %s 返回空节点列表", seed)
			continue
		}
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].NodeID < nodes[j].NodeID })
		d.mu.Lock()
		d.nodes = append([]ClusterNode(nil), nodes...)
		d.fetchedAt = time.Now()
		d.mu.Unlock()
		return nodes, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("imclient: 无法获取 IM 节点列表")
	}
	return nil, lastErr
}

func (d *ClusterDirectory) fetch(ctx context.Context, seed string) ([]ClusterNode, error) {
	if d.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, seed+"/internal/v1/cluster/nodes", nil)
	if err != nil {
		return nil, fmt.Errorf("imclient: 创建节点列表请求失败: %w", err)
	}
	if d.internalKey != "" {
		req.Header.Set("X-Internal-Token", d.internalKey)
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("imclient: 获取节点列表失败 (%s): %w", seed, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("imclient: 读取节点列表响应失败: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, statusError(http.MethodGet, "/internal/v1/cluster/nodes", resp.StatusCode, body)
	}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Nodes []ClusterNode `json:"nodes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("imclient: 解析节点列表响应失败: %w", err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("imclient: 节点列表返回业务错误 code=%d msg=%s", env.Code, env.Msg)
	}
	out := make([]ClusterNode, 0, len(env.Data.Nodes))
	for _, n := range env.Data.Nodes {
		if n.NodeID == "" {
			continue
		}
		if n.Status != "" && n.Status != "alive" {
			continue
		}
		out = append(out, n)
	}
	return out, nil
}
