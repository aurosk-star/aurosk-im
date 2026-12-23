package im

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestLogStoreRingQueryAndFilters(t *testing.T) {
	store := NewLogStore(3)
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	store.Append(LogEntry{Time: base, Level: "INFO", Message: "first", Attrs: map[string]any{"app_id": "a"}})
	store.Append(LogEntry{Time: base.Add(time.Second), Level: "WARN", Message: "second", Attrs: map[string]any{"app_id": "b"}})
	store.Append(LogEntry{Time: base.Add(2 * time.Second), Level: "ERROR", Message: "third", Attrs: map[string]any{"app_id": "a", "detail": "boom"}})
	// 超过容量后覆盖最旧记录。
	store.Append(LogEntry{Time: base.Add(3 * time.Second), Level: "info", Message: "fourth", Attrs: map[string]any{"app_id": "a"}})

	items, total := store.Query(LogQuery{})
	if total != 3 || len(items) != 3 {
		t.Fatalf("ring query total=%d items=%d, want 3", total, len(items))
	}
	if items[0].Message != "fourth" || items[1].Message != "third" || items[2].Message != "second" {
		t.Fatalf("unexpected order: %+v", items)
	}
	if items[0].Level != "info" || items[0].ID <= items[1].ID {
		t.Fatalf("unexpected normalized entry: %+v", items[0])
	}

	// 级别下限过滤。
	items, total = store.Query(LogQuery{Level: "warn"})
	if total != 2 || len(items) != 2 || items[0].Message != "third" {
		t.Fatalf("level filter = total %d items %+v", total, items)
	}

	// 关键词匹配消息与 attrs。
	items, total = store.Query(LogQuery{Keyword: "BOOM"})
	if total != 1 || len(items) != 1 || items[0].Message != "third" {
		t.Fatalf("keyword attrs filter = total %d items %+v", total, items)
	}

	// 应用过滤与分页。
	items, total = store.Query(LogQuery{AppID: "a", Limit: 1, Offset: 1})
	if total != 2 || len(items) != 1 || items[0].Message != "third" {
		t.Fatalf("app + paging filter = total %d items %+v", total, items)
	}

	// 默认值与上限。
	items, _ = store.Query(LogQuery{Limit: 0})
	if len(items) != 3 {
		t.Fatalf("default limit items=%d", len(items))
	}
	items, _ = store.Query(LogQuery{Limit: maxLogPageSize + 100})
	if len(items) != 3 {
		t.Fatalf("max limit items=%d", len(items))
	}

	// nil store 安全。
	var nilStore *LogStore
	nilStore.Append(LogEntry{Message: "ignored"})
	if items, total := nilStore.Query(LogQuery{}); total != 0 || len(items) != 0 {
		t.Fatalf("nil store query = %d %d", len(items), total)
	}
}

func TestLogHandlerCapturesStructuredAttrs(t *testing.T) {
	store := NewLogStore(10)
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug})
	logger := slog.New(NewLogHandler(base, store))
	logger.With("component", "test").WithGroup("req").Info("hello",
		"uid", "u1",
		"err", errors.New("boom"),
		"cost", 2*time.Second,
		"at", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		slog.Group("group", "k", "v"),
	)
	logger.Debug("debug msg")
	// 空 group 与 WithAttrs 空切片不应改变 handler。
	h := NewLogHandler(base, store).WithAttrs(nil).WithGroup("")
	_ = h.Handle(context.Background(), slog.Record{})

	items, total := store.Query(LogQuery{})
	if total != 3 {
		t.Fatalf("captured total=%d, want 3", total)
	}
	entry := items[2]
	if entry.Message != "hello" || entry.Level != "info" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	attrs := entry.Attrs
	if attrs["component"] != "test" || attrs["req.uid"] != "u1" || attrs["req.err"] != "boom" ||
		attrs["req.cost"] != "2s" || attrs["req.at"] != "2026-01-01T00:00:00Z" {
		t.Fatalf("unexpected attrs: %+v", attrs)
	}
	if attrs["req.group.k"] != "v" {
		t.Fatalf("unexpected nested group: %+v", attrs)
	}
	if items[1].Message != "debug msg" || items[1].Level != "debug" {
		t.Fatalf("debug entry not captured: %+v", items[1])
	}
}

func TestLogValueHelpers(t *testing.T) {
	if got := logStringAttr(map[string]any{"app_id": "heart"}, "app_id"); got != "heart" {
		t.Fatalf("logStringAttr = %q", got)
	}
	if got := logStringAttr(map[string]any{"app_id": 123}, "app_id"); got != "" {
		t.Fatalf("non-string attr = %q", got)
	}
	if got := logStringAttr(nil, "app_id"); got != "" {
		t.Fatalf("nil attrs = %q", got)
	}
	if got := logValueString(map[string]any{"a": 1}); !strings.Contains(got, `"a":1`) {
		t.Fatalf("logValueString = %q", got)
	}
	if got := logValueString(nil); got != "" {
		t.Fatalf("nil logValueString = %q", got)
	}
	if logLevelRank("error") != 4 || logLevelRank("warning") != 3 || logLevelRank("unknown") != 0 {
		t.Fatalf("unexpected level ranks")
	}
}

func TestAdminLogsAPIAndRecoveryMiddleware(t *testing.T) {
	env := newIntegrationEnv(t, nil)
	now := time.Now().UTC()
	env.logs.Append(LogEntry{Time: now, Level: "info", Message: "access log", Attrs: map[string]any{"category": "access", "app_id": testAppID}})
	env.logs.Append(LogEntry{Time: now, Level: "error", Message: "other app error", Attrs: map[string]any{"app_id": "other"}})
	env.logs.Append(LogEntry{Time: now, Level: "warn", Message: "audit log", Attrs: map[string]any{"category": "audit", "action": "admin.group.update", "app_id": testAppID}})

	adminToken := mustAdminToken(t, env)
	rec, envResp := doReq(t, env.router, http.MethodGet, "/api/admin/v1/logs?q=audit&level=warn", authHeader(adminToken), nil)
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("admin logs = %d %s", rec.Code, rec.Body.String())
	}
	result := decodeData[struct {
		Items []LogEntry `json:"items"`
		Total int        `json:"total"`
	}](t, envResp)
	if result.Total != 1 || len(result.Items) != 1 || result.Items[0].Message != "audit log" {
		t.Fatalf("unexpected admin logs result: %+v", result)
	}

	// 非法分页参数。
	rec, _ = doReq(t, env.router, http.MethodGet, "/api/admin/v1/logs?limit=-1", authHeader(adminToken), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative limit = %d, want 400", rec.Code)
	}

	// 应用级 token 只能看到本应用日志。
	appToken, _, err := env.adminAuth.IssueToken(AdminRoleApp, testAppID)
	if err != nil {
		t.Fatalf("issue app admin token: %v", err)
	}
	rec, envResp = doReq(t, env.router, http.MethodGet, "/api/admin/v1/logs", authHeader(appToken), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("app logs = %d %s", rec.Code, rec.Body.String())
	}
	appResult := decodeData[struct {
		Items []LogEntry `json:"items"`
		Total int        `json:"total"`
	}](t, envResp)
	if appResult.Total != 2 || len(appResult.Items) != 2 {
		t.Fatalf("app logs should only include own app: %+v", appResult)
	}
	for _, item := range appResult.Items {
		if item.Attrs["app_id"] != testAppID {
			t.Fatalf("leaked other app log: %+v", item)
		}
	}

	// 恢复中间件：panic 记录日志并返回 500。
	store := NewLogStore(10)
	oldDefault := slog.Default()
	slog.SetDefault(slog.New(NewLogHandler(slog.NewTextHandler(io.Discard, nil), store)))
	defer slog.SetDefault(oldDefault)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(requestIDMiddleware(), recoveryMiddleware())
	r.GET("/panic", func(c *gin.Context) { panic("boom") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "服务器内部错误") {
		t.Fatalf("recovery response = %d %s", w.Code, w.Body.String())
	}
	items, total := store.Query(LogQuery{Level: "error", Keyword: "panic"})
	if total != 1 || len(items) != 1 || !strings.Contains(items[0].Message, "panic recovered") {
		t.Fatalf("panic log not captured: %+v", items)
	}
}
