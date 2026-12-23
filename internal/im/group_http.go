package im

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func (h *httpHandler) createGroup(c *gin.Context) {
	var req imapi.CreateGroupRequest
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.CreateGroup(c.Request.Context(), appIDFrom(c), uidFrom(c), req)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) listGroups(c *gin.Context) {
	resp, err := h.svc.ListGroups(c.Request.Context(), appIDFrom(c), uidFrom(c))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) getGroup(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	resp, err := h.svc.GetGroup(c.Request.Context(), appIDFrom(c), convID, uidFrom(c))
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) updateGroup(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	var req imapi.UpdateGroupRequest
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.UpdateGroup(c.Request.Context(), appIDFrom(c), convID, uidFrom(c), req)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) addGroupMembers(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	var req imapi.AddGroupMembersRequest
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.AddGroupMembers(c.Request.Context(), appIDFrom(c), convID, uidFrom(c), req)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) removeGroupMember(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	target := strings.TrimSpace(c.Param("uid"))
	if err := h.svc.RemoveGroupMember(c.Request.Context(), appIDFrom(c), convID, uidFrom(c), target); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}

func (h *httpHandler) setGroupMemberRole(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	target := strings.TrimSpace(c.Param("uid"))
	var req imapi.SetGroupMemberRoleRequest
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.SetGroupMemberRole(c.Request.Context(), appIDFrom(c), convID, uidFrom(c), target, req.Role)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, resp)
}

func (h *httpHandler) leaveGroup(c *gin.Context) {
	convID, ok := parsePathID(c, "id")
	if !ok {
		return
	}
	if err := h.svc.LeaveGroup(c.Request.Context(), appIDFrom(c), convID, uidFrom(c)); err != nil {
		respondServiceError(c, err)
		return
	}
	respondOK(c, nil)
}
