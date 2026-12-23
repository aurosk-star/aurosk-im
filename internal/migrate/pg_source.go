package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

// Source 抽象迁移所需的源数据读取，便于测试注入内存实现。
type Source interface {
	LoadUsers(ctx context.Context) ([]UserRow, error)
	LoadConversations(ctx context.Context) ([]ConversationRow, error)
	LoadMessages(ctx context.Context) ([]MessageRow, error)
	LoadBlocks(ctx context.Context) ([]BlockRow, error)
}

// UserRow 是源库 users 表的一行。
type UserRow struct {
	ID        int64
	Nickname  string
	Avatar    string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ConversationRow 是源库 conversations 表的一行。
type ConversationRow struct {
	ID            int64
	UserAID       int64
	UserBID       int64
	LastMessage   string
	LastMessageAt *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// MessageStreamer 可选实现，按主键游标分批读取消息，避免一次性加载全部消息到内存。
// 迁移按 _id upsert 幂等，中断后直接重新执行即可从源库重新流式续跑。
type MessageStreamer interface {
	StreamMessages(ctx context.Context, batchSize int, fn func([]MessageRow) error) error
}

// MessageRow 是源库 messages 表的一行。
type MessageRow struct {
	ID             int64
	ConversationID int64
	SenderID       int64
	Seq            int64
	Type           string
	Content        string
	MediaURL       string
	MediaMeta      json.RawMessage
	ReadAt         *time.Time
	RecalledAt     *time.Time
	CreatedAt      time.Time
}

// BlockRow 是源库 blocks 表的一行。
type BlockRow struct {
	ID        int64
	BlockerID int64
	BlockedID int64
	CreatedAt time.Time
}

// MuteRow 是从外部（如 Redis）读取到的禁言记录。
type MuteRow struct {
	UID        string
	MutedUntil time.Time
	Reason     string
}

// MuteSource 抽象禁言数据来源，可选。
type MuteSource interface {
	LoadMutes(ctx context.Context, now time.Time) ([]MuteRow, error)
}

// PGSource 使用 database/sql + lib/pq 从主库 PostgreSQL 读取迁移数据。
type PGSource struct {
	db  *sql.DB
	own bool
}

// NewPGSource 基于已有 *sql.DB 构造源；调用方负责关闭 db。
func NewPGSource(db *sql.DB) *PGSource {
	return &PGSource{db: db}
}

// OpenPGSource 根据 DSN 建立 PostgreSQL 连接并校验连通性。
func OpenPGSource(ctx context.Context, dsn string) (*PGSource, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 PostgreSQL 连接失败: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接 PostgreSQL 失败: %w", err)
	}
	return &PGSource{db: db, own: true}, nil
}

// Close 关闭由 OpenPGSource 创建的连接。
func (s *PGSource) Close() error {
	if s == nil || !s.own || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// LoadUsers 读取全部用户。
func (s *PGSource) LoadUsers(ctx context.Context) ([]UserRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(nickname, ''), avatar, COALESCE(status, ''), created_at, updated_at
		FROM users
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询 users 失败: %w", err)
	}
	defer rows.Close()

	var out []UserRow
	for rows.Next() {
		var row UserRow
		var avatar sql.NullString
		if err := rows.Scan(&row.ID, &row.Nickname, &avatar, &row.Status, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, fmt.Errorf("扫描 users 行失败: %w", err)
		}
		row.Avatar = avatar.String
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 users 失败: %w", err)
	}
	return out, nil
}

// LoadConversations 读取全部会话。
func (s *PGSource) LoadConversations(ctx context.Context) ([]ConversationRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_a_id, user_b_id, last_message, last_message_at, created_at, updated_at
		FROM conversations
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询 conversations 失败: %w", err)
	}
	defer rows.Close()

	var out []ConversationRow
	for rows.Next() {
		var row ConversationRow
		var lastMessage sql.NullString
		var lastMessageAt sql.NullTime
		if err := rows.Scan(&row.ID, &row.UserAID, &row.UserBID, &lastMessage, &lastMessageAt, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, fmt.Errorf("扫描 conversations 行失败: %w", err)
		}
		row.LastMessage = lastMessage.String
		if lastMessageAt.Valid {
			t := lastMessageAt.Time
			row.LastMessageAt = &t
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 conversations 失败: %w", err)
	}
	return out, nil
}

// StreamMessages 使用 keyset 分页（WHERE id > lastID ORDER BY id LIMIT batchSize）流式读取消息。
func (s *PGSource) StreamMessages(ctx context.Context, batchSize int, fn func([]MessageRow) error) error {
	if batchSize <= 0 {
		batchSize = 1000
	}
	var lastID int64
	for {
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, conversation_id, sender_id, seq, COALESCE(type, ''), COALESCE(content, ''),
			       media_url, media_meta, read_at, recalled_at, created_at
			FROM messages
			WHERE id > $1
			ORDER BY id
			LIMIT $2`, lastID, batchSize)
		if err != nil {
			return fmt.Errorf("查询 messages 失败: %w", err)
		}
		batch := make([]MessageRow, 0, batchSize)
		for rows.Next() {
			var row MessageRow
			var mediaURL sql.NullString
			var mediaMeta []byte
			var readAt, recalledAt sql.NullTime
			if err := rows.Scan(&row.ID, &row.ConversationID, &row.SenderID, &row.Seq,
				&row.Type, &row.Content, &mediaURL, &mediaMeta, &readAt, &recalledAt, &row.CreatedAt); err != nil {
				_ = rows.Close()
				return fmt.Errorf("扫描 messages 行失败: %w", err)
			}
			row.MediaURL = mediaURL.String
			if len(mediaMeta) > 0 {
				row.MediaMeta = append(json.RawMessage(nil), mediaMeta...)
			}
			if readAt.Valid {
				t := readAt.Time
				row.ReadAt = &t
			}
			if recalledAt.Valid {
				t := recalledAt.Time
				row.RecalledAt = &t
			}
			batch = append(batch, row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("遍历 messages 失败: %w", err)
		}
		_ = rows.Close()
		if len(batch) == 0 {
			return nil
		}
		if err := fn(batch); err != nil {
			return err
		}
		lastID = batch[len(batch)-1].ID
		if len(batch) < batchSize {
			return nil
		}
	}
}

// LoadMessages 读取全部消息。
func (s *PGSource) LoadMessages(ctx context.Context) ([]MessageRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, conversation_id, sender_id, seq, COALESCE(type, ''), COALESCE(content, ''),
		       media_url, media_meta, read_at, recalled_at, created_at
		FROM messages
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询 messages 失败: %w", err)
	}
	defer rows.Close()

	var out []MessageRow
	for rows.Next() {
		var row MessageRow
		var mediaURL sql.NullString
		var mediaMeta []byte
		var readAt, recalledAt sql.NullTime
		if err := rows.Scan(
			&row.ID, &row.ConversationID, &row.SenderID, &row.Seq, &row.Type, &row.Content,
			&mediaURL, &mediaMeta, &readAt, &recalledAt, &row.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("扫描 messages 行失败: %w", err)
		}
		row.MediaURL = mediaURL.String
		if len(mediaMeta) > 0 {
			row.MediaMeta = json.RawMessage(mediaMeta)
		}
		if readAt.Valid {
			t := readAt.Time
			row.ReadAt = &t
		}
		if recalledAt.Valid {
			t := recalledAt.Time
			row.RecalledAt = &t
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 messages 失败: %w", err)
	}
	return out, nil
}

// LoadBlocks 读取全部拉黑关系。
func (s *PGSource) LoadBlocks(ctx context.Context) ([]BlockRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, blocker_id, blocked_id, created_at
		FROM blocks
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询 blocks 失败: %w", err)
	}
	defer rows.Close()

	var out []BlockRow
	for rows.Next() {
		var row BlockRow
		if err := rows.Scan(&row.ID, &row.BlockerID, &row.BlockedID, &row.CreatedAt); err != nil {
			return nil, fmt.Errorf("扫描 blocks 行失败: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 blocks 失败: %w", err)
	}
	return out, nil
}

// RedisMuteSource 从 Redis 的 mute:user:* 键读取剩余 TTL 作为禁言时长。
type RedisMuteSource struct {
	Client *redis.Client
	Prefix string
}

// LoadMutes 扫描 mute:user:*，TTL<=0 的键跳过。
func (s *RedisMuteSource) LoadMutes(ctx context.Context, now time.Time) ([]MuteRow, error) {
	if s == nil || s.Client == nil {
		return nil, nil
	}
	prefix := s.Prefix
	if prefix == "" {
		prefix = "mute:user:"
	}
	var out []MuteRow
	var cursor uint64
	for {
		keys, next, err := s.Client.Scan(ctx, cursor, prefix+"*", 100).Result()
		if err != nil {
			return nil, fmt.Errorf("扫描 Redis 禁言键失败: %w", err)
		}
		for _, key := range keys {
			ttl, err := s.Client.TTL(ctx, key).Result()
			if err != nil {
				return nil, fmt.Errorf("读取 Redis 键 %s 的 TTL 失败: %w", key, err)
			}
			if ttl <= 0 {
				// 无过期时间（-1）或键已不存在（-2）均跳过。
				continue
			}
			uid := strings.TrimPrefix(key, prefix)
			if uid == "" {
				continue
			}
			out = append(out, MuteRow{
				UID:        uid,
				MutedUntil: now.Add(ttl).UTC(),
				Reason:     "migrated",
			})
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}
