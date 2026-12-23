package im

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// Metrics 是进程内轻量监控指标，以 Prometheus 文本格式暴露在 /metrics。
// 不引入额外依赖，覆盖 HTTP、WS、消息投递、限流与管理登录关键指标。
type Metrics struct {
	startedAt time.Time

	httpRequests      atomic.Int64
	httpErrors        atomic.Int64
	wsCurrent         atomic.Int64
	wsTotal           atomic.Int64
	messagesSent      atomic.Int64
	messageSendFailed atomic.Int64
	rateLimitHits     atomic.Int64
	deliveryFailures  atomic.Int64
	adminLoginFailed  atomic.Int64
}

// NewMetrics 创建指标收集器。
func NewMetrics() *Metrics {
	return &Metrics{startedAt: time.Now().UTC()}
}

func (m *Metrics) httpRequest(status int) {
	if m == nil {
		return
	}
	m.httpRequests.Add(1)
	if status >= 400 {
		m.httpErrors.Add(1)
	}
}

func (m *Metrics) wsConnected() {
	if m == nil {
		return
	}
	m.wsCurrent.Add(1)
	m.wsTotal.Add(1)
}

func (m *Metrics) wsDisconnected() {
	if m == nil {
		return
	}
	if m.wsCurrent.Add(-1) < 0 {
		m.wsCurrent.Store(0)
	}
}

func (m *Metrics) messageSent() {
	if m != nil {
		m.messagesSent.Add(1)
	}
}

func (m *Metrics) messageSendFailure() {
	if m != nil {
		m.messageSendFailed.Add(1)
	}
}

func (m *Metrics) rateLimitHit() {
	if m != nil {
		m.rateLimitHits.Add(1)
	}
}

func (m *Metrics) deliveryFailure() {
	if m != nil {
		m.deliveryFailures.Add(1)
	}
}

func (m *Metrics) adminLoginFailure() {
	if m != nil {
		m.adminLoginFailed.Add(1)
	}
}

// Render 输出 Prometheus 文本格式指标。
func (m *Metrics) Render() string {
	if m == nil {
		return ""
	}
	uptime := int64(time.Since(m.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	var b strings.Builder
	writeMetric := func(name, typ, help string, value int64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %d\n", name, help, name, typ, name, value)
	}
	writeMetric("aurosk_im_uptime_seconds", "gauge", "Process uptime in seconds.", uptime)
	writeMetric("aurosk_im_http_requests_total", "counter", "Total HTTP requests handled.", m.httpRequests.Load())
	writeMetric("aurosk_im_http_errors_total", "counter", "Total HTTP responses with status >= 400.", m.httpErrors.Load())
	writeMetric("aurosk_im_ws_connections_current", "gauge", "Current local WebSocket connections.", m.wsCurrent.Load())
	writeMetric("aurosk_im_ws_connections_total", "counter", "Total accepted WebSocket connections.", m.wsTotal.Load())
	writeMetric("aurosk_im_messages_sent_total", "counter", "Total messages accepted and stored.", m.messagesSent.Load())
	writeMetric("aurosk_im_message_send_failures_total", "counter", "Total message send failures.", m.messageSendFailed.Load())
	writeMetric("aurosk_im_rate_limit_hits_total", "counter", "Total message rate limit rejections.", m.rateLimitHits.Load())
	writeMetric("aurosk_im_delivery_failures_total", "counter", "Total WS delivery failures (local + cluster).", m.deliveryFailures.Load())
	writeMetric("aurosk_im_admin_login_failures_total", "counter", "Total failed admin login attempts.", m.adminLoginFailed.Load())
	return b.String()
}
