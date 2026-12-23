package im

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

// Client 表示一条客户端 WebSocket 连接。
type Client struct {
	appID     string
	uid       string
	hub       *Hub
	conn      *websocket.Conn
	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

// NewClient 创建客户端连接包装。
func NewClient(appID, uid string, hub *Hub, conn *websocket.Conn) *Client {
	return &Client{
		appID: appID,
		uid:   uid,
		hub:   hub,
		conn:  conn,
		send:  make(chan []byte, 256),
		done:  make(chan struct{}),
	}
}

// Close 幂等关闭连接；不关闭 send channel，避免并发发送 panic。
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}

// Enqueue 非阻塞入队一帧；缓冲满时关闭连接促使其重连补齐。
func (c *Client) Enqueue(data []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- data:
		return true
	case <-c.done:
		return false
	default:
		slog.Warn("im ws send buffer full, closing connection", "app_id", c.appID, "uid", c.uid)
		go c.Close()
		return false
	}
}

// Done 返回关闭信号通道。
func (c *Client) Done() <-chan struct{} { return c.done }

// ReadPump 读取客户端帧并交给 Hub 有界队列处理。
func (c *Client) ReadPump() {
	defer func() {
		recoverGoroutine("client.ReadPump")
		c.hub.Unregister(c)
		c.Close()
	}()
	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg imapi.WSMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			if frame, ferr := imapi.MarshalFrame(imapi.WSTypeError, imapi.ErrorPayload{Message: "消息格式错误"}); ferr == nil {
				c.Enqueue(frame)
			}
			continue
		}
		c.hub.HandleIncoming(c.appID, c.uid, &msg)
	}
}

// WritePump 写出队列帧并定期发送 ping。
func (c *Client) WritePump() {
	defer recoverGoroutine("client.WritePump")
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				c.Close()
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.Close()
				return
			}
		}
	}
}
