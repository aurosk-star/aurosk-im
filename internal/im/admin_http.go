package im

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const (
	ctxKeyAdminRole = "im_admin_role"
	ctxKeyAdminApp  = "im_admin_app"
	ctxKeyAdminUser = "im_admin_user"
)

type adminLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	AppID    string `json:"app_id"`
	AppKey   string `json:"app_key"`
}

func (h *httpHandler) adminLogin(c *gin.Context) {
	var req adminLoginRequest
	if !bindJSON(c, &req) {
		return
	}
	ctx := c.Request.Context()
	ipKey := "admin:ip:" + c.ClientIP()
	username := strings.TrimSpace(req.Username)
	identifierKey := ipKey
	if username != "" || req.Password != "" {
		if username != "" {
			identifierKey = "admin:user:" + username
		}
	} else {
		appID := strings.TrimSpace(req.AppID)
		if appID != "" {
			identifierKey = "admin:app:" + appID
		}
	}
	if h.loginGuard.Blocked(ctx, ipKey) || h.loginGuard.Blocked(ctx, identifierKey) {
		respondError(c, http.StatusTooManyRequests, "登录失败次数过多，请稍后重试")
		return
	}
	if username != "" || req.Password != "" {
		if !h.adminAuth.CredentialsConfigured() {
			respondError(c, http.StatusBadRequest, "未配置管理员账号，请使用应用凭证登录")
			return
		}
		if !h.adminAuth.VerifyCredentials(req.Username, req.Password) {
			h.loginGuard.Failure(ctx, ipKey)
			h.loginGuard.Failure(ctx, identifierKey)
			h.metrics.adminLoginFailure()
			auditLog(c, "admin.login.failed", "", "username="+username)
			respondError(c, http.StatusUnauthorized, "用户名或密码错误")
			return
		}
		token, exp, err := h.adminAuth.IssueToken(AdminRoleSuper, "")
		if err != nil {
			respondServiceError(c, err)
			return
		}
		h.loginGuard.Reset(ctx, identifierKey)
		c.Set(ctxKeyAdminUser, h.adminAuth.username)
		auditLog(c, "admin.login.success", "", "username="+h.adminAuth.username)
		respondOK(c, gin.H{
			"token":      token,
			"expires_at": formatTime(exp),
			"role":       AdminRoleSuper,
			"app_id":     "",
			"username":   h.adminAuth.username,
		})
		return
	}

	appID := strings.TrimSpace(req.AppID)
	appKey := strings.TrimSpace(req.AppKey)
	if appID == "" || appKey == "" {
		respondError(c, http.StatusBadRequest, "请提供管理员账号或应用凭证")
		return
	}
	app, err := h.store.GetApp(ctx, appID)
	if err != nil {
		if errors.Is(err, ErrAppNotFound) {
			h.loginGuard.Failure(ctx, ipKey)
			h.loginGuard.Failure(ctx, identifierKey)
			h.metrics.adminLoginFailure()
			auditLog(c, "admin.login.failed", appID, "reason=app_not_found")
			respondError(c, http.StatusUnauthorized, "应用不存在或密钥错误")
		} else {
			respondServiceError(c, err)
		}
		return
	}
	if app.Disabled {
		respondError(c, http.StatusForbidden, "应用已禁用")
		return
	}
	if !VerifyAppKey(app.APIKeyHash, appKey) {
		h.loginGuard.Failure(ctx, ipKey)
		h.loginGuard.Failure(ctx, identifierKey)
		h.metrics.adminLoginFailure()
		auditLog(c, "admin.login.failed", app.ID, "reason=bad_app_key")
		respondError(c, http.StatusUnauthorized, "应用不存在或密钥错误")
		return
	}
	token, exp, err := h.adminAuth.IssueToken(AdminRoleApp, app.ID)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	h.loginGuard.Reset(ctx, identifierKey)
	c.Set(ctxKeyAdminUser, app.ID)
	auditLog(c, "admin.login.success", app.ID, "role=app")
	respondOK(c, gin.H{
		"token":      token,
		"expires_at": formatTime(exp),
		"role":       AdminRoleApp,
		"app_id":     app.ID,
		"username":   app.ID,
	})
}

func (h *httpHandler) adminAuthMiddleware(c *gin.Context) {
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
	claims, err := h.adminAuth.ParseToken(token)
	if err != nil {
		respondAuthError(c, http.StatusUnauthorized, "Token 无效或已过期")
		c.Abort()
		return
	}
	if claims.Role == AdminRoleApp {
		app, err := h.store.GetApp(c.Request.Context(), claims.AppID)
		if err != nil {
			if errors.Is(err, ErrAppNotFound) {
				respondAuthError(c, http.StatusUnauthorized, "应用不存在")
			} else {
				respondServiceError(c, err)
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
		c.Set(ctxKeyAdminUser, app.ID)
	} else {
		c.Set(ctxKeyAdminUser, h.adminAuth.username)
	}
	c.Set(ctxKeyAdminRole, claims.Role)
	c.Set(ctxKeyAdminApp, claims.AppID)
	c.Next()
}

func adminRoleFrom(c *gin.Context) string {
	v, _ := c.Get(ctxKeyAdminRole)
	s, _ := v.(string)
	return s
}

func adminTokenAppFrom(c *gin.Context) string {
	v, _ := c.Get(ctxKeyAdminApp)
	s, _ := v.(string)
	return s
}

// resolveAdminAppID 解析当前监控请求的目标应用：
// 应用级 token 强制使用 token 中的 app_id；超级管理员使用查询参数 app_id，缺省取第一个应用。
func (h *httpHandler) resolveAdminAppID(c *gin.Context) (string, bool) {
	if adminRoleFrom(c) == AdminRoleApp {
		appID := adminTokenAppFrom(c)
		if appID == "" {
			respondError(c, http.StatusForbidden, "无权访问")
			return "", false
		}
		return appID, true
	}
	appID := strings.TrimSpace(c.Query("app_id"))
	if appID == "" {
		apps, err := h.store.ListApps(c.Request.Context())
		if err != nil {
			respondServiceError(c, err)
			return "", false
		}
		if len(apps) == 0 {
			respondError(c, http.StatusNotFound, "暂无应用")
			return "", false
		}
		appID = apps[0].ID
	}
	return appID, true
}

func parseNonNegativeQuery(c *gin.Context, name string, def int) (int, bool) {
	raw := c.Query(name)
	if raw == "" {
		return def, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		respondError(c, http.StatusBadRequest, "参数无效")
		return 0, false
	}
	return v, true
}

func parseNonNegativeInt64Query(c *gin.Context, name string, def int64) (int64, bool) {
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

func (h *httpHandler) adminApps(c *gin.Context) {
	apps, err := h.svc.AdminApps(c.Request.Context(), adminRoleFrom(c), adminTokenAppFrom(c))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{"items": apps})
}

func (h *httpHandler) adminOverview(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	overview, err := h.svc.AdminOverview(c.Request.Context(), appID)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, overview)
}

func (h *httpHandler) adminOnlineUsers(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	limit, ok := parseNonNegativeQuery(c, "limit", 50)
	if !ok {
		return
	}
	offset, ok := parseNonNegativeQuery(c, "offset", 0)
	if !ok {
		return
	}
	items, total, err := h.svc.AdminOnlineUsers(c.Request.Context(), appID, c.Query("q"), limit, offset)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{"items": items, "total": total})
}

func (h *httpHandler) adminNodes(c *gin.Context) {
	var nodes []NodeInfo
	if h.hub != nil {
		nodes = h.hub.Nodes(c.Request.Context())
	}
	if nodes == nil {
		nodes = []NodeInfo{}
	}
	alive := 0
	for _, n := range nodes {
		if n.Status == "alive" {
			alive++
		}
	}
	respondOK(c, gin.H{"items": nodes, "total": len(nodes), "alive": alive})
}

func (h *httpHandler) adminConversations(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	limit, ok := parseNonNegativeQuery(c, "limit", 20)
	if !ok {
		return
	}
	offset, ok := parseNonNegativeQuery(c, "offset", 0)
	if !ok {
		return
	}
	items, total, err := h.svc.AdminConversations(c.Request.Context(), appID, c.Query("uid"), limit, offset)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{"items": items, "total": total})
}

func (h *httpHandler) adminMessages(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	cursor, ok := parseNonNegativeInt64Query(c, "cursor", 0)
	if !ok {
		return
	}
	pageSize, ok := parseNonNegativeQuery(c, "page_size", 50)
	if !ok {
		return
	}
	resp, err := h.svc.AdminMessages(c.Request.Context(), appID, convID, cursor, pageSize)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) adminUsers(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	limit, ok := parseNonNegativeQuery(c, "limit", 20)
	if !ok {
		return
	}
	offset, ok := parseNonNegativeQuery(c, "offset", 0)
	if !ok {
		return
	}
	items, total, err := h.svc.AdminUsers(c.Request.Context(), appID, c.Query("q"), limit, offset)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{"items": items, "total": total})
}

func (h *httpHandler) adminEvents(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	limit, ok := parseNonNegativeQuery(c, "limit", 50)
	if !ok {
		return
	}
	events, err := h.svc.AdminEvents(c.Request.Context(), appID, limit)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{"items": events})
}

func (h *httpHandler) adminLogs(c *gin.Context) {
	limit, ok := parseNonNegativeQuery(c, "limit", 100)
	if !ok {
		return
	}
	offset, ok := parseNonNegativeQuery(c, "offset", 0)
	if !ok {
		return
	}
	q := LogQuery{
		Level:   strings.TrimSpace(c.Query("level")),
		Keyword: strings.TrimSpace(c.Query("q")),
		Limit:   limit,
		Offset:  offset,
	}
	if adminRoleFrom(c) == AdminRoleApp {
		q.AppID = adminTokenAppFrom(c)
		if q.AppID == "" {
			respondError(c, http.StatusForbidden, "无权访问")
			return
		}
	} else if appID := strings.TrimSpace(c.Query("app_id")); appID != "" {
		q.AppID = appID
	}
	store := h.logs
	if store == nil {
		store = DefaultLogStore
	}
	items, total := store.Query(q)
	respondOK(c, gin.H{"items": items, "total": total})
}

func (h *httpHandler) adminGetRateLimit(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	cfg, err := h.svc.GetRateLimitConfig(c.Request.Context(), appID)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, cfg)
}

func (h *httpHandler) adminUpdateRateLimit(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	var cfg imapi.RateLimitConfig
	if !bindJSON(c, &cfg) {
		return
	}
	if err := h.svc.UpdateRateLimitConfig(c.Request.Context(), appID, cfg); err != nil {
		respondServiceError(c, err)
		return
	}
	auditLog(c, "admin.rate_limit.update", appID, "rate_limit updated")
	respondOK(c, cfg)
}

func (h *httpHandler) adminGroups(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	limit, ok := parseNonNegativeQuery(c, "limit", 20)
	if !ok {
		return
	}
	offset, ok := parseNonNegativeQuery(c, "offset", 0)
	if !ok {
		return
	}
	items, total, err := h.svc.AdminGroups(c.Request.Context(), appID, c.Query("q"), limit, offset)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, gin.H{"items": items, "total": total})
}

func (h *httpHandler) adminGroupDetail(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	detail, err := h.svc.AdminGroupDetail(c.Request.Context(), appID, convID)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, detail)
}

func (h *httpHandler) adminUpdateGroup(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	var req imapi.UpdateGroupRequest
	if !bindJSON(c, &req) {
		return
	}
	detail, err := h.svc.AdminUpdateGroup(c.Request.Context(), appID, convID, req)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	auditLog(c, "admin.group.update", appID, "group_id="+strconv.FormatInt(convID, 10))
	respondOK(c, detail)
}

func (h *httpHandler) adminDeleteGroup(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	if err := h.svc.AdminDeleteGroup(c.Request.Context(), appID, convID); err != nil {
		respondServiceError(c, err)
		return
	}
	auditLog(c, "admin.group.delete", appID, "group_id="+strconv.FormatInt(convID, 10))
	respondOK(c, nil)
}

func (h *httpHandler) adminRemoveGroupMember(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	target := strings.TrimSpace(c.Param("uid"))
	detail, err := h.svc.AdminRemoveGroupMember(c.Request.Context(), appID, convID, target)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	auditLog(c, "admin.group.member_remove", appID, "group_id="+strconv.FormatInt(convID, 10)+" uid="+target)
	respondOK(c, detail)
}

func (h *httpHandler) adminForceLogout(c *gin.Context) {
	appID, ok := h.resolveAdminAppID(c)
	if !ok {
		return
	}
	uid := strings.TrimSpace(c.Param("uid"))
	if err := h.svc.ForceLogout(c.Request.Context(), appID, uid); err != nil {
		respondServiceError(c, err)
		return
	}
	auditLog(c, "admin.user.logout", appID, "uid="+uid)
	respondOK(c, nil)
}
