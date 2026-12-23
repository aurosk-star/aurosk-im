// Package imapi 定义 IM 服务端与主程序、客户端共享的协议结构。
// 该包不依赖任何 IM 内部实现或主服务内部包，可被主程序与迁移工具复用。
package imapi

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// API 路径常量。
const (
	ServerPrefix = "/api/im/v1"
	ClientPrefix = "/api/v1"
	WSPath       = "/ws"
	HealthPath   = "/health"
	ReadyPath    = "/ready"
	MetricsPath  = "/metrics"

	PathUsers        = ServerPrefix + "/users"
	PathMessagesSys  = ServerPrefix + "/messages/system"
	PathPush         = ServerPrefix + "/push"
	PathBlocks       = ServerPrefix + "/blocks"
	PathMutes        = ServerPrefix + "/mutes"
	PathRateLimit    = ServerPrefix + "/config/rate-limit"
	PathEvents       = ServerPrefix + "/events"
	PathServerHealth = ServerPrefix + "/health"

	PathConversations = ClientPrefix + "/conversations"
	PathGroups        = ClientPrefix + "/groups"

	HeaderAppID  = "X-App-Id"
	HeaderAppKey = "X-App-Key"
)

// 会话类型。
const (
	ConversationTypeDirect = "direct"
	ConversationTypeGroup  = "group"
)

// 群成员角色。
const (
	GroupRoleOwner  = "owner"
	GroupRoleAdmin  = "admin"
	GroupRoleMember = "member"
)

// WS 帧类型。
const (
	WSTypeMessage    = "message"
	WSTypeRecall     = "recall"
	WSTypeReadSync   = "read_sync"
	WSTypeAck        = "ack"
	WSTypeSync       = "sync"
	WSTypeNotif      = "notif"
	WSTypeError      = "error"
	WSTypeRateLimit  = "rate_limit"
	WSTypeTyping     = "typing"
	WSTypeRead       = "read"
	WSTypePing       = "ping"
	WSTypePong       = "pong"
	WSTypeGroupEvent = "group_event"
)

// GroupEventPayload 是群生命周期实时通知帧负载。
type GroupEventPayload struct {
	Type        string    `json:"type"`
	GroupID     int64     `json:"group_id"`
	OperatorUID FlexUID   `json:"operator_uid,omitempty"`
	UID         FlexUID   `json:"uid,omitempty"`
	UIDs        []FlexUID `json:"uids,omitempty"`
	Role        string    `json:"role,omitempty"`
	OldOwnerUID FlexUID   `json:"old_owner_uid,omitempty"`
	OwnerUID    FlexUID   `json:"owner_uid,omitempty"`
	Name        string    `json:"name,omitempty"`
	Avatar      string    `json:"avatar,omitempty"`
	MemberCount int       `json:"member_count,omitempty"`
}

// 事件类型。
const (
	EventMessageCreated    = "message.created"
	EventGroupCreated      = "group.created"
	EventGroupUpdated      = "group.updated"
	EventGroupMemberJoined = "group.member_joined"
	EventGroupMemberLeft   = "group.member_left"
	EventGroupRoleChanged  = "group.role_changed"
	EventGroupDeleted      = "group.deleted"
)

// 消息类型。
const (
	MessageTypeText   = "text"
	MessageTypeImage  = "image"
	MessageTypeVoice  = "voice"
	MessageTypeVideo  = "video"
	MessageTypeNote   = "note"
	MessageTypeSystem = "system"
)

// FlexUID 在 JSON 中兼容数字与字符串两种 uid 形式：
// 解码时同时接受 123 与 "123"；编码时纯数字字符串输出为数字，其余输出为字符串。
type FlexUID string

func (f FlexUID) String() string { return string(f) }

func (f *FlexUID) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*f = FlexUID(str)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(b, &num); err != nil {
		return fmt.Errorf("invalid uid: %s", s)
	}
	*f = FlexUID(num.String())
	return nil
}

func (f FlexUID) MarshalJSON() ([]byte, error) {
	s := string(f)
	if s != "" {
		// 仅规范化十进制整数输出为 JSON 数字，避免 "007"、"+1" 等非法 JSON 数字。
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && strconv.FormatInt(n, 10) == s {
			return []byte(s), nil
		}
	}
	return json.Marshal(s)
}

// WSMessage 是 IM WebSocket 的统一帧结构。
type WSMessage struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// MarshalFrame 构造一帧 WS 消息。
func MarshalFrame(frameType string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(WSMessage{Type: frameType, Payload: raw})
}

// RateLimitConfig 是聊天发送限流配置。
type RateLimitConfig struct {
	PerMinute int `json:"per_minute"`
	PerDay    int `json:"per_day"`
}

// UserProfile 是服务端同步的用户资料。
type UserProfile struct {
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	Status   string `json:"status"`
}

// TokenResponse 是客户端 token 签发结果。
type TokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// SystemMessageRequest 是系统消息请求体。
type SystemMessageRequest struct {
	FromUID   string         `json:"from_uid"`
	ToUID     string         `json:"to_uid"`
	Type      string         `json:"type"`
	Content   string         `json:"content"`
	MediaURL  string         `json:"media_url"`
	MediaMeta map[string]any `json:"media_meta"`
}

// SendMessageResult 是发送消息后的结果。
type SendMessageResult struct {
	MessageID      int64  `json:"message_id"`
	ConversationID int64  `json:"conversation_id"`
	Seq            int64  `json:"seq"`
	CreatedAt      string `json:"created_at"`
	ClientMsgID    string `json:"client_msg_id"`
}

// PushRequest 是实时通知推送请求。
type PushRequest struct {
	UID     string          `json:"uid"`
	Payload json.RawMessage `json:"payload"`
}

// PushResponse 是推送结果。
type PushResponse struct {
	Delivered bool `json:"delivered"`
}

// MuteRequest 是禁言请求。
type MuteRequest struct {
	MutedUntil string `json:"muted_until"`
	Reason     string `json:"reason"`
}

// Event 是事件拉取接口返回的事件。
type Event struct {
	ID        int64          `json:"id"`
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
}

// EventsResponse 是事件拉取结果。
type EventsResponse struct {
	Events     []Event `json:"events"`
	NextCursor int64   `json:"next_cursor"`
	HasMore    bool    `json:"has_more"`
}

// ConvResp 是会话列表项，字段与现有客户端保持一致。
// 单聊时 Type 为 direct，群聊时 Type 为 group，并使用 Name/Avatar/MemberCount 描述群信息，
// 同时将 PeerName/PeerAvatar 填充为群名称/群头像以兼容旧客户端展示。
type ConvResp struct {
	ID            int64   `json:"id"`
	Type          string  `json:"type"`
	PeerID        FlexUID `json:"peer_id"`
	PeerName      string  `json:"peer_name"`
	PeerAvatar    string  `json:"peer_avatar"`
	Name          string  `json:"name"`
	Avatar        string  `json:"avatar"`
	OwnerUID      FlexUID `json:"owner_uid,omitempty"`
	MemberCount   int     `json:"member_count"`
	LastMessage   string  `json:"last_message"`
	LastMessageAt string  `json:"last_message_at"`
	UnreadCount   int     `json:"unread_count"`
	Online        bool    `json:"online"`
}

// GroupMemberResp 是群成员信息。
type GroupMemberResp struct {
	UID         FlexUID `json:"uid"`
	Nickname    string  `json:"nickname"`
	Avatar      string  `json:"avatar"`
	Role        string  `json:"role"`
	Unread      int     `json:"unread"`
	LastReadSeq int64   `json:"last_read_seq"`
	JoinedAt    string  `json:"joined_at"`
}

// GroupDetailResp 是群聊详情，内嵌 ConvResp 字段并附带成员列表。
type GroupDetailResp struct {
	ConvResp
	Members []GroupMemberResp `json:"members"`
}

// CreateGroupRequest 是创建群聊请求。
type CreateGroupRequest struct {
	Name      string    `json:"name"`
	Avatar    string    `json:"avatar"`
	MemberIDs []FlexUID `json:"member_ids"`
}

// UpdateGroupRequest 是更新群资料请求，字段为 nil 表示不修改。
type UpdateGroupRequest struct {
	Name   *string `json:"name"`
	Avatar *string `json:"avatar"`
}

// AddGroupMembersRequest 是添加群成员请求。
type AddGroupMembersRequest struct {
	UIDs []FlexUID `json:"uids"`
}

// SetGroupMemberRoleRequest 是设置群成员角色/转让群主请求。
type SetGroupMemberRoleRequest struct {
	Role string `json:"role"`
}

// MsgListResp 是消息列表响应。
type MsgListResp struct {
	Messages   []*MsgResp `json:"messages"`
	NextCursor int64      `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
}

// MsgResp 是消息项。
type MsgResp struct {
	ID             int64          `json:"id"`
	ConversationID int64          `json:"conversation_id"`
	SenderID       FlexUID        `json:"sender_id"`
	SenderName     string         `json:"sender_name,omitempty"`
	SenderAvatar   string         `json:"sender_avatar,omitempty"`
	Seq            int64          `json:"seq"`
	Type           string         `json:"type"`
	Content        string         `json:"content"`
	MediaURL       string         `json:"media_url"`
	MediaMeta      map[string]any `json:"media_meta"`
	RecalledAt     string         `json:"recalled_at,omitempty"`
	ReadAt         string         `json:"read_at,omitempty"`
	CreatedAt      string         `json:"created_at"`
}

// EnterConversationRequest 是进入/创建会话请求。
type EnterConversationRequest struct {
	PeerID FlexUID `json:"peer_id"`
}

// SendMessageRequest 是客户端发送消息请求。
type SendMessageRequest struct {
	ReceiverID  FlexUID        `json:"receiver_id"`
	MessageType string         `json:"message_type"`
	Content     string         `json:"content"`
	MediaURL    string         `json:"media_url"`
	MediaMeta   map[string]any `json:"media_meta"`
	ClientMsgID string         `json:"client_msg_id"`
}

// OutgoingMessage 是 WS message 帧负载，同时包含 type 与 message_type 以兼容客户端。
type OutgoingMessage struct {
	ID             int64          `json:"id"`
	ConversationID int64          `json:"conversation_id"`
	SenderID       FlexUID        `json:"sender_id"`
	SenderName     string         `json:"sender_name"`
	SenderAvatar   string         `json:"sender_avatar"`
	Seq            int64          `json:"seq"`
	Type           string         `json:"type"`
	MessageType    string         `json:"message_type"`
	Content        string         `json:"content"`
	MediaURL       string         `json:"media_url"`
	MediaMeta      map[string]any `json:"media_meta"`
	RecalledAt     string         `json:"recalled_at,omitempty"`
	ReadAt         string         `json:"read_at,omitempty"`
	CreatedAt      string         `json:"created_at"`
}

// AckPayload 是 WS ack 帧负载。
type AckPayload struct {
	MessageID      int64  `json:"message_id"`
	ConversationID int64  `json:"conversation_id"`
	Seq            int64  `json:"seq"`
	CreatedAt      string `json:"created_at"`
	ClientMsgID    string `json:"client_msg_id,omitempty"`
}

// ReadSyncPayload 是 WS read_sync 帧负载。
type ReadSyncPayload struct {
	ConversationID int64   `json:"conversation_id"`
	ReaderID       FlexUID `json:"reader_id"`
	LastReadSeq    int64   `json:"last_read_seq"`
}

// RecallPayload 是 WS recall 帧负载。
type RecallPayload struct {
	MessageID      int64 `json:"message_id"`
	ConversationID int64 `json:"conversation_id"`
}

// TypingPayload 是 WS typing 帧负载。
type TypingPayload struct {
	ConversationID int64   `json:"conversation_id"`
	SenderID       FlexUID `json:"sender_id"`
}

// SyncPayload 是连接建立时的同步负载（仅 IM 本地未读会话）。
type SyncPayload struct {
	UnreadConversations     []*ConvResp `json:"unread_conversations"`
	UnreadConversationCount int         `json:"unread_conversation_count"`
}

// ErrorPayload 是错误/限流帧负载。
type ErrorPayload struct {
	Message string `json:"message"`
}

// WS 入站负载。
// 单聊使用 receiver_id；群聊使用 conversation_id（receiver_id 留空）。
type WSMessagePayload struct {
	ConversationID int64          `json:"conversation_id"`
	ReceiverID     FlexUID        `json:"receiver_id"`
	MessageType    string         `json:"message_type"`
	Content        string         `json:"content"`
	MediaURL       string         `json:"media_url"`
	MediaMeta      map[string]any `json:"media_meta"`
	ClientMsgID    string         `json:"client_msg_id"`
}

type WSReadPayload struct {
	ConversationID int64 `json:"conversation_id"`
}

type WSRecallPayload struct {
	ConversationID int64 `json:"conversation_id"`
	MessageID      int64 `json:"message_id"`
}

type WSTypingPayload struct {
	ConversationID int64 `json:"conversation_id"`
}
