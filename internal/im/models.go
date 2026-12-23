package im

import (
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

// 集合名称。
const (
	collApps              = "apps"
	collUsers             = "users"
	collConversations     = "conversations"
	collMessages          = "messages"
	collBlocks            = "blocks"
	collMutes             = "mutes"
	collEvents            = "events"
	collCounters          = "counters"
	collMigrations        = "migrations"
	collPresence          = "presence"
	collClusterSeeds      = "cluster_seeds"
	collClusterMeta       = "cluster_meta"
	collRateLimitCounters = "rate_limit_counters"
	collLoginGuards       = "login_guards"
)

// 计数器名称。
const (
	counterConversation = "conversation"
	counterMessage      = "message"
	counterEvent        = "event"
)

// App 对应 apps 集合，_id 为 app_id。
type App struct {
	ID         string                 `bson:"_id"`
	Name       string                 `bson:"name"`
	APIKeyHash string                 `bson:"api_key_hash"`
	Disabled   bool                   `bson:"disabled"`
	RateLimit  *imapi.RateLimitConfig `bson:"rate_limit,omitempty"`
	CreatedAt  time.Time              `bson:"created_at"`
	UpdatedAt  time.Time              `bson:"updated_at,omitempty"`
}

// User 对应 users 集合。
// TokenVersion 在强制下线/登出时递增，用于使旧 token 立即失效。
type User struct {
	ID           string    `bson:"_id"`
	AppID        string    `bson:"app_id"`
	UID          string    `bson:"uid"`
	Nickname     string    `bson:"nickname"`
	Avatar       string    `bson:"avatar"`
	Status       string    `bson:"status"`
	TokenVersion int64     `bson:"token_version,omitempty"`
	CreatedAt    time.Time `bson:"created_at"`
	UpdatedAt    time.Time `bson:"updated_at"`
}

// ConversationMember 是群聊成员及其会话内状态。
type ConversationMember struct {
	UID         string    `bson:"uid"`
	Role        string    `bson:"role"`
	Unread      int       `bson:"unread"`
	LastReadSeq int64     `bson:"last_read_seq"`
	JoinedAt    time.Time `bson:"joined_at"`
}

// Conversation 对应 conversations 集合。
// 单聊使用 UserAUID/UserBUID（字典序规范化）与各自的已读/未读字段；
// 群聊使用 Type=group、Name/Avatar/OwnerUID 与 Members 列表，UserAUID/UserBUID 为空。
type Conversation struct {
	ID               int64                `bson:"_id"`
	AppID            string               `bson:"app_id"`
	Type             string               `bson:"type,omitempty"`
	Name             string               `bson:"name,omitempty"`
	Avatar           string               `bson:"avatar,omitempty"`
	OwnerUID         string               `bson:"owner_uid,omitempty"`
	Members          []ConversationMember `bson:"members,omitempty"`
	UserAUID         string               `bson:"user_a_uid,omitempty"`
	UserBUID         string               `bson:"user_b_uid,omitempty"`
	LastMessage      string               `bson:"last_message"`
	LastMessageAt    *time.Time           `bson:"last_message_at,omitempty"`
	LastSeq          int64                `bson:"last_seq"`
	UserALastReadSeq int64                `bson:"user_a_last_read_seq"`
	UserBLastReadSeq int64                `bson:"user_b_last_read_seq"`
	UserAUnread      int                  `bson:"user_a_unread"`
	UserBUnread      int                  `bson:"user_b_unread"`
	CreatedAt        time.Time            `bson:"created_at"`
	UpdatedAt        time.Time            `bson:"updated_at"`
}

// IsGroup 判断是否为群聊会话。
func (c *Conversation) IsGroup() bool {
	return c.Type == imapi.ConversationTypeGroup
}

// TypeOrDefault 返回规范化的会话类型，历史单聊文档缺少 type 时按 direct 处理。
func (c *Conversation) TypeOrDefault() string {
	if c.IsGroup() {
		return imapi.ConversationTypeGroup
	}
	return imapi.ConversationTypeDirect
}

// Peer 返回给定用户对应的对端 uid；群聊没有单一对端，返回空字符串。
func (c *Conversation) Peer(uid string) string {
	if c.IsGroup() {
		return ""
	}
	if c.UserAUID == uid {
		return c.UserBUID
	}
	return c.UserAUID
}

// IsParticipant 判断用户是否属于会话。
func (c *Conversation) IsParticipant(uid string) bool {
	if c.IsGroup() {
		return c.Member(uid) != nil
	}
	return c.UserAUID == uid || c.UserBUID == uid
}

// Member 返回指定群成员，非群成员返回 nil。
func (c *Conversation) Member(uid string) *ConversationMember {
	if !c.IsGroup() {
		return nil
	}
	for i := range c.Members {
		if c.Members[i].UID == uid {
			return &c.Members[i]
		}
	}
	return nil
}

// UnreadFor 返回指定用户的未读数。
func (c *Conversation) UnreadFor(uid string) int {
	if c.IsGroup() {
		if m := c.Member(uid); m != nil {
			return m.Unread
		}
		return 0
	}
	if c.UserAUID == uid {
		return c.UserAUnread
	}
	return c.UserBUnread
}

// Recipients 返回消息/回执需要投递的目标用户，排除 excludeUID。
// 单聊返回对端；群聊返回除 excludeUID 外的全部成员。
func (c *Conversation) Recipients(excludeUID string) []string {
	if c.IsGroup() {
		out := make([]string, 0, len(c.Members))
		for _, m := range c.Members {
			if m.UID != excludeUID {
				out = append(out, m.UID)
			}
		}
		return out
	}
	peer := c.Peer(excludeUID)
	if peer == "" || peer == excludeUID {
		return nil
	}
	return []string{peer}
}

// MemberUIDs 返回全部群成员 uid（按成员顺序）。
func (c *Conversation) MemberUIDs() []string {
	out := make([]string, 0, len(c.Members))
	for _, m := range c.Members {
		out = append(out, m.UID)
	}
	return out
}

// Message 对应 messages 集合。
type Message struct {
	ID             int64          `bson:"_id"`
	AppID          string         `bson:"app_id"`
	ConversationID int64          `bson:"conversation_id"`
	SenderUID      string         `bson:"sender_uid"`
	Seq            int64          `bson:"seq"`
	Type           string         `bson:"type"`
	Content        string         `bson:"content"`
	MediaURL       string         `bson:"media_url"`
	MediaMeta      map[string]any `bson:"media_meta,omitempty"`
	ReadAt         *time.Time     `bson:"read_at,omitempty"`
	RecalledAt     *time.Time     `bson:"recalled_at,omitempty"`
	CreatedAt      time.Time      `bson:"created_at"`
	ClientMsgID    string         `bson:"client_msg_id,omitempty"`
	IdempotencyKey string         `bson:"idempotency_key,omitempty"`
}

// Block 对应 blocks 集合。
type Block struct {
	ID         string    `bson:"_id"`
	AppID      string    `bson:"app_id"`
	BlockerUID string    `bson:"blocker_uid"`
	BlockedUID string    `bson:"blocked_uid"`
	CreatedAt  time.Time `bson:"created_at"`
}

// Mute 对应 mutes 集合。
type Mute struct {
	ID         string    `bson:"_id"`
	AppID      string    `bson:"app_id"`
	UID        string    `bson:"uid"`
	MutedUntil time.Time `bson:"muted_until"`
	Reason     string    `bson:"reason"`
	CreatedAt  time.Time `bson:"created_at"`
	UpdatedAt  time.Time `bson:"updated_at"`
}

// EventDoc 对应 events 集合。
type EventDoc struct {
	ID        int64          `bson:"_id"`
	AppID     string         `bson:"app_id"`
	Type      string         `bson:"type"`
	Payload   map[string]any `bson:"payload"`
	CreatedAt time.Time      `bson:"created_at"`
}

// Counter 对应 counters 集合。
type Counter struct {
	ID  string `bson:"_id"`
	Seq int64  `bson:"seq"`
}

func userDocID(appID, uid string) string {
	return appID + ":" + uid
}

func blockDocID(appID, blocker, blocked string) string {
	return appID + ":" + blocker + ":" + blocked
}

func muteDocID(appID, uid string) string {
	return appID + ":" + uid
}
