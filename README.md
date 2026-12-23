<p align="center">
  <img src="assets/logo.svg" width="88" height="88" alt="aurosk-IM logo" />
</p>

<h1 align="center">aurosk-IM</h1>

<p align="center">
  <img src="assets/banner.png" alt="aurosk-IM banner" width="100%" />
</p>

[![CI](https://img.shields.io/github/actions/workflow/status/aurosk-star/aurosk-im/ci.yml?branch=main&label=CI)](https://github.com/aurosk-star/aurosk-im/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/aurosk-star/aurosk-im?label=release&color=orange)](https://github.com/aurosk-star/aurosk-im/releases)
[![Docker](https://img.shields.io/github/actions/workflow/status/aurosk-star/aurosk-im/release.yml?label=docker&logo=github)](https://github.com/aurosk-star/aurosk-im/actions/workflows/release.yml)
[![GHCR](https://img.shields.io/badge/GHCR-ghcr.io%2Faurosk--star%2Faurosk--im-blue?logo=github)](https://github.com/aurosk-star/aurosk-im/pkgs/container/aurosk-im)
[![Go](https://img.shields.io/github/go-mod/go-version/aurosk-star/aurosk-im?label=go)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

独立部署、多租户的即时通讯（IM）服务，采用「主程序轻接入 + 客户端直连 IM」的服务形态。

- 主程序只需配置 IM 的 **API 地址 + APP ID + APP KEY**，通过服务端 API 单向同步用户资料、拉黑、禁言、限流配置与系统消息。
- 客户端从主程序获取 IM 地址与 token 后**直连 IM**：REST 调用客户端 API，WebSocket 连接 `/ws`。
- 所有 WebSocket（聊天 + 通知）统一由 IM 单一连接承载。
- IM **不回调主程序**，不共享主程序的数据库、Redis 或内网。
- IM 自带 MongoDB（默认数据库 `heart_im`，**必须为副本集**），不依赖 Redis；消息限流、登录失败锁定、在线状态和集群 Seed 均使用 MongoDB 原子操作/TTL 跨节点共享。

## 特性

- 多租户：所有数据按 `app_id` 隔离，应用凭证使用 SHA-256 哈希 + 常量时间校验；禁用应用会立即拦截客户端 REST/WS，并断开该应用在线连接。
- 会话与消息：单聊与群聊会话、会话内自增 `seq`、游标分页、未读数、已读回执、2 分钟内撤回、会话内消息搜索；支持 `client_msg_id` / `Idempotency-Key` 幂等发送。
- 群聊：支持创建群聊、群列表/详情、群资料更新、成员添加/移除/退群、管理员设置与群主转让（群主/管理员/成员三级权限，成员上限 500，并发添加有原子上限保护）；群消息向除发送者外全部成员投递，群已读按成员维度记录；群生命周期写入事件流并向成员推送 `group_event` WS 帧。
- 消息类型：`text` / `image` / `voice` / `video` / `note`（客户端），系统消息额外支持 `system`；正文原样存储（不做 HTML 剥离），服务端校验长度、控制字符、媒体 URL 与元数据大小。
- WebSocket：连接建立下发本地未读会话 `sync` 帧；支持 `message`/`read`/`typing`/`recall`/`ping` 入站与 `message`/`ack`/`read_sync`/`recall`/`typing`/`pong`/`notif`/`group_event`/`rate_limit`/`error` 出站；新连接替换旧连接；发送缓冲满主动断开促重连；入站帧与 goroutine 均带 panic 保护。
- 通知推送与离线边界：`POST /api/im/v1/push` 仅向**在线**连接下发 `notif` 帧，不持久化；本服务不集成 APNs/FCM/厂商离线推送，App 被杀或离线后需由业务侧接入推送通道，或在下次上线时通过会话未读/消息拉取补偿。
- 安全：客户端与管理端使用独立 JWT secret 且启动时拒绝弱密钥/默认值；管理端登录与服务端鉴权失败按 IP/账号限流锁定（5 次/15 分钟，MongoDB 跨节点共享，异常时降级内存）；用户 token 带版本号，支持登出/强制下线与用户状态鉴权；统一 1MB 请求体上限、HTTP 读写超时与安全响应头。
- 系统消息：跳过限流、禁言、拉黑检查，支持 `Idempotency-Key` 幂等；自动确保系统账号与会话对端用户记录一致。
- 限流与风控：按应用配置分钟/日发送上限（默认 30/500，0 表示不限制）；禁言与双向拉黑校验；本地 2 秒缓存；使用 MongoDB 单文档原子 pipeline 完成分钟/日计数与限额判断，跨节点共享；MongoDB 异常时降级到进程内滑动窗口，内存窗口定期清理并有容量上限。
- 事件流与可观测性：发送消息写入 `message.created` 事件，提供 `GET /api/im/v1/events` 游标拉取，7 天 TTL 自动清理；新增请求 ID/结构化访问日志、管理端写操作审计日志、`/metrics` Prometheus 文本指标、`/ready` 就绪检查与 `/health` MongoDB 状态。
- 多实例扩展：启用 `cluster` 后节点通过 memberlist（SWIM）去中心化发现，节点间 gRPC 直连投递，在线状态、消息限流与登录失败锁定均通过 MongoDB 副本集跨节点共享；集群 Seed 持久化在 MongoDB，可在管理后台动态添加，无需重启节点。
- 管理端：内置监控面板 `/admin/` 由 `admin-web`（Vite + React Router + shadcn/ui）构建后内嵌于 Go 二进制，列表统一使用 shadcn Base Data Table，滚动区域使用 ScrollArea，提供总览、在线用户、集群节点、会话与消息、**独立群聊管理页**、用户、事件流、**运行日志**（访问/审计/错误日志实时查看与检索）、限流配置。
- 数据迁移：`cmd/im-migrate` 支持 PostgreSQL → MongoDB 幂等迁移、可选 Redis 禁言 TTL 迁移与只读校验；消息按主键 keyset 流式分批读写，校验使用聚合批量查询，支持中断后直接重跑续迁。
- 健康检查：`/health`、`/ready` 与 `/api/im/v1/health` 返回 MongoDB 状态，依赖异常返回 503。

## 目录结构

```text
aurosk-IM/
├── cmd/
│   ├── im/                     # IM 服务入口
│   └── im-migrate/             # PostgreSQL → MongoDB 迁移工具入口
├── admin-web/                  # 内置监控面板源码（Vite + React Router + shadcn/ui，构建后嵌入 internal/adminui/dist）
├── internal/
│   ├── adminui/                # 内置监控面板静态资源（go:embed）
│   ├── config/                 # 配置加载、默认值、环境变量覆盖与校验
│   ├── im/                     # IM 核心实现（HTTP/WS、Hub、Store、限流、鉴权、管理 API、Origin 校验）
│   ├── imapi/                  # 主程序/客户端共享的 DTO、协议与路径常量
│   ├── imclient/               # 主程序调用 IM 服务端 API 的 HTTP SDK
│   └── migrate/                # 迁移实现（PG/Redis 数据源、构建文档、校验）
├── config/
│   ├── im.example.yaml         # 容器/生产配置示例
│   └── im.local.example.yaml   # 本地开发配置示例
├── deploy/
│   ├── Dockerfile              # 多阶段构建 im 与 im-migrate
│   ├── docker-compose.im.yml   # 单机（默认单节点集群）：MongoDB 副本集 + IM 服务
│   └── docker-compose.cluster.yml # 集群示例：3 节点 MongoDB 副本集 + 3 个 IM 节点
├── docs/
│   ├── architecture.md         # 架构设计
│   ├── api.md                  # HTTP API 与 WebSocket 协议
│   ├── deployment.md           # 部署、反向代理、多实例、灰度与回滚
│   └── migration.md            # 数据迁移指南
├── sdk/
│   ├── README.md               # SDK 总览、仓库地址、安装/测试/发版说明
│   ├── go/                     # 对应 github.com/aurosk-star/im-sdk-go
│   ├── node/                   # 对应 github.com/aurosk-star/im-sdk-node
│   ├── php/                    # 对应 github.com/aurosk-star/im-sdk-php
│   └── js/                     # 对应 github.com/aurosk-star/im-sdk-js
├── scripts/
│   ├── smoke.sh                # curl 冒烟脚本
│   ├── check-boundaries.sh     # 依赖边界检查（禁止依赖主服务内部包）
│   ├── check-coverage.sh       # 分包子句覆盖率门禁（默认 >= 80%）
│   └── sync-sdks.sh            # 从独立 GitHub 仓库同步 sdk/ 副本
├── deploy.sh                   # 交互式部署引导脚本（单实例/集群/仅生成配置）
├── .github/workflows/ci.yml    # CI：构建、vet、race 测试、覆盖率门禁、镜像构建/扫描、admin-web 与 SDK 测试
├── go.mod
└── go.sum
```

## 快速开始

### 方式一：交互式部署脚本（推荐）

```bash
bash deploy.sh
```

远程执行模式（会直接运行远端脚本，执行前请先校验来源与内容）：

```bash
# 推荐：先下载、审阅并校验，再执行
curl -fsSL https://raw.githubusercontent.com/<owner>/<repo>/main/deploy.sh -o /tmp/deploy.sh
less /tmp/deploy.sh
sha256sum /tmp/deploy.sh   # 与发布页/仓库中的校验和比对
bash /tmp/deploy.sh

# 或仅信任固定 commit 的原始地址
bash <(curl -fsSL https://raw.githubusercontent.com/<owner>/<repo>/<commit-sha>/deploy.sh)
```

脚本会逐项引导端口、对外地址、时区、Metrics Token、CORS、MongoDB、JWT 密钥、默认应用、管理员账号、集群参数以及镜像来源（GHCR 预构建镜像或本地源码构建），生成权限为 600 的 `.env`（或本地 `config/im.generated.yaml`），并可立即启动服务。管理员密码不会在终端摘要中回显，请从生成的 `.env` / YAML 文件查看。

### 方式二：Docker Compose 手动部署

```bash
export IM_TOKEN_SECRET="$(openssl rand -hex 32)"
export IM_ADMIN_TOKEN_SECRET="$(openssl rand -hex 32)"   # 必须与 IM_TOKEN_SECRET 不同
export IM_BOOTSTRAP_APP_KEY="$(openssl rand -hex 24)"     # 至少 16 字符
export IM_ADMIN_PASSWORD="$(openssl rand -hex 12)"        # 至少 8 字符
docker compose -f deploy/docker-compose.im.yml up -d --build
curl http://localhost:8081/health
# {"status":"ok","service":"aurosk-im","mongo":"ok"}

# 打开内置监控面板：http://localhost:8081/admin/
# 管理员账号 IM_ADMIN_USERNAME（默认 admin）/ IM_ADMIN_PASSWORD，
# 也可使用应用凭证（IM_BOOTSTRAP_APP_ID + IM_BOOTSTRAP_APP_KEY）登录。

IM_APP_KEY="$IM_BOOTSTRAP_APP_KEY" bash scripts/smoke.sh
```

### 方式三：使用预构建 GHCR 镜像

发版 tag `v*` 由 CI 自动构建并推送多架构镜像到 GitHub Container Registry：

```bash
docker pull ghcr.io/aurosk-star/aurosk-im:latest
# 或指定版本
docker pull ghcr.io/aurosk-star/aurosk-im:0.0.2
```

镜像入口与 `/etc/im/im.yaml` 默认配置与 Compose 部署一致，可直接配合 `deploy/docker-compose.im.yml` 使用。

### 方式四：本地 Mongo 副本集 + `go run`

```bash
# 1. 启动本地单节点副本集（成员地址为 127.0.0.1:27017）
docker run -d --name im-mongo-local \
  -p 127.0.0.1:27017:27017 \
  -v im_mongo_local_data:/data/db \
  mongo:7 --replSet rs0 --bind_ip_all
docker exec im-mongo-local mongosh --quiet --eval '
  rs.initiate({_id: "rs0", members: [{_id: 0, host: "127.0.0.1:27017"}]})
'

# 2. 准备本地配置并启动 IM
cp config/im.local.example.yaml config/im.local.yaml
go run ./cmd/im -config config/im.local.yaml

# 3. 验证
curl http://localhost:8081/health
```

> 单机部署默认以单节点集群运行（`cluster.enabled=true`、`seeds` 留空，节点自身即 1 个成员）；多节点只需配置 `seeds` 或后台添加节点即可扩容，在线状态、限流和登录失败计数通过 MongoDB 副本集共享。

## 配置说明

复制 `config/im.example.yaml`（或 `config/im.local.example.yaml`）为 `config/im.yaml`（或 `config/im.local.yaml`）后修改，也可通过环境变量覆盖（优先级高于 YAML）。完整配置项与环境变量见 [docs/deployment.md](docs/deployment.md#6-配置说明)。

主要配置块：

- `server`：`port`（默认 8081）、`public_base_url`、`public_ws_url`、`timezone`（监控统计时区，默认 `Asia/Shanghai`）
- `mongo`：`uri`、`database`（默认 `heart_im`）、`connect_timeout`（默认 `10s`）
- `cluster`：`enabled`、`node_id`、`bind_addr`、`bind_port`、`advertise_addr`、`advertise_port`、`grpc_addr`（节点间 gRPC 对外地址，启用时必填）、`internal_url`（兼容字段）、`seeds`、`secret_key`、`internal_token`
- `auth`：`token_secret`（必需，客户端 JWT，至少 32 字符且拒绝弱默认值）、`admin_token_secret`（必需，管理端 JWT，至少 32 字符且必须与 `token_secret` 不同）、`token_ttl`（默认 `24h`）、`bootstrap_app_id` / `bootstrap_app_key`（至少 16 字符）/ `bootstrap_app_name`
- `admin`：监控面板管理员账号 `username`（默认 `admin`）、`password`（至少 8 字符；留空则仅允许应用凭证登录）、`token_ttl`（默认 `12h`）
- `cors.origin_whitelist`：Origin 白名单，支持 `http://localhost:*` 端口通配符

主程序侧配置示例：

```yaml
im:
  mode: im
  base_url: https://im.example.com
  ws_url: wss://im.example.com/ws
  app_id: heart
  app_key: ${IM_APP_KEY}
```

## 核心接口摘要

服务端 API（前缀 `/api/im/v1`，请求头 `X-App-Id` + `X-App-Key`）：

- `PUT /users/{uid}`：同步用户资料（非 `active` 状态会立即断开在线连接）
- `POST /users/{uid}/token`：签发客户端 token（HS256 JWT，默认 24h，携带 token 版本号）
- `POST /users/{uid}/logout`：吊销该用户全部 token 并断开在线连接
- `POST /messages/system`：发送系统消息（支持 `Idempotency-Key` 幂等）
- `POST /push`：向在线用户推送 WS `notif` 帧
- `PUT/DELETE /blocks/{blocker}/{blocked}`：拉黑/取消拉黑
- `PUT/DELETE /mutes/{uid}`：禁言/解除禁言
- `GET/PUT /config/rate-limit`：读取/更新限流配置
- `GET /events?after=&limit=`：按游标拉取事件（`message.created`）
- `GET /health`、`GET /api/im/v1/health`：健康检查

客户端 API（前缀 `/api/v1/conversations`，请求头 `Authorization: Bearer <token>`；群聊接口前缀 `/api/v1/groups`）：

- `GET ""`：会话列表（支持 `limit` / `offset` 分页，批量查询在线状态）
- `POST ""`：进入/创建会话
- `GET /{id}/messages?cursor=&page_size=`：消息分页
- `GET /{id}/messages/search?q=&cursor=&page_size=`：消息搜索
- `POST /{id}/messages`：发送消息（支持 `client_msg_id` 或 `Idempotency-Key` 幂等；正文 ≤ 4096 字符、媒体 URL ≤ 2048 字符、媒体元数据 ≤ 4096 字节）
- `POST /{id}/read`：标记已读
- `POST /{id}/messages/{msgId}/recall`：撤回消息（发送者 2 分钟内）
- 群聊：`GET/POST /api/v1/groups`、`GET/PUT /api/v1/groups/{id}`、`POST /api/v1/groups/{id}/members`、`DELETE /api/v1/groups/{id}/members/{uid}`、`PUT /api/v1/groups/{id}/members/{uid}/role`、`POST /api/v1/groups/{id}/leave`

WebSocket：

- `GET /ws`（`Sec-WebSocket-Protocol: heart-im, token.<token>` 或 `Authorization: Bearer <token>`）：连接后下发 `sync` 帧；入站 `message`/`read`/`typing`/`recall`/`ping`，出站 `message`/`ack`/`read_sync`/`recall`/`typing`/`pong`/`notif`/`group_event`/`rate_limit`/`error`。群创建/资料变更/成员增减/角色变更/转让/解散会向相关成员推送 `group_event`。

内置监控面板与集群视图：

- `GET /admin/`：内置监控面板（`/` 与 `/admin` 自动跳转，`admin-web` Vite 构建产物内嵌）；提供总览、在线用户、集群节点、会话/消息、**群聊管理**、用户、事件流、运行日志、限流配置页面。
- 管理 API（前缀 `/api/admin/v1`，`POST /login` 登录后携带 `Authorization: Bearer <admin_token>`）：
  - `GET /apps`、`GET /overview?app_id=`、`GET /online-users?app_id=&q=&limit=&offset=`、`GET /nodes`
  - `GET /conversations?app_id=&uid=&limit=&offset=`、`GET /conversations/{id}/messages?app_id=&cursor=&page_size=`
  - `GET /groups?app_id=&q=&limit=&offset=`、`GET /groups/{id}`、`PUT /groups/{id}`、`DELETE /groups/{id}`、`DELETE /groups/{id}/members/{uid}`
  - `GET /users?app_id=&q=&limit=&offset=`、`POST /users/{uid}/logout?app_id=`、`GET /events?app_id=&limit=`、`GET /logs?level=&q=&limit=&offset=`、`GET/PUT /rate-limit?app_id=`
- 运维接口：`GET /health`、`GET /ready`、`GET /metrics`（Prometheus 文本格式）。

### 两套管理台定位

- **内置 `internal/adminui`**：默认管理台，静态资源通过 `go:embed` 打进 IM 二进制，随服务直接访问 `http://<host>:8081/admin/`，零额外部署，适合运维与日常监控。
- **`admin-web/`**：内置监控面板的 Vite + React Router + shadcn/ui 源码。修改前端后执行 `scripts/build-adminui.sh`（内部运行 `npm run build`）构建并复制到 `internal/adminui/dist`，随后重新编译 IM 二进制即可内置；也可用 `npm run dev` 单独开发调试（页面挂载在 `/admin/`，`/api` 代理到本地 IM）。

集群部署：启用 `cluster` 后，所有实例共享同一个 MongoDB 副本集，并使用相同的 `auth.token_secret`、`auth.admin_token_secret`、`cluster.secret_key`、`cluster.internal_token`；节点通过 memberlist（SWIM）自动发现，跨节点消息投递走 gRPC，在线状态存 MongoDB `presence` 集合，消息限流与登录失败锁定使用 MongoDB 原子计数。集群 Seed 保存在 MongoDB，可在监控面板「集群节点」页动态添加/删除，无需重启节点。详见 [docs/deployment.md](docs/deployment.md#9-多实例部署)。

详细协议、错误码与示例见 [docs/api.md](docs/api.md)。

## 测试

```bash
# 单元测试（集成测试在未设置环境变量时自动跳过）
go test ./...

# 带 MongoDB 集成测试（MongoDB 需为副本集）
IM_TEST_MONGO_URI="mongodb://127.0.0.1:27017/?replicaSet=rs0" \
go test ./...

# 覆盖率（每个 internal/* 包要求 >= 80%，需带集成环境运行）
go test ./... -coverprofile=coverage.out
./scripts/check-coverage.sh coverage.out 80

# SDK 副本测试（独立仓库负责正式发版，见 sdk/README.md）
cd sdk/go && go test ./...
cd sdk/node && npm ci && npm test
cd sdk/js && npm ci && npm test
php sdk/php/tests/run.php
```

## SDK

SDK 文件统一放在 [`sdk/`](sdk/README.md) 下，同时各自维护独立 GitHub 仓库（独立仓库为发布源，通过 `scripts/sync-sdks.sh` 同步到本目录）：

- SDK 总览、安装、测试与 CI 发版说明：[sdk/README.md](sdk/README.md)
- Go 服务端 SDK：[aurosk-star/im-sdk-go](https://github.com/aurosk-star/im-sdk-go)
- Node.js / TypeScript 服务端 SDK：[aurosk-star/im-sdk-node](https://github.com/aurosk-star/im-sdk-node)
- PHP 服务端 SDK：[aurosk-star/im-sdk-php](https://github.com/aurosk-star/im-sdk-php)
- TypeScript 客户端 SDK（浏览器 / React Native）：[aurosk-star/im-sdk-js](https://github.com/aurosk-star/im-sdk-js)

发版由独立仓库 CI 完成：普通 push 仅测试；推送 `vX.Y.Z` tag 或在 Actions 手动触发 `Release` 后，CI 校验版本、测试、构建生产包与 `SHA256SUMS` 并创建/更新 GitHub Release。

## 数据迁移与文档

- 数据迁移：[docs/migration.md](docs/migration.md)
- 架构设计：[docs/architecture.md](docs/architecture.md)
- API 文档：[docs/api.md](docs/api.md)
- 部署运维：[docs/deployment.md](docs/deployment.md)
- 冒烟脚本：[scripts/smoke.sh](scripts/smoke.sh)

迁移命令示例：

```bash
go run ./cmd/im-migrate \
  -pg-dsn "postgres://heart:heart123@127.0.0.1:5433/heart?sslmode=disable" \
  -mongo-uri "mongodb://127.0.0.1:27017/heart_im?replicaSet=rs0" \
  -mongo-db heart_im \
  -app-id heart \
  -verify-only
```
