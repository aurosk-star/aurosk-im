package im

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

// AdminAppInfo 是监控面板展示的应用信息（不包含密钥哈希）。
type AdminAppInfo struct {
	ID        string                `json:"id"`
	Name      string                `json:"name"`
	Disabled  bool                  `json:"disabled"`
	CreatedAt string                `json:"created_at"`
	RateLimit imapi.RateLimitConfig `json:"rate_limit"`
}

// AdminStats 是总览统计指标。
type AdminStats struct {
	OnlineUsers        int   `json:"online_users"`
	LocalConnections   int   `json:"local_connections"`
	ClusterConnections int   `json:"cluster_connections"`
	OnlineNodes        int   `json:"online_nodes"`
	TotalNodes         int   `json:"total_nodes"`
	TotalUsers         int64 `json:"total_users"`
	TotalConversations int64 `json:"total_conversations"`
	TotalMessages      int64 `json:"total_messages"`
	MessagesToday      int64 `json:"messages_today"`
	MessagesLast24H    int64 `json:"messages_last_24h"`
}

// AdminRuntime 是当前实例的运行时信息。
type AdminRuntime struct {
	Goroutines    int     `json:"goroutines"`
	HeapAllocMB   float64 `json:"heap_alloc_mb"`
	HeapSysMB     float64 `json:"heap_sys_mb"`
	NumGC         uint32  `json:"num_gc"`
	GoVersion     string  `json:"go_version"`
	UptimeSeconds int64   `json:"uptime_seconds"`
	InstanceID    string  `json:"instance_id"`
	StartedAt     string  `json:"started_at"`
	Version       string  `json:"version"`
}

// AdminDependency 是依赖组件健康状态。
type AdminDependency struct {
	OK        bool  `json:"ok"`
	LatencyMS int64 `json:"latency_ms"`
}

// AdminDependencies 汇总依赖状态。
type AdminDependencies struct {
	Mongo AdminDependency `json:"mongo"`
}

// AdminNodeSummary 是节点数量摘要。
type AdminNodeSummary struct {
	Total int `json:"total"`
	Alive int `json:"alive"`
}

// AdminOverview 是监控总览响应。
type AdminOverview struct {
	App          *AdminAppInfo     `json:"app"`
	Stats        AdminStats        `json:"stats"`
	Trend        []DayCount        `json:"trend"`
	Runtime      AdminRuntime      `json:"runtime"`
	Dependencies AdminDependencies `json:"dependencies"`
	Nodes        AdminNodeSummary  `json:"nodes"`
}

// AdminOnlineUserItem 是在线用户列表项。
type AdminOnlineUserItem struct {
	AppID     string   `json:"app_id"`
	UID       string   `json:"uid"`
	Nickname  string   `json:"nickname"`
	Avatar    string   `json:"avatar"`
	Instances []string `json:"instances"`
	Local     bool     `json:"local"`
}

// AdminConversationItem 是管理端会话列表项。
type AdminConversationItem struct {
	ID               int64  `json:"id"`
	AppID            string `json:"app_id"`
	Type             string `json:"type"`
	Name             string `json:"name"`
	Avatar           string `json:"avatar"`
	OwnerUID         string `json:"owner_uid"`
	MemberCount      int    `json:"member_count"`
	UserAUID         string `json:"user_a_uid"`
	UserAName        string `json:"user_a_name"`
	UserBUID         string `json:"user_b_uid"`
	UserBName        string `json:"user_b_name"`
	LastMessage      string `json:"last_message"`
	LastMessageAt    string `json:"last_message_at"`
	LastSeq          int64  `json:"last_seq"`
	UserAUnread      int    `json:"user_a_unread"`
	UserBUnread      int    `json:"user_b_unread"`
	UserALastReadSeq int64  `json:"user_a_last_read_seq"`
	UserBLastReadSeq int64  `json:"user_b_last_read_seq"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

// AdminUserItem 是管理端用户列表项。
type AdminUserItem struct {
	UID       string `json:"uid"`
	Nickname  string `json:"nickname"`
	Avatar    string `json:"avatar"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func toAdminAppInfo(app *App, cfg imapi.RateLimitConfig) AdminAppInfo {
	return AdminAppInfo{
		ID:        app.ID,
		Name:      app.Name,
		Disabled:  app.Disabled,
		CreatedAt: formatTime(app.CreatedAt),
		RateLimit: cfg,
	}
}

// AdminApps 返回监控面板可见的应用列表。
func (s *Service) AdminApps(ctx context.Context, role, appID string) ([]AdminAppInfo, error) {
	apps, err := s.store.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AdminAppInfo, 0, len(apps))
	for _, app := range apps {
		if role == AdminRoleApp && app.ID != appID {
			continue
		}
		cfg := DefaultRateLimitConfig
		if app.RateLimit != nil {
			cfg = *app.RateLimit
		}
		out = append(out, toAdminAppInfo(app, cfg))
	}
	return out, nil
}

type adminOverviewCache struct {
	expires     time.Time
	totalUsers  int64
	totalConvs  int64
	totalMsgs   int64
	todayMsgs   int64
	last24hMsgs int64
	trend       []DayCount
}

const adminOverviewCacheTTL = 10 * time.Second

type adminOnlineCache struct {
	expires time.Time
	items   []AdminOnlineUserItem
}

const adminOnlineCacheTTL = 5 * time.Second

// cachedOnlineUserItems 返回带短 TTL 缓存的在线用户列表（含昵称/头像），
// 供总览与在线用户页共用，避免后台自动刷新反复执行全量 SCAN + SMEMBERS + 用户查询。
func (s *Service) cachedOnlineUserItems(ctx context.Context, appID string) ([]AdminOnlineUserItem, error) {
	if s.hub == nil {
		return []AdminOnlineUserItem{}, nil
	}
	now := s.now()
	s.onlineCacheMu.Lock()
	cached, ok := s.onlineCache[appID]
	s.onlineCacheMu.Unlock()
	if ok && now.Before(cached.expires) {
		return cached.items, nil
	}

	online := s.hub.OnlineUsers(ctx, appID)
	uids := make([]string, 0, len(online))
	for _, u := range online {
		uids = append(uids, u.UID)
	}
	users, err := s.store.GetUsers(ctx, appID, uids)
	if err != nil {
		return nil, err
	}
	items := make([]AdminOnlineUserItem, 0, len(online))
	for _, u := range online {
		item := AdminOnlineUserItem{
			AppID:     u.AppID,
			UID:       u.UID,
			Instances: u.Instances,
			Local:     u.Local,
		}
		if item.Instances == nil {
			item.Instances = []string{}
		}
		if usr := users[u.UID]; usr != nil {
			item.Nickname = usr.Nickname
			item.Avatar = usr.Avatar
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UID < items[j].UID })
	s.onlineCacheMu.Lock()
	if s.onlineCache == nil {
		s.onlineCache = make(map[string]adminOnlineCache)
	}
	s.onlineCache[appID] = adminOnlineCache{
		expires: now.Add(adminOnlineCacheTTL),
		items:   items,
	}
	s.onlineCacheMu.Unlock()
	return items, nil
}

// AdminOverview 汇总监控总览数据；数据库计数与趋势结果做 10 秒短缓存，避免高频轮询打满集合扫描。
func (s *Service) AdminOverview(ctx context.Context, appID string) (*AdminOverview, error) {
	app, err := s.store.GetApp(ctx, appID)
	if err != nil {
		if errors.Is(err, ErrAppNotFound) {
			return nil, notFound("应用不存在")
		}
		return nil, err
	}
	rateCfg, err := s.rateCfg.Get(ctx, appID)
	if err != nil {
		if errors.Is(err, ErrAppNotFound) {
			return nil, notFound("应用不存在")
		}
		return nil, err
	}

	now := s.now()
	loc := s.location
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	dayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)

	var (
		totalUsers, totalConvs, totalMsgs, todayMsgs, last24hMsgs int64
		trend                                                     []DayCount
	)
	s.adminCacheMu.Lock()
	cached, ok := s.adminCache[appID]
	s.adminCacheMu.Unlock()
	if ok && now.Before(cached.expires) {
		totalUsers, totalConvs, totalMsgs = cached.totalUsers, cached.totalConvs, cached.totalMsgs
		todayMsgs, last24hMsgs, trend = cached.todayMsgs, cached.last24hMsgs, cached.trend
	} else {
		totalUsers, err = s.store.CountUsers(ctx, appID)
		if err != nil {
			return nil, err
		}
		totalConvs, err = s.store.CountConversations(ctx, appID)
		if err != nil {
			return nil, err
		}
		totalMsgs, err = s.store.CountMessages(ctx, appID)
		if err != nil {
			return nil, err
		}
		todayMsgs, err = s.store.CountMessagesSince(ctx, appID, dayStart)
		if err != nil {
			return nil, err
		}
		last24hMsgs, err = s.store.CountMessagesSince(ctx, appID, now.Add(-24*time.Hour))
		if err != nil {
			return nil, err
		}

		trendStart := dayStart.AddDate(0, 0, -6)
		rawTrend, terr := s.store.MessageTrend(ctx, appID, trendStart, loc)
		if terr != nil {
			return nil, terr
		}
		byDate := make(map[string]int64, len(rawTrend))
		for _, d := range rawTrend {
			byDate[d.Date] = d.Count
		}
		trend = make([]DayCount, 0, 7)
		for i := 0; i < 7; i++ {
			day := trendStart.AddDate(0, 0, i)
			date := day.Format("2006-01-02")
			trend = append(trend, DayCount{Date: date, Count: byDate[date]})
		}
		s.adminCacheMu.Lock()
		s.adminCache[appID] = adminOverviewCache{
			expires:     now.Add(adminOverviewCacheTTL),
			totalUsers:  totalUsers,
			totalConvs:  totalConvs,
			totalMsgs:   totalMsgs,
			todayMsgs:   todayMsgs,
			last24hMsgs: last24hMsgs,
			trend:       trend,
		}
		s.adminCacheMu.Unlock()
	}

	onlineUsers := 0
	localConns := 0
	nodes := []NodeInfo{}
	if s.hub != nil {
		onlineItems, err := s.cachedOnlineUserItems(ctx, appID)
		if err != nil {
			return nil, err
		}
		onlineUsers = len(onlineItems)
		localConns = s.hub.OnlineCount()
		nodes = s.hub.Nodes(ctx)
	}
	aliveNodes := 0
	clusterConns := 0
	for _, n := range nodes {
		if n.Status == "alive" {
			aliveNodes++
			clusterConns += n.OnlineConnections
		}
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	uptime := int64(0)
	instanceID := ""
	version := "dev"
	startedAt := ""
	if s.hub != nil {
		if d := now.Sub(s.hub.StartedAt()); d > 0 {
			uptime = int64(d.Seconds())
		}
		instanceID = s.hub.InstanceID()
		version = s.hub.Version()
		startedAt = formatTime(s.hub.StartedAt())
	}

	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	mongoDep := AdminDependency{}
	mongoStart := time.Now()
	if err := s.store.Ping(pingCtx); err == nil {
		mongoDep.OK = true
	}
	mongoDep.LatencyMS = time.Since(mongoStart).Milliseconds()

	appInfo := toAdminAppInfo(app, rateCfg)
	return &AdminOverview{
		App: &appInfo,
		Stats: AdminStats{
			OnlineUsers:        onlineUsers,
			LocalConnections:   localConns,
			ClusterConnections: clusterConns,
			OnlineNodes:        aliveNodes,
			TotalNodes:         len(nodes),
			TotalUsers:         totalUsers,
			TotalConversations: totalConvs,
			TotalMessages:      totalMsgs,
			MessagesToday:      todayMsgs,
			MessagesLast24H:    last24hMsgs,
		},
		Trend: trend,
		Runtime: AdminRuntime{
			Goroutines:    runtime.NumGoroutine(),
			HeapAllocMB:   round2(float64(mem.HeapAlloc) / 1024 / 1024),
			HeapSysMB:     round2(float64(mem.HeapSys) / 1024 / 1024),
			NumGC:         mem.NumGC,
			GoVersion:     runtime.Version(),
			UptimeSeconds: uptime,
			InstanceID:    instanceID,
			StartedAt:     startedAt,
			Version:       version,
		},
		Dependencies: AdminDependencies{Mongo: mongoDep},
		Nodes:        AdminNodeSummary{Total: len(nodes), Alive: aliveNodes},
	}, nil
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func normalizeLimitOffset(limit, def, max, offset int) (int, int) {
	if limit <= 0 {
		limit = def
	}
	if limit > max {
		limit = max
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// AdminOnlineUsers 返回在线用户列表（支持 uid/昵称筛选与分页）。
func (s *Service) AdminOnlineUsers(ctx context.Context, appID, query string, limit, offset int) ([]AdminOnlineUserItem, int, error) {
	online, err := s.cachedOnlineUserItems(ctx, appID)
	if err != nil {
		return nil, 0, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	items := make([]AdminOnlineUserItem, 0, len(online))
	for _, item := range online {
		if q != "" && !strings.Contains(strings.ToLower(item.UID), q) && !strings.Contains(strings.ToLower(item.Nickname), q) {
			continue
		}
		items = append(items, item)
	}
	total := len(items)
	limit, offset = normalizeLimitOffset(limit, 50, 500, offset)
	if offset >= total {
		return []AdminOnlineUserItem{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return items[offset:end], total, nil
}

// AdminConversations 返回管理端会话列表。
func (s *Service) AdminConversations(ctx context.Context, appID, uid string, limit, offset int) ([]AdminConversationItem, int64, error) {
	limit, offset = normalizeLimitOffset(limit, 20, 100, offset)
	convs, total, err := s.store.ListConversationsAdmin(ctx, appID, uid, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	uidSet := make(map[string]bool)
	uids := make([]string, 0)
	for _, c := range convs {
		if c.IsGroup() {
			continue
		}
		for _, u := range []string{c.UserAUID, c.UserBUID} {
			if u == "" || uidSet[u] {
				continue
			}
			uidSet[u] = true
			uids = append(uids, u)
		}
	}
	users, err := s.store.GetUsers(ctx, appID, uids)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AdminConversationItem, 0, len(convs))
	for _, c := range convs {
		item := AdminConversationItem{
			ID:               c.ID,
			AppID:            c.AppID,
			Type:             c.TypeOrDefault(),
			Name:             c.Name,
			Avatar:           c.Avatar,
			OwnerUID:         c.OwnerUID,
			MemberCount:      2,
			UserAUID:         c.UserAUID,
			UserBUID:         c.UserBUID,
			LastMessage:      c.LastMessage,
			LastMessageAt:    formatTimePtr(c.LastMessageAt),
			LastSeq:          c.LastSeq,
			UserAUnread:      c.UserAUnread,
			UserBUnread:      c.UserBUnread,
			UserALastReadSeq: c.UserALastReadSeq,
			UserBLastReadSeq: c.UserBLastReadSeq,
			CreatedAt:        formatTime(c.CreatedAt),
			UpdatedAt:        formatTime(c.UpdatedAt),
		}
		if c.IsGroup() {
			item.MemberCount = len(c.Members)
		}
		if u := users[c.UserAUID]; u != nil {
			item.UserAName = u.Nickname
		}
		if u := users[c.UserBUID]; u != nil {
			item.UserBName = u.Nickname
		}
		items = append(items, item)
	}
	return items, total, nil
}

// AdminMessages 返回指定会话的消息分页（管理端）。
func (s *Service) AdminMessages(ctx context.Context, appID string, convID, cursor int64, pageSize int) (*imapi.MsgListResp, error) {
	if convID <= 0 {
		return nil, badRequest("会话ID无效")
	}
	if _, err := s.store.FindConversationByID(ctx, appID, convID); err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return nil, notFound("会话不存在")
		}
		return nil, err
	}
	if cursor < 0 {
		cursor = 0
	}
	pageSize = normalizePageSize(pageSize, 50, 100)
	msgs, hasMore, err := s.store.GetMessages(ctx, appID, convID, cursor, pageSize)
	if err != nil {
		return nil, err
	}
	return toMsgListResp(msgs, hasMore), nil
}

// AdminUsers 返回管理端用户列表。
func (s *Service) AdminUsers(ctx context.Context, appID, query string, limit, offset int) ([]AdminUserItem, int64, error) {
	limit, offset = normalizeLimitOffset(limit, 20, 100, offset)
	users, total, err := s.store.ListUsers(ctx, appID, query, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AdminUserItem, 0, len(users))
	for _, u := range users {
		items = append(items, AdminUserItem{
			UID:       u.UID,
			Nickname:  u.Nickname,
			Avatar:    u.Avatar,
			Status:    u.Status,
			CreatedAt: formatTime(u.CreatedAt),
			UpdatedAt: formatTime(u.UpdatedAt),
		})
	}
	return items, total, nil
}

// AdminEvents 返回最近事件列表（倒序）。
func (s *Service) AdminEvents(ctx context.Context, appID string, limit int) ([]imapi.Event, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	docs, err := s.store.ListRecentEvents(ctx, appID, limit)
	if err != nil {
		return nil, err
	}
	events := make([]imapi.Event, 0, len(docs))
	for _, d := range docs {
		payload := d.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		events = append(events, imapi.Event{
			ID:        d.ID,
			Type:      d.Type,
			Payload:   payload,
			CreatedAt: formatTime(d.CreatedAt),
		})
	}
	return events, nil
}
