package imclient

// API 路径与请求头常量。
const (
	ServerPrefix = "/api/im/v1"

	PathUsers        = ServerPrefix + "/users"
	PathMessagesSys  = ServerPrefix + "/messages/system"
	PathPush         = ServerPrefix + "/push"
	PathBlocks       = ServerPrefix + "/blocks"
	PathMutes        = ServerPrefix + "/mutes"
	PathRateLimit    = ServerPrefix + "/config/rate-limit"
	PathEvents       = ServerPrefix + "/events"
	PathServerHealth = ServerPrefix + "/health"

	HeaderAppID  = "X-App-Id"
	HeaderAppKey = "X-App-Key"

	MessageTypeSystem   = "system"
	EventMessageCreated = "message.created"
)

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
