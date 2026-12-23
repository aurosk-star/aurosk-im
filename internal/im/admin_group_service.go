package im

import (
	"context"
	"errors"
	"strings"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

// AdminGroupItem 是管理端群聊列表项。
type AdminGroupItem struct {
	ID            int64  `json:"id"`
	AppID         string `json:"app_id"`
	Name          string `json:"name"`
	Avatar        string `json:"avatar"`
	OwnerUID      string `json:"owner_uid"`
	OwnerName     string `json:"owner_name"`
	MemberCount   int    `json:"member_count"`
	LastMessage   string `json:"last_message"`
	LastMessageAt string `json:"last_message_at"`
	LastSeq       int64  `json:"last_seq"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// AdminGroupMember 是管理端群成员信息。
type AdminGroupMember struct {
	UID         string `json:"uid"`
	Nickname    string `json:"nickname"`
	Avatar      string `json:"avatar"`
	Role        string `json:"role"`
	Unread      int    `json:"unread"`
	LastReadSeq int64  `json:"last_read_seq"`
	JoinedAt    string `json:"joined_at"`
}

// AdminGroupDetail 是管理端群聊详情。
type AdminGroupDetail struct {
	AdminGroupItem
	Members []AdminGroupMember `json:"members"`
}

// AdminGroups 分页查询群聊（管理端）。
func (s *Service) AdminGroups(ctx context.Context, appID, query string, limit, offset int) ([]AdminGroupItem, int64, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	convs, total, err := s.store.FindGroupsAdmin(ctx, appID, query, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	ownerSet := make(map[string]bool, len(convs))
	owners := make([]string, 0, len(convs))
	for _, c := range convs {
		if c.OwnerUID != "" && !ownerSet[c.OwnerUID] {
			ownerSet[c.OwnerUID] = true
			owners = append(owners, c.OwnerUID)
		}
	}
	users, err := s.store.GetUsers(ctx, appID, owners)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AdminGroupItem, 0, len(convs))
	for _, c := range convs {
		item := buildAdminGroupItem(c)
		if u := users[c.OwnerUID]; u != nil {
			item.OwnerName = u.Nickname
		}
		items = append(items, item)
	}
	return items, total, nil
}

// AdminGroupDetail 返回群聊详情与成员列表。
func (s *Service) AdminGroupDetail(ctx context.Context, appID string, convID int64) (*AdminGroupDetail, error) {
	conv, err := s.loadAdminGroup(ctx, appID, convID)
	if err != nil {
		return nil, err
	}
	return s.buildAdminGroupDetail(ctx, appID, conv)
}

// AdminUpdateGroup 管理端更新群名称/头像。
func (s *Service) AdminUpdateGroup(ctx context.Context, appID string, convID int64, req imapi.UpdateGroupRequest) (*AdminGroupDetail, error) {
	if _, err := s.loadAdminGroup(ctx, appID, convID); err != nil {
		return nil, err
	}
	namePtr, avatarPtr, err := validateGroupUpdate(req)
	if err != nil {
		return nil, err
	}
	updated, err := s.store.UpdateGroupInfo(ctx, appID, convID, namePtr, avatarPtr)
	if err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return nil, notFound("群聊不存在")
		}
		return nil, err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupUpdated, map[string]any{
		"group_id":     updated.ID,
		"name":         updated.Name,
		"avatar":       updated.Avatar,
		"operator_uid": "admin",
		"updated_at":   formatTime(now),
	}, now); err != nil {
		return nil, err
	}
	s.notifyGroupEvent(appID, updated, imapi.EventGroupUpdated, imapi.GroupEventPayload{
		Name:        updated.Name,
		Avatar:      updated.Avatar,
		MemberCount: len(updated.Members),
	})
	return s.buildAdminGroupDetail(ctx, appID, updated)
}

// AdminRemoveGroupMember 管理端移除群成员（不能直接移除群主）。
func (s *Service) AdminRemoveGroupMember(ctx context.Context, appID string, convID int64, target string) (*AdminGroupDetail, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, badRequest("用户ID无效")
	}
	conv, err := s.loadAdminGroup(ctx, appID, convID)
	if err != nil {
		return nil, err
	}
	if target == conv.OwnerUID {
		return nil, badRequest("不能移除群主，请先转让群主")
	}
	if conv.Member(target) == nil {
		return nil, badRequest("成员不存在")
	}
	updated, err := s.store.RemoveGroupMember(ctx, appID, convID, target)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupMemberLeft, map[string]any{
		"group_id":     updated.ID,
		"uid":          target,
		"operator_uid": "admin",
		"member_count": len(updated.Members),
		"created_at":   formatTime(now),
	}, now); err != nil {
		return nil, err
	}
	s.notifyGroupEvent(appID, updated, imapi.EventGroupMemberLeft, imapi.GroupEventPayload{
		UID:         imapi.FlexUID(target),
		MemberCount: len(updated.Members),
	}, target)
	return s.buildAdminGroupDetail(ctx, appID, updated)
}

// AdminDeleteGroup 管理端解散群聊（删除会话与消息）。
func (s *Service) AdminDeleteGroup(ctx context.Context, appID string, convID int64) error {
	conv, err := s.loadAdminGroup(ctx, appID, convID)
	if err != nil {
		return err
	}
	if err := s.store.DeleteGroup(ctx, appID, convID); err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return notFound("群聊不存在")
		}
		return err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupDeleted, map[string]any{
		"group_id":     convID,
		"name":         conv.Name,
		"member_count": len(conv.Members),
		"operator_uid": "admin",
		"created_at":   formatTime(now),
	}, now); err != nil {
		return err
	}
	s.notifyGroupEvent(appID, conv, imapi.EventGroupDeleted, imapi.GroupEventPayload{
		Name:        conv.Name,
		OwnerUID:    imapi.FlexUID(conv.OwnerUID),
		MemberCount: len(conv.Members),
	})
	return nil
}

func (s *Service) loadAdminGroup(ctx context.Context, appID string, convID int64) (*Conversation, error) {
	conv, err := s.store.FindConversationByID(ctx, appID, convID)
	if err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return nil, notFound("群聊不存在")
		}
		return nil, err
	}
	if !conv.IsGroup() {
		return nil, notFound("群聊不存在")
	}
	return conv, nil
}

func buildAdminGroupItem(c *Conversation) AdminGroupItem {
	return AdminGroupItem{
		ID:            c.ID,
		AppID:         c.AppID,
		Name:          c.Name,
		Avatar:        c.Avatar,
		OwnerUID:      c.OwnerUID,
		MemberCount:   len(c.Members),
		LastMessage:   c.LastMessage,
		LastMessageAt: formatTimePtr(c.LastMessageAt),
		LastSeq:       c.LastSeq,
		CreatedAt:     formatTime(c.CreatedAt),
		UpdatedAt:     formatTime(c.UpdatedAt),
	}
}

func (s *Service) buildAdminGroupDetail(ctx context.Context, appID string, conv *Conversation) (*AdminGroupDetail, error) {
	users, err := s.store.GetUsers(ctx, appID, conv.MemberUIDs())
	if err != nil {
		return nil, err
	}
	detail := &AdminGroupDetail{
		AdminGroupItem: buildAdminGroupItem(conv),
		Members:        make([]AdminGroupMember, 0, len(conv.Members)),
	}
	if u := users[conv.OwnerUID]; u != nil {
		detail.OwnerName = u.Nickname
	}
	for _, m := range conv.Members {
		item := AdminGroupMember{
			UID:         m.UID,
			Role:        m.Role,
			Unread:      m.Unread,
			LastReadSeq: m.LastReadSeq,
			JoinedAt:    formatTime(m.JoinedAt),
		}
		if u := users[m.UID]; u != nil {
			item.Nickname = u.Nickname
			item.Avatar = u.Avatar
		}
		detail.Members = append(detail.Members, item)
	}
	return detail, nil
}
