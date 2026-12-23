package im

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	gorilla "github.com/gorilla/websocket"

	"github.com/aurosk-star/aurosk-im/internal/adminui"
	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const (
	ctxKeyAppID = "im_app_id"
	ctxKeyUID   = "im_uid"
)

// HTTPDeps 是 HTTP/WS 路由的依赖集合。
type HTTPDeps struct {
	Store         *Store
	Service       *Service
	Auth          *Auth
	Hub           *Hub
	Origin        *OriginMatcher
	AdminAuth     *AdminAuth
	LoginGuard    *LoginGuard
	Metrics       *Metrics
	Logs          *LogStore
	MetricsToken  string
	InternalToken string
}

type httpHandler struct {
	store         *Store
	svc           *Service
	auth          *Auth
	hub           *Hub
	origin        *OriginMatcher
	adminAuth     *AdminAuth
	loginGuard    *LoginGuard
	metrics       *Metrics
	logs          *LogStore
	metricsToken  string
	internalToken string
}

type apiResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

func respondOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, apiResponse{Code: 0, Msg: "ok", Data: data})
}

func respondError(c *gin.Context, status int, msg string) {
	c.JSON(status, apiResponse{Code: -1, Msg: msg, Data: nil})
}

func respondAuthError(c *gin.Context, status int, msg string) {
	c.JSON(status, apiResponse{Code: 1000, Msg: msg, Data: nil})
}

func respondServiceError(c *gin.Context, err error) {
	ae := AsAppError(err)
	if ae.Status >= http.StatusInternalServerError {
		slog.Error("im http internal error", "path", c.Request.URL.Path, "error", err)
	}
	respondError(c, ae.Status, ae.Msg)
}

// NewRouter 构造 IM HTTP/WS 路由。
func NewRouter(deps HTTPDeps) *gin.Engine {
	origin := deps.Origin
	if origin == nil {
		origin, _ = NewOriginMatcher(nil)
	}
	adminAuth := deps.AdminAuth
	if adminAuth == nil {
		// 未显式注入时使用随机密钥，避免固定弱密钥或与客户端 token 共用签名密钥。
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			adminAuth = NewAdminAuth(
				"ephemeral-admin-"+strconv.FormatInt(time.Now().UnixNano(), 10),
				12*time.Hour,
				"admin",
				"",
			)
		} else {
			adminAuth = NewAdminAuth(hex.EncodeToString(secret), 12*time.Hour, "admin", "")
		}
	}
	loginGuard := deps.LoginGuard
	if loginGuard == nil {
		loginGuard = NewLoginGuard(deps.Store)
	}
	metrics := deps.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}
	if deps.Hub != nil {
		deps.Hub.SetMetrics(metrics)
	}
	if deps.Service != nil {
		deps.Service.SetMetrics(metrics)
	}
	logs := deps.Logs
	if logs == nil {
		logs = DefaultLogStore
	}
	internalToken := strings.TrimSpace(deps.InternalToken)
	if internalToken == "" && deps.Hub != nil {
		internalToken = deps.Hub.InternalToken()
	}
	h := &httpHandler{
		store:         deps.Store,
		svc:           deps.Service,
		auth:          deps.Auth,
		hub:           deps.Hub,
		origin:        origin,
		adminAuth:     adminAuth,
		loginGuard:    loginGuard,
		metrics:       metrics,
		logs:          logs,
		metricsToken:  strings.TrimSpace(deps.MetricsToken),
		internalToken: internalToken,
	}
	if deps.Hub != nil && deps.Service != nil {
		deps.Hub.SetMessageHandler(deps.Service.HandleWSMessage)
	}

	r := gin.New()
	r.Use(recoveryMiddleware())
	r.Use(requestIDMiddleware())
	r.Use(securityHeadersMiddleware())
	r.Use(accessLogMiddleware(metrics))
	r.Use(bodyLimitMiddleware(maxRequestBodyBytes))
	r.Use(corsMiddleware(origin))

	r.GET(imapi.HealthPath, h.health)
	r.GET(imapi.ReadyPath, h.health)
	r.GET(imapi.PathServerHealth, h.health)
	r.GET(imapi.MetricsPath, h.metricsHandler)

	// 内置监控面板（静态资源内嵌于二进制）。
	r.GET("/", func(c *gin.Context) {
		c.Redirect(http.StatusFound, "/admin/")
	})
	// 仅注册通配路由：/admin 由 Gin 自动 301 到 /admin/，/admin/ 直接命中静态服务。
	r.GET("/admin/*filepath", gin.WrapH(http.StripPrefix("/admin", adminui.FileServer())))

	// 监控面板 API。
	admin := r.Group("/api/admin/v1")
	{
		admin.POST("/login", h.adminLogin)
		authed := admin.Group("")
		authed.Use(h.adminAuthMiddleware)
		{
			authed.GET("/apps", h.adminApps)
			authed.GET("/overview", h.adminOverview)
			authed.GET("/online-users", h.adminOnlineUsers)
			authed.GET("/nodes", h.adminNodes)
			authed.GET("/cluster/seeds", h.adminClusterSeeds)
			authed.POST("/cluster/seeds", h.adminAddClusterSeed)
			authed.DELETE("/cluster/seeds", h.adminDeleteClusterSeed)
			authed.GET("/conversations", h.adminConversations)
			authed.GET("/conversations/:id/messages", h.adminMessages)
			authed.GET("/groups", h.adminGroups)
			authed.GET("/groups/:id", h.adminGroupDetail)
			authed.PUT("/groups/:id", h.adminUpdateGroup)
			authed.DELETE("/groups/:id", h.adminDeleteGroup)
			authed.DELETE("/groups/:id/members/:uid", h.adminRemoveGroupMember)
			authed.GET("/users", h.adminUsers)
			authed.POST("/users/:uid/logout", h.adminForceLogout)
			authed.GET("/events", h.adminEvents)
			authed.GET("/logs", h.adminLogs)
			authed.GET("/rate-limit", h.adminGetRateLimit)
			authed.PUT("/rate-limit", h.adminUpdateRateLimit)
		}
	}

	server := r.Group(imapi.ServerPrefix)
	server.Use(h.serverAuth)
	{
		server.PUT("/users/:uid", h.upsertUser)
		server.POST("/users/:uid/token", h.issueToken)
		server.POST("/users/:uid/logout", h.forceLogout)
		server.POST("/messages/system", h.sendSystem)
		server.POST("/push", h.push)
		server.PUT("/blocks/:blocker/:blocked", h.setBlock)
		server.DELETE("/blocks/:blocker/:blocked", h.deleteBlock)
		server.PUT("/mutes/:uid", h.setMute)
		server.DELETE("/mutes/:uid", h.deleteMute)
		server.GET("/config/rate-limit", h.getRateLimit)
		server.PUT("/config/rate-limit", h.updateRateLimit)
		server.GET("/events", h.pullEvents)
	}

	client := r.Group(imapi.ClientPrefix + "/conversations")
	client.Use(h.clientAuth)
	{
		client.GET("", h.listConversations)
		client.POST("", h.enterConversation)
		client.GET("/:id/messages", h.getMessages)
		client.GET("/:id/messages/search", h.searchMessages)
		client.POST("/:id/messages", h.sendMessage)
		client.POST("/:id/read", h.markRead)
		client.POST("/:id/messages/:msgId/recall", h.recallMessage)
	}

	groups := r.Group(imapi.PathGroups)
	groups.Use(h.clientAuth)
	{
		groups.GET("", h.listGroups)
		groups.POST("", h.createGroup)
		groups.GET("/:id", h.getGroup)
		groups.PUT("/:id", h.updateGroup)
		groups.POST("/:id/members", h.addGroupMembers)
		groups.DELETE("/:id/members/:uid", h.removeGroupMember)
		groups.PUT("/:id/members/:uid/role", h.setGroupMemberRole)
		groups.POST("/:id/leave", h.leaveGroup)
	}

	// 节点列表 HTTP 接口（供主程序按用户哈希选择节点）；节点间投递/断开/信息走 gRPC。
	internal := r.Group("/internal/v1")
	internal.Use(h.internalAuthMiddleware)
	{
		internal.GET("/cluster/nodes", h.internalClusterNodes)
	}

	r.GET(imapi.WSPath, h.wsUpgrade)
	r.NoRoute(func(c *gin.Context) {
		respondError(c, http.StatusNotFound, "接口不存在")
	})
	return r
}

func corsMiddleware(origin *OriginMatcher) gin.HandlerFunc {
	return func(c *gin.Context) {
		reqOrigin := c.GetHeader("Origin")
		if reqOrigin != "" && origin.Allow(reqOrigin) {
			c.Header("Access-Control-Allow-Origin", reqOrigin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-App-Id, X-App-Key")
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}
		if c.Request.Method == http.MethodOptions {
			if reqOrigin != "" && !origin.Allow(reqOrigin) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func (h *httpHandler) internalAuthMiddleware(c *gin.Context) {
	if h.internalToken == "" {
		// 未配置内部令牌时不暴露节点间内部接口，避免默认配置下被任意调用。
		respondError(c, http.StatusServiceUnavailable, "内部接口未启用")
		c.Abort()
		return
	}
	supplied := strings.TrimSpace(c.GetHeader("X-Internal-Token"))
	if supplied == "" {
		auth := strings.TrimSpace(c.GetHeader("Authorization"))
		if strings.HasPrefix(auth, "Bearer ") {
			supplied = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if subtle.ConstantTimeCompare([]byte(supplied), []byte(h.internalToken)) != 1 {
		respondError(c, http.StatusUnauthorized, "内部接口鉴权失败")
		c.Abort()
		return
	}
	c.Next()
}

func (h *httpHandler) internalClusterNodes(c *gin.Context) {
	if h.hub == nil {
		respondOK(c, gin.H{"nodes": []any{}})
		return
	}
	respondOK(c, gin.H{"nodes": h.hub.ClusterNodes()})
}

func (h *httpHandler) serverAuth(c *gin.Context) {
	appID := strings.TrimSpace(c.GetHeader(imapi.HeaderAppID))
	appKey := strings.TrimSpace(c.GetHeader(imapi.HeaderAppKey))
	if appID == "" || appKey == "" {
		respondError(c, http.StatusUnauthorized, "缺少应用凭证")
		c.Abort()
		return
	}
	app, err := h.store.GetApp(c.Request.Context(), appID)
	if err != nil {
		if errors.Is(err, ErrAppNotFound) {
			respondError(c, http.StatusUnauthorized, "应用不存在")
		} else {
			slog.Error("im server auth lookup failed", "error", err)
			respondError(c, http.StatusInternalServerError, "服务器内部错误")
		}
		c.Abort()
		return
	}
	if app.Disabled {
		if h.hub != nil {
			h.hub.DisconnectApp(app.ID)
		}
		respondError(c, http.StatusForbidden, "应用已禁用")
		c.Abort()
		return
	}
	guardKey := "server:" + appID + ":" + c.ClientIP()
	if h.loginGuard.Blocked(c.Request.Context(), guardKey) {
		respondError(c, http.StatusTooManyRequests, "鉴权失败次数过多，请稍后重试")
		c.Abort()
		return
	}
	if !VerifyAppKey(app.APIKeyHash, appKey) {
		h.loginGuard.Failure(c.Request.Context(), guardKey)
		respondError(c, http.StatusUnauthorized, "应用密钥错误")
		c.Abort()
		return
	}
	h.loginGuard.Reset(c.Request.Context(), guardKey)
	c.Set(ctxKeyAppID, app.ID)
	c.Next()
}

// authenticateClient 校验客户端 token 对应的应用状态、用户状态与 token_version。
// 返回 HTTP 状态码、错误文案与是否通过；status=0 表示通过。
func (h *httpHandler) authenticateClient(ctx context.Context, claims *ClientClaims) (int, string) {
	app, err := h.store.GetApp(ctx, claims.AppID)
	if err != nil {
		if errors.Is(err, ErrAppNotFound) {
			return http.StatusUnauthorized, "应用不存在"
		}
		slog.Error("im client auth app lookup failed", "error", err)
		return http.StatusInternalServerError, "服务器内部错误"
	}
	if app.Disabled {
		if h.hub != nil {
			h.hub.DisconnectApp(app.ID)
		}
		return http.StatusForbidden, "应用已禁用"
	}
	user, err := h.store.GetUser(ctx, claims.AppID, claims.UID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return http.StatusUnauthorized, "用户不存在"
		}
		slog.Error("im client auth user lookup failed", "error", err)
		return http.StatusInternalServerError, "服务器内部错误"
	}
	if user.Status != "" && user.Status != "active" {
		if h.hub != nil {
			h.hub.DisconnectUser(claims.AppID, claims.UID)
		}
		return http.StatusForbidden, "账号已被禁用"
	}
	if claims.TokenVersion != user.TokenVersion {
		return http.StatusUnauthorized, "Token 已失效，请重新登录"
	}
	return 0, ""
}

func (h *httpHandler) clientAuth(c *gin.Context) {
	authz := strings.TrimSpace(c.GetHeader("Authorization"))
	token := ""
	if len(authz) > 7 && strings.EqualFold(authz[:7], "bearer ") {
		token = strings.TrimSpace(authz[7:])
	}
	if token == "" {
		respondAuthError(c, http.StatusUnauthorized, "未认证")
		c.Abort()
		return
	}
	claims, err := h.auth.ParseToken(token)
	if err != nil {
		respondAuthError(c, http.StatusUnauthorized, "Token 无效或已过期")
		c.Abort()
		return
	}
	status, msg := h.authenticateClient(c.Request.Context(), claims)
	if status != 0 {
		if status == http.StatusUnauthorized {
			respondAuthError(c, status, msg)
		} else {
			respondError(c, status, msg)
		}
		c.Abort()
		return
	}
	c.Set(ctxKeyAppID, claims.AppID)
	c.Set(ctxKeyUID, claims.UID)
	c.Next()
}

func appIDFrom(c *gin.Context) string {
	v, _ := c.Get(ctxKeyAppID)
	s, _ := v.(string)
	return s
}

func uidFrom(c *gin.Context) string {
	v, _ := c.Get(ctxKeyUID)
	s, _ := v.(string)
	return s
}

func (h *httpHandler) health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	mongoStatus := "ok"
	healthy := true
	if h.store != nil {
		if err := h.store.Ping(ctx); err != nil {
			mongoStatus = "error"
			healthy = false
		}
	}
	status := http.StatusOK
	overall := "ok"
	if !healthy {
		status = http.StatusServiceUnavailable
		overall = "error"
	}
	c.JSON(status, gin.H{
		"status":  overall,
		"service": "aurosk-im",
		"mongo":   mongoStatus,
	})
}

func (h *httpHandler) metricsHandler(c *gin.Context) {
	if h.metricsToken != "" {
		provided := strings.TrimSpace(c.GetHeader("X-Metrics-Token"))
		if authz := strings.TrimSpace(c.GetHeader("Authorization")); authz != "" {
			if len(authz) > 7 && strings.EqualFold(authz[:7], "bearer ") {
				provided = strings.TrimSpace(authz[7:])
			}
		}
		if subtle.ConstantTimeCompare([]byte(provided), []byte(h.metricsToken)) != 1 {
			respondError(c, http.StatusUnauthorized, "未认证")
			return
		}
	} else if !isLoopbackRemote(c.Request.RemoteAddr) {
		// 未配置 metrics_token 时仅允许本机访问，避免 /metrics 在公网或反向代理后公开。
		respondError(c, http.StatusUnauthorized, "未认证")
		return
	}
	c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(h.metrics.Render()))
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ---------- 服务端 API ----------

func (h *httpHandler) upsertUser(c *gin.Context) {
	uid := strings.TrimSpace(c.Param("uid"))
	var req imapi.UserProfile
	if !bindJSON(c, &req) {
		return
	}
	user, err := h.svc.UpsertUser(c.Request.Context(), appIDFrom(c), uid, req)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{
		"uid":      user.UID,
		"nickname": user.Nickname,
		"avatar":   user.Avatar,
		"status":   user.Status,
	})
}

func (h *httpHandler) issueToken(c *gin.Context) {
	uid := strings.TrimSpace(c.Param("uid"))
	resp, err := h.svc.IssueToken(c.Request.Context(), appIDFrom(c), uid)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) forceLogout(c *gin.Context) {
	uid := strings.TrimSpace(c.Param("uid"))
	if err := h.svc.ForceLogout(c.Request.Context(), appIDFrom(c), uid); err != nil {
		respondServiceError(c, err)
		return
	}
	auditLog(c, "server.user.logout", appIDFrom(c), "uid="+uid)
	respondOK(c, nil)
}

func (h *httpHandler) sendSystem(c *gin.Context) {
	var req imapi.SystemMessageRequest
	if !bindJSON(c, &req) {
		return
	}
	res, err := h.svc.SendSystem(c.Request.Context(), appIDFrom(c), req, c.GetHeader("Idempotency-Key"))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, res)
}

func (h *httpHandler) push(c *gin.Context) {
	var req imapi.PushRequest
	if !bindJSON(c, &req) {
		return
	}
	delivered, err := h.svc.Push(c.Request.Context(), appIDFrom(c), req.UID, req.Payload)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, imapi.PushResponse{Delivered: delivered})
}

func (h *httpHandler) setBlock(c *gin.Context) {
	blocker := strings.TrimSpace(c.Param("blocker"))
	blocked := strings.TrimSpace(c.Param("blocked"))
	if err := h.svc.SetBlock(c.Request.Context(), appIDFrom(c), blocker, blocked); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

func (h *httpHandler) deleteBlock(c *gin.Context) {
	blocker := strings.TrimSpace(c.Param("blocker"))
	blocked := strings.TrimSpace(c.Param("blocked"))
	if err := h.svc.DeleteBlock(c.Request.Context(), appIDFrom(c), blocker, blocked); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

func (h *httpHandler) setMute(c *gin.Context) {
	uid := strings.TrimSpace(c.Param("uid"))
	var req imapi.MuteRequest
	if !bindJSON(c, &req) {
		return
	}
	if err := h.svc.SetMute(c.Request.Context(), appIDFrom(c), uid, req); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

func (h *httpHandler) deleteMute(c *gin.Context) {
	uid := strings.TrimSpace(c.Param("uid"))
	if err := h.svc.DeleteMute(c.Request.Context(), appIDFrom(c), uid); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

func (h *httpHandler) getRateLimit(c *gin.Context) {
	cfg, err := h.svc.GetRateLimitConfig(c.Request.Context(), appIDFrom(c))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, cfg)
}

func (h *httpHandler) updateRateLimit(c *gin.Context) {
	var cfg imapi.RateLimitConfig
	if !bindJSON(c, &cfg) {
		return
	}
	if err := h.svc.UpdateRateLimitConfig(c.Request.Context(), appIDFrom(c), cfg); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, cfg)
}

func (h *httpHandler) pullEvents(c *gin.Context) {
	var after int64
	if raw := c.Query("after"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			respondError(c, http.StatusBadRequest, "after 参数无效")
			return
		}
		after = v
	}
	limit := 100
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			respondError(c, http.StatusBadRequest, "limit 参数无效")
			return
		}
		limit = v
	}
	resp, err := h.svc.PullEvents(c.Request.Context(), appIDFrom(c), after, limit)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

// ---------- 客户端 API ----------

func (h *httpHandler) listConversations(c *gin.Context) {
	limit, ok := parseQueryInt(c, "limit", 200)
	if !ok {
		return
	}
	if limit > 500 {
		limit = 500
	}
	offset, ok := parseQueryInt64(c, "offset", 0)
	if !ok {
		return
	}
	resp, err := h.svc.ListConversationsPage(c.Request.Context(), appIDFrom(c), uidFrom(c), limit, int(offset))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) enterConversation(c *gin.Context) {
	var req imapi.EnterConversationRequest
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.EnterConversation(c.Request.Context(), appIDFrom(c), uidFrom(c), string(req.PeerID))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func parsePathID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		respondError(c, http.StatusBadRequest, "参数无效")
		return 0, false
	}
	return id, true
}

func parseQueryInt64(c *gin.Context, name string, def int64) (int64, bool) {
	raw := c.Query(name)
	if raw == "" {
		return def, true
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		respondError(c, http.StatusBadRequest, "参数无效")
		return 0, false
	}
	return v, true
}

func parseQueryInt(c *gin.Context, name string, def int) (int, bool) {
	raw := c.Query(name)
	if raw == "" {
		return def, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		respondError(c, http.StatusBadRequest, "参数无效")
		return 0, false
	}
	return v, true
}

func (h *httpHandler) getMessages(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	cursor, ok := parseQueryInt64(c, "cursor", 0)
	if !ok {
		return
	}
	pageSize, ok := parseQueryInt(c, "page_size", 50)
	if !ok {
		return
	}
	resp, err := h.svc.GetMessages(c.Request.Context(), appIDFrom(c), convID, uidFrom(c), cursor, pageSize)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) searchMessages(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	cursor, ok := parseQueryInt64(c, "cursor", 0)
	if !ok {
		return
	}
	pageSize, ok := parseQueryInt(c, "page_size", 20)
	if !ok {
		return
	}
	resp, err := h.svc.SearchMessages(c.Request.Context(), appIDFrom(c), convID, uidFrom(c), c.Query("q"), cursor, pageSize)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) sendMessage(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	var req imapi.SendMessageRequest
	if !bindJSON(c, &req) {
		return
	}
	clientMsgID := req.ClientMsgID
	if strings.TrimSpace(clientMsgID) == "" {
		clientMsgID = strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	}
	res, err := h.svc.SendMessage(c.Request.Context(), SendInput{
		AppID:          appIDFrom(c),
		FromUID:        uidFrom(c),
		ReceiverUID:    string(req.ReceiverID),
		ConversationID: convID,
		MessageType:    req.MessageType,
		Content:        req.Content,
		MediaURL:       req.MediaURL,
		MediaMeta:      req.MediaMeta,
		ClientMsgID:    clientMsgID,
		Ack:            false,
	})
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, res)
}

func (h *httpHandler) markRead(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	if err := h.svc.MarkRead(c.Request.Context(), appIDFrom(c), convID, uidFrom(c)); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

func (h *httpHandler) recallMessage(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	msgID, ok := parsePathID(c, "msgId")
	if !ok {
		return
	}
	if err := h.svc.RecallMessage(c.Request.Context(), appIDFrom(c), convID, msgID, uidFrom(c)); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

// ---------- WebSocket ----------

// wsAuthToken extracts the client token from the Authorization header or the
// "token.<jwt>" WebSocket subprotocol, so credentials never appear in URLs/logs.
func wsAuthToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		if token := strings.TrimSpace(auth[7:]); token != "" {
			return token
		}
	}
	for _, proto := range gorilla.Subprotocols(r) {
		if strings.HasPrefix(proto, "token.") {
			if token := strings.TrimSpace(strings.TrimPrefix(proto, "token.")); token != "" {
				return token
			}
		}
	}
	return ""
}

func (h *httpHandler) wsUpgrade(c *gin.Context) {
	token := wsAuthToken(c.Request)
	if token == "" {
		respondAuthError(c, http.StatusUnauthorized, "missing token")
		return
	}
	claims, err := h.auth.ParseToken(token)
	if err != nil {
		slog.Warn("im ws invalid token", "origin", c.Request.Header.Get("Origin"), "error", err)
		respondAuthError(c, http.StatusUnauthorized, "invalid token")
		return
	}
	if status, msg := h.authenticateClient(c.Request.Context(), claims); status != 0 {
		if status == http.StatusUnauthorized {
			respondAuthError(c, status, msg)
		} else {
			respondError(c, status, msg)
		}
		return
	}
	if !h.origin.Allow(c.GetHeader("Origin")) {
		slog.Warn("im ws origin rejected", "origin", c.GetHeader("Origin"))
		respondError(c, http.StatusForbidden, "origin not allowed")
		return
	}

	upgrader := gorilla.Upgrader{
		CheckOrigin:  func(r *http.Request) bool { return true },
		Subprotocols: []string{"heart-im"},
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		slog.Warn("im ws upgrade failed", "uid", claims.UID, "error", err)
		return
	}
	client := NewClient(claims.AppID, claims.UID, h.hub, conn)
	h.hub.Register(client)
	go client.WritePump()
	go client.ReadPump()

	if frame, err := h.svc.SyncFrame(c.Request.Context(), claims.AppID, claims.UID); err == nil {
		client.Enqueue(frame)
	} else {
		slog.Warn("im ws sync failed", "app_id", claims.AppID, "uid", claims.UID, "error", err)
	}
}
