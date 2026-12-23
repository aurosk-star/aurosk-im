package im

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func TestNormalizePair(t *testing.T) {
	cases := []struct {
		a, b         string
		wantA, wantB string
	}{
		{"b", "a", "a", "b"},
		{"a", "b", "a", "b"},
		{"u1", "u1", "u1", "u1"},
		{"10", "2", "10", "2"}, // 按字典序，"10" < "2"
		{"2", "10", "10", "2"},
		{"", "a", "", "a"},
	}
	for _, tc := range cases {
		gotA, gotB := normalizePair(tc.a, tc.b)
		if gotA != tc.wantA || gotB != tc.wantB {
			t.Errorf("normalizePair(%q, %q) = (%q, %q), 期望 (%q, %q)",
				tc.a, tc.b, gotA, gotB, tc.wantA, tc.wantB)
		}
	}
}

func TestMakeLastMsgPreview(t *testing.T) {
	cases := []struct {
		name    string
		msgType string
		content string
		want    string
	}{
		{"图片", imapi.MessageTypeImage, "任意内容", "[图片]"},
		{"语音", imapi.MessageTypeVoice, "任意内容", "[语音]"},
		{"视频", imapi.MessageTypeVideo, "任意内容", "[视频]"},
		{"推文", imapi.MessageTypeNote, "任意内容", "[推文]"},
		{"文本短内容", imapi.MessageTypeText, "你好", "你好"},
		{"系统文本", imapi.MessageTypeSystem, "系统通知", "系统通知"},
		{"未知类型按文本处理", "unknown", "内容", "内容"},
		{"空内容", imapi.MessageTypeText, "", ""},
		{"文本恰好 50 字符不截断", imapi.MessageTypeText, strings.Repeat("a", 50), strings.Repeat("a", 50)},
		{"文本超长截断", imapi.MessageTypeText, strings.Repeat("a", 51), strings.Repeat("a", 50) + "..."},
		{"中文按 rune 截断", imapi.MessageTypeText, strings.Repeat("中", 55), strings.Repeat("中", 50) + "..."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := makeLastMsgPreview(tc.msgType, tc.content); got != tc.want {
				t.Errorf("makeLastMsgPreview(%q, %q) = %q, 期望 %q", tc.msgType, tc.content, got, tc.want)
			}
		})
	}
}

func TestValidateMessagePayload(t *testing.T) {
	valid := []struct {
		msgType string
		content string
		media   string
		meta    map[string]any
		client  string
	}{
		{imapi.MessageTypeText, "hello", "", nil, "c1"},
		{imapi.MessageTypeText, "<b>保留标签</b>", "", nil, ""},
		{imapi.MessageTypeImage, "", "https://example.com/a.jpg", map[string]any{"w": 1}, "c2"},
		{imapi.MessageTypeNote, "caption", "", nil, ""},
	}
	for _, tc := range valid {
		if err := validateMessagePayload(tc.msgType, tc.content, tc.media, tc.meta, tc.client); err != nil {
			t.Errorf("valid payload rejected: %+v err=%v", tc, err)
		}
	}
	invalid := []struct {
		name    string
		msgType string
		content string
		media   string
		meta    map[string]any
		client  string
	}{
		{"文本为空", imapi.MessageTypeText, "   ", "", nil, ""},
		{"媒体类型无内容", imapi.MessageTypeImage, " ", "", nil, ""},
		{"内容过长", imapi.MessageTypeText, strings.Repeat("长", maxTextContentRunes+1), "", nil, ""},
		{"非法控制字符", imapi.MessageTypeText, "a\x00b", "", nil, ""},
		{"非法媒体地址协议", imapi.MessageTypeImage, "", "javascript:alert(1)", nil, ""},
		{"媒体地址过长", imapi.MessageTypeImage, "", "https://example.com/" + strings.Repeat("a", maxMediaURLLen), nil, ""},
		{"媒体元数据过大", imapi.MessageTypeImage, "", "https://example.com/a.jpg", map[string]any{"k": strings.Repeat("v", maxMediaMetaBytes)}, ""},
		{"client_msg_id 过长", imapi.MessageTypeText, "hi", "", nil, strings.Repeat("x", maxClientMsgIDLen+1)},
	}
	for _, tc := range invalid {
		if err := validateMessagePayload(tc.msgType, tc.content, tc.media, tc.meta, tc.client); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestTruncateStr(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"abcdef", 3, "abc..."},
		{"abc", 3, "abc"},
		{"ab", 3, "ab"},
		{"", 3, ""},
		{"中文测试", 2, "中文..."},
		{"中文", 2, "中文"},
		{"abc", 0, "..."},
	}
	for _, tc := range cases {
		if got := truncateStr(tc.in, tc.max); got != tc.want {
			t.Errorf("truncateStr(%q, %d) = %q, 期望 %q", tc.in, tc.max, got, tc.want)
		}
	}
}

func TestToMsgResp(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	readAt := created.Add(time.Minute)

	m := &Message{
		ID:             1,
		ConversationID: 2,
		SenderUID:      "u1",
		Seq:            3,
		Type:           imapi.MessageTypeText,
		Content:        "hi",
		MediaURL:       "http://media",
		CreatedAt:      created,
		ReadAt:         &readAt,
	}
	resp := toMsgResp(m)
	if resp.ID != 1 || resp.ConversationID != 2 || resp.Seq != 3 {
		t.Errorf("基本字段错误: %+v", resp)
	}
	if resp.SenderID != imapi.FlexUID("u1") {
		t.Errorf("SenderID = %q, 期望 u1", resp.SenderID)
	}
	if resp.Type != imapi.MessageTypeText || resp.Content != "hi" || resp.MediaURL != "http://media" {
		t.Errorf("内容字段错误: %+v", resp)
	}
	if resp.MediaMeta == nil || len(resp.MediaMeta) != 0 {
		t.Errorf("未撤回且 MediaMeta 为 nil 时应返回非 nil 空 map, 实际 %#v", resp.MediaMeta)
	}
	if resp.RecalledAt != "" {
		t.Errorf("未撤回消息 RecalledAt 应为空, 实际 %q", resp.RecalledAt)
	}
	if resp.ReadAt != formatTime(readAt) {
		t.Errorf("ReadAt = %q, 期望 %q", resp.ReadAt, formatTime(readAt))
	}
	if resp.CreatedAt != formatTime(created) {
		t.Errorf("CreatedAt = %q, 期望 %q", resp.CreatedAt, formatTime(created))
	}

	// 保留已有 MediaMeta。
	m.MediaMeta = map[string]any{"w": 100}
	resp = toMsgResp(m)
	if resp.MediaMeta["w"] != 100 {
		t.Errorf("MediaMeta 应保留, 实际 %#v", resp.MediaMeta)
	}
}

func TestToMsgRespRecalled(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	recalledAt := created.Add(2 * time.Minute)
	m := &Message{
		ID:             5,
		ConversationID: 6,
		SenderUID:      "u2",
		Seq:            7,
		Type:           imapi.MessageTypeImage,
		Content:        "secret",
		MediaURL:       "http://media/secret.png",
		MediaMeta:      map[string]any{"k": "v"},
		RecalledAt:     &recalledAt,
		CreatedAt:      created,
	}
	resp := toMsgResp(m)
	if resp.Content != "[此消息已被撤回]" {
		t.Errorf("撤回消息内容 = %q, 期望 [此消息已被撤回]", resp.Content)
	}
	if resp.MediaURL != "" {
		t.Errorf("撤回消息 MediaURL 应清空, 实际 %q", resp.MediaURL)
	}
	if resp.MediaMeta != nil {
		t.Errorf("撤回消息 MediaMeta 应清空, 实际 %#v", resp.MediaMeta)
	}
	if resp.RecalledAt != formatTime(recalledAt) {
		t.Errorf("RecalledAt = %q, 期望 %q", resp.RecalledAt, formatTime(recalledAt))
	}
	if resp.ReadAt != "" {
		t.Errorf("未读消息 ReadAt 应为空, 实际 %q", resp.ReadAt)
	}
}

func TestToMsgListResp(t *testing.T) {
	// 空列表应返回非 nil 空切片。
	empty := toMsgListResp(nil, false)
	if empty == nil || empty.Messages == nil {
		t.Fatal("空列表应返回非 nil 响应与切片")
	}
	if len(empty.Messages) != 0 {
		t.Errorf("空列表长度 = %d, 期望 0", len(empty.Messages))
	}
	if empty.NextCursor != 0 || empty.HasMore {
		t.Errorf("空列表 NextCursor=%d HasMore=%v, 期望 0/false", empty.NextCursor, empty.HasMore)
	}

	empty2 := toMsgListResp([]*Message{}, true)
	if empty2.Messages == nil || len(empty2.Messages) != 0 {
		t.Error("空切片输入也应返回非 nil 空 Messages")
	}
	if !empty2.HasMore {
		t.Error("HasMore 应透传")
	}

	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	msgs := []*Message{
		{ID: 1, ConversationID: 10, SenderUID: "a", Seq: 5, Type: imapi.MessageTypeText, Content: "first", CreatedAt: created},
		{ID: 2, ConversationID: 10, SenderUID: "b", Seq: 9, Type: imapi.MessageTypeText, Content: "second", CreatedAt: created},
	}
	resp := toMsgListResp(msgs, true)
	if len(resp.Messages) != 2 {
		t.Fatalf("消息数量 = %d, 期望 2", len(resp.Messages))
	}
	if resp.Messages[0].ID != 1 || resp.Messages[1].ID != 2 {
		t.Errorf("消息顺序错误: %+v", resp.Messages)
	}
	if resp.NextCursor != 9 {
		t.Errorf("NextCursor = %d, 期望最后一条消息的 seq 9", resp.NextCursor)
	}
	if !resp.HasMore {
		t.Error("HasMore 应为 true")
	}
}

func TestNormalizePageSize(t *testing.T) {
	cases := []struct {
		size, def, max, want int
	}{
		{0, 50, 100, 50},
		{-1, 50, 100, 50},
		{1, 50, 100, 1},
		{50, 50, 100, 50},
		{100, 50, 100, 100},
		{101, 50, 100, 100},
		{0, 20, 100, 20},
		{500, 20, 100, 100},
	}
	for _, tc := range cases {
		if got := normalizePageSize(tc.size, tc.def, tc.max); got != tc.want {
			t.Errorf("normalizePageSize(%d, %d, %d) = %d, 期望 %d",
				tc.size, tc.def, tc.max, got, tc.want)
		}
	}
}

func TestWsErrMessage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"AppError", &AppError{Status: 400, Msg: "参数错误"}, "参数错误"},
		{"badRequest 帮助函数", badRequest("接收方无效"), "接收方无效"},
		{"ErrRateLimit", &ErrRateLimit{Msg: "发送太频繁，请稍后"}, "发送太频繁，请稍后"},
		{"包装的 ErrRateLimit", fmt.Errorf("wrap: %w", &ErrRateLimit{Msg: "已达每日发送上限"}), "已达每日发送上限"},
		{"包装的 AppError", fmt.Errorf("wrap: %w", forbidden("无权访问")), "无权访问"},
		{"普通错误", errors.New("boom"), "服务器内部错误"},
		{"nil 错误", nil, "服务器内部错误"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := wsErrMessage(tc.err); got != tc.want {
				t.Errorf("wsErrMessage(%v) = %q, 期望 %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestFormatTime(t *testing.T) {
	if got := formatTime(time.Time{}); got != "" {
		t.Errorf("零值时间应返回空串, 实际 %q", got)
	}
	loc := time.FixedZone("CST", 8*3600)
	tm := time.Date(2026, 1, 2, 11, 4, 5, 0, loc) // 对应 UTC 03:04:05
	if got, want := formatTime(tm), "2026-01-02T03:04:05Z"; got != want {
		t.Errorf("formatTime = %q, 期望 %q", got, want)
	}
	utc := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if got, want := formatTime(utc), "2026-01-02T03:04:05Z"; got != want {
		t.Errorf("formatTime(UTC) = %q, 期望 %q", got, want)
	}

	if got := formatTimePtr(nil); got != "" {
		t.Errorf("formatTimePtr(nil) = %q, 期望空串", got)
	}
	zero := time.Time{}
	if got := formatTimePtr(&zero); got != "" {
		t.Errorf("formatTimePtr(零值) = %q, 期望空串", got)
	}
	if got, want := formatTimePtr(&tm), "2026-01-02T03:04:05Z"; got != want {
		t.Errorf("formatTimePtr = %q, 期望 %q", got, want)
	}
}
