// Package imclient 提供主程序调用 IM 服务端 API 的 HTTP SDK。
// 该包只依赖标准库与 internal/imapi，不依赖主服务或 IM 内部实现。
package imclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

// DefaultTimeout 是客户端默认的请求超时时间。
const DefaultTimeout = 10 * time.Second

// maxErrorBody 是错误信息中响应体的最大保留长度。
const maxErrorBody = 512

// envelope 是 IM 服务端统一响应包。
type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// Client 是 IM 服务端 API 客户端。
type Client struct {
	baseURL    string
	appID      string
	appKey     string
	httpClient *http.Client
	timeout    time.Duration
}

// Option 用于配置 Client。
type Option func(*Client)

// WithHTTPClient 设置自定义的 http.Client。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithTimeout 设置单次请求超时时间。
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		c.timeout = d
	}
}

// NewClient 创建 IM 服务端 API 客户端。
func NewClient(baseURL, appID, appKey string, opts ...Option) *Client {
	c := &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		appID:      appID,
		appKey:     appKey,
		httpClient: &http.Client{},
		timeout:    DefaultTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.httpClient == nil {
		c.httpClient = &http.Client{}
	}
	return c
}

// execute 发送 HTTP 请求并返回状态码与响应体。
func (c *Client) execute(ctx context.Context, method, path string, body any, headers map[string]string) (int, []byte, error) {
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("imclient: 序列化请求体失败: %w", err)
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("imclient: 创建请求失败: %w", err)
	}
	req.Header.Set(imapi.HeaderAppID, c.appID)
	req.Header.Set(imapi.HeaderAppKey, c.appKey)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("imclient: %s %s 请求失败: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("imclient: 读取响应失败: %w", err)
	}
	return resp.StatusCode, respBody, nil
}

// statusError 构造非 2xx 响应错误，响应体做截断处理。
func statusError(method, path string, status int, body []byte) error {
	return fmt.Errorf("imclient: %s %s 返回状态码 %d: %s", method, path, status, truncateBody(body))
}

func truncateBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > maxErrorBody {
		return s[:maxErrorBody] + "..."
	}
	return s
}

// do 发送请求并按统一响应包解析结果。
func (c *Client) do(ctx context.Context, method, path string, body any, headers map[string]string, out any) error {
	status, respBody, err := c.execute(ctx, method, path, body, headers)
	if err != nil {
		return err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return statusError(method, path, status, respBody)
	}
	if len(bytes.TrimSpace(respBody)) == 0 {
		return nil
	}

	var env envelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return fmt.Errorf("imclient: 解析 %s %s 响应失败: %w", method, path, err)
	}
	if env.Code != 0 {
		return fmt.Errorf("imclient: %s %s 返回业务错误 code=%d msg=%s", method, path, env.Code, env.Msg)
	}
	if out != nil && len(env.Data) > 0 && string(bytes.TrimSpace(env.Data)) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("imclient: 解析 %s %s 响应数据失败: %w", method, path, err)
		}
	}
	return nil
}

// UpsertUser 同步用户资料。
func (c *Client) UpsertUser(ctx context.Context, uid string, profile imapi.UserProfile) error {
	path := imapi.PathUsers + "/" + url.PathEscape(uid)
	return c.do(ctx, http.MethodPut, path, profile, nil, nil)
}

// IssueToken 为用户签发客户端连接 token。
func (c *Client) IssueToken(ctx context.Context, uid string) (*imapi.TokenResponse, error) {
	path := imapi.PathUsers + "/" + url.PathEscape(uid) + "/token"
	var res imapi.TokenResponse
	if err := c.do(ctx, http.MethodPost, path, nil, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// RevokeToken 强制登出用户：递增 token_version 并断开该用户全部在线连接。
func (c *Client) RevokeToken(ctx context.Context, uid string) error {
	path := imapi.PathUsers + "/" + url.PathEscape(uid) + "/logout"
	return c.do(ctx, http.MethodPost, path, nil, nil, nil)
}

// SendSystemMessage 发送系统消息，idempotencyKey 非空时携带幂等头。
func (c *Client) SendSystemMessage(ctx context.Context, req imapi.SystemMessageRequest, idempotencyKey string) (*imapi.SendMessageResult, error) {
	var headers map[string]string
	if idempotencyKey != "" {
		headers = map[string]string{"Idempotency-Key": idempotencyKey}
	}
	var res imapi.SendMessageResult
	if err := c.do(ctx, http.MethodPost, imapi.PathMessagesSys, req, headers, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// pushBody 是推送请求体。
type pushBody struct {
	UID     string `json:"uid"`
	Payload any    `json:"payload"`
}

// Push 向指定用户推送实时通知，返回是否已投递。
func (c *Client) Push(ctx context.Context, uid string, payload any) (bool, error) {
	body := pushBody{UID: uid, Payload: payload}
	var res imapi.PushResponse
	if err := c.do(ctx, http.MethodPost, imapi.PathPush, body, nil, &res); err != nil {
		return false, err
	}
	return res.Delivered, nil
}

// SetBlock 设置用户拉黑关系。
func (c *Client) SetBlock(ctx context.Context, blocker, blocked string) error {
	path := imapi.PathBlocks + "/" + url.PathEscape(blocker) + "/" + url.PathEscape(blocked)
	return c.do(ctx, http.MethodPut, path, nil, nil, nil)
}

// DeleteBlock 取消用户拉黑关系。
func (c *Client) DeleteBlock(ctx context.Context, blocker, blocked string) error {
	path := imapi.PathBlocks + "/" + url.PathEscape(blocker) + "/" + url.PathEscape(blocked)
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}

// SetMute 设置用户禁言。
func (c *Client) SetMute(ctx context.Context, uid string, req imapi.MuteRequest) error {
	path := imapi.PathMutes + "/" + url.PathEscape(uid)
	return c.do(ctx, http.MethodPut, path, req, nil, nil)
}

// DeleteMute 取消用户禁言。
func (c *Client) DeleteMute(ctx context.Context, uid string) error {
	path := imapi.PathMutes + "/" + url.PathEscape(uid)
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}

// GetRateLimitConfig 获取聊天发送限流配置。
func (c *Client) GetRateLimitConfig(ctx context.Context) (*imapi.RateLimitConfig, error) {
	var res imapi.RateLimitConfig
	if err := c.do(ctx, http.MethodGet, imapi.PathRateLimit, nil, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// UpdateRateLimitConfig 更新聊天发送限流配置。
func (c *Client) UpdateRateLimitConfig(ctx context.Context, cfg imapi.RateLimitConfig) error {
	return c.do(ctx, http.MethodPut, imapi.PathRateLimit, cfg, nil, nil)
}

// PullEvents 拉取 after 之后的事件。
func (c *Client) PullEvents(ctx context.Context, after int64, limit int) (*imapi.EventsResponse, error) {
	path := fmt.Sprintf("%s?after=%d&limit=%d", imapi.PathEvents, after, limit)
	var res imapi.EventsResponse
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Health 检查 IM 服务端健康状态。
func (c *Client) Health(ctx context.Context) error {
	status, respBody, err := c.execute(ctx, http.MethodGet, imapi.PathServerHealth, nil, nil)
	if err != nil {
		return err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return statusError(http.MethodGet, imapi.PathServerHealth, status, respBody)
	}
	if len(bytes.TrimSpace(respBody)) == 0 {
		return nil
	}
	var env envelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		// 健康检查允许返回非统一响应包内容，2xx 即视为健康。
		return nil
	}
	if env.Code != 0 {
		return fmt.Errorf("imclient: %s 返回业务错误 code=%d msg=%s", imapi.PathServerHealth, env.Code, env.Msg)
	}
	return nil
}
