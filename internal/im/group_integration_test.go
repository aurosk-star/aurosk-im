package im

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func mustCreateGroup(t *testing.T, env *integrationEnv, token string, body map[string]any) imapi.GroupDetailResp {
	t.Helper()
	rec, envResp := doReq(t, env.router, http.MethodPost, "/api/v1/groups", authHeader(token), body)
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("create group failed: %d %s", rec.Code, rec.Body.String())
	}
	return decodeData[imapi.GroupDetailResp](t, envResp)
}

func groupPath(id int64, suffix string) string {
	return fmt.Sprintf("/api/v1/groups/%d%s", id, suffix)
}

func TestGroupConversationHelpers(t *testing.T) {
	group := &Conversation{
		ID:       10,
		AppID:    testAppID,
		Type:     imapi.ConversationTypeGroup,
		Name:     "开发组",
		Avatar:   "g.png",
		OwnerUID: "1",
		Members: []ConversationMember{
			{UID: "1", Role: imapi.GroupRoleOwner, Unread: 2, LastReadSeq: 5},
			{UID: "2", Role: imapi.GroupRoleMember, Unread: 3},
		},
	}
	if !group.IsGroup() || group.TypeOrDefault() != imapi.ConversationTypeGroup {
		t.Fatalf("group type helpers failed")
	}
	if group.Peer("1") != "" {
		t.Fatalf("group Peer should be empty")
	}
	if !group.IsParticipant("1") || !group.IsParticipant("2") || group.IsParticipant("3") {
		t.Fatalf("group IsParticipant failed")
	}
	if m := group.Member("2"); m == nil || m.Role != imapi.GroupRoleMember {
		t.Fatalf("group Member failed: %+v", m)
	}
	if group.Member("3") != nil {
		t.Fatalf("non-member should be nil")
	}
	if group.UnreadFor("2") != 3 || group.UnreadFor("1") != 2 || group.UnreadFor("3") != 0 {
		t.Fatalf("group UnreadFor failed")
	}
	r1 := group.Recipients("1")
	if len(r1) != 1 || r1[0] != "2" {
		t.Fatalf("group Recipients(1) = %v", r1)
	}
	r2 := group.Recipients("2")
	if len(r2) != 1 || r2[0] != "1" {
		t.Fatalf("group Recipients(2) = %v", r2)
	}
	uids := group.MemberUIDs()
	if len(uids) != 2 || uids[0] != "1" || uids[1] != "2" {
		t.Fatalf("group MemberUIDs = %v", uids)
	}

	direct := &Conversation{
		ID:          11,
		AppID:       testAppID,
		UserAUID:    "1",
		UserBUID:    "2",
		UserAUnread: 4,
		UserBUnread: 1,
	}
	if direct.IsGroup() || direct.TypeOrDefault() != imapi.ConversationTypeDirect {
		t.Fatalf("legacy direct type should default to direct")
	}
	if direct.Peer("1") != "2" || direct.Peer("2") != "1" {
		t.Fatalf("direct Peer failed")
	}
	if !direct.IsParticipant("1") || direct.IsParticipant("3") {
		t.Fatalf("direct IsParticipant failed")
	}
	if direct.UnreadFor("1") != 4 || direct.UnreadFor("2") != 1 {
		t.Fatalf("direct UnreadFor failed")
	}
	if direct.Member("1") != nil {
		t.Fatalf("direct Member should be nil")
	}
	rec := direct.Recipients("1")
	if len(rec) != 1 || rec[0] != "2" {
		t.Fatalf("direct Recipients(1) = %v", rec)
	}

	uids, err := normalizeGroupUIDs([]imapi.FlexUID{" 2 ", "3", "2", "1", ""}, "1")
	if err == nil {
		t.Fatalf("empty uid should fail: %v", uids)
	}
	uids, err = normalizeGroupUIDs([]imapi.FlexUID{" 2 ", "3", "2", "1"}, "1")
	if err != nil {
		t.Fatalf("normalizeGroupUIDs: %v", err)
	}
	if len(uids) != 2 || uids[0] != "2" || uids[1] != "3" {
		t.Fatalf("normalizeGroupUIDs = %v", uids)
	}

	svc := &Service{}
	users := map[string]*User{"1": {UID: "1", Nickname: "Alice", Avatar: "a.png"}}
	groupResp := svc.toConvResp(group, "2", users)
	if groupResp.Type != imapi.ConversationTypeGroup || groupResp.Name != "开发组" || groupResp.Avatar != "g.png" ||
		groupResp.PeerName != "开发组" || groupResp.PeerAvatar != "g.png" || groupResp.OwnerUID != "1" ||
		groupResp.MemberCount != 2 || groupResp.UnreadCount != 3 || groupResp.PeerID != "" || groupResp.Online {
		t.Fatalf("unexpected group ConvResp: %+v", groupResp)
	}
	directResp := svc.toConvResp(direct, "1", users)
	if directResp.Type != imapi.ConversationTypeDirect || directResp.PeerID != "2" || directResp.PeerName != "" ||
		directResp.MemberCount != 2 || directResp.UnreadCount != 4 || directResp.Name != "" {
		t.Fatalf("unexpected direct ConvResp: %+v", directResp)
	}
	detail := svc.toGroupDetailResp(group, "1", map[string]*User{"2": {UID: "2", Nickname: "Bob"}})
	if len(detail.Members) != 2 || detail.Members[1].Nickname != "Bob" || detail.Members[0].Role != imapi.GroupRoleOwner {
		t.Fatalf("unexpected group detail: %+v", detail)
	}
}

func TestGroupHTTPLifecycleAndPermissions(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	seedUser(t, env, "1", "Alice")
	seedUser(t, env, "2", "Bob")
	seedUser(t, env, "3", "Carol")
	seedUser(t, env, "4", "Dave")
	token1 := seedToken(t, env, "1")
	token2 := seedToken(t, env, "2")
	token3 := seedToken(t, env, "3")
	token4 := seedToken(t, env, "4")

	// 创建校验。
	tooManyMembers := make([]string, 0, 500)
	for i := 0; i < 500; i++ {
		tooManyMembers = append(tooManyMembers, fmt.Sprintf("u%d", i))
	}
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"空名称", map[string]any{"name": "  ", "member_ids": []string{"2"}}},
		{"无成员", map[string]any{"name": "群", "member_ids": []string{"1"}}},
		{"成员不存在", map[string]any{"name": "群", "member_ids": []string{"2", "missing"}}},
		{"名称过长", map[string]any{"name": strings.Repeat("长", 51), "member_ids": []string{"2"}}},
		{"成员超上限", map[string]any{"name": "大群", "member_ids": tooManyMembers}},
	} {
		rec, _ := doReq(t, env.router, http.MethodPost, "/api/v1/groups", authHeader(token1), tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d %s, want 400", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 创建成功：重复成员与创建者自身会被去重/忽略。
	group := mustCreateGroup(t, env, token1, map[string]any{
		"name":       "<b>开发组</b>",
		"avatar":     "g.png",
		"member_ids": []string{"2", "2", "1"},
	})
	if group.ID <= 0 || group.Type != imapi.ConversationTypeGroup || group.Name != "<b>开发组</b>" ||
		group.Avatar != "g.png" || group.OwnerUID != "1" || group.MemberCount != 2 || len(group.Members) != 2 {
		t.Fatalf("unexpected created group: %+v", group)
	}
	if group.Members[0].UID != "1" || group.Members[0].Role != imapi.GroupRoleOwner ||
		group.Members[1].UID != "2" || group.Members[1].Role != imapi.GroupRoleMember ||
		group.Members[0].Nickname != "Alice" || group.Members[1].Nickname != "Bob" {
		t.Fatalf("unexpected group members: %+v", group.Members)
	}

	// 群列表与详情。
	rec, envResp := doReq(t, env.router, http.MethodGet, "/api/v1/groups", authHeader(token2), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list groups: %d %s", rec.Code, rec.Body.String())
	}
	groups := decodeData[[]imapi.ConvResp](t, envResp)
	if len(groups) != 1 || groups[0].ID != group.ID || groups[0].UnreadCount != 0 {
		t.Fatalf("unexpected group list: %+v", groups)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/v1/groups", authHeader(token4), nil)
	if rec.Code != http.StatusOK || len(decodeData[[]imapi.ConvResp](t, envResp)) != 0 {
		t.Fatalf("non-member group list should be empty: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, groupPath(group.ID, ""), authHeader(token4), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-member detail = %d, want 403", rec.Code)
	}

	// 更新群资料：成员无权，群主可改。
	rec, _ = doReq(t, env.router, http.MethodPut, groupPath(group.ID, ""), authHeader(token2), map[string]any{"name": "新名字"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member update group = %d, want 403", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPut, groupPath(group.ID, ""), authHeader(token1), map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty update = %d, want 400", rec.Code)
	}
	rec, envResp = doReq(t, env.router, http.MethodPut, groupPath(group.ID, ""), authHeader(token1), map[string]any{"name": "核心组"})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner update group: %d %s", rec.Code, rec.Body.String())
	}
	if decodeData[imapi.GroupDetailResp](t, envResp).Name != "核心组" {
		t.Fatalf("group name not updated")
	}

	// 设置管理员：仅群主可操作。
	rec, _ = doReq(t, env.router, http.MethodPut, groupPath(group.ID, "/members/2/role"), authHeader(token2), map[string]any{"role": "admin"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member set role = %d, want 403", rec.Code)
	}
	for _, tc := range []struct {
		name   string
		target string
		role   string
		want   int
	}{
		{"非法角色", "2", "super", http.StatusBadRequest},
		{"修改自己", "1", "admin", http.StatusBadRequest},
		{"成员不存在", "99", "admin", http.StatusBadRequest},
	} {
		rec, _ = doReq(t, env.router, http.MethodPut, groupPath(group.ID, "/members/"+tc.target+"/role"), authHeader(token1), map[string]any{"role": tc.role})
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
	rec, envResp = doReq(t, env.router, http.MethodPut, groupPath(group.ID, "/members/2/role"), authHeader(token1), map[string]any{"role": "admin"})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner set admin: %d %s", rec.Code, rec.Body.String())
	}
	if decodeData[imapi.GroupDetailResp](t, envResp).Members[1].Role != imapi.GroupRoleAdmin {
		t.Fatalf("member 2 should be admin")
	}
	// 管理员可以修改群资料。
	rec, _ = doReq(t, env.router, http.MethodPut, groupPath(group.ID, ""), authHeader(token2), map[string]any{"avatar": "g2.png"})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin update group: %d %s", rec.Code, rec.Body.String())
	}

	// 添加成员：管理员可添加，重复/不存在校验。
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/members"), authHeader(token3), map[string]any{"uids": []string{"3"}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-member add = %d, want 403", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/members"), authHeader(token2), map[string]any{"uids": []string{}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty add = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/members"), authHeader(token2), map[string]any{"uids": []string{"2"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("add existing = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/members"), authHeader(token2), map[string]any{"uids": []string{"missing"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("add unknown = %d, want 400", rec.Code)
	}
	rec, envResp = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/members"), authHeader(token2), map[string]any{"uids": []string{"3", "3"}})
	if rec.Code != http.StatusOK || decodeData[imapi.GroupDetailResp](t, envResp).MemberCount != 3 {
		t.Fatalf("admin add member: %d %s", rec.Code, rec.Body.String())
	}

	// 移除成员：普通成员无权，管理员不能移除群主，管理员可移除普通成员。
	rec, _ = doReq(t, env.router, http.MethodDelete, groupPath(group.ID, "/members/2"), authHeader(token3), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member remove other = %d, want 403", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodDelete, groupPath(group.ID, "/members/1"), authHeader(token2), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin remove owner = %d, want 403", rec.Code)
	}
	rec, _ = doReq(t, env.router, http.MethodDelete, groupPath(group.ID, "/members/3"), authHeader(token2), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin remove member: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodGet, groupPath(group.ID, ""), authHeader(token3), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("removed member detail = %d, want 403", rec.Code)
	}
	// 群主可把管理员降为普通成员。
	rec, envResp = doReq(t, env.router, http.MethodPut, groupPath(group.ID, "/members/2/role"), authHeader(token1), map[string]any{"role": "member"})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner demote admin: %d %s", rec.Code, rec.Body.String())
	}
	if decodeData[imapi.GroupDetailResp](t, envResp).Members[1].Role != imapi.GroupRoleMember {
		t.Fatalf("member 2 should be demoted to member")
	}

	// 退群与转让群主。
	rec, envResp = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/members"), authHeader(token1), map[string]any{"uids": []string{"4"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner add member 4: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/leave"), authHeader(token1), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("owner leave = %d, want 400", rec.Code)
	}
	rec, envResp = doReq(t, env.router, http.MethodPut, groupPath(group.ID, "/members/4/role"), authHeader(token1), map[string]any{"role": "owner"})
	if rec.Code != http.StatusOK {
		t.Fatalf("transfer owner: %d %s", rec.Code, rec.Body.String())
	}
	detail := decodeData[imapi.GroupDetailResp](t, envResp)
	if detail.OwnerUID != "4" {
		t.Fatalf("owner not transferred: %+v", detail)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, groupPath(group.ID, ""), authHeader(token1), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail after transfer: %d %s", rec.Code, rec.Body.String())
	}
	detail = decodeData[imapi.GroupDetailResp](t, envResp)
	roles := map[string]string{}
	for _, m := range detail.Members {
		roles[m.UID.String()] = m.Role
	}
	if detail.OwnerUID != "4" || roles["1"] != imapi.GroupRoleAdmin || roles["4"] != imapi.GroupRoleOwner || roles["2"] != imapi.GroupRoleMember {
		t.Fatalf("unexpected roles after transfer: owner=%s roles=%v", detail.OwnerUID, roles)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/leave"), authHeader(token1), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin leave: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doReq(t, env.router, http.MethodPost, groupPath(group.ID, "/leave"), authHeader(token4), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("new owner leave = %d, want 400", rec.Code)
	}

	// 群事件已写入事件流。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/im/v1/events?limit=500", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pull events: %d %s", rec.Code, rec.Body.String())
	}
	events := decodeData[imapi.EventsResponse](t, envResp).Events
	seen := map[string]bool{}
	for _, ev := range events {
		seen[ev.Type] = true
	}
	for _, typ := range []string{imapi.EventGroupCreated, imapi.EventGroupUpdated, imapi.EventGroupMemberJoined, imapi.EventGroupMemberLeft, imapi.EventGroupRoleChanged} {
		if !seen[typ] {
			t.Errorf("missing group event type %s, got %v", typ, seen)
		}
	}

	// 管理端会话列表包含群聊信息，按成员 uid 也能筛选到。
	adminToken := mustAdminToken(t, env)
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations?uid=2", authHeader(adminToken), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin conversations: %d %s", rec.Code, rec.Body.String())
	}
	adminConvs := decodeData[struct {
		Items []AdminConversationItem `json:"items"`
		Total int64                   `json:"total"`
	}](t, envResp)
	if len(adminConvs.Items) != 1 {
		t.Fatalf("admin conversations for uid=2: %+v", adminConvs)
	}
	ci := adminConvs.Items[0]
	if ci.Type != imapi.ConversationTypeGroup || ci.Name != "核心组" || ci.Avatar != "g2.png" ||
		ci.OwnerUID != "4" || ci.MemberCount != 2 || ci.ID != group.ID {
		t.Fatalf("unexpected admin group conversation item: %+v", ci)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/conversations?uid=3", authHeader(adminToken), nil)
	if rec.Code != http.StatusOK || len(decodeData[struct {
		Items []AdminConversationItem `json:"items"`
	}](t, envResp).Items) != 0 {
		t.Fatalf("removed member should not match admin conversation filter: %d %s", rec.Code, rec.Body.String())
	}
}

func TestGroupMessagingReadAndDelivery(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	seedUser(t, env, "1", "Alice")
	seedUser(t, env, "2", "Bob")
	seedUser(t, env, "3", "Carol")
	seedUser(t, env, "4", "Dave")
	token1 := seedToken(t, env, "1")
	token2 := seedToken(t, env, "2")
	token3 := seedToken(t, env, "3")
	token4 := seedToken(t, env, "4")

	group := mustCreateGroup(t, env, token1, map[string]any{
		"name":       "项目群",
		"member_ids": []string{"2", "3"},
	})
	gid := group.ID

	// 群内发送 REST：receiver_id 可留空。
	rec, envResp := doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages", gid), authHeader(token1), map[string]any{
		"message_type":  "text",
		"content":       "大家好",
		"client_msg_id": "g1",
	})
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("group REST send: %d %s", rec.Code, rec.Body.String())
	}
	sent := decodeData[imapi.SendMessageResult](t, envResp)
	if sent.ConversationID != gid || sent.Seq != 1 || sent.ClientMsgID != "g1" {
		t.Fatalf("unexpected send result: %+v", sent)
	}

	// 未读数：发送者不增加，其他成员 +1。
	for uid, token := range map[string]string{"1": token1, "2": token2, "3": token3} {
		rec, envResp = doReq(t, env.router, http.MethodGet, "/api/v1/conversations", authHeader(token), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list conversations %s: %d", uid, rec.Code)
		}
		list := decodeData[[]imapi.ConvResp](t, envResp)
		if len(list) != 1 || list[0].ID != gid || list[0].Type != imapi.ConversationTypeGroup {
			t.Fatalf("user %s conversations: %+v", uid, list)
		}
		wantUnread := 1
		if uid == "1" {
			wantUnread = 0
		}
		if list[0].UnreadCount != wantUnread || list[0].MemberCount != 3 || list[0].Name != "项目群" {
			t.Fatalf("user %s unread/conv resp: %+v", uid, list[0])
		}
	}
	// 非成员发送被拒绝。
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages", gid), authHeader(token4), map[string]any{
		"message_type": "text", "content": "偷发",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-member send = %d, want 403", rec.Code)
	}

	// 拉黑不影响群聊发送。
	if err := env.svc.SetBlock(ctx, testAppID, "2", "1"); err != nil {
		t.Fatalf("set block: %v", err)
	}
	rec, envResp = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages", gid), authHeader(token1), map[string]any{
		"message_type": "text", "content": "拉黑也能群聊",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("group send with block: %d %s", rec.Code, rec.Body.String())
	}
	if err := env.svc.DeleteBlock(ctx, testAppID, "2", "1"); err != nil {
		t.Fatalf("delete block: %v", err)
	}

	// WS 连接：非发送成员收到 sync（含群未读），并接收后续群消息、已读回执、输入中、撤回。
	server := httptest.NewServer(env.router)
	defer server.Close()

	ws2 := mustDialWS(t, server.URL, token2, "http://localhost:3000")
	sync2 := mustReadWSFrame(t, ws2, 2*time.Second)
	if sync2.Type != imapi.WSTypeSync {
		t.Fatalf("ws2 first frame = %s", sync2.Type)
	}
	syncData := decodeRaw[imapi.SyncPayload](t, sync2.Payload)
	if len(syncData.UnreadConversations) != 1 || syncData.UnreadConversations[0].ID != gid || syncData.UnreadConversations[0].UnreadCount != 2 {
		t.Fatalf("unexpected group sync: %+v", syncData)
	}
	ws3 := mustDialWS(t, server.URL, token3, "http://localhost:3000")
	sync3 := mustReadWSFrame(t, ws3, 2*time.Second)
	if sync3.Type != imapi.WSTypeSync {
		t.Fatalf("ws3 first frame = %s", sync3.Type)
	}
	ws1 := mustDialWS(t, server.URL, token1, "http://localhost:3000")
	sync1 := mustReadWSFrame(t, ws1, 2*time.Second)
	if sync1.Type != imapi.WSTypeSync {
		t.Fatalf("ws1 first frame = %s", sync1.Type)
	}

	// WS 群聊发送：payload 使用 conversation_id。
	if err := ws1.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeMessage,
		Payload: json.RawMessage(fmt.Sprintf(`{"conversation_id":%d,"message_type":"text","content":"WS群消息","client_msg_id":"gw1"}`, gid)),
	}); err != nil {
		t.Fatalf("ws group send: %v", err)
	}
	ackFrame := mustReadWSFrame(t, ws1, 2*time.Second)
	if ackFrame.Type != imapi.WSTypeAck {
		t.Fatalf("expected ack, got %s %s", ackFrame.Type, string(ackFrame.Payload))
	}
	ack := decodeRaw[imapi.AckPayload](t, ackFrame.Payload)
	if ack.ConversationID != gid || ack.Seq != 3 || ack.ClientMsgID != "gw1" {
		t.Fatalf("unexpected group ack: %+v", ack)
	}
	for name, conn := range map[string]interface {
		ReadMessage() (int, []byte, error)
		SetReadDeadline(time.Time) error
	}{"ws2": ws2, "ws3": ws3} {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("%s read group message: %v", name, err)
		}
		var frame imapi.WSMessage
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("%s decode frame: %v", name, err)
		}
		if frame.Type != imapi.WSTypeMessage {
			t.Fatalf("%s expected message, got %s", name, frame.Type)
		}
		out := decodeRaw[map[string]any](t, frame.Payload)
		if out["content"] != "WS群消息" || int64(out["conversation_id"].(float64)) != gid || out["sender_name"] != "Alice" {
			t.Fatalf("%s unexpected group message payload: %+v", name, out)
		}
	}

	// 历史消息接口应补充发送者昵称/头像，供群聊客户端展示发送者信息。
	rec, envResp = doReq(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/conversations/%d/messages?page_size=10", gid), authHeader(token3), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("group get messages: %d %s", rec.Code, rec.Body.String())
	}
	historyList := decodeData[imapi.MsgListResp](t, envResp)
	foundSenderInfo := false
	for _, m := range historyList.Messages {
		if m.Content == "WS群消息" {
			if m.SenderName != "Alice" {
				t.Fatalf("expected sender_name Alice, got %+v", m)
			}
			foundSenderInfo = true
		}
	}
	if !foundSenderInfo {
		t.Fatalf("WS群消息 not found in history: %+v", historyList.Messages)
	}

	// 群成员已读：清零自己的未读、推进 last_read_seq、不写消息 read_at，并给其他成员推送 read_sync。
	rec, envResp = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/read", gid), authHeader(token2), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("group mark read: %d %s", rec.Code, rec.Body.String())
	}
	readSync := mustReadWSFrame(t, ws3, 2*time.Second)
	if readSync.Type != imapi.WSTypeReadSync {
		t.Fatalf("ws3 expected read_sync, got %s", readSync.Type)
	}
	rs := decodeRaw[imapi.ReadSyncPayload](t, readSync.Payload)
	if rs.ConversationID != gid || rs.ReaderID != "2" || rs.LastReadSeq != 3 {
		t.Fatalf("unexpected group read_sync: %+v", rs)
	}
	readSync1 := mustReadWSFrame(t, ws1, 2*time.Second)
	if readSync1.Type != imapi.WSTypeReadSync {
		t.Fatalf("ws1 expected read_sync, got %s", readSync1.Type)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, groupPath(gid, ""), authHeader(token2), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("group detail after read: %d", rec.Code)
	}
	detail := decodeData[imapi.GroupDetailResp](t, envResp)
	for _, m := range detail.Members {
		switch m.UID.String() {
		case "2":
			if m.Unread != 0 || m.LastReadSeq != 3 {
				t.Errorf("reader member state: %+v", m)
			}
		case "3":
			if m.Unread != 3 || m.LastReadSeq != 0 {
				t.Errorf("other member state: %+v", m)
			}
		case "1":
			if m.Unread != 0 {
				t.Errorf("sender unread should stay 0: %+v", m)
			}
		}
	}
	// 消息 read_at 不应被群已读写入。
	rec, envResp = doReq(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/conversations/%d/messages", gid), authHeader(token2), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get group messages: %d", rec.Code)
	}
	msgList := decodeData[imapi.MsgListResp](t, envResp)
	if len(msgList.Messages) != 3 {
		t.Fatalf("group messages len = %d, want 3", len(msgList.Messages))
	}
	for _, m := range msgList.Messages {
		if m.ReadAt != "" {
			t.Errorf("group message should not have read_at: %+v", m)
		}
	}

	// typing 转发给其他全部成员。
	if err := ws1.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeTyping,
		Payload: json.RawMessage(fmt.Sprintf(`{"conversation_id":%d}`, gid)),
	}); err != nil {
		t.Fatalf("ws group typing: %v", err)
	}
	for name, conn := range map[string]interface {
		ReadMessage() (int, []byte, error)
		SetReadDeadline(time.Time) error
	}{"ws2": ws2, "ws3": ws3} {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("%s read typing: %v", name, err)
		}
		var frame imapi.WSMessage
		_ = json.Unmarshal(raw, &frame)
		if frame.Type != imapi.WSTypeTyping {
			t.Fatalf("%s expected typing, got %s", name, frame.Type)
		}
		payload := decodeRaw[imapi.TypingPayload](t, frame.Payload)
		if payload.ConversationID != gid || payload.SenderID != "1" {
			t.Fatalf("%s unexpected typing payload: %+v", name, payload)
		}
	}

	// 撤回群消息：通知其他全部成员。
	if err := ws1.WriteJSON(imapi.WSMessage{
		Type:    imapi.WSTypeRecall,
		Payload: json.RawMessage(fmt.Sprintf(`{"conversation_id":%d,"message_id":%d}`, gid, ack.MessageID)),
	}); err != nil {
		t.Fatalf("ws group recall: %v", err)
	}
	for name, conn := range map[string]interface {
		ReadMessage() (int, []byte, error)
		SetReadDeadline(time.Time) error
	}{"ws2": ws2, "ws3": ws3} {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("%s read recall: %v", name, err)
		}
		var frame imapi.WSMessage
		_ = json.Unmarshal(raw, &frame)
		if frame.Type != imapi.WSTypeRecall {
			t.Fatalf("%s expected recall, got %s", name, frame.Type)
		}
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/conversations/%d/messages/search?q=WS", gid), authHeader(token2), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search group messages: %d %s", rec.Code, rec.Body.String())
	}
	if len(decodeData[imapi.MsgListResp](t, envResp).Messages) != 0 {
		t.Fatalf("recalled group message should be excluded from search")
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/conversations/%d/messages/search?q=大家好", gid), authHeader(token2), nil)
	if rec.Code != http.StatusOK || len(decodeData[imapi.MsgListResp](t, envResp).Messages) != 1 {
		t.Fatalf("group search failed: %d %s", rec.Code, rec.Body.String())
	}

	// 禁言对群聊同样生效。
	if err := env.svc.SetMute(ctx, testAppID, "2", imapi.MuteRequest{MutedUntil: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}); err != nil {
		t.Fatalf("set mute: %v", err)
	}
	rec, _ = doReq(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/conversations/%d/messages", gid), authHeader(token2), map[string]any{
		"message_type": "text", "content": "禁言中",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("muted group send = %d, want 403", rec.Code)
	}

	// 管理端可查看群消息，事件 payload 含 group_id 与 member_count。
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/im/v1/events?limit=500", appHeaders(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pull events: %d", rec.Code)
	}
	foundGroupMsgEvent := false
	for _, ev := range decodeData[imapi.EventsResponse](t, envResp).Events {
		if ev.Type == imapi.EventMessageCreated && ev.Payload["group_id"] != nil {
			foundGroupMsgEvent = true
			if int64(ev.Payload["group_id"].(float64)) != gid || ev.Payload["member_count"].(float64) != 3 {
				t.Fatalf("unexpected group message event payload: %+v", ev.Payload)
			}
			if _, hasTo := ev.Payload["to_uid"]; hasTo {
				t.Fatalf("group message event should not contain to_uid: %+v", ev.Payload)
			}
			break
		}
	}
	if !foundGroupMsgEvent {
		t.Fatalf("group message.created event not found")
	}
	adminToken := mustAdminToken(t, env)
	rec, envResp = doReq(t, env.router, http.MethodGet, fmt.Sprintf("/api/admin/v1/conversations/%d/messages", gid), authHeader(adminToken), nil)
	if rec.Code != http.StatusOK || len(decodeData[imapi.MsgListResp](t, envResp).Messages) != 3 {
		t.Fatalf("admin group messages: %d %s", rec.Code, rec.Body.String())
	}
}

func TestLegacyConversationIndexMigration(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	ctx := context.Background()
	coll := env.store.conversations

	// 模拟旧版本：删除新索引，创建旧单聊唯一索引并写入缺少 type 的历史会话。
	if err := coll.Indexes().DropOne(ctx, "uniq_direct_pair"); err != nil {
		t.Fatalf("drop new index: %v", err)
	}
	_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "app_id", Value: 1}, {Key: "user_a_uid", Value: 1}, {Key: "user_b_uid", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	if err != nil {
		t.Fatalf("create legacy index: %v", err)
	}
	now := time.Now().UTC()
	legacyID, err := env.store.nextID(ctx, counterConversation)
	if err != nil {
		t.Fatalf("next id: %v", err)
	}
	legacyDoc := bson.M{
		"_id":           legacyID,
		"app_id":        testAppID,
		"user_a_uid":    "1",
		"user_b_uid":    "2",
		"last_message":  "旧消息",
		"last_seq":      int64(1),
		"user_a_unread": 0,
		"user_b_unread": 1,
		"created_at":    now,
		"updated_at":    now,
	}
	if _, err := coll.InsertOne(ctx, legacyDoc); err != nil {
		t.Fatalf("insert legacy conversation: %v", err)
	}
	// 模拟新库/未执行过迁移标记的场景，使 EnsureIndexes 重新执行一次性迁移。
	if _, err := env.store.migrations.DeleteMany(ctx, bson.M{"_id": conversationMigrationName}); err != nil {
		t.Fatalf("reset migration marker: %v", err)
	}

	if err := env.store.EnsureIndexes(ctx); err != nil {
		t.Fatalf("EnsureIndexes migration: %v", err)
	}
	var migrated Conversation
	if err := coll.FindOne(ctx, bson.M{"_id": legacyID}).Decode(&migrated); err != nil {
		t.Fatalf("find migrated: %v", err)
	}
	if migrated.Type != imapi.ConversationTypeDirect || migrated.IsGroup() || migrated.UnreadFor("2") != 1 {
		t.Fatalf("legacy conversation not migrated: %+v", migrated)
	}
	specs, err := coll.Indexes().ListSpecifications(ctx)
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	names := map[string]bool{}
	for _, spec := range specs {
		names[spec.Name] = true
	}
	if !names["uniq_direct_pair"] || !names["idx_group_members"] {
		t.Fatalf("new conversation indexes missing: %v", names)
	}
	for name := range names {
		if name == "app_id_1_user_a_uid_1_user_b_uid_1" {
			t.Fatalf("legacy unique index still exists: %v", names)
		}
	}
	// 旧会话仍可查询，且可创建多个群聊而不触发唯一索引冲突。
	list, err := env.store.FindConversations(ctx, testAppID, "1")
	if err != nil || len(list) != 1 || list[0].ID != legacyID {
		t.Fatalf("legacy conversation lookup: %+v err=%v", list, err)
	}
	if _, err := env.store.CreateGroup(ctx, testAppID, "群1", "", "1", []string{"2"}); err != nil {
		t.Fatalf("create group 1: %v", err)
	}
	if _, err := env.store.CreateGroup(ctx, testAppID, "群2", "", "1", []string{"2"}); err != nil {
		t.Fatalf("create group 2: %v", err)
	}
}
