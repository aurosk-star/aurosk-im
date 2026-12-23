package im

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func waitDone(t *testing.T, c *Client, timeout time.Duration) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(timeout):
		t.Fatalf("等待连接关闭超时 (%v)", timeout)
	}
}

func isDone(c *Client) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

func TestRunSafelyRecoversPanic(t *testing.T) {
	ran := false
	runSafely("test.panic", func() {
		panic("boom")
	})
	runSafely("test.after", func() {
		ran = true
	})
	if !ran {
		t.Fatalf("runSafely should keep working after a panic")
	}
}

func TestHubBasic(t *testing.T) {
	h := NewHub(HubOptions{InstanceID: "test-instance"})
	defer h.Close()

	if got := h.InstanceID(); got != "test-instance" {
		t.Errorf("InstanceID = %q, 期望 test-instance", got)
	}
	if h.OnlineCount() != 0 {
		t.Errorf("初始在线数 = %d, 期望 0", h.OnlineCount())
	}
	if h.IsOnline("app", "u1") {
		t.Error("未注册用户不应在线")
	}
	if h.LocalClient("app", "u1") != nil {
		t.Error("未注册用户 LocalClient 应为 nil")
	}

	// nil 参数安全。
	h.Register(nil)
	h.Unregister(nil)

	c := NewClient("app", "u1", h, nil)
	h.Register(c)
	if !h.IsOnline("app", "u1") {
		t.Error("注册后应在线")
	}
	if h.OnlineCount() != 1 {
		t.Errorf("在线数 = %d, 期望 1", h.OnlineCount())
	}
	if h.LocalClient("app", "u1") != c {
		t.Error("LocalClient 应返回已注册连接")
	}
	// 不同 app 下相同 uid 互不影响。
	if h.IsOnline("other-app", "u1") {
		t.Error("不同 app 的相同 uid 不应视为在线")
	}

	// 本地投递成功，帧进入客户端发送队列。
	if ok := h.SendToUser("app", "u1", []byte("hello")); !ok {
		t.Fatal("在线用户 SendToUser 应返回 true")
	}
	select {
	case data := <-c.send:
		if string(data) != "hello" {
			t.Errorf("收到帧 = %q, 期望 hello", string(data))
		}
	default:
		t.Fatal("SendToUser 后发送队列中应有帧")
	}

	// 离线用户返回 false。
	if ok := h.SendToUser("app", "nobody", []byte("x")); ok {
		t.Error("离线用户 SendToUser 应返回 false")
	}

	h.Unregister(c)
	if h.IsOnline("app", "u1") {
		t.Error("注销后不应在线")
	}
	if h.OnlineCount() != 0 {
		t.Errorf("注销后在线数 = %d, 期望 0", h.OnlineCount())
	}
	if h.LocalClient("app", "u1") != nil {
		t.Error("注销后 LocalClient 应为 nil")
	}
	if ok := h.SendToUser("app", "u1", []byte("x")); ok {
		t.Error("注销后 SendToUser 应返回 false")
	}
}

func TestHubKeyHelpers(t *testing.T) {
	if got := userKey("app", "uid"); got != "app\x00uid" {
		t.Errorf("userKey = %q", got)
	}
}

func TestHubReplaceConnection(t *testing.T) {
	h := NewHub(HubOptions{InstanceID: "replace"})
	defer h.Close()

	oldClient := NewClient("app", "u1", h, nil)
	h.Register(oldClient)

	newClient := NewClient("app", "u1", h, nil)
	h.Register(newClient)

	// 旧连接应被关闭，新连接保留。
	waitDone(t, oldClient, time.Second)
	if isDone(newClient) {
		t.Fatal("新连接不应被关闭")
	}
	if h.LocalClient("app", "u1") != newClient {
		t.Error("LocalClient 应指向新连接")
	}
	if h.OnlineCount() != 1 {
		t.Errorf("在线数 = %d, 期望 1", h.OnlineCount())
	}
	if !h.IsOnline("app", "u1") {
		t.Error("替换后用户仍应在线")
	}

	// 旧连接迟到的 Unregister 不应删除新连接与在线状态。
	h.Unregister(oldClient)
	if h.LocalClient("app", "u1") != newClient {
		t.Error("旧连接 Unregister 不应移除新连接")
	}
	if !h.IsOnline("app", "u1") {
		t.Error("旧连接 Unregister 不应影响在线状态")
	}
	if h.OnlineCount() != 1 {
		t.Errorf("旧连接 Unregister 后在线数 = %d, 期望 1", h.OnlineCount())
	}

	// 同一连接重复注册不应关闭自己。
	h.Register(newClient)
	if isDone(newClient) {
		t.Error("同一连接重复注册不应关闭自身")
	}

	h.Unregister(newClient)
	if h.OnlineCount() != 0 || h.IsOnline("app", "u1") {
		t.Error("新连接注销后应离线")
	}
}

func TestHubClientCloseAndEnqueue(t *testing.T) {
	h := NewHub(HubOptions{InstanceID: "client"})
	defer h.Close()

	c := NewClient("app", "u1", h, nil)
	if !c.Enqueue([]byte("a")) {
		t.Fatal("正常入队应返回 true")
	}
	select {
	case data := <-c.send:
		if string(data) != "a" {
			t.Errorf("收到帧 = %q, 期望 a", string(data))
		}
	default:
		t.Fatal("入队后应可读到帧")
	}

	// 填满发送缓冲（容量 256）。
	for i := 0; i < cap(c.send); i++ {
		if !c.Enqueue([]byte{byte(i)}) {
			t.Fatalf("第 %d 次入队应成功", i)
		}
	}
	// 缓冲满时应返回 false 并触发关闭连接。
	if c.Enqueue([]byte("overflow")) {
		t.Fatal("缓冲满时入队应返回 false")
	}
	waitDone(t, c, 2*time.Second)

	// 关闭后入队返回 false；Close 幂等。
	if c.Enqueue([]byte("after-close")) {
		t.Error("关闭后入队应返回 false")
	}
	c.Close()
	c.Close()
	if !isDone(c) {
		t.Error("Close 后 Done 应关闭")
	}
}

func TestHubHandleIncomingQueueFullSendsErrorFrame(t *testing.T) {
	// QueueSize=1 且不启动 worker，第二次入队会命中队列满分支。
	h := NewHub(HubOptions{QueueSize: 1, Workers: 1, InstanceID: "queue-full"})
	defer h.Close()

	c := NewClient("app", "u1", h, nil)
	h.Register(c)

	msg := &imapi.WSMessage{Type: imapi.WSTypePing}
	h.HandleIncoming("app", "u1", msg) // 占满队列
	h.HandleIncoming("app", "u1", msg) // 队列满，应向本地连接发送 error 帧

	select {
	case frame := <-c.send:
		var wsMsg imapi.WSMessage
		if err := json.Unmarshal(frame, &wsMsg); err != nil {
			t.Fatalf("error 帧不是合法 JSON: %v", err)
		}
		if wsMsg.Type != imapi.WSTypeError {
			t.Errorf("帧类型 = %q, 期望 %q", wsMsg.Type, imapi.WSTypeError)
		}
		var payload imapi.ErrorPayload
		if err := json.Unmarshal(wsMsg.Payload, &payload); err != nil {
			t.Fatalf("error 帧负载解析失败: %v", err)
		}
		if payload.Message == "" {
			t.Error("error 帧应包含非空错误信息")
		}
	default:
		t.Fatal("队列满时应向本地连接发送 error 帧")
	}

	// 队列满且用户不在线时不应 panic 或阻塞。
	h.HandleIncoming("app", "offline-user", msg)
}

func TestHubStartProcessesIncoming(t *testing.T) {
	h := NewHub(HubOptions{QueueSize: 128, Workers: 1, InstanceID: "worker"})
	received := make(chan string, 1)
	h.SetMessageHandler(func(ctx context.Context, appID, uid string, msg *imapi.WSMessage) {
		received <- appID + ":" + uid + ":" + msg.Type
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Start(ctx)
	h.Start(ctx) // 幂等，不应重复启动 worker

	msg := &imapi.WSMessage{Type: imapi.WSTypePing}
	h.HandleIncoming("app-1", "user-1", msg)

	select {
	case got := <-received:
		if got != "app-1:user-1:ping" {
			t.Errorf("handler 收到 = %q, 期望 app-1:user-1:ping", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 handler 处理入站消息超时")
	}

	// 未设置 handler 时入站消息也不应导致 panic。
	h.SetMessageHandler(nil)
	h.HandleIncoming("app-1", "user-1", msg)
	h.Close()
	h.Close()
}

func TestHubClose(t *testing.T) {
	h := NewHub(HubOptions{InstanceID: "close"})
	c1 := NewClient("app", "u1", h, nil)
	c2 := NewClient("app", "u2", h, nil)
	h.Register(c1)
	h.Register(c2)
	if h.OnlineCount() != 2 {
		t.Fatalf("在线数 = %d, 期望 2", h.OnlineCount())
	}

	h.Close()
	if !isDone(c1) || !isDone(c2) {
		t.Error("Close 应关闭所有连接")
	}
	if h.OnlineCount() != 0 {
		t.Errorf("Close 后在线数 = %d, 期望 0", h.OnlineCount())
	}
	if h.IsOnline("app", "u1") || h.LocalClient("app", "u1") != nil {
		t.Error("Close 后应清理所有连接")
	}
	if h.SendToUser("app", "u1", []byte("x")) {
		t.Error("Close 后 SendToUser 应返回 false")
	}
	// 幂等。
	h.Close()
}

func TestHubConcurrentOperations(t *testing.T) {
	h := NewHub(HubOptions{QueueSize: 64, InstanceID: "concurrent"})
	defer h.Close()

	const workers = 8
	const iters = 40
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			uid := fmt.Sprintf("u%d", i)
			for j := 0; j < iters; j++ {
				c := NewClient("app", uid, h, nil)
				h.Register(c)
				c.Enqueue([]byte("x"))
				h.SendToUser("app", uid, []byte("y"))
				h.IsOnline("app", uid)
				h.LocalClient("app", uid)
				h.OnlineCount()
				h.Unregister(c)
				c.Close()
			}
		}(i)
	}

	// 多个协程竞争同一用户，验证替换/注销并发安全。
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				c := NewClient("app", "shared", h, nil)
				h.Register(c)
				h.SendToUser("app", "shared", []byte("z"))
				h.IsOnline("app", "shared")
				h.Unregister(c)
				c.Close()
			}
		}()
	}

	wg.Wait()
}
