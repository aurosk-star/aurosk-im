package im

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	maxRequestBodyBytes = 1 << 20 // 1MB，覆盖系统消息/媒体元数据，拒绝异常超大请求体
	ctxKeyRequestID     = "im_request_id"
)

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader("X-Request-ID"))
		if id == "" || len(id) > 64 {
			var b [12]byte
			if _, err := rand.Read(b[:]); err == nil {
				id = hex.EncodeToString(b[:])
			} else {
				id = time.Now().UTC().Format("20060102150405.000000000")
			}
		}
		c.Set(ctxKeyRequestID, id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'")
		c.Next()
	}
}

func bodyLimitMiddleware(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength > maxBytes {
			respondError(c, http.StatusRequestEntityTooLarge, "请求体过大")
			c.Abort()
			return
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

func accessLogMiddleware(metrics *Metrics) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		status := c.Writer.Status()
		if metrics != nil {
			metrics.httpRequest(status)
		}
		path := c.Request.URL.Path
		// 静态资源与健康检查降噪；API 与 WS 升级请求记录结构化访问日志。
		if strings.HasPrefix(path, "/api/") || path == "/ws" {
			slog.Info("im http access",
				"category", "access",
				"request_id", c.GetString(ctxKeyRequestID),
				"method", c.Request.Method,
				"path", path,
				"status", status,
				"latency_ms", time.Since(start).Milliseconds(),
				"client_ip", c.ClientIP(),
				"app_id", appIDFrom(c),
				"uid", uidFrom(c),
			)
		}
	}
}

// recoveryMiddleware 捕获请求处理中的 panic，输出结构化错误日志并返回 500。
func recoveryMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("im http panic recovered",
					"category", "panic",
					"request_id", c.GetString(ctxKeyRequestID),
					"method", c.Request.Method,
					"path", c.Request.URL.Path,
					"panic", rec,
					"stack", string(debug.Stack()),
				)
				if !c.Writer.Written() {
					respondError(c, http.StatusInternalServerError, "服务器内部错误")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}

// bindJSON 统一绑定 JSON 请求体，并将超限错误映射为 413。
func bindJSON(c *gin.Context, obj any) bool {
	if err := c.ShouldBindJSON(obj); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			respondError(c, http.StatusRequestEntityTooLarge, "请求体过大")
			return false
		}
		respondError(c, http.StatusBadRequest, "请求格式错误")
		return false
	}
	return true
}

// auditLog 记录管理端写操作审计日志。
func auditLog(c *gin.Context, action, appID, detail string) {
	slog.Info("im audit",
		"category", "audit",
		"request_id", c.GetString(ctxKeyRequestID),
		"action", action,
		"app_id", appID,
		"detail", detail,
		"client_ip", c.ClientIP(),
		"operator", c.GetString(ctxKeyAdminUser),
	)
}
