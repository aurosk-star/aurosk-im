package im

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func requireSuperAdmin(c *gin.Context) bool {
	if adminRoleFrom(c) != AdminRoleSuper {
		respondError(c, http.StatusForbidden, "仅超级管理员可操作集群配置")
		return false
	}
	return true
}

func normalizeSeedAddress(raw string) (string, error) {
	address := strings.TrimSpace(raw)
	if address == "" {
		return "", errors.New("Seed 地址不能为空")
	}
	if strings.Contains(address, "://") || strings.ContainsAny(address, " \t\r\n/") {
		return "", errors.New("Seed 地址格式应为 host:port，例如 192.168.1.21:17946")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || strings.TrimSpace(host) == "" {
		return "", errors.New("Seed 地址格式应为 host:port，例如 192.168.1.21:17946")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 {
		return "", errors.New("Seed 端口必须在 1-65535 之间")
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

func (h *httpHandler) syncClusterSeeds(ctx context.Context) {
	if h.store == nil || h.hub == nil {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	seeds, err := h.store.ListClusterSeeds(callCtx)
	if err != nil {
		slog.Warn("list cluster seeds for sync failed", "error", err)
		return
	}
	addresses := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		addresses = append(addresses, seed.Address)
	}
	h.hub.SyncClusterSeeds(addresses)
}

func (h *httpHandler) adminClusterSeeds(c *gin.Context) {
	if !requireSuperAdmin(c) {
		return
	}
	if h.store == nil {
		respondError(c, http.StatusServiceUnavailable, "存储不可用")
		return
	}
	seeds, err := h.store.ListClusterSeeds(c.Request.Context())
	if err != nil {
		respondServiceError(c, err)
		return
	}
	if seeds == nil {
		seeds = []ClusterSeed{}
	}
	respondOK(c, gin.H{"items": seeds, "total": len(seeds)})
}

func (h *httpHandler) adminAddClusterSeed(c *gin.Context) {
	if !requireSuperAdmin(c) {
		return
	}
	if h.store == nil {
		respondError(c, http.StatusServiceUnavailable, "存储不可用")
		return
	}
	var req struct {
		Address string `json:"address"`
	}
	if !bindJSON(c, &req) {
		return
	}
	address, err := normalizeSeedAddress(req.Address)
	if err != nil {
		respondError(c, http.StatusBadRequest, err.Error())
		return
	}
	operator := c.GetString(ctxKeyAdminUser)
	seed, err := h.store.AddClusterSeed(c.Request.Context(), address, operator)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	h.syncClusterSeeds(c.Request.Context())
	auditLog(c, "admin.cluster_seed.add", "", "address="+address)
	respondOK(c, seed)
}

func (h *httpHandler) adminDeleteClusterSeed(c *gin.Context) {
	if !requireSuperAdmin(c) {
		return
	}
	if h.store == nil {
		respondError(c, http.StatusServiceUnavailable, "存储不可用")
		return
	}
	address, err := normalizeSeedAddress(c.Query("address"))
	if err != nil {
		respondError(c, http.StatusBadRequest, err.Error())
		return
	}
	deleted, err := h.store.DeleteClusterSeed(c.Request.Context(), address)
	if err != nil {
		respondServiceError(c, err)
		return
	}
	if !deleted {
		respondError(c, http.StatusNotFound, "Seed 不存在")
		return
	}
	h.syncClusterSeeds(c.Request.Context())
	auditLog(c, "admin.cluster_seed.delete", "", "address="+address)
	respondOK(c, gin.H{"address": address, "deleted": true})
}
