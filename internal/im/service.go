package im

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

var validClientMessageTypes = map[string]bool{
	imapi.MessageTypeText:  true,
	imapi.MessageTypeImage: true,
	imapi.MessageTypeVoice: true,
	imapi.MessageTypeVideo: true,
	imapi.MessageTypeNote:  true,
}

var validSystemMessageTypes = map[string]bool{
	imapi.MessageTypeText:   true,
	imapi.MessageTypeImage:  true,
	imapi.MessageTypeVoice:  true,
	imapi.MessageTypeVideo:  true,
	imapi.MessageTypeNote:   true,
	imapi.MessageTypeSystem: true,
}

// Service 承载 IM 全部业务逻辑。
type Service struct {
	store    *Store
	hub      *Hub
	auth     *Auth
	rateCfg  *RateLimitStore
	limiter  *RateLimiter
	now      func() time.Time
	location *time.Location
	metrics  *Metrics

	adminCacheMu sync.Mutex
	adminCache   map[string]adminOverviewCache

	onlineCacheMu sync.Mutex
	onlineCache   map[string]adminOnlineCache
}

// NewService 创建业务服务。
func NewService(store *Store, hub *Hub, auth *Auth, rateCfg *RateLimitStore, limiter *RateLimiter) *Service {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.UTC
	}
	return &Service{
		store:       store,
		hub:         hub,
		auth:        auth,
		rateCfg:     rateCfg,
		limiter:     limiter,
		now:         func() time.Time { return time.Now().UTC() },
		location:    loc,
		adminCache:  make(map[string]adminOverviewCache),
		onlineCache: make(map[string]adminOnlineCache),
	}
}

// SetLocation 设置监控统计使用的时区。
func (s *Service) SetLocation(loc *time.Location) {
	if loc != nil {
		s.location = loc
	}
}

// SetMetrics 注入监控指标收集器。
func (s *Service) SetMetrics(m *Metrics) { s.metrics = m }

// UpsertUser 同步用户资料；用户状态变为非 active 时立即断开其在线连接。
func (s *Service) UpsertUser(ctx context.Context, appID, uid string, p imapi.UserProfile) (*User, error) {
	user, err := s.store.UpsertUser(ctx, appID, uid, p)
	if err != nil {
		return nil, err
	}
	if user.Status != "" && user.Status != "active" && s.hub != nil {
		s.hub.DisconnectUser(appID, uid)
	}
	return user, nil
}

// IssueToken 为用户签发客户端 token（携带当前 token_version）。
func (s *Service) IssueToken(ctx context.Context, appID, uid string) (*imapi.TokenResponse, error) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil, badRequest("用户ID无效")
	}
	if err := s.store.EnsureUser(ctx, appID, uid); err != nil {
		return nil, err
	}
	user, err := s.store.GetUser(ctx, appID, uid)
	if err != nil {
		return nil, err
	}
	token, exp, err := s.auth.IssueToken(appID, uid, user.TokenVersion)
	if err != nil {
		return nil, err
	}
	return &imapi.TokenResponse{Token: token, ExpiresAt: formatTime(exp)}, nil
}

// ForceLogout 吊销用户已签发的全部 token 并断开其在线连接。
func (s *Service) ForceLogout(ctx context.Context, appID, uid string) error {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return badRequest("用户ID无效")
	}
	if _, err := s.store.RevokeUserTokens(ctx, appID, uid); err != nil {
		return err
	}
	if s.hub != nil {
		s.hub.DisconnectUser(appID, uid)
	}
	return nil
}

// ListConversations 返回用户的全部会话列表（内部/兼容用途）。
func (s *Service) ListConversations(ctx context.Context, appID, uid string) ([]*imapi.ConvResp, error) {
	convs, err := s.store.FindConversations(ctx, appID, uid)
	if err != nil {
		return nil, err
	}
	return s.buildConvResps(ctx, appID, uid, convs)
}

// ListConversationsPage 分页返回用户的会话列表，并批量查询用户资料与在线状态。
func (s *Service) ListConversationsPage(ctx context.Context, appID, uid string, limit, offset int) ([]*imapi.ConvResp, error) {
	convs, err := s.store.FindConversationsPage(ctx, appID, uid, limit, offset)
	if err != nil {
		return nil, err
	}
	return s.buildConvResps(ctx, appID, uid, convs)
}

func (s *Service) buildConvResps(ctx context.Context, appID, uid string, convs []*Conversation) ([]*imapi.ConvResp, error) {
	peerSet := make(map[string]bool, len(convs))
	peers := make([]string, 0, len(convs))
	for _, c := range convs {
		if c.IsGroup() {
			continue
		}
		p := c.Peer(uid)
		if p == "" || peerSet[p] {
			continue
		}
		peerSet[p] = true
		peers = append(peers, p)
	}
	users, err := s.store.GetUsers(ctx, appID, peers)
	if err != nil {
		return nil, err
	}
	var online map[string]bool
	if s.hub != nil && len(peers) > 0 {
		online = s.hub.OnlineStatus(appID, peers)
	}
	out := make([]*imapi.ConvResp, 0, len(convs))
	for _, c := range convs {
		out = append(out, s.toConvRespWithOnline(c, uid, users, online))
	}
	return out, nil
}

// UnreadConversations 仅查询存在未读消息的会话（用于 WS 建连同步帧）。
func (s *Service) UnreadConversations(ctx context.Context, appID, uid string) ([]*imapi.ConvResp, error) {
	convs, err := s.store.FindUnreadConversations(ctx, appID, uid, 500)
	if err != nil {
		return nil, err
	}
	return s.buildConvResps(ctx, appID, uid, convs)
}

// SyncFrame 生成连接建立时的本地未读会话同步帧。
func (s *Service) SyncFrame(ctx context.Context, appID, uid string) ([]byte, error) {
	convs, err := s.UnreadConversations(ctx, appID, uid)
	if err != nil {
		return nil, err
	}
	if convs == nil {
		convs = make([]*imapi.ConvResp, 0)
	}
	return imapi.MarshalFrame(imapi.WSTypeSync, imapi.SyncPayload{
		UnreadConversations:     convs,
		UnreadConversationCount: len(convs),
	})
}

func (s *Service) toConvResp(c *Conversation, uid string, users map[string]*User) *imapi.ConvResp {
	return s.toConvRespWithOnline(c, uid, users, nil)
}

func (s *Service) toConvRespWithOnline(c *Conversation, uid string, users map[string]*User, online map[string]bool) *imapi.ConvResp {
	resp := &imapi.ConvResp{
		ID:            c.ID,
		Type:          c.TypeOrDefault(),
		LastMessage:   c.LastMessage,
		LastMessageAt: formatTimePtr(c.LastMessageAt),
		UnreadCount:   c.UnreadFor(uid),
		MemberCount:   2,
	}
	if c.IsGroup() {
		// 群聊：用群名称/头像填充 peer_* 字段，兼容只读取 peer_name 的旧客户端。
		resp.PeerID = ""
		resp.Name = c.Name
		resp.Avatar = c.Avatar
		resp.PeerName = c.Name
		resp.PeerAvatar = c.Avatar
		resp.OwnerUID = imapi.FlexUID(c.OwnerUID)
		resp.MemberCount = len(c.Members)
		return resp
	}
	peer := c.Peer(uid)
	resp.PeerID = imapi.FlexUID(peer)
	if u := users[peer]; u != nil {
		resp.PeerName = u.Nickname
		resp.PeerAvatar = u.Avatar
	}
	if online != nil {
		resp.Online = online[peer]
	} else if s.hub != nil {
		resp.Online = s.hub.IsOnline(c.AppID, peer)
	}
	return resp
}

// EnterConversation 进入或创建与 peer 的会话。
func (s *Service) EnterConversation(ctx context.Context, appID, uid, peer string) (*imapi.ConvResp, error) {
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return nil, badRequest("接收方无效")
	}
	if peer == uid {
		return nil, badRequest("不能创建自聊会话")
	}
	if peer == "system" {
		if err := s.store.EnsureUser(ctx, appID, "system"); err != nil {
			return nil, err
		}
	} else if _, err := s.store.GetUser(ctx, appID, peer); err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, badRequest("接收方不存在")
		}
		return nil, err
	}
	conv, err := s.store.GetOrCreateConversation(ctx, appID, uid, peer)
	if err != nil {
		return nil, err
	}
	users, err := s.store.GetUsers(ctx, appID, []string{peer})
	if err != nil {
		return nil, err
	}
	return s.toConvResp(conv, uid, users), nil
}

func (s *Service) loadParticipantConversation(ctx context.Context, appID string, convID int64, uid string) (*Conversation, error) {
	if convID <= 0 {
		return nil, forbidden("无权访问")
	}
	conv, err := s.store.FindConversationByID(ctx, appID, convID)
	if err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return nil, forbidden("无权访问")
		}
		return nil, err
	}
	if !conv.IsParticipant(uid) {
		return nil, forbidden("无权访问")
	}
	return conv, nil
}

// GetMessages 分页查询会话消息。
func (s *Service) GetMessages(ctx context.Context, appID string, convID int64, uid string, cursor int64, pageSize int) (*imapi.MsgListResp, error) {
	if _, err := s.loadParticipantConversation(ctx, appID, convID, uid); err != nil {
		return nil, err
	}
	if cursor < 0 {
		cursor = 0
	}
	pageSize = normalizePageSize(pageSize, 50, 100)
	msgs, hasMore, err := s.store.GetMessages(ctx, appID, convID, cursor, pageSize)
	if err != nil {
		return nil, err
	}
	resp := toMsgListResp(msgs, hasMore)
	s.enrichMsgListResp(ctx, appID, resp)
	return resp, nil
}

// SearchMessages 会话内搜索消息。
func (s *Service) SearchMessages(ctx context.Context, appID string, convID int64, uid, query string, cursor int64, pageSize int) (*imapi.MsgListResp, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, badRequest("搜索关键词不能为空")
	}
	if _, err := s.loadParticipantConversation(ctx, appID, convID, uid); err != nil {
		return nil, err
	}
	if cursor < 0 {
		cursor = 0
	}
	pageSize = normalizePageSize(pageSize, 20, 100)
	msgs, hasMore, err := s.store.SearchMessages(ctx, appID, convID, query, cursor, pageSize)
	if err != nil {
		return nil, err
	}
	resp := toMsgListResp(msgs, hasMore)
	s.enrichMsgListResp(ctx, appID, resp)
	return resp, nil
}

// enrichMsgListResp 为历史消息补充发送者昵称与头像，供群聊等场景展示。
func (s *Service) enrichMsgListResp(ctx context.Context, appID string, resp *imapi.MsgListResp) {
	if resp == nil || len(resp.Messages) == 0 {
		return
	}
	seen := make(map[string]bool, len(resp.Messages))
	uids := make([]string, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		uid := string(m.SenderID)
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		uids = append(uids, uid)
	}
	users, err := s.store.GetUsers(ctx, appID, uids)
	if err != nil {
		slog.Warn("enrich message sender info failed", "app_id", appID, "error", err)
		return
	}
	for _, m := range resp.Messages {
		uid := string(m.SenderID)
		if u, ok := users[uid]; ok && u != nil {
			m.SenderName = u.Nickname
			m.SenderAvatar = u.Avatar
		} else if uid == "system" {
			m.SenderName = "系统"
		}
	}
}

func normalizePageSize(size, def, max int) int {
	if size <= 0 {
		return def
	}
	if size > max {
		return max
	}
	return size
}

func toMsgListResp(msgs []*Message, hasMore bool) *imapi.MsgListResp {
	list := make([]*imapi.MsgResp, 0, len(msgs))
	var nextCursor int64
	for _, m := range msgs {
		list = append(list, toMsgResp(m))
		nextCursor = m.Seq
	}
	return &imapi.MsgListResp{Messages: list, NextCursor: nextCursor, HasMore: hasMore}
}

func toMsgResp(m *Message) *imapi.MsgResp {
	content := m.Content
	mediaURL := m.MediaURL
	mediaMeta := m.MediaMeta
	var recalledAt string
	if m.RecalledAt != nil {
		content = "[此消息已被撤回]"
		mediaURL = ""
		mediaMeta = nil
		recalledAt = formatTime(*m.RecalledAt)
	} else if mediaMeta == nil {
		mediaMeta = map[string]any{}
	}
	return &imapi.MsgResp{
		ID:             m.ID,
		ConversationID: m.ConversationID,
		SenderID:       imapi.FlexUID(m.SenderUID),
		Seq:            m.Seq,
		Type:           m.Type,
		Content:        content,
		MediaURL:       mediaURL,
		MediaMeta:      mediaMeta,
		RecalledAt:     recalledAt,
		ReadAt:         formatTimePtr(m.ReadAt),
		CreatedAt:      formatTime(m.CreatedAt),
	}
}

const (
	maxTextContentRunes = 4096
	maxMediaURLLen      = 2048
	maxMediaMetaBytes   = 4096
	maxClientMsgIDLen   = 128
)

// SendInput 是客户端发送消息的输入。
type SendInput struct {
	AppID          string
	FromUID        string
	ReceiverUID    string
	ConversationID int64
	MessageType    string
	Content        string
	MediaURL       string
	MediaMeta      map[string]any
	ClientMsgID    string
	Ack            bool
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r == 0 || r == 0x7f || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			return true
		}
	}
	return false
}

// validateMessagePayload 校验消息内容/媒体地址/媒体元数据/客户端消息 ID 的长度与合法性。
// 消息内容按原文存储，不做 HTML 剥离；展示端负责转义。
func validateMessagePayload(msgType, content, mediaURL string, mediaMeta map[string]any, clientMsgID string) error {
	if len(clientMsgID) > maxClientMsgIDLen || hasControlChars(clientMsgID) {
		return badRequest("client_msg_id 无效")
	}
	if hasControlChars(content) {
		return badRequest("消息内容包含非法字符")
	}
	if utf8.RuneCountInString(content) > maxTextContentRunes {
		return badRequest("消息内容过长")
	}
	if msgType == imapi.MessageTypeText {
		if strings.TrimSpace(content) == "" {
			return badRequest("消息内容不能为空")
		}
	} else if strings.TrimSpace(content) == "" && strings.TrimSpace(mediaURL) == "" {
		return badRequest("消息内容不能为空")
	}
	mediaURL = strings.TrimSpace(mediaURL)
	if len(mediaURL) > maxMediaURLLen || hasControlChars(mediaURL) {
		return badRequest("媒体地址无效")
	}
	if mediaURL != "" {
		lower := strings.ToLower(mediaURL)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "/") {
			return badRequest("媒体地址无效")
		}
	}
	if len(mediaMeta) > 0 {
		raw, err := json.Marshal(mediaMeta)
		if err != nil {
			return badRequest("媒体元数据无效")
		}
		if len(raw) > maxMediaMetaBytes {
			return badRequest("媒体元数据过大")
		}
	}
	return nil
}

// SendMessage 校验限流/禁言/拉黑后发送消息并投递 WS 帧。
// 单聊需要 receiver_id 且与对端一致；群聊通过 conversation_id 发送，receiver_id 可留空，跳过拉黑校验。
func (s *Service) SendMessage(ctx context.Context, in SendInput) (*imapi.SendMessageResult, error) {
	if !validClientMessageTypes[in.MessageType] {
		return nil, badRequest("不支持的消息类型")
	}
	in.ClientMsgID = strings.TrimSpace(in.ClientMsgID)
	in.MediaURL = strings.TrimSpace(in.MediaURL)
	if err := validateMessagePayload(in.MessageType, in.Content, in.MediaURL, in.MediaMeta, in.ClientMsgID); err != nil {
		if s.metrics != nil {
			s.metrics.messageSendFailure()
		}
		return nil, err
	}
	// 客户端幂等重试：已存在相同 client_msg_id 时直接返回原结果，不重复计未读/限流/投递。
	if in.ClientMsgID != "" {
		existing, err := s.store.FindMessageByClientMsgID(ctx, in.AppID, in.FromUID, in.ClientMsgID)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return &imapi.SendMessageResult{
				MessageID:      existing.ID,
				ConversationID: existing.ConversationID,
				Seq:            existing.Seq,
				CreatedAt:      formatTime(existing.CreatedAt),
				ClientMsgID:    existing.ClientMsgID,
			}, nil
		}
	}
	receiver := strings.TrimSpace(in.ReceiverUID)
	convID := in.ConversationID
	var conv *Conversation
	if convID > 0 {
		loaded, err := s.loadParticipantConversation(ctx, in.AppID, convID, in.FromUID)
		if err != nil {
			return nil, err
		}
		conv = loaded
	}
	isGroup := conv != nil && conv.IsGroup()
	if !isGroup {
		if receiver == "" {
			return nil, badRequest("接收方无效")
		}
		if receiver == in.FromUID {
			return nil, badRequest("不能给自己发送消息")
		}
		if conv != nil && conv.Peer(in.FromUID) != receiver {
			return nil, forbidden("无权访问")
		}
		if receiver == "system" {
			if err := s.store.EnsureUser(ctx, in.AppID, "system"); err != nil {
				return nil, err
			}
		} else if _, err := s.store.GetUser(ctx, in.AppID, receiver); err != nil {
			if errors.Is(err, ErrUserNotFound) {
				return nil, badRequest("接收方不存在")
			}
			return nil, err
		}
	} else {
		receiver = ""
	}

	cfg, err := s.rateCfg.Get(ctx, in.AppID)
	if err != nil {
		return nil, err
	}
	if allowed, msg := s.limiter.Allow(ctx, in.AppID, in.FromUID, cfg); !allowed {
		if s.metrics != nil {
			s.metrics.rateLimitHit()
			s.metrics.messageSendFailure()
		}
		return nil, &ErrRateLimit{Msg: msg}
	}

	muted, err := s.store.IsMuted(ctx, in.AppID, in.FromUID)
	if err != nil {
		return nil, err
	}
	if muted {
		return nil, forbidden("账号已被禁言")
	}
	if !isGroup {
		blockedByReceiver, err := s.store.IsBlocked(ctx, in.AppID, receiver, in.FromUID)
		if err != nil {
			return nil, err
		}
		if blockedByReceiver {
			return nil, forbidden("无法发送消息，对方已将你拉黑")
		}
		blockedBySelf, err := s.store.IsBlocked(ctx, in.AppID, in.FromUID, receiver)
		if err != nil {
			return nil, err
		}
		if blockedBySelf {
			return nil, forbidden("你已拉黑此用户，无法发送消息")
		}
	}

	if conv == nil {
		created, err := s.store.GetOrCreateConversation(ctx, in.AppID, in.FromUID, receiver)
		if err != nil {
			return nil, err
		}
		convID = created.ID
	}

	mediaMeta := in.MediaMeta
	if mediaMeta == nil {
		mediaMeta = map[string]any{}
	}
	now := s.now()
	msg, conv, created, err := s.store.sendMessage(ctx, SendMessageInput{
		AppID:          in.AppID,
		ConversationID: convID,
		FromUID:        in.FromUID,
		ToUID:          receiver,
		Type:           in.MessageType,
		Content:        in.Content,
		MediaURL:       in.MediaURL,
		MediaMeta:      mediaMeta,
		ClientMsgID:    in.ClientMsgID,
		Now:            now,
	})
	if err != nil {
		if s.metrics != nil {
			s.metrics.messageSendFailure()
		}
		return nil, err
	}
	if created {
		if s.metrics != nil {
			s.metrics.messageSent()
		}
		if conv == nil {
			conv, _ = s.store.FindConversationByID(ctx, in.AppID, msg.ConversationID)
		}
		s.deliverMessage(ctx, in.AppID, msg, conv)
	}
	if in.Ack && created {
		ack, err := imapi.MarshalFrame(imapi.WSTypeAck, imapi.AckPayload{
			MessageID:      msg.ID,
			ConversationID: msg.ConversationID,
			Seq:            msg.Seq,
			CreatedAt:      formatTime(msg.CreatedAt),
			ClientMsgID:    in.ClientMsgID,
		})
		if err == nil && s.hub != nil {
			s.hub.SendToUser(in.AppID, in.FromUID, ack)
		}
	}
	return &imapi.SendMessageResult{
		MessageID:      msg.ID,
		ConversationID: msg.ConversationID,
		Seq:            msg.Seq,
		CreatedAt:      formatTime(msg.CreatedAt),
		ClientMsgID:    msg.ClientMsgID,
	}, nil
}

func (s *Service) deliverMessage(ctx context.Context, appID string, msg *Message, conv *Conversation) {
	if msg == nil || conv == nil || s.hub == nil {
		return
	}
	recipients := conv.Recipients(msg.SenderUID)
	if len(recipients) == 0 {
		return
	}
	senderName, senderAvatar := "", ""
	if u, err := s.store.GetUser(ctx, appID, msg.SenderUID); err == nil && u != nil {
		senderName = u.Nickname
		senderAvatar = u.Avatar
	} else if msg.SenderUID == "system" {
		senderName = "系统"
	}
	out := imapi.OutgoingMessage{
		ID:             msg.ID,
		ConversationID: msg.ConversationID,
		SenderID:       imapi.FlexUID(msg.SenderUID),
		SenderName:     senderName,
		SenderAvatar:   senderAvatar,
		Seq:            msg.Seq,
		Type:           msg.Type,
		MessageType:    msg.Type,
		Content:        msg.Content,
		MediaURL:       msg.MediaURL,
		MediaMeta:      msg.MediaMeta,
		CreatedAt:      formatTime(msg.CreatedAt),
	}
	if out.MediaMeta == nil {
		out.MediaMeta = map[string]any{}
	}
	if msg.RecalledAt != nil {
		out.RecalledAt = formatTime(*msg.RecalledAt)
	}
	if msg.ReadAt != nil {
		out.ReadAt = formatTime(*msg.ReadAt)
	}
	frame, err := imapi.MarshalFrame(imapi.WSTypeMessage, out)
	if err != nil {
		slog.Warn("marshal ws message frame failed", "error", err)
		return
	}
	for _, toUID := range recipients {
		s.hub.SendToUser(appID, toUID, frame)
	}
}

// SendSystem 发送系统消息：跳过限流、禁言、拉黑，支持幂等键。
func (s *Service) SendSystem(ctx context.Context, appID string, req imapi.SystemMessageRequest, idempotencyKey string) (*imapi.SendMessageResult, error) {
	from := strings.TrimSpace(req.FromUID)
	if from == "" {
		from = "system"
	}
	to := strings.TrimSpace(req.ToUID)
	if to == "" {
		return nil, badRequest("接收方无效")
	}
	if from == to {
		return nil, badRequest("不能给自己发送消息")
	}
	msgType := strings.TrimSpace(req.Type)
	if msgType == "" {
		msgType = imapi.MessageTypeText
	}
	if !validSystemMessageTypes[msgType] {
		return nil, badRequest("不支持的消息类型")
	}
	if err := validateMessagePayload(msgType, req.Content, req.MediaURL, req.MediaMeta, ""); err != nil {
		return nil, err
	}
	// 保证系统消息双方用户文档存在，避免会话对端/发送者资料缺失。
	if err := s.store.EnsureUser(ctx, appID, from); err != nil {
		return nil, err
	}
	if err := s.store.EnsureUser(ctx, appID, to); err != nil {
		return nil, err
	}
	mediaMeta := req.MediaMeta
	if mediaMeta == nil {
		mediaMeta = map[string]any{}
	}
	key := strings.TrimSpace(idempotencyKey)
	if key != "" {
		existing, err := s.store.FindMessageByIdempotencyKey(ctx, appID, key)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return &imapi.SendMessageResult{
				MessageID:      existing.ID,
				ConversationID: existing.ConversationID,
				Seq:            existing.Seq,
				CreatedAt:      formatTime(existing.CreatedAt),
			}, nil
		}
	}
	conv, err := s.store.GetOrCreateConversation(ctx, appID, from, to)
	if err != nil {
		return nil, err
	}
	msg, convAfter, created, err := s.store.sendMessage(ctx, SendMessageInput{
		AppID:          appID,
		ConversationID: conv.ID,
		FromUID:        from,
		ToUID:          to,
		Type:           msgType,
		Content:        req.Content,
		MediaURL:       strings.TrimSpace(req.MediaURL),
		MediaMeta:      mediaMeta,
		IdempotencyKey: key,
		Now:            s.now(),
	})
	if err != nil {
		return nil, err
	}
	if created {
		if s.metrics != nil {
			s.metrics.messageSent()
		}
		if convAfter == nil {
			convAfter = conv
		}
		s.deliverMessage(ctx, appID, msg, convAfter)
	}
	return &imapi.SendMessageResult{
		MessageID:      msg.ID,
		ConversationID: msg.ConversationID,
		Seq:            msg.Seq,
		CreatedAt:      formatTime(msg.CreatedAt),
	}, nil
}

// Push 向用户在线连接推送任意 WS 负载（notif 帧）。
func (s *Service) Push(ctx context.Context, appID, uid string, payload json.RawMessage) (bool, error) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return false, badRequest("用户ID无效")
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if !json.Valid(payload) {
		return false, badRequest("payload 不是合法 JSON")
	}
	frame, err := imapi.MarshalFrame(imapi.WSTypeNotif, payload)
	if err != nil {
		return false, err
	}
	if s.hub == nil {
		return false, nil
	}
	return s.hub.SendToUser(appID, uid, frame), nil
}

// SetBlock 同步拉黑关系。
func (s *Service) SetBlock(ctx context.Context, appID, blocker, blocked string) error {
	if strings.TrimSpace(blocker) == "" || strings.TrimSpace(blocked) == "" {
		return badRequest("用户ID无效")
	}
	if blocker == blocked {
		return badRequest("不能拉黑自己")
	}
	return s.store.SetBlock(ctx, appID, blocker, blocked)
}

// DeleteBlock 同步取消拉黑。
func (s *Service) DeleteBlock(ctx context.Context, appID, blocker, blocked string) error {
	if strings.TrimSpace(blocker) == "" || strings.TrimSpace(blocked) == "" {
		return badRequest("用户ID无效")
	}
	return s.store.DeleteBlock(ctx, appID, blocker, blocked)
}

// SetMute 同步禁言。
func (s *Service) SetMute(ctx context.Context, appID, uid string, req imapi.MuteRequest) error {
	if strings.TrimSpace(uid) == "" {
		return badRequest("用户ID无效")
	}
	raw := strings.TrimSpace(req.MutedUntil)
	if raw == "" {
		return badRequest("muted_until 不能为空")
	}
	until, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return badRequest("muted_until 格式无效")
	}
	return s.store.SetMute(ctx, appID, uid, until, req.Reason)
}

// DeleteMute 解除禁言。
func (s *Service) DeleteMute(ctx context.Context, appID, uid string) error {
	if strings.TrimSpace(uid) == "" {
		return badRequest("用户ID无效")
	}
	return s.store.DeleteMute(ctx, appID, uid)
}

// GetRateLimitConfig 读取聊天限流配置。
func (s *Service) GetRateLimitConfig(ctx context.Context, appID string) (imapi.RateLimitConfig, error) {
	return s.rateCfg.Get(ctx, appID)
}

// UpdateRateLimitConfig 更新聊天限流配置。
func (s *Service) UpdateRateLimitConfig(ctx context.Context, appID string, cfg imapi.RateLimitConfig) error {
	if cfg.PerMinute < 0 || cfg.PerDay < 0 {
		return badRequest("限流配置不能为负数")
	}
	return s.rateCfg.Update(ctx, appID, cfg)
}

// PullEvents 按游标拉取事件。
func (s *Service) PullEvents(ctx context.Context, appID string, after int64, limit int) (*imapi.EventsResponse, error) {
	if after < 0 {
		after = 0
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	docs, hasMore, err := s.store.ListEvents(ctx, appID, after, limit)
	if err != nil {
		return nil, err
	}
	events := make([]imapi.Event, 0, len(docs))
	next := after
	for _, d := range docs {
		payload := d.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		events = append(events, imapi.Event{
			ID:        d.ID,
			Type:      d.Type,
			Payload:   payload,
			CreatedAt: formatTime(d.CreatedAt),
		})
		next = d.ID
	}
	return &imapi.EventsResponse{Events: events, NextCursor: next, HasMore: hasMore}, nil
}

// MarkRead 标记会话已读并向对端推送 read_sync。
func (s *Service) MarkRead(ctx context.Context, appID string, convID int64, uid string) error {
	if convID <= 0 {
		return badRequest("会话ID无效")
	}
	lastRead, conv, err := s.store.MarkRead(ctx, appID, convID, uid)
	if err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return forbidden("无权访问")
		}
		return err
	}
	if conv != nil && lastRead > 0 && s.hub != nil {
		frame, err := imapi.MarshalFrame(imapi.WSTypeReadSync, imapi.ReadSyncPayload{
			ConversationID: convID,
			ReaderID:       imapi.FlexUID(uid),
			LastReadSeq:    lastRead,
		})
		if err == nil {
			for _, target := range conv.Recipients(uid) {
				s.hub.SendToUser(appID, target, frame)
			}
		}
	}
	return nil
}

// RecallMessage 撤回消息并向对端推送 recall。
func (s *Service) RecallMessage(ctx context.Context, appID string, convID, msgID int64, uid string) error {
	if convID <= 0 || msgID <= 0 {
		return badRequest("参数无效")
	}
	_, conv, err := s.store.RecallMessage(ctx, appID, convID, msgID, uid)
	if err != nil {
		return err
	}
	if conv != nil && s.hub != nil {
		frame, err := imapi.MarshalFrame(imapi.WSTypeRecall, imapi.RecallPayload{
			MessageID:      msgID,
			ConversationID: convID,
		})
		if err == nil {
			for _, target := range conv.Recipients(uid) {
				s.hub.SendToUser(appID, target, frame)
			}
		}
	}
	return nil
}

// HandleWSMessage 处理客户端 WS 入站消息。
func (s *Service) HandleWSMessage(ctx context.Context, appID, uid string, msg *imapi.WSMessage) {
	if msg == nil {
		s.sendError(appID, uid, "消息格式错误")
		return
	}
	switch msg.Type {
	case imapi.WSTypeMessage:
		var payload imapi.WSMessagePayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			s.sendError(appID, uid, "消息格式错误")
			return
		}
		_, err := s.SendMessage(ctx, SendInput{
			AppID:          appID,
			FromUID:        uid,
			ReceiverUID:    string(payload.ReceiverID),
			ConversationID: payload.ConversationID,
			MessageType:    payload.MessageType,
			Content:        payload.Content,
			MediaURL:       payload.MediaURL,
			MediaMeta:      payload.MediaMeta,
			ClientMsgID:    payload.ClientMsgID,
			Ack:            true,
		})
		if err != nil {
			var rl *ErrRateLimit
			if errors.As(err, &rl) {
				s.sendFrame(appID, uid, imapi.WSTypeRateLimit, imapi.ErrorPayload{Message: rl.Msg})
				return
			}
			s.sendError(appID, uid, wsErrMessage(err))
		}
	case imapi.WSTypeRead:
		var payload imapi.WSReadPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.ConversationID <= 0 {
			s.sendError(appID, uid, "会话ID无效")
			return
		}
		if err := s.MarkRead(ctx, appID, payload.ConversationID, uid); err != nil {
			s.sendError(appID, uid, wsErrMessage(err))
		}
	case imapi.WSTypeTyping:
		var payload imapi.WSTypingPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.ConversationID <= 0 {
			s.sendError(appID, uid, "会话ID无效")
			return
		}
		conv, err := s.store.FindConversationByID(ctx, appID, payload.ConversationID)
		if err != nil || !conv.IsParticipant(uid) {
			s.sendError(appID, uid, "无权访问")
			return
		}
		for _, target := range conv.Recipients(uid) {
			s.sendFrame(appID, target, imapi.WSTypeTyping, imapi.TypingPayload{
				ConversationID: payload.ConversationID,
				SenderID:       imapi.FlexUID(uid),
			})
		}
	case imapi.WSTypeRecall:
		var payload imapi.WSRecallPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.ConversationID <= 0 || payload.MessageID <= 0 {
			s.sendError(appID, uid, "撤回参数无效")
			return
		}
		if err := s.RecallMessage(ctx, appID, payload.ConversationID, payload.MessageID, uid); err != nil {
			s.sendError(appID, uid, wsErrMessage(err))
		}
	case imapi.WSTypePing:
		s.sendFrame(appID, uid, imapi.WSTypePong, json.RawMessage(`{}`))
	default:
		s.sendError(appID, uid, "不支持的消息类型")
	}
}

func wsErrMessage(err error) string {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae.Msg
	}
	var rl *ErrRateLimit
	if errors.As(err, &rl) {
		return rl.Msg
	}
	slog.Error("im ws handler internal error", "error", err)
	return "服务器内部错误"
}

func (s *Service) sendError(appID, uid, message string) {
	s.sendFrame(appID, uid, imapi.WSTypeError, imapi.ErrorPayload{Message: message})
}

func (s *Service) sendFrame(appID, uid, frameType string, payload any) {
	if s.hub == nil {
		return
	}
	frame, err := imapi.MarshalFrame(frameType, payload)
	if err != nil {
		return
	}
	s.hub.SendToUser(appID, uid, frame)
}
