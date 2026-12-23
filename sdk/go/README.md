# im-sdk-go

[![CI](https://img.shields.io/github/actions/workflow/status/aurosk-star/im-sdk-go/ci.yml?branch=main&label=CI)](https://github.com/aurosk-star/im-sdk-go/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/aurosk-star/im-sdk-go?label=release&color=orange)](https://github.com/aurosk-star/im-sdk-go/releases)
[![Downloads](https://img.shields.io/github/downloads/aurosk-star/im-sdk-go/total?label=downloads&color=blue)](https://github.com/aurosk-star/im-sdk-go/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/aurosk-star/im-sdk-go.svg)](https://pkg.go.dev/github.com/aurosk-star/im-sdk-go)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[aurosk-IM](https://github.com/aurosk-star/aurosk-im) 服务端 API（`/api/im/v1`）与集群节点目录的 Go SDK，仅依赖标准库，要求 Go 1.21+。

- 仓库地址：https://github.com/aurosk-star/im-sdk-go
- 当前版本：`v1.0.0`（Apache-2.0）
- 相关仓库：[aurosk-im](https://github.com/aurosk-star/aurosk-im) · [im-sdk-node](https://github.com/aurosk-star/im-sdk-node) · [im-sdk-php](https://github.com/aurosk-star/im-sdk-php) · [im-sdk-js](https://github.com/aurosk-star/im-sdk-js)

## 安装

```bash
go get github.com/aurosk-star/im-sdk-go
```

## 使用

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	imclient "github.com/aurosk-star/im-sdk-go"
)

func main() {
	im := imclient.NewClient(
		"http://127.0.0.1:8081",
		"heart",   // app_id
		"app-key", // app_key
		imclient.WithTimeout(5*time.Second),
	)
	ctx := context.Background()

	// 同步用户资料
	if err := im.UpsertUser(ctx, "1001", imclient.UserProfile{
		Nickname: "张三",
		Avatar:   "https://cdn.example.com/a.png",
		Status:   "active",
	}); err != nil {
		log.Fatal(err)
	}

	// 签发客户端连接 token
	tok, err := im.IssueToken(ctx, "1001")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(tok.Token, tok.ExpiresAt)

	// 发送系统消息（可带幂等键）
	if _, err := im.SendSystemMessage(ctx, imclient.SystemMessageRequest{
		FromUID: "system",
		ToUID:   "1001",
		Type:    imclient.MessageTypeSystem,
		Content: "欢迎使用 IM",
	}, "welcome-1001"); err != nil {
		log.Fatal(err)
	}

	// 向在线用户推送实时通知
	delivered, err := im.Push(ctx, "1001", map[string]any{"kind": "notice"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("delivered:", delivered)

	// 强制登出 / 吊销 token
	if err := im.RevokeToken(ctx, "1001"); err != nil {
		log.Fatal(err)
	}
}
```

## 覆盖的接口

| 方法 | 说明 |
|---|---|
| `UpsertUser` | 同步用户资料 |
| `IssueToken` / `RevokeToken` | 签发客户端 token / 强制登出 |
| `SendSystemMessage` | 发送系统消息（支持 `Idempotency-Key`） |
| `Push` | 向在线用户推送实时通知 |
| `SetBlock` / `DeleteBlock` | 设置 / 取消拉黑关系 |
| `SetMute` / `DeleteMute` | 设置 / 取消禁言 |
| `GetRateLimitConfig` / `UpdateRateLimitConfig` | 读取 / 更新发送限流配置 |
| `PullEvents` | 游标拉取事件流 |
| `Health` | 健康检查 |

请求头自动携带 `X-App-Id` / `X-App-Key`，响应按 `{code,msg,data}` 统一包解析，非 2xx 或业务码非 0 返回错误（错误体截断到 512 字节）。

## 集群节点目录

`ClusterDirectory` 通过任意 IM 节点的 `GET /internal/v1/cluster/nodes`（`X-Internal-Token` 鉴权）获取完整存活节点列表，带 5 秒缓存与 seed 故障转移：

```go
dir := imclient.NewClusterDirectory(
	[]string{"http://10.0.0.11:8081", "http://10.0.0.12:8081"},
	"internal-token-0123456789",
)
nodes, err := dir.Nodes(ctx)
```

`ClusterNode` 包含 `node_id`、`grpc_addr`、`internal_url`、`public_base_url`、`public_ws_url`、`version`、`status`、`local`。

## 测试

```bash
go test ./...
```

## 生产包、版本与发版

- 当前版本 `v1.0.0`，遵循语义化版本；协议不兼容变更升级主版本号。
- **普通 push / PR 只运行 CI 测试与构建，不会发版。**
- 发版由 CI 完成：推送 `vX.Y.Z` 标签（或在 Actions 手动触发 `Release` 并填写版本号），CI 执行测试、生成源码生产包与 `SHA256SUMS`，创建/更新 GitHub Release 并上传资产，同时该 tag 作为 Go 模块版本。
- 生产包：GitHub Release 资产 `im-sdk-go-X.Y.Z.tar.gz`；Go 模块通过 `go get github.com/aurosk-star/im-sdk-go@vX.Y.Z` 使用。
