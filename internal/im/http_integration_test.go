package im

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func doReq(t *testing.T, router http.Handler, method, path string, headers map[string]string, body any) (*httptest.ResponseRecorder, envelope) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		switch v := body.(type) {
		case string:
			buf.WriteString(v)
		case []byte:
			buf.Write(v)
		default:
			if err := json.NewEncoder(&buf).Encode(v); err != nil {
				t.Fatalf("marshal body: %v", err)
			}
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	// 默认模拟本机请求，便于测试未配置 metrics_token 时的回环访问策略。
	req.RemoteAddr = "127.0.0.1:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var env envelope
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
	}
	return rec, env
}

func appHeaders() map[string]string {
	return map[string]string{imapi.HeaderAppID: testAppID, imapi.HeaderAppKey: testAppKey}
}

func authHeader(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func withHeaders(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func decodeData[T any](t *testing.T, env envelope) T {
	t.Helper()
	var out T
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return out
	}
	if err := json.Unmarshal(env.Data, &out); err != nil {
		t.Fatalf("decode data %s: %v", string(env.Data), err)
	}
	return out
}

func dialWS(t *testing.T, serverURL, token, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/ws"
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 3 * time.Second,
		Subprotocols:     []string{"heart-im", "token." + token},
	}
	return dialer.Dial(wsURL, header)
}

func mustDialWS(t *testing.T, serverURL, token, origin string) *websocket.Conn {
	t.Helper()
	conn, resp, err := dialWS(t, serverURL, token, origin)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial ws failed (status=%d): %v", status, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readWSFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) (imapi.WSMessage, error) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return imapi.WSMessage{}, err
	}
	var msg imapi.WSMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return imapi.WSMessage{}, err
	}
	return msg, nil
}

func mustReadWSFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) imapi.WSMessage {
	t.Helper()
	msg, err := readWSFrame(t, conn, timeout)
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	return msg
}

func TestHTTPHealthAuthAndServerAPI(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()

	rec, _ := doReq(t, env.router, http.MethodGet, "/health", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("health: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/im/v1/health", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("server health: %d", rec.Code)
	}

	// 服务端 API 鉴权。
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/users/1", nil, imapi.UserProfile{Nickname: "A"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without app headers, got %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/users/1", map[string]string{
		imapi.HeaderAppID: testAppID, imapi.HeaderAppKey: "wrong",
	}, imapi.UserProfile{Nickname: "A"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 wrong key, got %d", rec.Code)
	}
	rec, envResp := doReq(t, env.router, http.MethodPut, "/api/im/v1/users/1", appHeaders(), imapi.UserProfile{Nickname: "A", Avatar: "a.png"})
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("upsert user: %d %s", rec.Code, rec.Body.String())
	}
	user := decodeData[map[string]any](t, envResp)
	if user["nickname"] != "A" || user["uid"] != "1" {
		t.Fatalf("unexpected user resp: %+v", user)
	}

	// 禁用应用。
	if _, err := env.store.apps.UpdateOne(ctx, bson.M{"_id": testAppID}, bson.M{"$set": bson.M{"disabled": true}}); err != nil {
		t.Fatalf("disable app: %v", err)
	}
	env.store.invalidateAuthCache(testAppID)
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/users/1", appHeaders(), imapi.UserProfile{Nickname: "A"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 disabled app, got %d", rec.Code)
	}
	_, _ = env.store.apps.UpdateOne(ctx, bson.M{"_id": testAppID}, bson.M{"$set": bson.M{"disabled": false}})
	env.store.invalidateAuthCache(testAppID)

	// 签发 token。
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/im/v1/users/1/token", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("issue token: %d %s", rec.Code, rec.Body.String())
	}
	tok := decodeData[imapi.TokenResponse](t, envResp)
	if tok.Token == "" || tok.ExpiresAt == "" {
		t.Fatalf("empty token response: %+v", tok)
	}
	claims, err := env.auth.ParseToken(tok.Token)
	if err != nil || claims.AppID != testAppID || claims.UID != "1" {
		t.Fatalf("parse issued token: %+v err=%v", claims, err)
	}
	// token 接口按需创建用户。
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/im/v1/users/9/token", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("token for new user: %d", rec.Code)
	}
	if _, err := env.store.GetUser(ctx, testAppID, "9"); err != nil {
		t.Fatalf("token endpoint should ensure user: %v", err)
	}
	// 客户端 token 不能调用服务端 API。
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/users/1", authHeader(tok.Token), imapi.UserProfile{Nickname: "X"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("client token on server API should be 401, got %d", rec.Code)
	}

	// 限流配置读写。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/im/v1/config/rate-limit", appHeaders(), nil)
	cfg := decodeData[imapi.RateLimitConfig](t, envResp)
	if rec.Code != http.StatusOK || cfg.PerMinute != 30 || cfg.PerDay != 500 {
		t.Fatalf("default rate limit: %+v code=%d", cfg, rec.Code)
	}
	rec, envResp = doReq(t, env.router, http.MethodPut, "/api/im/v1/config/rate-limit", appHeaders(), imapi.RateLimitConfig{PerMinute: 10, PerDay: 100})
	if rec.Code != http.StatusOK {
		t.Fatalf("update rate limit: %d %s", rec.Code, rec.Body.String())
	}
	cfg = decodeData[imapi.RateLimitConfig](t, envResp)
	if cfg.PerMinute != 10 || cfg.PerDay != 100 {
		t.Fatalf("updated rate limit: %+v", cfg)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/config/rate-limit", appHeaders(), imapi.RateLimitConfig{PerMinute: -1, PerDay: 10})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative rate limit, got %d", rec.Code)
	}

	// 拉黑/禁言幂等接口。
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/blocks/1/2", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("set block: %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodDelete, "/api/im/v1/blocks/1/2", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete block: %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/mutes/1", appHeaders(), imapi.MuteRequest{MutedUntil: "bad"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid muted_until, got %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/mutes/1", appHeaders(), imapi.MuteRequest{MutedUntil: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Reason: "违规"})
	if rec.Code != http.StatusOK {
		t.Fatalf("set mute: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodDelete, "/api/im/v1/mutes/1", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete mute: %d", rec.Code)
	}

	// 离线推送。
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/im/v1/push", appHeaders(), map[string]any{"uid": "2", "payload": map[string]any{"type": "notif"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("push offline: %d %s", rec.Code, rec.Body.String())
	}
	pushResp := decodeData[imapi.PushResponse](t, envResp)
	if pushResp.Delivered {
		t.Fatalf("offline push should be delivered=false")
	}
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/im/v1/push", appHeaders(), map[string]any{"uid": "", "payload": map[string]any{}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 empty uid push, got %d", rec.Code)
	}

	// 系统消息与幂等键。
	sysReq := imapi.SystemMessageRequest{FromUID: "admin", ToUID: "2", Content: "系统通知"}
	hdr := withHeaders(appHeaders(), map[string]string{"Idempotency-Key": "sys-1"})
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", hdr, sysReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("system message: %d %s", rec.Code, rec.Body.String())
	}
	res1 := decodeData[imapi.SendMessageResult](t, envResp)
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", hdr, sysReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("system message retry: %d", rec.Code)
	}
	res2 := decodeData[imapi.SendMessageResult](t, envResp)
	if res1.MessageID != res2.MessageID || res1.Seq != res2.Seq {
		t.Fatalf("system message idempotency failed: %+v vs %+v", res1, res2)
	}
	if n, _ := env.store.messages.CountDocuments(ctx, bson.M{"app_id": testAppID, "idempotency_key": "sys-1"}); n != 1 {
		t.Fatalf("expected 1 system message, got %d", n)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", appHeaders(), imapi.SystemMessageRequest{ToUID: "2", Type: "bogus"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid system message type, got %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", appHeaders(), imapi.SystemMessageRequest{FromUID: "2", ToUID: "2"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 self system message, got %d", rec.Code)
	}

	// 事件拉取。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/im/v1/events?after=0&limit=1", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pull events: %d %s", rec.Code, rec.Body.String())
	}
	evResp := decodeData[imapi.EventsResponse](t, envResp)
	if len(evResp.Events) != 1 || evResp.HasMore || evResp.NextCursor != evResp.Events[0].ID {
		t.Fatalf("unexpected events response: %+v", evResp)
	}
	if evResp.Events[0].Payload["created_at"] == nil {
		t.Fatalf("event payload missing created_at: %+v", evResp.Events[0].Payload)
	}
	for _, q := range []string{"?after=-1", "?limit=0", "?limit=abc"} {
		rec, _ = doReq(t, env.router, http.MethodGet, "/api/im/v1/events"+q, appHeaders(), nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for events%s, got %d", q, rec.Code)
		}
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/im/v1/unknown", appHeaders(), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	// CORS 预检。
	rec, _ = doReq(t, env.router, http.MethodOptions, "/api/v1/conversations", map[string]string{"Origin": "http://localhost:3000"}, nil)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Fatalf("cors preflight: %d %v", rec.Code, rec.Header())
	}
	rec, _ = doReq(t, env.router, http.MethodOptions, "/api/v1/conversations", map[string]string{"Origin": "http://evil.com"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed cors origin, got %d", rec.Code)
	}
}

func TestClientRESTFlow(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	seedUser(t, env, "3", "C")
	token1 := seedToken(t, env, "1")
	token2 := seedToken(t, env, "2")
	token3 := seedToken(t, env, "3")
	h1 := authHeader(token1)
	h2 := authHeader(token2)
	h3 := authHeader(token3)

	// 未认证。
	rec, _ := doReq(t, env.router, http.MethodGet, "/api/v1/conversations", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", authHeader("bad-token"), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 invalid token, got %d", rec.Code)
	}

	// 空会话列表必须是 JSON 数组。
	rec, envResp := doReq(t, env.router, http.MethodGet, "/api/v1/conversations", h1, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(string(envResp.Data)) != "[]" {
		t.Fatalf("empty conversations: %d %s", rec.Code, string(envResp.Data))
	}

	// 进入会话：数字与字符串 peer_id 均接受，响应 peer_id 为数字。
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/v1/conversations", h1, map[string]any{"peer_id": 2})
	if rec.Code != http.StatusOK {
		t.Fatalf("enter conversation: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(string(envResp.Data), `"peer_id":2`) {
		t.Fatalf("peer_id should be numeric: %s", string(envResp.Data))
	}
	conv := decodeData[imapi.ConvResp](t, envResp)
	if conv.ID <= 0 || conv.PeerName != "B" {
		t.Fatalf("unexpected conversation: %+v", conv)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/v1/conversations", h1, map[string]any{"peer_id": "2"})
	if rec.Code != http.StatusOK {
		t.Fatalf("enter conversation string peer: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/v1/conversations", h1, map[string]any{"peer_id": 1})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 self conversation, got %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, "/api/v1/conversations", h1, map[string]any{"peer_id": 99})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 missing peer, got %d", rec.Code)
	}

	// 发送消息。
	sendPath := fmt.Sprintf("/api/v1/conversations/%d/messages", conv.ID)
	rec, envResp = doReq(t, env.router, http.MethodPost, sendPath, h1, imapi.SendMessageRequest{
		ReceiverID:  "2",
		MessageType: "text",
		Content:     "你好",
		ClientMsgID: "c1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("send message: %d %s", rec.Code, rec.Body.String())
	}
	res := decodeData[imapi.SendMessageResult](t, envResp)
	if res.MessageID <= 0 || res.ConversationID != conv.ID || res.Seq != 1 || res.ClientMsgID != "c1" || res.CreatedAt == "" {
		t.Fatalf("unexpected send result: %+v", res)
	}
	// 非法类型不写入、不递增未读。
	rec, _ = doReq(t, env.router, http.MethodPost, sendPath, h1, imapi.SendMessageRequest{ReceiverID: "2", MessageType: "bogus", Content: "x"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid type, got %d", rec.Code)
	}
	// 接收方与路径会话不匹配。
	rec, _ = doReq(t, env.router, http.MethodPost, sendPath, h1, imapi.SendMessageRequest{ReceiverID: "3", MessageType: "text", Content: "x"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 receiver mismatch, got %d", rec.Code)
	}
	// 第三方访问会话被拒绝。
	rec, _ = doReq(t, env.router, http.MethodGet, sendPath, h3, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 non participant, got %d", rec.Code)
	}
	// 接收方会话未读为 1。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", h2, nil)
	convs2 := decodeData[[]imapi.ConvResp](t, envResp)
	if len(convs2) != 1 || convs2[0].UnreadCount != 1 {
		t.Fatalf("receiver unread mismatch: %+v", convs2)
	}

	// 消息历史与分页。
	rec, envResp = doReq(t, env.router, http.MethodGet, sendPath+"?cursor=0&page_size=1", h1, nil)
	msgList := decodeData[imapi.MsgListResp](t, envResp)
	if rec.Code != http.StatusOK || len(msgList.Messages) != 1 || msgList.Messages[0].Content != "你好" || msgList.Messages[0].SenderID != "1" {
		t.Fatalf("message history: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(string(envResp.Data), `"sender_id":1`) {
		t.Fatalf("sender_id should be numeric: %s", string(envResp.Data))
	}
	for _, q := range []string{"?cursor=-1", "?page_size=0", "?page_size=abc"} {
		rec, _ = doReq(t, env.router, http.MethodGet, sendPath+q, h1, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", q, rec.Code)
		}
	}

	// 搜索：中文、元字符、空白关键词。
	rec, _ = doReq(t, env.router, http.MethodPost, sendPath, h1, imapi.SendMessageRequest{ReceiverID: "2", MessageType: "text", Content: "a.*b"})
	if rec.Code != http.StatusOK {
		t.Fatalf("send regex content: %d", rec.Code)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, sendPath+"/search?q="+url.QueryEscape("你好"), h1, nil)
	searchResp := decodeData[imapi.MsgListResp](t, envResp)
	if rec.Code != http.StatusOK || len(searchResp.Messages) != 1 || searchResp.Messages[0].Content != "你好" {
		t.Fatalf("search chinese: %d %s", rec.Code, rec.Body.String())
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, sendPath+"/search?q="+url.QueryEscape(".*"), h1, nil)
	searchResp = decodeData[imapi.MsgListResp](t, envResp)
	if rec.Code != http.StatusOK || len(searchResp.Messages) != 1 || searchResp.Messages[0].Content != "a.*b" {
		t.Fatalf("search regex meta: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, sendPath+"/search?q="+url.QueryEscape("   "), h1, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 blank search, got %d", rec.Code)
	}

	// 已读。
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/read", conv.ID), h2, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mark read: %d %s", rec.Code, rec.Body.String())
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, sendPath, h2, nil)
	msgList = decodeData[imapi.MsgListResp](t, envResp)
	if len(msgList.Messages) != 2 || msgList.Messages[0].ReadAt == "" {
		t.Fatalf("messages should be marked read: %s", rec.Body.String())
	}

	// 撤回。
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages/%d/recall", conv.ID, res.MessageID), h2, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-sender recall should fail, got %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages/%d/recall", conv.ID, res.MessageID), h1, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recall: %d %s", rec.Code, rec.Body.String())
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, sendPath, h1, nil)
	msgList = decodeData[imapi.MsgListResp](t, envResp)
	var recalledMsg *imapi.MsgResp
	for _, m := range msgList.Messages {
		if m.ID == res.MessageID {
			recalledMsg = m
		}
	}
	if recalledMsg == nil || recalledMsg.Content != "[此消息已被撤回]" || recalledMsg.RecalledAt == "" {
		t.Fatalf("recalled message state: %+v", recalledMsg)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages/%d/recall", conv.ID, res.MessageID), h1, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("second recall should fail, got %d", rec.Code)
	}

	// 拉黑与禁言拦截。
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/blocks/2/1", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("block: %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, sendPath, h1, imapi.SendMessageRequest{ReceiverID: "2", MessageType: "text", Content: "被拉黑"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "拉黑") {
		t.Fatalf("blocked send: %d %s", rec.Code, rec.Body.String())
	}
	_, _ = doReq(t, env.router, http.MethodDelete, "/api/im/v1/blocks/2/1", appHeaders(), nil)

	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/mutes/1", appHeaders(), imapi.MuteRequest{MutedUntil: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if rec.Code != http.StatusOK {
		t.Fatalf("mute: %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, sendPath, h1, imapi.SendMessageRequest{ReceiverID: "2", MessageType: "text", Content: "被禁言"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "禁言") {
		t.Fatalf("muted send: %d %s", rec.Code, rec.Body.String())
	}
	_, _ = doReq(t, env.router, http.MethodDelete, "/api/im/v1/mutes/1", appHeaders(), nil)

	// 限流：用新用户避免受前面发送计数影响。
	seedUser(t, env, "4", "D")
	token4 := seedToken(t, env, "4")
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/v1/conversations", authHeader(token4), map[string]any{"peer_id": 2})
	conv4 := decodeData[imapi.ConvResp](t, envResp)
	if rec.Code != http.StatusOK {
		t.Fatalf("enter conv4: %d", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/config/rate-limit", appHeaders(), imapi.RateLimitConfig{PerMinute: 2, PerDay: 100})
	if rec.Code != http.StatusOK {
		t.Fatalf("set rate limit: %d", rec.Code)
	}
	send4 := fmt.Sprintf("/api/v1/conversations/%d/messages", conv4.ID)
	for i := 0; i < 2; i++ {
		rec, _ = doReq(t, env.router, http.MethodPost, send4, authHeader(token4), imapi.SendMessageRequest{ReceiverID: "2", MessageType: "text", Content: "限流测试"})
		if rec.Code != http.StatusOK {
			t.Fatalf("send %d under limit: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	rec, _ = doReq(t, env.router, http.MethodPost, send4, authHeader(token4), imapi.SendMessageRequest{ReceiverID: "2", MessageType: "text", Content: "超限"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d %s", rec.Code, rec.Body.String())
	}
	_, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/config/rate-limit", appHeaders(), imapi.RateLimitConfig{PerMinute: 30, PerDay: 500})
}

func TestWSFlowPushAndReplacement(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	seedUser(t, env, "1", "A")
	seedUser(t, env, "2", "B")
	token1 := seedToken(t, env, "1")
	token2 := seedToken(t, env, "2")
	conv := seedConversation(t, env, "1", "2")
	// 先通过 REST 发一条，制造未读。
	if _, err := env.svc.SendMessage(context.Background(), SendInput{
		AppID: testAppID, FromUID: "1", ReceiverUID: "2", ConversationID: conv.ID,
		MessageType: imapi.MessageTypeText, Content: "初始未读",
	}); err != nil {
		t.Fatalf("seed message: %v", err)
	}

	server := httptest.NewServer(env.router)
	defer server.Close()

	// 无效 token / 非法 Origin。
	if _, resp, err := dialWS(t, server.URL, "bad", "http://localhost:3000"); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad ws token, err=%v", err)
	}
	if _, resp, err := dialWS(t, server.URL, token1, "http://evil.com"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad origin, err=%v", err)
	}
	// 用错误密钥签发。
	otherAuth := NewAuth("wrong-secret", time.Hour)
	badToken, _, _ := otherAuth.IssueToken(testAppID, "1")
	if _, resp, err := dialWS(t, server.URL, badToken, "http://localhost:3000"); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong secret ws token, err=%v", err)
	}

	ws2 := mustDialWS(t, server.URL, token2, "http://localhost:3000")
	syncFrame := mustReadWSFrame(t, ws2, 2*time.Second)
	if syncFrame.Type != imapi.WSTypeSync {
		t.Fatalf("first frame should be sync, got %s", syncFrame.Type)
	}
	var syncPayload map[string]json.RawMessage
	if err := json.Unmarshal(syncFrame.Payload, &syncPayload); err != nil {
		t.Fatalf("unmarshal sync: %v", err)
	}
	if _, hasNotifCount := syncPayload["unread_notification_count"]; hasNotifCount {
		t.Fatalf("IM sync should not include notification fields")
	}
	var syncData imapi.SyncPayload
	if err := json.Unmarshal(syncFrame.Payload, &syncData); err != nil {
		t.Fatalf("decode sync payload: %v", err)
	}
	if len(syncData.UnreadConversations) != 1 || syncData.UnreadConversations[0].UnreadCount != 1 || syncData.UnreadConversationCount != 1 {
		t.Fatalf("unexpected sync payload: %+v", syncData)
	}

	ws1 := mustDialWS(t, server.URL, token1, "http://localhost:3000")
	first1 := mustReadWSFrame(t, ws1, 2*time.Second)
	if first1.Type != imapi.WSTypeSync {
		t.Fatalf("user1 first frame should be sync, got %s", first1.Type)
	}

	// WS 发送消息 -> 发送方收到 ack，接收方收到 message。
	if err := ws1.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeMessage,
		Payload: json.RawMessage(`{"receiver_id":2,"message_type":"text","content":"来自WS","client_msg_id":"ws1"}`),
	}); err != nil {
		t.Fatalf("ws send: %v", err)
	}
	ackFrame := mustReadWSFrame(t, ws1, 2*time.Second)
	if ackFrame.Type != imapi.WSTypeAck {
		t.Fatalf("expected ack, got %s payload=%s", ackFrame.Type, string(ackFrame.Payload))
	}
	ack := decodeRaw[imapi.AckPayload](t, ackFrame.Payload)
	if ack.MessageID <= 0 || ack.ConversationID != conv.ID || ack.Seq != 2 || ack.ClientMsgID != "ws1" {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	msgFrame := mustReadWSFrame(t, ws2, 2*time.Second)
	if msgFrame.Type != imapi.WSTypeMessage {
		t.Fatalf("expected message frame, got %s", msgFrame.Type)
	}
	outMsg := decodeRaw[map[string]any](t, msgFrame.Payload)
	if outMsg["content"] != "来自WS" || outMsg["type"] != "text" || outMsg["message_type"] != "text" {
		t.Fatalf("unexpected message frame payload: %+v", outMsg)
	}

	// WS 已读 -> 对方收到 read_sync。
	if err := ws2.WriteJSON(imapi.WSMessage{Type: imapi.WSTypeRead, Payload: json.RawMessage(fmt.Sprintf(`{"conversation_id":%d}`, conv.ID))}); err != nil {
		t.Fatalf("ws read: %v", err)
	}
	readFrame := mustReadWSFrame(t, ws1, 2*time.Second)
	if readFrame.Type != imapi.WSTypeReadSync {
		t.Fatalf("expected read_sync, got %s", readFrame.Type)
	}
	readSync := decodeRaw[imapi.ReadSyncPayload](t, readFrame.Payload)
	if readSync.ConversationID != conv.ID || readSync.ReaderID != "2" || readSync.LastReadSeq != 2 {
		t.Fatalf("unexpected read_sync: %+v", readSync)
	}

	// ping -> pong。
	if err := ws2.WriteJSON(imapi.WSMessage{Type: imapi.WSTypePing, Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("ws ping: %v", err)
	}
	pong := mustReadWSFrame(t, ws2, 2*time.Second)
	if pong.Type != imapi.WSTypePong {
		t.Fatalf("expected pong, got %s", pong.Type)
	}

	// typing 转发。
	if err := ws1.WriteJSON(imapi.WSMessage{Type: imapi.WSTypeTyping, Payload: json.RawMessage(fmt.Sprintf(`{"conversation_id":%d}`, conv.ID))}); err != nil {
		t.Fatalf("ws typing: %v", err)
	}
	typing := mustReadWSFrame(t, ws2, 2*time.Second)
	if typing.Type != imapi.WSTypeTyping {
		t.Fatalf("expected typing, got %s", typing.Type)
	}

	// recall 转发。
	if err := ws1.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeRecall,
		Payload: json.RawMessage(fmt.Sprintf(`{"conversation_id":%d,"message_id":%d}`, conv.ID, ack.MessageID)),
	}); err != nil {
		t.Fatalf("ws recall: %v", err)
	}
	recall := mustReadWSFrame(t, ws2, 2*time.Second)
	if recall.Type != imapi.WSTypeRecall {
		t.Fatalf("expected recall, got %s", recall.Type)
	}

	// 不支持的入站类型 -> error。
	if err := ws2.WriteJSON(imapi.WSMessage{Type: "unknown", Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("ws unknown: %v", err)
	}
	errFrame := mustReadWSFrame(t, ws2, 2*time.Second)
	if errFrame.Type != imapi.WSTypeError {
		t.Fatalf("expected error frame, got %s", errFrame.Type)
	}

	// 在线推送 -> notif 帧。
	rec, envResp := doReq(t, env.router, http.MethodPost, "/api/im/v1/push", appHeaders(), map[string]any{
		"uid": "2",
		"payload": map[string]any{
			"id": 77, "type": "like", "content": "有人点赞", "target_type": "note", "target_id": 5,
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("push online: %d %s", rec.Code, rec.Body.String())
	}
	pushResp := decodeData[imapi.PushResponse](t, envResp)
	if !pushResp.Delivered {
		t.Fatalf("online push should be delivered=true")
	}
	notif := mustReadWSFrame(t, ws2, 2*time.Second)
	if notif.Type != imapi.WSTypeNotif {
		t.Fatalf("expected notif frame, got %s", notif.Type)
	}
	notifPayload := decodeRaw[map[string]any](t, notif.Payload)
	if notifPayload["type"] != "like" || notifPayload["content"] != "有人点赞" {
		t.Fatalf("unexpected notif payload: %+v", notifPayload)
	}

	// 新连接替换旧连接：旧连接关闭，新连接继续收到推送。
	ws2New := mustDialWS(t, server.URL, token2, "http://localhost:3000")
	newSync := mustReadWSFrame(t, ws2New, 2*time.Second)
	if newSync.Type != imapi.WSTypeSync {
		t.Fatalf("new connection first frame should be sync, got %s", newSync.Type)
	}
	// 旧连接最终应读到关闭错误。
	_ = ws2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := ws2.ReadMessage(); err == nil {
		t.Fatalf("old connection should be closed after replacement")
	}
	// 旧连接延迟断开不能清理新连接在线状态。
	oldClient := &Client{appID: testAppID, uid: "2"}
	env.hub.Unregister(oldClient)
	if !env.hub.IsOnline(testAppID, "2") {
		t.Fatalf("new connection should stay online")
	}
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/im/v1/push", appHeaders(), map[string]any{"uid": "2", "payload": map[string]any{"type": "follow"}})
	if rec.Code != http.StatusOK || !decodeData[imapi.PushResponse](t, envResp).Delivered {
		t.Fatalf("push after replacement failed: %d %s", rec.Code, rec.Body.String())
	}
	notif2 := mustReadWSFrame(t, ws2New, 2*time.Second)
	if notif2.Type != imapi.WSTypeNotif {
		t.Fatalf("new connection should receive notif, got %s", notif2.Type)
	}

	// WS 限流：新用户避免历史计数影响。
	seedUser(t, env, "5", "E")
	seedUser(t, env, "6", "F")
	token5 := seedToken(t, env, "5")
	ws5 := mustDialWS(t, server.URL, token5, "http://localhost:3000")
	_ = mustReadWSFrame(t, ws5, 2*time.Second) // sync
	_, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/config/rate-limit", appHeaders(), imapi.RateLimitConfig{PerMinute: 1, PerDay: 100})
	if err := ws5.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeMessage,
		Payload: json.RawMessage(`{"receiver_id":6,"message_type":"text","content":"第一条"}`),
	}); err != nil {
		t.Fatalf("ws send 1: %v", err)
	}
	first := mustReadWSFrame(t, ws5, 2*time.Second)
	if first.Type != imapi.WSTypeAck {
		t.Fatalf("expected ack for first ws send, got %s", first.Type)
	}
	if err := ws5.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeMessage,
		Payload: json.RawMessage(`{"receiver_id":6,"message_type":"text","content":"第二条"}`),
	}); err != nil {
		t.Fatalf("ws send 2: %v", err)
	}
	limitFrame := mustReadWSFrame(t, ws5, 2*time.Second)
	if limitFrame.Type != imapi.WSTypeRateLimit {
		t.Fatalf("expected rate_limit, got %s payload=%s", limitFrame.Type, string(limitFrame.Payload))
	}
	_, _ = doReq(t, env.router, http.MethodPut, "/api/im/v1/config/rate-limit", appHeaders(), imapi.RateLimitConfig{PerMinute: 30, PerDay: 500})

	// REST 发送不额外下发 WS ack。
	seedUser(t, env, "7", "G")
	token7 := seedToken(t, env, "7")
	conv7 := seedConversation(t, env, "7", "2")
	ws7 := mustDialWS(t, server.URL, token7, "http://localhost:3000")
	_ = mustReadWSFrame(t, ws7, 2*time.Second) // sync
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages", conv7.ID), authHeader(token7), imapi.SendMessageRequest{
		ReceiverID: "2", MessageType: "text", Content: "REST 发送",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rest send: %d %s", rec.Code, rec.Body.String())
	}
	if frame, err := readWSFrame(t, ws7, 200*time.Millisecond); err == nil {
		t.Fatalf("REST send should not push WS ack, got frame %s", frame.Type)
	}
	// 接收方新连接应收到这条消息（ws2New 已连接）。
	restMsg := mustReadWSFrame(t, ws2New, 2*time.Second)
	if restMsg.Type != imapi.WSTypeMessage {
		t.Fatalf("receiver should get message frame, got %s", restMsg.Type)
	}
}

func TestSystemMessageIdempotentNoDuplicateWS(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	seedUser(t, env, "2", "B")
	token2 := seedToken(t, env, "2")
	server := httptest.NewServer(env.router)
	defer server.Close()
	ws := mustDialWS(t, server.URL, token2, "http://localhost:3000")
	_ = mustReadWSFrame(t, ws, 2*time.Second) // sync

	req := imapi.SystemMessageRequest{FromUID: "admin", ToUID: "2", Content: "审核通知"}
	hdr := withHeaders(appHeaders(), map[string]string{"Idempotency-Key": "sys-ws-1"})
	rec, envResp := doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", hdr, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("system message: %d %s", rec.Code, rec.Body.String())
	}
	first := decodeData[imapi.SendMessageResult](t, envResp)
	msgFrame := mustReadWSFrame(t, ws, 2*time.Second)
	if msgFrame.Type != imapi.WSTypeMessage {
		t.Fatalf("expected message frame, got %s", msgFrame.Type)
	}

	// 相同幂等键重试：返回同一条消息，且不重复下发 WS 帧。
	rec, envResp = doReq(t, env.router, http.MethodPost, "/api/im/v1/messages/system", hdr, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("system retry: %d %s", rec.Code, rec.Body.String())
	}
	second := decodeData[imapi.SendMessageResult](t, envResp)
	if first.MessageID != second.MessageID || first.Seq != second.Seq {
		t.Fatalf("idempotent retry mismatch: %+v vs %+v", first, second)
	}
	if frame, err := readWSFrame(t, ws, 200*time.Millisecond); err == nil {
		t.Fatalf("idempotent retry should not push duplicate WS frame, got %s", frame.Type)
	}
	if n, _ := env.store.messages.CountDocuments(context.Background(), bson.M{"app_id": testAppID, "idempotency_key": "sys-ws-1"}); n != 1 {
		t.Fatalf("expected 1 message, got %d", n)
	}
}

func decodeRaw[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode raw %s: %v", string(raw), err)
	}
	return out
}
