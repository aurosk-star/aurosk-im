package im

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func adminLogin(t *testing.T, env *integrationEnv, body map[string]string) (int, envelope) {
	t.Helper()
	rec, envResp := doReq(t, env.router, http.MethodPost, "/api/admin/v1/login", nil, body)
	return rec.Code, envResp
}

func mustAdminToken(t *testing.T, env *integrationEnv) string {
	t.Helper()
	code, envResp := adminLogin(t, env, map[string]string{"username": "admin", "password": "admin-pass"})
	if code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("admin login failed: %d %+v", code, envResp)
	}
	data := decodeData[map[string]any](t, envResp)
	token, _ := data["token"].(string)
	if token == "" || data["role"] != AdminRoleSuper {
		t.Fatalf("unexpected admin login data: %+v", data)
	}
	return token
}

func TestAdminHTTPLoginAndRoles(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()

	// 管理员登录。
	code, envResp := adminLogin(t, env, map[string]string{"username": "admin", "password": "wrong"})
	if code != http.StatusUnauthorized {
		t.Fatalf("wrong admin password = %d, want 401", code)
	}
	adminToken := mustAdminToken(t, env)

	// 无凭证访问管理 API。
	rec, _ := doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview without token = %d, want 401", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview", authHeader("bad.token.here"), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview bad token = %d, want 401", rec.Code)
	}
	// 客户端 token 不可访问管理 API。
	clientToken := seedToken(t, env, "u1")
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview", authHeader(clientToken), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview with client token = %d, want 401", rec.Code)
	}

	// 应用凭证登录。
	code, envResp = adminLogin(t, env, map[string]string{"app_id": testAppID, "app_key": "wrong"})
	if code != http.StatusUnauthorized {
		t.Fatalf("wrong app key login = %d, want 401", code)
	}
	code, envResp = adminLogin(t, env, map[string]string{"app_id": "missing-app", "app_key": testAppKey})
	if code != http.StatusUnauthorized {
		t.Fatalf("missing app login = %d, want 401", code)
	}
	code, envResp = adminLogin(t, env, map[string]string{"app_id": testAppID, "app_key": testAppKey})
	if code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("app login failed: %d %+v", code, envResp)
	}
	appData := decodeData[map[string]any](t, envResp)
	if appData["role"] != AdminRoleApp || appData["app_id"] != testAppID || appData["token"] == "" {
		t.Fatalf("unexpected app login data: %+v", appData)
	}
	appToken := appData["token"].(string)

	// 应用角色只能看到自己。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/apps", authHeader(appToken), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("app apps = %d %s", rec.Code, rec.Body.String())
	}
	appsResp := decodeData[struct {
		Items []AdminAppInfo `json:"items"`
	}](t, envResp)
	if len(appsResp.Items) != 1 || appsResp.Items[0].ID != testAppID {
		t.Fatalf("unexpected app list: %+v", appsResp.Items)
	}
	// 应用角色即使传入其他 app_id 也只能查看自己的应用。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview?app_id=other", authHeader(appToken), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("app role overview = %d %s", rec.Code, rec.Body.String())
	}
	appOverview := decodeData[AdminOverview](t, envResp)
	if appOverview.App == nil || appOverview.App.ID != testAppID {
		t.Fatalf("app role should be pinned to own app: %+v", appOverview.App)
	}

	// 应用禁用后不可登录。
	if _, err := env.store.apps.UpdateOne(ctx, bson.M{"_id": testAppID}, bson.M{"$set": bson.M{"disabled": true}}); err != nil {
		t.Fatalf("disable app: %v", err)
	}
	env.store.invalidateAuthCache(testAppID)
	code, _ = adminLogin(t, env, map[string]string{"app_id": testAppID, "app_key": testAppKey})
	if code != http.StatusForbidden {
		t.Fatalf("disabled app login = %d, want 403", code)
	}

	// 管理员可查看应用列表（含禁用状态）。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/apps", authHeader(adminToken), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin apps = %d %s", rec.Code, rec.Body.String())
	}
	appsResp = decodeData[struct {
		Items []AdminAppInfo `json:"items"`
	}](t, envResp)
	if len(appsResp.Items) != 1 || !appsResp.Items[0].Disabled || appsResp.Items[0].RateLimit.PerMinute != DefaultRateLimitConfig.PerMinute {
		t.Fatalf("unexpected admin app list: %+v", appsResp.Items)
	}

	// 删除所有应用后，超级管理员默认应用返回 404。
	if _, err := env.store.apps.DeleteMany(ctx, bson.M{}); err != nil {
		t.Fatalf("delete apps: %v", err)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview", authHeader(adminToken), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("overview without apps = %d %s", rec.Code, rec.Body.String())
	}
	// 指定不存在应用。
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview?app_id=nope", authHeader(adminToken), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("overview unknown app = %d, want 404", rec.Code)
	}
}

func TestAdminHTTPOverviewAndMonitoring(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	token := mustAdminToken(t, env)
	headers := authHeader(token)

	seedUser(t, env, "u1", "Alice")
	seedUser(t, env, "u2", "Bob")
	conv := seedConversation(t, env, "u1", "u2")
	if _, err := env.svc.SendMessage(ctx, SendInput{
		AppID: testAppID, FromUID: "u1", ReceiverUID: "u2", ConversationID: conv.ID,
		MessageType: imapi.MessageTypeText, Content: "hello admin",
	}); err != nil {
		t.Fatalf("send message: %v", err)
	}
	localClient := NewClient(testAppID, "u1", env.hub, nil)
	env.hub.Register(localClient)
	t.Cleanup(func() { env.hub.Unregister(localClient); localClient.Close() })

	// 总览。
	rec, envResp := doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview", headers, nil)
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("overview = %d %s", rec.Code, rec.Body.String())
	}
	ov := decodeData[AdminOverview](t, envResp)
	if ov.App == nil || ov.App.ID != testAppID || ov.App.Name != "Heart" {
		t.Fatalf("unexpected overview app: %+v", ov.App)
	}
	if ov.Stats.TotalUsers != 2 || ov.Stats.TotalConversations != 1 || ov.Stats.TotalMessages != 1 {
		t.Errorf("unexpected totals: %+v", ov.Stats)
	}
	if ov.Stats.MessagesToday != 1 || ov.Stats.MessagesLast24H != 1 {
		t.Errorf("unexpected message counts: %+v", ov.Stats)
	}
	if ov.Stats.OnlineUsers != 1 || ov.Stats.LocalConnections != 1 || ov.Stats.OnlineNodes != 1 || ov.Stats.TotalNodes != 1 {
		t.Errorf("unexpected online stats: %+v", ov.Stats)
	}
	if len(ov.Trend) != 7 {
		t.Fatalf("trend len = %d, want 7", len(ov.Trend))
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	today := time.Now().In(loc).Format("2006-01-02")
	if ov.Trend[6].Date != today || ov.Trend[6].Count != 1 {
		t.Errorf("unexpected today trend: %+v (today=%s)", ov.Trend[6], today)
	}
	if ov.Runtime.InstanceID == "" || ov.Runtime.GoVersion == "" || ov.Runtime.StartedAt == "" || ov.Runtime.Version == "" {
		t.Errorf("unexpected runtime: %+v", ov.Runtime)
	}
	if !ov.Dependencies.Mongo.OK {
		t.Errorf("mongo dependency should be ok: %+v", ov.Dependencies.Mongo)
	}
	if ov.Nodes.Total != 1 || ov.Nodes.Alive != 1 {
		t.Errorf("unexpected nodes summary: %+v", ov.Nodes)
	}

	// 指定 app_id（管理员）。
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview?app_id="+testAppID, headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview with app_id = %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview?app_id=other", headers, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("overview with unknown app_id = %d, want 404", rec.Code)
	}

	// 在线用户。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/online-users", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("online-users = %d %s", rec.Code, rec.Body.String())
	}
	onlineResp := decodeData[struct {
		Items []AdminOnlineUserItem `json:"items"`
		Total int                   `json:"total"`
	}](t, envResp)
	if onlineResp.Total != 1 || len(onlineResp.Items) != 1 {
		t.Fatalf("unexpected online users: %+v", onlineResp)
	}
	ou := onlineResp.Items[0]
	if ou.UID != "u1" || ou.Nickname != "Alice" || !ou.Local || len(ou.Instances) != 1 || ou.Instances[0] != env.hub.InstanceID() {
		t.Errorf("unexpected online user item: %+v", ou)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/online-users?q=alice", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("online-users q = %d", rec.Code)
	}
	onlineResp = decodeData[struct {
		Items []AdminOnlineUserItem `json:"items"`
		Total int                   `json:"total"`
	}](t, envResp)
	if onlineResp.Total != 1 {
		t.Errorf("q=alice should match nickname, got %+v", onlineResp)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/online-users?q=zzz", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("online-users q=zzz = %d", rec.Code)
	}
	onlineResp = decodeData[struct {
		Items []AdminOnlineUserItem `json:"items"`
		Total int                   `json:"total"`
	}](t, envResp)
	if onlineResp.Total != 0 || len(onlineResp.Items) != 0 {
		t.Errorf("q=zzz should match nothing, got %+v", onlineResp)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/online-users?limit=1&offset=1", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("online-users paging = %d", rec.Code)
	}
	onlineResp = decodeData[struct {
		Items []AdminOnlineUserItem `json:"items"`
		Total int                   `json:"total"`
	}](t, envResp)
	if onlineResp.Total != 1 || len(onlineResp.Items) != 0 {
		t.Errorf("offset beyond total should be empty, got %+v", onlineResp)
	}

	// 节点。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/nodes", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("nodes = %d %s", rec.Code, rec.Body.String())
	}
	nodesResp := decodeData[struct {
		Items []NodeInfo `json:"items"`
		Total int        `json:"total"`
		Alive int        `json:"alive"`
	}](t, envResp)
	if nodesResp.Total != 1 || nodesResp.Alive != 1 || len(nodesResp.Items) != 1 {
		t.Fatalf("unexpected nodes resp: %+v", nodesResp)
	}
	if !nodesResp.Items[0].Local || nodesResp.Items[0].InstanceID != env.hub.InstanceID() || nodesResp.Items[0].OnlineConnections != 1 {
		t.Errorf("unexpected local node: %+v", nodesResp.Items[0])
	}

	// 会话列表。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("conversations = %d %s", rec.Code, rec.Body.String())
	}
	convResp := decodeData[struct {
		Items []AdminConversationItem `json:"items"`
		Total int64                   `json:"total"`
	}](t, envResp)
	if convResp.Total != 1 || len(convResp.Items) != 1 {
		t.Fatalf("unexpected conversations: %+v", convResp)
	}
	ci := convResp.Items[0]
	if ci.ID != conv.ID || ci.UserAUID != "u1" || ci.UserAName != "Alice" || ci.UserBUID != "u2" || ci.UserBName != "Bob" ||
		ci.LastMessage != "hello admin" || ci.LastSeq != 1 || ci.UserBUnread != 1 || ci.LastMessageAt == "" {
		t.Errorf("unexpected conversation item: %+v", ci)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations?uid=u2", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("conversations uid = %d", rec.Code)
	}
	convResp = decodeData[struct {
		Items []AdminConversationItem `json:"items"`
		Total int64                   `json:"total"`
	}](t, envResp)
	if convResp.Total != 1 || len(convResp.Items) != 1 {
		t.Errorf("uid filter should match u2, got %+v", convResp)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations?uid=nobody", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("conversations uid=nobody = %d", rec.Code)
	}
	convResp = decodeData[struct {
		Items []AdminConversationItem `json:"items"`
		Total int64                   `json:"total"`
	}](t, envResp)
	if convResp.Total != 0 || len(convResp.Items) != 0 {
		t.Errorf("uid=nobody should match nothing, got %+v", convResp)
	}

	// 会话消息。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations/"+itoa(conv.ID)+"/messages", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin messages = %d %s", rec.Code, rec.Body.String())
	}
	msgs := decodeData[imapi.MsgListResp](t, envResp)
	if len(msgs.Messages) != 1 || msgs.Messages[0].Content != "hello admin" || msgs.Messages[0].Seq != 1 {
		t.Fatalf("unexpected admin messages: %+v", msgs)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations/not-a-number/messages", headers, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad conv id = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations/999999/messages", headers, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing conv = %d, want 404", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations/"+itoa(conv.ID)+"/messages?cursor=-1", headers, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative cursor = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations/"+itoa(conv.ID)+"/messages?page_size=abc", headers, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad page_size = %d, want 400", rec.Code)
	}

	// 用户列表。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/users", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("users = %d %s", rec.Code, rec.Body.String())
	}
	usersResp := decodeData[struct {
		Items []AdminUserItem `json:"items"`
		Total int64           `json:"total"`
	}](t, envResp)
	if usersResp.Total != 2 || len(usersResp.Items) != 2 {
		t.Fatalf("unexpected users: %+v", usersResp)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/users?q=ali", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("users q = %d", rec.Code)
	}
	usersResp = decodeData[struct {
		Items []AdminUserItem `json:"items"`
		Total int64           `json:"total"`
	}](t, envResp)
	if usersResp.Total != 1 || len(usersResp.Items) != 1 || usersResp.Items[0].UID != "u1" {
		t.Errorf("users q=ali unexpected: %+v", usersResp)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/users?limit=1&offset=1", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("users paging = %d", rec.Code)
	}
	usersResp = decodeData[struct {
		Items []AdminUserItem `json:"items"`
		Total int64           `json:"total"`
	}](t, envResp)
	if usersResp.Total != 2 || len(usersResp.Items) != 1 {
		t.Errorf("users paging unexpected: %+v", usersResp)
	}

	// 事件流。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/events", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("events = %d %s", rec.Code, rec.Body.String())
	}
	eventsResp := decodeData[struct {
		Items []imapi.Event `json:"items"`
	}](t, envResp)
	if len(eventsResp.Items) == 0 || eventsResp.Items[0].Type != "message.created" {
		t.Fatalf("unexpected events: %+v", eventsResp)
	}

	// 限流配置。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/rate-limit", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get rate-limit = %d %s", rec.Code, rec.Body.String())
	}
	cfg := decodeData[imapi.RateLimitConfig](t, envResp)
	if cfg.PerMinute != DefaultRateLimitConfig.PerMinute || cfg.PerDay != DefaultRateLimitConfig.PerDay {
		t.Errorf("unexpected default rate limit: %+v", cfg)
	}
	rec, envResp = doReq(t, env.router, http.MethodPut, "/api/admin/v1/rate-limit", headers, imapi.RateLimitConfig{PerMinute: 5, PerDay: 100})
	if rec.Code != http.StatusOK {
		t.Fatalf("put rate-limit = %d %s", rec.Code, rec.Body.String())
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/rate-limit", headers, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get updated rate-limit = %d", rec.Code)
	}
	cfg = decodeData[imapi.RateLimitConfig](t, envResp)
	if cfg.PerMinute != 5 || cfg.PerDay != 100 {
		t.Errorf("rate-limit not updated: %+v", cfg)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/admin/v1/rate-limit", headers, "{bad")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad rate-limit body = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/admin/v1/rate-limit", headers, imapi.RateLimitConfig{PerMinute: -1, PerDay: 100})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative rate-limit = %d, want 400", rec.Code)
	}

	// 非法分页参数。
	for _, path := range []string{
		"/api/admin/v1/online-users?limit=-1",
		"/api/admin/v1/online-users?offset=abc",
		"/api/admin/v1/conversations?limit=-1",
		"/api/admin/v1/users?offset=-2",
		"/api/admin/v1/events?limit=abc",
	} {
		rec, _ = doReq(t, env.router, http.MethodGet, path, headers, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, rec.Code)
		}
	}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}
