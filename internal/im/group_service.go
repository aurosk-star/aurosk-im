package im

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const (
	maxGroupMembers   = 500
	maxGroupNameRunes = 50
	maxGroupAvatarLen = 512
)

func validateGroupName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", badRequest("群名称不能为空")
	}
	if hasControlChars(name) {
		return "", badRequest("群名称包含非法字符")
	}
	if utf8.RuneCountInString(name) > maxGroupNameRunes {
		return "", badRequest("群名称不能超过50个字符")
	}
	return name, nil
}

func validateGroupAvatar(raw string) (string, error) {
	avatar := strings.TrimSpace(raw)
	if len(avatar) > maxGroupAvatarLen || hasControlChars(avatar) {
		return "", badRequest("群头像地址过长")
	}
	return avatar, nil
}

func validateGroupUpdate(req imapi.UpdateGroupRequest) (*string, *string, error) {
	if req.Name == nil && req.Avatar == nil {
		return nil, nil, badRequest("没有需要更新的内容")
	}
	var namePtr, avatarPtr *string
	if req.Name != nil {
		name, err := validateGroupName(*req.Name)
		if err != nil {
			return nil, nil, err
		}
		namePtr = &name
	}
	if req.Avatar != nil {
		avatar, err := validateGroupAvatar(*req.Avatar)
		if err != nil {
			return nil, nil, err
		}
		avatarPtr = &avatar
	}
	return namePtr, avatarPtr, nil
}

// CreateGroup 创建群聊：创建者为群主，member_ids 为其他成员。
func (s *Service) CreateGroup(ctx context.Context, appID, uid string, req imapi.CreateGroupRequest) (*imapi.GroupDetailResp, error) {
	name, err := validateGroupName(req.Name)
	if err != nil {
		return nil, err
	}
	avatar, err := validateGroupAvatar(req.Avatar)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.GetUser(ctx, appID, uid); err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, badRequest("群主用户不存在")
		}
		return nil, err
	}
	members, err := normalizeGroupUIDs(req.MemberIDs, uid)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, badRequest("群成员不能为空")
	}
	if len(members)+1 > maxGroupMembers {
		return nil, badRequest("群成员数量不能超过500人")
	}
	users, err := s.store.GetUsers(ctx, appID, members)
	if err != nil {
		return nil, err
	}
	if len(users) != len(members) {
		return nil, badRequest("群成员不存在")
	}
	conv, err := s.store.CreateGroup(ctx, appID, name, avatar, uid, members)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupCreated, map[string]any{
		"group_id":     conv.ID,
		"name":         conv.Name,
		"avatar":       conv.Avatar,
		"owner_uid":    conv.OwnerUID,
		"member_uids":  conv.MemberUIDs(),
		"member_count": len(conv.Members),
		"created_at":   formatTime(now),
	}, now); err != nil {
		return nil, err
	}
	s.notifyGroupEvent(appID, conv, imapi.EventGroupCreated, imapi.GroupEventPayload{
		Name:        conv.Name,
		Avatar:      conv.Avatar,
		OwnerUID:    imapi.FlexUID(conv.OwnerUID),
		OperatorUID: imapi.FlexUID(uid),
		MemberCount: len(conv.Members),
	})
	return s.buildGroupDetail(ctx, appID, conv, uid)
}

// ListGroups 返回当前用户加入的群聊列表。
func (s *Service) ListGroups(ctx context.Context, appID, uid string) ([]*imapi.ConvResp, error) {
	convs, err := s.store.FindGroups(ctx, appID, uid)
	if err != nil {
		return nil, err
	}
	out := make([]*imapi.ConvResp, 0, len(convs))
	for _, c := range convs {
		out = append(out, s.toConvResp(c, uid, nil))
	}
	return out, nil
}

// GetGroup 返回群聊详情与成员列表。
func (s *Service) GetGroup(ctx context.Context, appID string, convID int64, uid string) (*imapi.GroupDetailResp, error) {
	conv, err := s.loadGroup(ctx, appID, convID, uid)
	if err != nil {
		return nil, err
	}
	return s.buildGroupDetail(ctx, appID, conv, uid)
}

// UpdateGroup 更新群名称/头像（群主或管理员可操作）。
func (s *Service) UpdateGroup(ctx context.Context, appID string, convID int64, uid string, req imapi.UpdateGroupRequest) (*imapi.GroupDetailResp, error) {
	conv, err := s.loadGroup(ctx, appID, convID, uid)
	if err != nil {
		return nil, err
	}
	if err := requireGroupManager(conv, uid); err != nil {
		return nil, err
	}
	namePtr, avatarPtr, err := validateGroupUpdate(req)
	if err != nil {
		return nil, err
	}
	updated, err := s.store.UpdateGroupInfo(ctx, appID, conv.ID, namePtr, avatarPtr)
	if err != nil {
		if errors.Is(err, ErrConversationNotFound) {
			return nil, forbidden("无权访问")
		}
		return nil, err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupUpdated, map[string]any{
		"group_id":     updated.ID,
		"name":         updated.Name,
		"avatar":       updated.Avatar,
		"operator_uid": uid,
		"updated_at":   formatTime(now),
	}, now); err != nil {
		return nil, err
	}
	s.notifyGroupEvent(appID, updated, imapi.EventGroupUpdated, imapi.GroupEventPayload{
		Name:        updated.Name,
		Avatar:      updated.Avatar,
		OperatorUID: imapi.FlexUID(uid),
		MemberCount: len(updated.Members),
	})
	return s.buildGroupDetail(ctx, appID, updated, uid)
}

// AddGroupMembers 添加群成员（群主或管理员可操作）。
func (s *Service) AddGroupMembers(ctx context.Context, appID string, convID int64, uid string, req imapi.AddGroupMembersRequest) (*imapi.GroupDetailResp, error) {
	conv, err := s.loadGroup(ctx, appID, convID, uid)
	if err != nil {
		return nil, err
	}
	if err := requireGroupManager(conv, uid); err != nil {
		return nil, err
	}
	uids, err := normalizeGroupUIDs(req.UIDs, "")
	if err != nil {
		return nil, err
	}
	if len(uids) == 0 {
		return nil, badRequest("群成员不能为空")
	}
	existing := make(map[string]bool, len(conv.Members))
	for _, m := range conv.Members {
		existing[m.UID] = true
	}
	newUIDs := make([]string, 0, len(uids))
	for _, u := range uids {
		if !existing[u] {
			newUIDs = append(newUIDs, u)
		}
	}
	if len(newUIDs) == 0 {
		return nil, badRequest("成员已在群中")
	}
	if len(conv.Members)+len(newUIDs) > maxGroupMembers {
		return nil, badRequest("群成员数量不能超过500人")
	}
	users, err := s.store.GetUsers(ctx, appID, newUIDs)
	if err != nil {
		return nil, err
	}
	if len(users) != len(newUIDs) {
		return nil, badRequest("用户不存在")
	}
	updated, err := s.store.AddGroupMembers(ctx, appID, conv.ID, newUIDs)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupMemberJoined, map[string]any{
		"group_id":     updated.ID,
		"uids":         newUIDs,
		"operator_uid": uid,
		"member_count": len(updated.Members),
		"created_at":   formatTime(now),
	}, now); err != nil {
		return nil, err
	}
	flexUIDs := make([]imapi.FlexUID, 0, len(newUIDs))
	for _, u := range newUIDs {
		flexUIDs = append(flexUIDs, imapi.FlexUID(u))
	}
	s.notifyGroupEvent(appID, updated, imapi.EventGroupMemberJoined, imapi.GroupEventPayload{
		UIDs:        flexUIDs,
		OperatorUID: imapi.FlexUID(uid),
		MemberCount: len(updated.Members),
	})
	return s.buildGroupDetail(ctx, appID, updated, uid)
}

// RemoveGroupMember 移除群成员：成员可移除自己（退群），群主/管理员可移除他人。
func (s *Service) RemoveGroupMember(ctx context.Context, appID string, convID int64, uid, target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return badRequest("用户ID无效")
	}
	conv, err := s.loadGroup(ctx, appID, convID, uid)
	if err != nil {
		return err
	}
	actor := conv.Member(uid)
	if actor == nil {
		return forbidden("无权访问")
	}
	if target == uid {
		if actor.Role == imapi.GroupRoleOwner {
			return badRequest("群主需先转让群主后再退出")
		}
	} else {
		if actor.Role != imapi.GroupRoleOwner && actor.Role != imapi.GroupRoleAdmin {
			return forbidden("无权操作")
		}
		targetMember := conv.Member(target)
		if targetMember == nil {
			return badRequest("成员不存在")
		}
		if actor.Role == imapi.GroupRoleAdmin && targetMember.Role != imapi.GroupRoleMember {
			return forbidden("无权操作")
		}
	}
	updated, err := s.store.RemoveGroupMember(ctx, appID, conv.ID, target)
	if err != nil {
		return err
	}
	now := s.now()
	if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupMemberLeft, map[string]any{
		"group_id":     updated.ID,
		"uid":          target,
		"operator_uid": uid,
		"member_count": len(updated.Members),
		"created_at":   formatTime(now),
	}, now); err != nil {
		return err
	}
	s.notifyGroupEvent(appID, updated, imapi.EventGroupMemberLeft, imapi.GroupEventPayload{
		UID:         imapi.FlexUID(target),
		OperatorUID: imapi.FlexUID(uid),
		MemberCount: len(updated.Members),
	}, target)
	return nil
}

// LeaveGroup 退出群聊；群主需先转让群主。
func (s *Service) LeaveGroup(ctx context.Context, appID string, convID int64, uid string) error {
	return s.RemoveGroupMember(ctx, appID, convID, uid, uid)
}

// SetGroupMemberRole 设置成员角色：仅群主可操作；role=owner 表示转让群主（原群主降为管理员）。
func (s *Service) SetGroupMemberRole(ctx context.Context, appID string, convID int64, uid, target, role string) (*imapi.GroupDetailResp, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, badRequest("用户ID无效")
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role != imapi.GroupRoleOwner && role != imapi.GroupRoleAdmin && role != imapi.GroupRoleMember {
		return nil, badRequest("角色无效")
	}
	conv, err := s.loadGroup(ctx, appID, convID, uid)
	if err != nil {
		return nil, err
	}
	actor := conv.Member(uid)
	if actor == nil {
		return nil, forbidden("无权访问")
	}
	if actor.Role != imapi.GroupRoleOwner {
		return nil, forbidden("无权操作")
	}
	if target == uid {
		return nil, badRequest("不能修改自己的角色")
	}
	if conv.Member(target) == nil {
		return nil, badRequest("成员不存在")
	}
	now := s.now()
	var updated *Conversation
	if role == imapi.GroupRoleOwner {
		updated, err = s.store.TransferGroupOwner(ctx, appID, conv.ID, uid, target)
		if err != nil {
			return nil, err
		}
		if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupRoleChanged, map[string]any{
			"group_id":      updated.ID,
			"uid":           target,
			"role":          imapi.GroupRoleOwner,
			"old_owner_uid": uid,
			"operator_uid":  uid,
			"created_at":    formatTime(now),
		}, now); err != nil {
			return nil, err
		}
		s.notifyGroupEvent(appID, updated, imapi.EventGroupRoleChanged, imapi.GroupEventPayload{
			UID:         imapi.FlexUID(target),
			Role:        imapi.GroupRoleOwner,
			OldOwnerUID: imapi.FlexUID(uid),
			OwnerUID:    imapi.FlexUID(updated.OwnerUID),
			OperatorUID: imapi.FlexUID(uid),
			MemberCount: len(updated.Members),
		})
	} else {
		updated, err = s.store.SetGroupMemberRole(ctx, appID, conv.ID, target, role)
		if err != nil {
			return nil, err
		}
		if err := s.store.AppendEvent(ctx, appID, imapi.EventGroupRoleChanged, map[string]any{
			"group_id":     updated.ID,
			"uid":          target,
			"role":         role,
			"operator_uid": uid,
			"created_at":   formatTime(now),
		}, now); err != nil {
			return nil, err
		}
		s.notifyGroupEvent(appID, updated, imapi.EventGroupRoleChanged, imapi.GroupEventPayload{
			UID:         imapi.FlexUID(target),
			Role:        role,
			OperatorUID: imapi.FlexUID(uid),
			MemberCount: len(updated.Members),
		})
	}
	return s.buildGroupDetail(ctx, appID, updated, uid)
}

// notifyGroupEvent 向群成员（及额外指定的用户，如被移除者）推送群生命周期 WS 通知帧。
func (s *Service) notifyGroupEvent(appID string, conv *Conversation, typ string, payload imapi.GroupEventPayload, extraUIDs ...string) {
	if s.hub == nil || conv == nil {
		return
	}
	payload.Type = typ
	payload.GroupID = conv.ID
	if payload.MemberCount == 0 {
		payload.MemberCount = len(conv.Members)
	}
	frame, err := imapi.MarshalFrame(imapi.WSTypeGroupEvent, payload)
	if err != nil {
		slog.Warn("marshal group event frame failed", "error", err)
		return
	}
	seen := make(map[string]bool, len(conv.Members)+len(extraUIDs))
	targets := append(conv.MemberUIDs(), extraUIDs...)
	for _, target := range targets {
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		s.hub.SendToUser(appID, target, frame)
	}
}

// loadGroup 加载群聊并校验当前用户是群成员；不存在或非群聊统一返回无权访问。
func (s *Service) loadGroup(ctx context.Context, appID string, convID int64, uid string) (*Conversation, error) {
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
	if !conv.IsGroup() || !conv.IsParticipant(uid) {
		return nil, forbidden("无权访问")
	}
	return conv, nil
}

func requireGroupManager(conv *Conversation, uid string) error {
	m := conv.Member(uid)
	if m == nil {
		return forbidden("无权访问")
	}
	if m.Role != imapi.GroupRoleOwner && m.Role != imapi.GroupRoleAdmin {
		return forbidden("无权操作")
	}
	return nil
}

func normalizeGroupUIDs(raw []imapi.FlexUID, exclude string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		uid := strings.TrimSpace(r.String())
		if uid == "" {
			return nil, badRequest("用户ID无效")
		}
		if uid == exclude || seen[uid] {
			continue
		}
		seen[uid] = true
		out = append(out, uid)
	}
	return out, nil
}

func (s *Service) buildGroupDetail(ctx context.Context, appID string, conv *Conversation, uid string) (*imapi.GroupDetailResp, error) {
	users, err := s.store.GetUsers(ctx, appID, conv.MemberUIDs())
	if err != nil {
		return nil, err
	}
	return s.toGroupDetailResp(conv, uid, users), nil
}

func (s *Service) toGroupDetailResp(c *Conversation, uid string, users map[string]*User) *imapi.GroupDetailResp {
	resp := &imapi.GroupDetailResp{ConvResp: *s.toConvResp(c, uid, users)}
	resp.Members = make([]imapi.GroupMemberResp, 0, len(c.Members))
	for _, m := range c.Members {
		item := imapi.GroupMemberResp{
			UID:         imapi.FlexUID(m.UID),
			Role:        m.Role,
			Unread:      m.Unread,
			LastReadSeq: m.LastReadSeq,
			JoinedAt:    formatTime(m.JoinedAt),
		}
		if u := users[m.UID]; u != nil {
			item.Nickname = u.Nickname
			item.Avatar = u.Avatar
		}
		resp.Members = append(resp.Members, item)
	}
	return resp
}
