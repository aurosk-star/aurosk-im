package im

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	defaultLogCapacity = 1000
	defaultLogPageSize = 100
	maxLogPageSize     = 500
)

// LogEntry 是管理端可查看的一条结构化运行日志。
type LogEntry struct {
	ID      int64          `json:"id"`
	Time    time.Time      `json:"time"`
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

// LogQuery 描述日志查询条件。
type LogQuery struct {
	Level   string
	Keyword string
	AppID   string
	Limit   int
	Offset  int
}

// LogStore 是固定容量的内存环形日志缓冲区，供管理端实时查看最近日志。
type LogStore struct {
	mu       sync.RWMutex
	entries  []LogEntry
	start    int
	count    int
	nextID   int64
	capacity int
}

// NewLogStore 创建指定容量的日志缓冲区。
func NewLogStore(capacity int) *LogStore {
	if capacity <= 0 {
		capacity = defaultLogCapacity
	}
	return &LogStore{
		entries:  make([]LogEntry, capacity),
		capacity: capacity,
	}
}

// DefaultLogStore 是进程默认日志缓冲区，由 main 安装的 LogHandler 写入。
var DefaultLogStore = NewLogStore(defaultLogCapacity)

// Append 追加一条日志；写满后覆盖最旧记录。
func (s *LogStore) Append(entry LogEntry) {
	if s == nil {
		return
	}
	if entry.Time.IsZero() {
		entry.Time = time.Now().UTC()
	} else {
		entry.Time = entry.Time.UTC()
	}
	if entry.Level == "" {
		entry.Level = "info"
	} else {
		entry.Level = strings.ToLower(entry.Level)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	entry.ID = s.nextID
	if s.count < s.capacity {
		idx := (s.start + s.count) % s.capacity
		s.entries[idx] = entry
		s.count++
		return
	}
	s.entries[s.start] = entry
	s.start = (s.start + 1) % s.capacity
}

// Query 按级别下限、关键词、应用 ID 过滤日志，按时间倒序分页返回。
func (s *LogStore) Query(q LogQuery) ([]LogEntry, int) {
	if s == nil {
		return []LogEntry{}, 0
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultLogPageSize
	}
	if limit > maxLogPageSize {
		limit = maxLogPageSize
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	minRank := logLevelRank(q.Level)
	keyword := strings.ToLower(strings.TrimSpace(q.Keyword))
	appID := strings.TrimSpace(q.AppID)

	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]LogEntry, 0, limit)
	total := 0
	for i := s.count - 1; i >= 0; i-- {
		entry := s.entries[(s.start+i)%s.capacity]
		if minRank > 0 && logLevelRank(entry.Level) < minRank {
			continue
		}
		if appID != "" && logStringAttr(entry.Attrs, "app_id") != appID {
			continue
		}
		if keyword != "" && !logEntryContains(entry, keyword) {
			continue
		}
		if total >= offset && len(items) < limit {
			items = append(items, entry)
		}
		total++
	}
	return items, total
}

func logLevelRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return 1
	case "info":
		return 2
	case "warn", "warning":
		return 3
	case "error":
		return 4
	default:
		return 0
	}
}

func logStringAttr(attrs map[string]any, key string) string {
	if attrs == nil {
		return ""
	}
	v, ok := attrs[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func logEntryContains(entry LogEntry, keyword string) bool {
	if strings.Contains(strings.ToLower(entry.Message), keyword) {
		return true
	}
	if len(entry.Attrs) == 0 {
		return false
	}
	for k, v := range entry.Attrs {
		if strings.Contains(strings.ToLower(k), keyword) {
			return true
		}
		if strings.Contains(strings.ToLower(logValueString(v)), keyword) {
			return true
		}
	}
	return false
}

func logValueString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return ""
}

// LogHandler 将 slog 记录同时输出到原有 handler 与内存 LogStore。
type LogHandler struct {
	base   slog.Handler
	store  *LogStore
	attrs  []slog.Attr
	groups []string
}

// NewLogHandler 包装 base handler，使所有 slog 日志可被管理端查看。
func NewLogHandler(base slog.Handler, store *LogStore) *LogHandler {
	if base == nil {
		base = slog.Default().Handler()
	}
	if store == nil {
		store = DefaultLogStore
	}
	return &LogHandler{base: base, store: store}
}

func (h *LogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.base.Enabled(ctx, level)
}

func (h *LogHandler) Handle(ctx context.Context, r slog.Record) error {
	err := h.base.Handle(ctx, r)
	if h.store != nil {
		attrs := make(map[string]any, len(h.attrs)+r.NumAttrs())
		for _, a := range h.attrs {
			addLogAttr(attrs, "", a)
		}
		prefix := strings.Join(h.groups, ".")
		r.Attrs(func(a slog.Attr) bool {
			addLogAttr(attrs, prefix, a)
			return true
		})
		entry := LogEntry{
			Time:    r.Time,
			Level:   r.Level.String(),
			Message: r.Message,
		}
		if len(attrs) > 0 {
			entry.Attrs = attrs
		}
		h.store.Append(entry)
	}
	return err
}

func (h *LogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	nextAttrs := make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	nextAttrs = append(nextAttrs, h.attrs...)
	nextAttrs = append(nextAttrs, attrs...)
	nextGroups := make([]string, len(h.groups))
	copy(nextGroups, h.groups)
	return &LogHandler{
		base:   h.base.WithAttrs(attrs),
		store:  h.store,
		attrs:  nextAttrs,
		groups: nextGroups,
	}
}

func (h *LogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	nextAttrs := make([]slog.Attr, len(h.attrs))
	copy(nextAttrs, h.attrs)
	nextGroups := make([]string, 0, len(h.groups)+1)
	nextGroups = append(nextGroups, h.groups...)
	nextGroups = append(nextGroups, name)
	return &LogHandler{
		base:   h.base.WithGroup(name),
		store:  h.store,
		attrs:  nextAttrs,
		groups: nextGroups,
	}
}

func addLogAttr(dst map[string]any, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Key == "" && a.Value.Kind() == slog.KindAny && a.Value.Any() == nil {
		return
	}
	key := a.Key
	if prefix != "" {
		if key == "" {
			key = prefix
		} else {
			key = prefix + "." + key
		}
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, ga := range a.Value.Group() {
			addLogAttr(dst, key, ga)
		}
		return
	}
	if key == "" {
		return
	}
	dst[key] = logValueAny(a.Value)
}

func logValueAny(v slog.Value) any {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindAny:
		raw := v.Any()
		if err, ok := raw.(error); ok {
			return err.Error()
		}
		if t, ok := raw.(time.Time); ok {
			return t.UTC().Format(time.RFC3339Nano)
		}
		return raw
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	default:
		return v.Any()
	}
}
