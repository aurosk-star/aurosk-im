package im

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func TestLoginGuardMemoryLifecycle(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	g := NewLoginGuard(nil)
	g.now = func() time.Time { return now }
	ctx := context.Background()

	if g.Blocked(ctx, "k") {
		t.Fatalf("fresh key should not be blocked")
	}
	for i := 0; i < loginGuardMaxFailures; i++ {
		g.Failure(ctx, "k")
	}
	if !g.Blocked(ctx, "k") {
		t.Fatalf("key should be blocked after %d failures", loginGuardMaxFailures)
	}
	g.Reset(ctx, "k")
	if g.Blocked(ctx, "k") {
		t.Fatalf("key should be unblocked after reset")
	}
	for i := 0; i < loginGuardMaxFailures; i++ {
		g.Failure(ctx, "expire")
	}
	now = now.Add(loginGuardWindow + time.Second)
	if g.Blocked(ctx, "expire") {
		t.Fatalf("lock should expire after window")
	}
	// nil 接收者安全。
	var nilGuard *LoginGuard
	if nilGuard.Blocked(ctx, "x") {
		t.Fatalf("nil guard should not block")
	}
	nilGuard.Failure(ctx, "x")
	nilGuard.Reset(ctx, "x")
}

func TestLoginGuardMemoryCleanup(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	g := NewLoginGuard(nil)
	g.now = func() time.Time { return now }
	ctx := context.Background()

	g.Failure(ctx, "stale")
	now = now.Add(loginGuardWindow + time.Second)
	if g.Blocked(ctx, "fresh") {
		t.Fatalf("fresh key should not be blocked")
	}
	g.mu.Lock()
	count := len(g.entries)
	g.mu.Unlock()
	if count != 0 {
		t.Fatalf("stale login guard entries should be cleaned, got %d", count)
	}
}

func TestMetricsEndpointTokenAuth(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	router := NewRouter(HTTPDeps{
		Store:        env.store,
		Service:      env.svc,
		Auth:         env.auth,
		Hub:          env.hub,
		AdminAuth:    env.adminAuth,
		Logs:         env.logs,
		MetricsToken: "metrics-secret",
	})
	rec, _ := doReq(t, router, http.MethodGet, imapi.MetricsPath, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("metrics without token = %d, want 401", rec.Code)
	}
	rec, _ = doReq(t, router, http.MethodGet, imapi.MetricsPath, map[string]string{"X-Metrics-Token": "wrong"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("metrics with wrong token = %d, want 401", rec.Code)
	}
	rec, _ = doReq(t, router, http.MethodGet, imapi.MetricsPath, map[string]string{"X-Metrics-Token": "metrics-secret"}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "aurosk_im_http_requests_total") {
		t.Fatalf("metrics with valid token = %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, router, http.MethodGet, imapi.MetricsPath, authHeader("metrics-secret"), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics with bearer token = %d, want 200", rec.Code)
	}
}

func TestMetricsEndpointWithoutTokenOnlyLoopback(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	rec, _ := doReq(t, env.router, http.MethodGet, imapi.MetricsPath, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback metrics without token = %d, want 200", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, imapi.MetricsPath, nil)
	req.RemoteAddr = "203.0.113.5:54321"
	rec = httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("public metrics without token = %d, want 401", rec.Code)
	}
}

func TestMetricsRenderAndCounters(t *testing.T) {
	m := NewMetrics()
	m.httpRequest(http.StatusOK)
	m.httpRequest(http.StatusInternalServerError)
	m.wsConnected()
	m.wsDisconnected()
	m.messageSent()
	m.messageSendFailure()
	m.rateLimitHit()
	m.deliveryFailure()
	m.adminLoginFailure()

	out := m.Render()
	for _, want := range []string{
		"aurosk_im_http_requests_total 2",
		"aurosk_im_http_errors_total 1",
		"aurosk_im_ws_connections_current 0",
		"aurosk_im_ws_connections_total 1",
		"aurosk_im_messages_sent_total 1",
		"aurosk_im_message_send_failures_total 1",
		"aurosk_im_rate_limit_hits_total 1",
		"aurosk_im_delivery_failures_total 1",
		"aurosk_im_admin_login_failures_total 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics output missing %q:\n%s", want, out)
		}
	}
}

func TestMemoryRateLimiterCleanup(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	l := &RateLimiter{
		mem: &memoryRateLimiter{windows: make(map[string]*rateWindow)},
		now: func() time.Time { return now },
	}
	cfg := imapi.RateLimitConfig{PerMinute: 2, PerDay: 10}
	// 预置已过期窗口，触发清理后应被移除。
	l.mem.windows["old\x001"] = &rateWindow{
		minute: []int64{now.Add(-2 * time.Minute).Unix()},
		day:    []int64{now.Add(-25 * time.Hour).Unix()},
	}
	l.mem.lastCleanup = now.Unix() - memoryRateLimiterCleanupInterval - 1
	if ok, msg := l.Allow(context.Background(), testAppID, "1", cfg); !ok {
		t.Fatalf("allow failed: %s", msg)
	}
	if _, ok := l.mem.windows["old\x001"]; ok {
		t.Fatalf("expired window should be cleaned up")
	}
	// 窗口数量达到上限时应淘汰并保持有界。
	l.mem.windows = make(map[string]*rateWindow, memoryRateLimiterMaxWindows)
	for i := 0; i < memoryRateLimiterMaxWindows; i++ {
		key := testAppID + "\x00" + strings.Repeat("u", 1) + time.Duration(i).String()
		l.mem.windows[key] = &rateWindow{minute: []int64{now.Unix()}}
	}
	if ok, msg := l.Allow(context.Background(), testAppID, "new", cfg); !ok {
		t.Fatalf("allow under pressure failed: %s", msg)
	}
	if len(l.mem.windows) > memoryRateLimiterMaxWindows {
		t.Fatalf("windows size = %d, want <= %d", len(l.mem.windows), memoryRateLimiterMaxWindows)
	}
}

func TestAsAppErrorSentinelMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{
		{ErrAppNotFound, http.StatusNotFound},
		{ErrAppDisabled, http.StatusForbidden},
		{ErrUserNotFound, http.StatusNotFound},
		{ErrConversationNotFound, http.StatusNotFound},
		{errors.New("other"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		ae := AsAppError(tc.err)
		if ae == nil || ae.Status != tc.status {
			t.Errorf("AsAppError(%v) = %+v, want status %d", tc.err, ae, tc.status)
		}
	}
	if AsAppError(nil) != nil {
		t.Fatalf("AsAppError(nil) should be nil")
	}
	if ae := AsAppError(badRequest("x")); ae.Status != http.StatusBadRequest {
		t.Fatalf("AppError passthrough failed: %+v", ae)
	}
}

func TestProductionHealthMetricsAndClientAuth(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "u1", "Alice")
	seedUser(t, env, "u2", "Bob")
	token := seedToken(t, env, "u1")

	// /ready 与 /metrics。
	rec, _ := doReq(t, env.router, http.MethodGet, imapi.ReadyPath, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("ready = %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, imapi.MetricsPath, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "aurosk_im_http_requests_total") {
		t.Fatalf("metrics = %d %s", rec.Code, rec.Body.String())
	}

	// 正常访问。
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", authHeader(token), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("conversations before logout = %d %s", rec.Code, rec.Body.String())
	}

	// 服务端强制登出后旧 token 失效。
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/im/v1/users/u1/logout", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("server force logout = %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", authHeader(token), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("conversations with revoked token = %d, want 401", rec.Code)
	}

	// 重新签发后可访问；禁用用户后被拒绝。
	token = seedToken(t, env, "u1")
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/users/u1", appHeaders(), map[string]any{"status": "disabled"})
	if rec.Code != http.StatusOK {
		t.Fatalf("disable user = %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", authHeader(token), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled user request = %d, want 403", rec.Code)
	}

	// 恢复用户后禁用应用，客户端请求被拒绝；应用角色管理员 token 也被拒绝。
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/users/u1", appHeaders(), map[string]any{"status": "active"})
	if rec.Code != http.StatusOK {
		t.Fatalf("enable user = %d %s", rec.Code, rec.Body.String())
	}
	token = seedToken(t, env, "u1")
	if _, err := env.store.apps.UpdateOne(ctx, bson.M{"_id": testAppID}, bson.M{"$set": bson.M{"disabled": true}}); err != nil {
		t.Fatalf("disable app: %v", err)
	}
	env.store.invalidateAuthCache(testAppID)
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", authHeader(token), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled app client request = %d, want 403", rec.Code)
	}
	appToken, _, err := env.adminAuth.IssueToken(AdminRoleApp, testAppID)
	if err != nil {
		t.Fatalf("issue app admin token: %v", err)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/overview?app_id="+testAppID, authHeader(appToken), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled app admin token request = %d, want 403", rec.Code)
	}

	// 请求体超过限制返回 413。
	big := strings.Repeat("x", maxRequestBodyBytes+128)
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", appHeaders(), big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d, want 413", rec.Code)
	}
}

func TestProductionMessageIdempotencyAndValidation(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "u1", "Alice")
	seedUser(t, env, "u2", "Bob")
	token := seedToken(t, env, "u1")
	conv := seedConversation(t, env, "u1", "u2")

	// 服务层 client_msg_id 幂等：重复发送返回同一条消息且只落库一条。
	in := SendInput{
		AppID: testAppID, FromUID: "u1", ReceiverUID: "u2", ConversationID: conv.ID,
		MessageType: imapi.MessageTypeText, Content: "hello", ClientMsgID: "client-1",
	}
	first, err := env.svc.SendMessage(ctx, in)
	if err != nil {
		t.Fatalf("first send: %v", err)
	}
	second, err := env.svc.SendMessage(ctx, in)
	if err != nil {
		t.Fatalf("second send: %v", err)
	}
	if first.MessageID != second.MessageID || first.Seq != second.Seq {
		t.Fatalf("idempotent send mismatch: %+v vs %+v", first, second)
	}
	count, err := env.store.CountMessages(ctx, testAppID)
	if err != nil || count != 1 {
		t.Fatalf("message count = %d err=%v, want 1", count, err)
	}

	// REST Idempotency-Key 与 client_msg_id 均生效。
	path := "/api/v1/conversations/" + strconv.FormatInt(conv.ID, 10) + "/messages"
	body := map[string]any{"receiver_id": "u2", "message_type": "text", "content": "rest hello", "client_msg_id": "rest-c1"}
	rec, envResp := doReq(t, env.router, http.MethodPost, path, withHeaders(authHeader(token), map[string]string{"Idempotency-Key": "rest-key-1"}), body)
	if rec.Code != http.StatusOK {
		t.Fatalf("rest send = %d %s", rec.Code, rec.Body.String())
	}
	firstRest := decodeData[imapi.SendMessageResult](t, envResp)
	rec, envResp = doReq(t, env.router, http.MethodPost, path, withHeaders(authHeader(token), map[string]string{"Idempotency-Key": "rest-key-1"}), body)
	if rec.Code != http.StatusOK {
		t.Fatalf("rest send retry = %d %s", rec.Code, rec.Body.String())
	}
	secondRest := decodeData[imapi.SendMessageResult](t, envResp)
	if firstRest.MessageID != secondRest.MessageID {
		t.Fatalf("REST idempotency mismatch: %+v vs %+v", firstRest, secondRest)
	}

	// 内容校验：空文本、非法媒体协议。
	rec, _ = doReq(t, env.router, http.MethodPost, path, authHeader(token), map[string]any{"message_type": "text", "content": "   "})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty content = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, path, authHeader(token), map[string]any{"message_type": "image", "media_url": "javascript:alert(1)"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid media url = %d, want 400", rec.Code)
	}

	// 接收方不存在。
	_, err = env.svc.SendMessage(ctx, SendInput{
		AppID: testAppID, FromUID: "u1", ReceiverUID: "ghost",
		MessageType: imapi.MessageTypeText, Content: "hi",
	})
	var appErr *AppError
	if !errors.As(err, &appErr) || appErr.Status != http.StatusBadRequest {
		t.Fatalf("missing receiver err = %v, want 400 AppError", err)
	}
}

func TestAdminGroupsAPILifecycleAndAudit(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "Alice")
	seedUser(t, env, "2", "Bob")
	seedUser(t, env, "3", "Carol")
	token := seedToken(t, env, "1")
	adminToken := mustAdminToken(t, env)
	adminHeaders := authHeader(adminToken)

	group := mustCreateGroup(t, env, token, map[string]any{
		"name": "运营群", "avatar": "https://example.com/g.png", "member_ids": []string{"2", "3"},
	})
	if _, err := env.svc.SendMessage(ctx, SendInput{
		AppID: testAppID, FromUID: "1", ReceiverUID: "", ConversationID: group.ID,
		MessageType: imapi.MessageTypeText, Content: "群公告",
	}); err != nil {
		t.Fatalf("send group message: %v", err)
	}

	// 列表与搜索。
	rec, envResp := doReq(t, env.router, http.MethodGet, "/api/admin/v1/groups?q=运营", adminHeaders, nil)
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("admin groups = %d %s", rec.Code, rec.Body.String())
	}
	list := decodeData[struct {
		Items []AdminGroupItem `json:"items"`
		Total int64            `json:"total"`
	}](t, envResp)
	if list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("admin groups result = %+v", list)
	}
	item := list.Items[0]
	if item.ID != group.ID || item.Name != "运营群" || item.OwnerUID != "1" || item.OwnerName != "Alice" ||
		item.MemberCount != 3 || item.LastMessage != "群公告" {
		t.Fatalf("unexpected admin group item: %+v", item)
	}

	// 详情。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/groups/"+strconv.FormatInt(group.ID, 10), adminHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin group detail = %d %s", rec.Code, rec.Body.String())
	}
	detail := decodeData[AdminGroupDetail](t, envResp)
	if detail.ID != group.ID || len(detail.Members) != 3 || detail.Members[0].UID == "" {
		t.Fatalf("unexpected admin group detail: %+v", detail)
	}

	// 更新群资料。
	rec, envResp = doReq(t, env.router, http.MethodPut, "/api/admin/v1/groups/"+strconv.FormatInt(group.ID, 10), adminHeaders, map[string]any{
		"name": "新运营群", "avatar": "https://example.com/new.png",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin update group = %d %s", rec.Code, rec.Body.String())
	}
	updated := decodeData[AdminGroupDetail](t, envResp)
	if updated.Name != "新运营群" || updated.Avatar != "https://example.com/new.png" {
		t.Fatalf("unexpected updated group: %+v", updated)
	}

	// 管理端移除群主应被拒绝，移除普通成员成功。
	rec, _ = doReq(t, env.router, http.MethodDelete, "/api/admin/v1/groups/"+strconv.FormatInt(group.ID, 10)+"/members/1", adminHeaders, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("remove owner = %d, want 400", rec.Code)
	}
	rec, envResp = doReq(t, env.router, http.MethodDelete, "/api/admin/v1/groups/"+strconv.FormatInt(group.ID, 10)+"/members/2", adminHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove member = %d %s", rec.Code, rec.Body.String())
	}
	afterRemove := decodeData[AdminGroupDetail](t, envResp)
	if len(afterRemove.Members) != 2 {
		t.Fatalf("members after remove = %d, want 2", len(afterRemove.Members))
	}

	// 管理端强制登出。
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/admin/v1/users/3/logout", adminHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin force logout = %d %s", rec.Code, rec.Body.String())
	}

	// 解散群聊并确认后续返回 404。
	rec, _ = doReq(t, env.router, http.MethodDelete, "/api/admin/v1/groups/"+strconv.FormatInt(group.ID, 10), adminHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete group = %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/groups/"+strconv.FormatInt(group.ID, 10), adminHeaders, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted group detail = %d, want 404", rec.Code)
	}
	// 单聊会话不属于群聊管理范围。
	direct := seedConversation(t, env, "1", "2")
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/groups/"+strconv.FormatInt(direct.ID, 10), adminHeaders, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("direct conversation as group = %d, want 404", rec.Code)
	}
}

func TestAdminLoginBruteForceProtection(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	for i := 0; i < loginGuardMaxFailures; i++ {
		code, _ := adminLogin(t, env, map[string]string{"username": "admin", "password": "wrong"})
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i, code)
		}
	}
	code, _ := adminLogin(t, env, map[string]string{"username": "admin", "password": "admin-pass"})
	if code != http.StatusTooManyRequests {
		t.Fatalf("blocked login = %d, want 429", code)
	}
}
