# aurosk-IM API 文档

本文档描述 aurosk-IM 独立 IM 服务对外提供的 HTTP API 与 WebSocket 协议。所有接口均由 IM 服务自身提供，IM 不回调主程序，也不访问主程序的数据库或 Redis。

- 服务端 API 前缀：`/api/im/v1`（主程序调用，应用级鉴权）
- 客户端 API 前缀：`/api/v1`（客户端直连，用户级 Bearer Token 鉴权）
- WebSocket：`/ws`（子协议 `heart-im, token.<client_token>` 或 `Authorization: Bearer`）
- 健康检查与运维：`/health`、`/ready`、`/api/im/v1/health`、`/metrics`

## 1. 通用约定

### 1.1 统一响应包

除健康检查外，所有 HTTP 接口均返回统一 JSON 响应包：

```json
{
  "code": 0,
  "msg": "ok",
  "data": {}
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `code` | int | `0` 表示成功；`-1` 表示业务/请求错误；`1000` 表示客户端鉴权失败 |
| `msg` | string | 成功时为 `ok`，失败时为中文错误信息 |
| `data` | any | 业务数据，失败时为 `null` |

错误响应使用对应的 HTTP 状态码，并返回 `{"code":-1,"msg":"...","data":null}`；客户端鉴权失败返回 `{"code":1000,"msg":"...","data":null}`。

所有接口请求体上限为 **1MB**，超过返回 HTTP 413；服务端对消息正文、媒体地址、媒体元数据与 `client_msg_id` 做长度/格式校验（见 4.5）。

### 1.2 服务端 API 鉴权

服务端 API（`/api/im/v1/*`，健康检查除外）通过请求头携带应用凭证：

```http
X-App-Id: heart
X-App-Key: <app_key>
```

- 缺失 `X-App-Id` 或 `X-App-Key`：HTTP 401，`code=-1`，`msg="缺少应用凭证"`
- 应用不存在：HTTP 401，`code=-1`，`msg="应用不存在"`
- 应用密钥错误：HTTP 401，`code=-1`，`msg="应用密钥错误"`
- 应用被禁用：HTTP 403，`code=-1`，`msg="应用已禁用"`
- 同一 IP 对同一应用连续鉴权失败达到 5 次后锁定 15 分钟：HTTP 429，`msg="鉴权失败次数过多，请稍后重试"`

服务端存储的是 `app_key` 的 SHA-256 哈希，校验使用常量时间比较。

### 1.3 客户端鉴权

客户端 API 与 WebSocket 使用主程序签发的用户级 token：

```http
Authorization: Bearer <token>
```

- token 为 HS256 JWT，由 IM 服务通过 `POST /api/im/v1/users/{uid}/token` 签发（主程序调用后下发给客户端）。
- claims 包含 `app_id`、`uid`、`ver`（token 版本号）、`exp`、`iat`，默认有效期 24 小时（由 `auth.token_ttl` 配置）。
- 每次客户端 REST/WS 请求都会校验：应用存在且未禁用、用户存在且 `status` 为空或 `active`、`ver` 等于用户当前 `token_version`。
- 缺少 token：HTTP 401，`code=1000`，`msg="未认证"`
- token 无效或过期：HTTP 401，`code=1000`，`msg="Token 无效或已过期"`
- token 已吊销（版本号不匹配）：HTTP 401，`code=1000`，`msg="Token 已失效，请重新登录"`
- 应用已禁用：HTTP 403，`code=-1`，`msg="应用已禁用"`；用户被禁用：HTTP 403，`code=-1`，`msg="账号已被禁用"`

### 1.4 UID 兼容性（FlexUID）

`peer_id`、`sender_id`、`receiver_id`、`reader_id` 等用户标识字段使用 `FlexUID`：

- 请求解码时同时接受数字（`123`）与字符串（`"123"`）。
- 响应编码时，纯数字字符串输出为 JSON 数字（`123`），非数字字符串（如 `"system"`、`"u_abc"`）输出为 JSON 字符串。

### 1.5 时间格式

所有时间字段均为 UTC 的 RFC3339 字符串，例如 `2026-01-02T15:04:05Z`。未设置的时间字段在响应中为空字符串（或按字段定义省略）。

## 2. 健康检查与运维指标

### GET `/health`、GET `/ready`、GET `/api/im/v1/health`

无需鉴权。用于容器健康检查与负载均衡探活。`/ready` 与 `/health` 返回相同结构。

MongoDB 正常时返回 HTTP 200：

```json
{
  "status": "ok",
  "service": "aurosk-im",
  "mongo": "ok"
}
```

MongoDB 异常（2 秒内检查失败）时返回 HTTP 503：

```json
{
  "status": "error",
  "service": "aurosk-im",
  "mongo": "error"
}
```

### GET `/metrics`

若配置了 `server.metrics_token`（环境变量 `IM_METRICS_TOKEN`），需携带 `Authorization: Bearer <token>` 或 `X-Metrics-Token: <token>`，否则返回 401；未配置时仅允许本机回环地址（`127.0.0.1`/`::1`）访问，其他来源返回 401，生产环境建议配置令牌后由 Prometheus 携带令牌抓取。

无需鉴权，返回 Prometheus 文本格式指标（`text/plain; version=0.0.4`），包含 HTTP 请求/错误数、WS 当前/累计连接数、消息发送成功/失败数、限流命中、WS 投递失败、管理端登录失败与进程运行时长等。

## 3. 服务端 API（`/api/im/v1`）

以下接口均需 `X-App-Id` + `X-App-Key` 请求头。所有数据按 `app_id` 隔离，不同应用之间互不可见。

### 3.1 同步用户资料

`PUT /api/im/v1/users/{uid}`

主程序在用户注册、资料变更时调用，幂等 upsert。

请求体：

```json
{
  "nickname": "张三",
  "avatar": "https://cdn.example.com/a.png",
  "status": "active"
}
```

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `nickname` | string | 否 | 昵称 |
| `avatar` | string | 否 | 头像 URL |
| `status` | string | 否 | 状态，空值时默认写入 `active` |

响应 `data`：

```json
{
  "uid": "1001",
  "nickname": "张三",
  "avatar": "https://cdn.example.com/a.png",
  "status": "active"
}
```

`uid` 为空时返回 HTTP 400 `用户ID无效`。

### 3.2 签发客户端 Token

`POST /api/im/v1/users/{uid}/token`

按需创建用户（用户不存在时写入最小用户记录），并签发客户端 JWT。

请求体为空。

响应 `data`：

```json
{
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...",
  "expires_at": "2026-01-03T15:04:05Z"
}
```

- token 使用 `auth.token_secret` 以 HS256 签名，claims 含 `app_id`、`uid`、`exp`、`iat`。
- `uid` 为空时返回 HTTP 400 `用户ID无效`。

### 3.2.1 强制登出 / 吊销 Token

`POST /api/im/v1/users/{uid}/logout`

请求体为空。递增用户 `token_version` 并断开该用户在全部实例上的在线连接，使其已签发 token 立即失效；用户不存在返回 404。成功响应 `data` 为 `null`。

### 3.3 发送系统消息

`POST /api/im/v1/messages/system`

发送系统/通知类消息。**跳过限流、禁言、拉黑检查**，适用于系统通知、官方账号消息等。

请求头可选：

```http
Idempotency-Key: <幂等键>
```

同一应用下相同 `Idempotency-Key` 重复请求会返回首次创建的消息结果，不会重复写入。

请求体：

```json
{
  "from_uid": "system",
  "to_uid": "1001",
  "type": "text",
  "content": "欢迎使用 IM",
  "media_url": "",
  "media_meta": {}
}
```

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `from_uid` | string | 否 | 发送方，默认 `system` |
| `to_uid` | string | 是 | 接收方 |
| `type` | string | 否 | 消息类型，默认 `text`；支持 `text` / `image` / `voice` / `video` / `note` / `system` |
| `content` | string | 否 | 文本内容，原样存储（不做 HTML 剥离），按 4.5 相同规则校验长度与控制字符 |
| `media_url` | string | 否 | 媒体地址 |
| `media_meta` | object | 否 | 媒体元数据，空值写入 `{}` |

约束：

- `to_uid` 为空：HTTP 400 `接收方无效`
- `from_uid == to_uid`：HTTP 400 `不能给自己发送消息`
- 非法 `type`：HTTP 400 `不支持的消息类型`
- 会话不存在时自动创建（`from_uid` 与 `to_uid` 的二人会话）；系统账号与接收方用户不存在时会自动补齐最小用户记录
- 消息会写入事件流（`message.created`）并向接收方在线连接推送 WS `message` 帧
- 文本内容、媒体 URL、媒体元数据、`Idempotency-Key` 限制与 4.5 一致

响应 `data`：

```json
{
  "message_id": 10001,
  "conversation_id": 5001,
  "seq": 1,
  "created_at": "2026-01-02T15:04:05Z",
  "client_msg_id": ""
}
```

### 3.4 实时通知推送

`POST /api/im/v1/push`

向指定用户的在线 WebSocket 连接下发 `notif` 帧。

请求体：

```json
{
  "uid": "1001",
  "payload": {
    "type": "like",
    "post_id": 123
  }
}
```

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `uid` | string | 是 | 目标用户 |
| `payload` | any | 否 | 合法 JSON；为空时使用 `{}`，非法 JSON 返回 HTTP 400 `payload 不是合法 JSON` |

响应 `data`：

```json
{
  "delivered": true
}
```

- 用户在线（本实例或通过集群 presence 发现的其他节点）时下发 `{"type":"notif","payload":<payload>}` 并返回 `delivered=true`。
- 用户离线时返回 `delivered=false`，**不持久化**，不进入离线队列。

### 3.5 拉黑关系同步

`PUT /api/im/v1/blocks/{blocker}/{blocked}`：写入拉黑关系，幂等。

`DELETE /api/im/v1/blocks/{blocker}/{blocked}`：删除拉黑关系，幂等。

成功响应 `data` 为 `null`。

约束：

- `blocker` 或 `blocked` 为空：HTTP 400 `用户ID无效`
- `blocker == blocked`：HTTP 400 `不能拉黑自己`

拉黑生效范围：任一方拉黑另一方后，双方互发消息均被拒绝（HTTP 403 / WS `error` 帧）。

### 3.6 禁言同步

`PUT /api/im/v1/mutes/{uid}`：设置或更新禁言，幂等。

请求体：

```json
{
  "muted_until": "2026-01-03T00:00:00Z",
  "reason": "违规发言"
}
```

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `muted_until` | string | 是 | RFC3339 时间 |
| `reason` | string | 否 | 禁言原因 |

`DELETE /api/im/v1/mutes/{uid}`：解除禁言，幂等。

成功响应 `data` 为 `null`。

约束：

- `uid` 为空：HTTP 400 `用户ID无效`
- `muted_until` 为空：HTTP 400 `muted_until 不能为空`
- `muted_until` 非 RFC3339：HTTP 400 `muted_until 格式无效`
- 仅当 `muted_until` 晚于当前时间时视为禁言中；禁言用户发送消息返回 HTTP 403 `账号已被禁言`

### 3.7 聊天限流配置

`GET /api/im/v1/config/rate-limit`：读取当前应用的限流配置。

`PUT /api/im/v1/config/rate-limit`：更新限流配置，响应 `data` 为更新后的配置。

请求/响应体：

```json
{
  "per_minute": 30,
  "per_day": 500
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `per_minute` | int | 每分钟发送上限，默认 30 |
| `per_day` | int | 每日发送上限，默认 500 |

- `0` 表示该维度不限制；两项均为 `0` 时不限流。
- 任一字段为负数：HTTP 400 `限流配置不能为负数`。
- 触发限流时，客户端发送消息返回 HTTP 429（`code=-1`），WS 入站消息返回 `rate_limit` 帧。

### 3.8 事件拉取

`GET /api/im/v1/events?after=&limit=`

按事件 ID 游标拉取当前应用的事件，用于主程序侧异步消费/对账。

| 查询参数 | 默认值 | 说明 |
|----------|--------|------|
| `after` | `0` | 只返回 `id > after` 的事件；非法或负数返回 HTTP 400 `after 参数无效` |
| `limit` | `100` | 单次上限，最大 `500`（超过自动截断为 500）；非法或 `<=0` 返回 HTTP 400 `limit 参数无效` |

响应 `data`：

```json
{
  "events": [
    {
      "id": 1,
      "type": "message.created",
      "payload": {
        "conversation_id": 5001,
        "message_id": 10001,
        "from_uid": "system",
        "to_uid": "1001",
        "created_at": "2026-01-02T15:04:05Z"
      },
      "created_at": "2026-01-02T15:04:05Z"
    }
  ],
  "next_cursor": 1,
  "has_more": false
}
```

- 事件按 `_id` 升序返回。
- `next_cursor` 为本批最后一条事件的 ID；无事件时等于请求的 `after`。
- `has_more` 表示是否还有更多事件。
- 事件类型：`message.created`（消息发送）以及 `group.created` / `group.updated` / `group.member_joined` / `group.member_left` / `group.role_changed`（群聊生命周期）。
- `message.created` payload 中 `created_at` 为 RFC3339 字符串；单聊包含 `to_uid`，群聊包含 `group_id`（等于 `conversation_id`）与 `member_count`，不包含 `to_uid`。
- 事件集合带 7 天 TTL 索引，过期自动清理。

## 4. 客户端 API

以下接口均需 `Authorization: Bearer <token>`。token 中的 `app_id` 与 `uid` 决定数据范围，跨用户/跨租户访问返回 HTTP 403 `无权访问`。

会话与消息接口位于 `/api/v1/conversations`（4.1–4.7，同时支持单聊与群聊）；群聊管理接口位于 `/api/v1/groups`（4.8）。

路径参数 `{id}` 必须为正整数，否则返回 HTTP 400 `参数无效`；查询参数 `cursor` 必须为非负整数、`page_size` 必须为正整数，否则返回 HTTP 400 `参数无效`。

### 4.1 会话列表

`GET /api/v1/conversations?limit=&offset=`

| 查询参数 | 默认值 | 说明 |
|----------|--------|------|
| `limit` | `200` | 最大 `500`，超过自动截断 |
| `offset` | `0` | 偏移量 |

在线状态通过本地连接与集群 MongoDB presence 批量查询。

响应 `data` 为 `ConvResp` 数组：

```json
[
  {
    "id": 5001,
    "type": "direct",
    "peer_id": 1002,
    "peer_name": "李四",
    "peer_avatar": "https://cdn.example.com/b.png",
    "name": "",
    "avatar": "",
    "member_count": 2,
    "last_message": "你好",
    "last_message_at": "2026-01-02T15:04:05Z",
    "unread_count": 2,
    "online": true
  },
  {
    "id": 5002,
    "type": "group",
    "peer_id": "",
    "peer_name": "开发组",
    "peer_avatar": "https://cdn.example.com/g.png",
    "name": "开发组",
    "avatar": "https://cdn.example.com/g.png",
    "owner_uid": 1001,
    "member_count": 3,
    "last_message": "大家好",
    "last_message_at": "2026-01-02T15:06:00Z",
    "unread_count": 1,
    "online": false
  }
]
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | int64 | 会话 ID |
| `type` | string | 会话类型：`direct`（单聊）或 `group`（群聊） |
| `peer_id` | FlexUID | 单聊对端用户 ID；群聊为空字符串 |
| `peer_name` | string | 单聊对端昵称；群聊填充为群名称以兼容旧客户端 |
| `peer_avatar` | string | 单聊对端头像；群聊填充为群头像 |
| `name` | string | 群名称；单聊为空字符串 |
| `avatar` | string | 群头像；单聊为空字符串 |
| `owner_uid` | FlexUID | 群主 uid（仅群聊返回） |
| `member_count` | int | 成员数量；单聊固定为 2 |
| `last_message` | string | 最后一条消息预览（图片/语音/视频/推文显示占位文案，文本截断 50 字符） |
| `last_message_at` | string | 最后消息时间，无消息时为空字符串 |
| `unread_count` | int | 当前用户未读数（群聊为当前成员的个人未读数） |
| `online` | bool | 单聊对端是否在线；群聊固定为 `false` |

排序：按 `last_message_at` 倒序；无消息的会话排在后面（同为空时按会话 ID 倒序）。会话列表同时包含当前用户的单聊与群聊。

### 4.2 进入/创建会话

`POST /api/v1/conversations`

请求体：

```json
{
  "peer_id": 1002
}
```

`peer_id` 可为数字或字符串。响应 `data` 为单个 `ConvResp`（字段同 4.1）。

约束：

- `peer_id` 为空：HTTP 400 `接收方无效`
- `peer_id` 等于当前用户：HTTP 400 `不能创建自聊会话`
- 对端用户不存在：HTTP 400 `接收方不存在`
- 会话按用户 ID 字符串字典序规范化存储，同一对用户只会有一个会话

### 4.3 拉取会话消息

`GET /api/v1/conversations/{id}/messages?cursor=&page_size=`

| 查询参数 | 默认值 | 说明 |
|----------|--------|------|
| `cursor` | `0` | 返回 `seq < cursor` 的消息；`0` 表示从最新开始 |
| `page_size` | `50` | 最大 `100`，超过自动截断 |

响应 `data`：

```json
{
  "messages": [
    {
      "id": 10001,
      "conversation_id": 5001,
      "sender_id": 1001,
      "sender_name": "张三",
      "sender_avatar": "https://cdn.example.com/a.png",
      "seq": 3,
      "type": "text",
      "content": "你好",
      "media_url": "",
      "media_meta": {},
      "read_at": "2026-01-02T15:05:00Z",
      "created_at": "2026-01-02T15:04:05Z"
    }
  ],
  "next_cursor": 3,
  "has_more": true
}
```

- 消息按 `seq` 倒序返回。
- 历史消息与搜索结果会补充 `sender_name`、`sender_avatar`（按用户资料查询，空值省略），供群聊等场景展示发送者。
- `next_cursor` 为本批最后一条消息的 `seq`，用于下一页请求。
- 已撤回消息的 `content` 替换为 `[此消息已被撤回]`，`media_url` 清空，`media_meta` 为 `null`，并返回 `recalled_at`。
- `read_at`、`recalled_at` 为 `omitempty`，未读/未撤回时不出现。

### 4.4 搜索会话消息

`GET /api/v1/conversations/{id}/messages/search?q=&cursor=&page_size=`

| 查询参数 | 默认值 | 说明 |
|----------|--------|------|
| `q` | 无 | 搜索关键词，必填；空白返回 HTTP 400 `搜索关键词不能为空` |
| `cursor` | `0` | 返回 `seq < cursor` 的消息 |
| `page_size` | `20` | 最大 `100`，超过自动截断 |

响应结构与 4.3 相同。

搜索行为：

- 对 `content` 做大小写不敏感的子串匹配（`$regex` + `$options: "i"`）。
- 关键词中的正则元字符（如 `.`、`*`、`+`、`(`、`[` 等）按字面量转义匹配。
- 过滤已撤回消息。
- 结果按 `seq` 倒序。

### 4.5 发送消息

`POST /api/v1/conversations/{id}/messages`

请求体：

```json
{
  "receiver_id": 1002,
  "message_type": "text",
  "content": "你好",
  "media_url": "",
  "media_meta": {},
  "client_msg_id": "c-123456"
}
```

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `receiver_id` | FlexUID | 单聊必填 | 单聊接收方，必须为当前会话对端；群聊可留空（即使传入也会被忽略） |
| `message_type` | string | 是 | 仅支持 `text` / `image` / `voice` / `video` / `note` |
| `content` | string | 否 | 文本内容，原样存储（不做 HTML 剥离，客户端需按文本渲染并转义） |
| `media_url` | string | 否 | 媒体地址 |
| `media_meta` | object | 否 | 媒体元数据，空值写入 `{}` |
| `client_msg_id` | string | 否 | 客户端消息 ID（≤128 字符），用于幂等发送并原样回传 |

响应 `data`：

```json
{
  "message_id": 10002,
  "conversation_id": 5001,
  "seq": 4,
  "created_at": "2026-01-02T15:06:00Z",
  "client_msg_id": "c-123456"
}
```

请求头可选：`Idempotency-Key: <幂等键>`；请求体 `client_msg_id` 为空时回退使用该请求头作为幂等键。同一发送者重复提交相同 `client_msg_id`（或相同 `Idempotency-Key`）会返回首次创建的消息结果，不重复落库、计未读或投递。

内容校验：

- `text` 正文去除首尾空白后不能为空，最多 4096 个字符；`image`/`voice`/`video`/`note` 至少提供 `content` 或 `media_url`。
- 正文与 `client_msg_id` 不允许控制字符（`\n`、`\r`、`\t` 除外）。
- `media_url` 最长 2048 字符，仅允许 `http://`、`https://` 或站内相对路径 `/`。
- `media_meta` 序列化后不超过 4096 字节。
- 单聊接收方用户必须存在，否则 HTTP 400 `接收方不存在`。

行为与错误：

- 发送成功后，单聊向对端在线连接推送 WS `message` 帧；群聊向除发送者外的全部群成员在线连接推送。
- **REST 发送不额外下发 WS `ack` 帧**（`ack` 仅用于 WS 入站发送）。
- 群聊消息会递增会话 `last_seq`，并仅将除发送者外全部群成员的未读数 `+1`；发送者未读数不变。
- 非法 `message_type`：HTTP 400 `不支持的消息类型`
- 单聊接收方为空：HTTP 400 `接收方无效`；给自己发送：HTTP 400 `不能给自己发送消息`
- 非会话参与者、跨租户、`receiver_id` 与会话对端不一致：HTTP 403 `无权访问`
- 被禁言：HTTP 403 `账号已被禁言`（单聊与群聊均生效）
- 单聊被对方拉黑：HTTP 403 `无法发送消息，对方已将你拉黑`；自己拉黑对方：HTTP 403 `你已拉黑此用户，无法发送消息`（群聊不校验拉黑关系）
- 触发限流：HTTP 429，`code=-1`，`msg` 为 `发送太频繁，请稍后` 或 `已达每日发送上限`

### 4.6 标记会话已读

`POST /api/v1/conversations/{id}/read`

请求体为空。响应 `data` 为 `null`。

行为（在 MongoDB 事务中完成）：

- 单聊：
  1. 标记对端发送的未读消息 `read_at` 为当前时间。
  2. 清零当前用户在该会话的未读数。
  3. 用 `$max` 将当前用户的 `last_read_seq` 推进到对端消息的最大 `seq`。
  4. 若存在对端消息（`lastRead > 0`），向对端在线连接推送 `read_sync` 帧。
- 群聊：
  1. 不写入消息的全局 `read_at` 字段。
  2. 清零当前成员在该群的个人未读数 `unread`。
  3. 将当前成员的 `last_read_seq` 推进到会话 `last_seq`（只增不减）。
  4. 若 `lastRead > 0`，向除当前成员外的全部群成员在线连接推送 `read_sync` 帧。

跨用户/跨租户/非群成员访问返回 HTTP 403 `无权访问`。

### 4.7 撤回消息

`POST /api/v1/conversations/{id}/messages/{msgId}/recall`

请求体为空。响应 `data` 为 `null`。

约束：

- 仅消息发送者本人可撤回；消息不存在、非本人发送、已撤回或不属于当前租户/会话：HTTP 400 `消息不存在或无权撤回`
- 仅消息创建后 2 分钟内可撤回；超时：HTTP 400 `超过2分钟无法撤回`
- 其余会话接口（消息列表、搜索、发送、已读）在非参与者或跨租户访问时返回 HTTP 403 `无权访问`

行为：

- 写入 `recalled_at`；若撤回的是会话最新一条消息，会话 `last_message` 更新为 `[消息已撤回]`，`last_message_at` 更新为当前时间。
- 单聊向对端、群聊向除发送者外全部群成员在线连接推送 `recall` 帧。

### 4.8 群聊接口（`/api/v1/groups`）

以下接口均需 `Authorization: Bearer <token>`，仅群成员可访问群详情与消息；非成员/群不存在/会话不是群聊统一返回 HTTP 403 `无权访问`。路径参数 `{id}` 必须为正整数，否则返回 HTTP 400 `参数无效`。

群成员角色：`owner`（群主，唯一）、`admin`（管理员）、`member`（普通成员）。群成员上限 500 人（通过 `$expr` 原子校验，并发添加不会突破上限），群名称原样存储且最多 50 个字符（拒绝控制字符），群头像地址最长 512 字节。创建群聊时群主必须为已存在用户。

群生命周期事件（创建、资料更新、成员加入/移除、角色变更、转让、解散）除写入事件流外，还会向相关成员在线连接推送 WS `group_event` 帧。

#### 4.8.1 创建群聊

`POST /api/v1/groups`

请求体：

```json
{
  "name": "开发组",
  "avatar": "https://cdn.example.com/g.png",
  "member_ids": [1002, 1003]
}
```

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `name` | string | 是 | 群名称，裁剪首尾空白后原样存储（不做 HTML 剥离），最多 50 个字符 |
| `avatar` | string | 否 | 群头像地址 |
| `member_ids` | FlexUID[] | 是 | 其他成员 uid；会自动去重并忽略创建者自身 |

响应 `data` 为 `GroupDetailResp`（字段见 4.8.2）。创建者自动成为群主 `owner`，其余成员为 `member`。写入 `group.created` 事件并向成员推送 WS `group_event` 帧。

错误：

- 群名称为空/过长：HTTP 400 `群名称不能为空` / `群名称不能超过50个字符`
- 群头像过长：HTTP 400 `群头像地址过长`
- 成员列表为空（忽略自身后）：HTTP 400 `群成员不能为空`
- 成员数量超过 500：HTTP 400 `群成员数量不能超过500人`
- 成员 uid 为空：HTTP 400 `用户ID无效`
- 成员用户不存在：HTTP 400 `群成员不存在`

#### 4.8.2 群聊列表与详情

`GET /api/v1/groups`：返回当前用户加入的群聊 `ConvResp` 数组（字段同 4.1，`type=group`）。

`GET /api/v1/groups/{id}`：返回群详情 `GroupDetailResp`，内嵌 `ConvResp` 字段并增加 `members`：

```json
{
  "id": 5002,
  "type": "group",
  "name": "开发组",
  "avatar": "https://cdn.example.com/g.png",
  "owner_uid": 1001,
  "member_count": 3,
  "last_message": "大家好",
  "last_message_at": "2026-01-02T15:06:00Z",
  "unread_count": 1,
  "members": [
    {
      "uid": 1001,
      "nickname": "张三",
      "avatar": "https://cdn.example.com/a.png",
      "role": "owner",
      "unread": 0,
      "last_read_seq": 3,
      "joined_at": "2026-01-02T15:00:00Z"
    }
  ]
}
```

#### 4.8.3 更新群资料

`PUT /api/v1/groups/{id}`，仅群主或管理员可操作（否则 HTTP 403 `无权操作`）。

请求体字段均为可选，至少提供一个：`{"name": "新群名", "avatar": "https://..."}`。未提供或均为空返回 HTTP 400 `没有需要更新的内容`。写入 `group.updated` 事件并推送 WS `group_event` 帧，响应 `data` 为 `GroupDetailResp`。

#### 4.8.4 添加群成员

`POST /api/v1/groups/{id}/members`，仅群主或管理员可操作。

请求体：`{"uids": [1003, 1004]}`。

- 空列表：HTTP 400 `群成员不能为空`
- uid 为空：HTTP 400 `用户ID无效`
- 全部已在群中：HTTP 400 `成员已在群中`
- 超过 500 人上限：HTTP 400 `群成员数量不能超过500人`
- 用户不存在：HTTP 400 `用户不存在`

已存在成员自动跳过。写入 `group.member_joined` 事件并推送 WS `group_event` 帧，响应 `data` 为 `GroupDetailResp`。

#### 4.8.5 移除成员 / 退群

`DELETE /api/v1/groups/{id}/members/{uid}`

- 成员移除自己即退群；群主不能直接退群，需先转让群主，否则 HTTP 400 `群主需先转让群主后再退出`
- 群主可移除管理员与普通成员；管理员只能移除普通成员；普通成员无权移除他人
- 无权限：HTTP 403 `无权操作`；目标不存在：HTTP 400 `成员不存在`

`POST /api/v1/groups/{id}/leave`：当前用户退群（等价于 `DELETE /api/v1/groups/{id}/members/{自己}`），群主调用返回 HTTP 400 `群主需先转让群主后再退出`。

写入 `group.member_left` 事件并推送 WS `group_event` 帧（被移除成员也会收到），成功响应 `data` 为 `null`。被移除/退群后无法再访问群详情与群消息。

#### 4.8.6 设置成员角色 / 转让群主

`PUT /api/v1/groups/{id}/members/{uid}/role`，仅群主可操作（否则 HTTP 403 `无权操作`）。

请求体：`{"role": "admin"}`，`role` 支持 `owner` / `admin` / `member`。

- `role=admin`：设为管理员；`role=member`：降为普通成员
- `role=owner`：转让群主，目标成员成为群主，原群主降为管理员
- 非法角色：HTTP 400 `角色无效`
- 目标为自己：HTTP 400 `不能修改自己的角色`
- 目标不存在：HTTP 400 `成员不存在`

写入 `group.role_changed` 事件并推送 WS `group_event` 帧（转让时 payload 额外包含 `old_owner_uid`、`owner_uid`），响应 `data` 为 `GroupDetailResp`。

## 5. WebSocket 协议

### 5.1 连接

```text
GET /ws
Sec-WebSocket-Protocol: heart-im, token.<client_token>
```

也支持 `Authorization: Bearer <client_token>` 请求头（非浏览器客户端）。服务端选择并回显子协议 `heart-im`。禁止通过 URL query 传递 token。

升级为 WebSocket 前校验：

1. `token` 必须有效（HS256 JWT，未过期且含 `app_id`、`uid`）；无效或缺失返回 HTTP 401 `{"code":1000,"msg":"invalid token"}` / `missing token`。
2. 应用必须存在且未禁用；不存在返回 401 `code=1000`，禁用返回 403 `code=-1` `应用已禁用`。
3. 用户必须存在且状态为空或 `active`，`ver` 必须等于当前 `token_version`；禁用返回 403 `code=-1` `账号已被禁用`，版本不匹配返回 401 `code=1000` `Token 已失效，请重新登录`。
4. Origin 白名单校验（见 `docs/deployment.md` 的 CORS 与 Origin 白名单章节）；不通过返回 HTTP 403 `origin not allowed`。无 Origin 请求（非浏览器客户端）始终允许；白名单为空时允许所有 Origin。

连接建立后：

- 同一用户同一应用的新连接会替换旧连接（旧连接被关闭）。
- 服务端立即下发 `sync` 帧（仅包含本地未读会话，不含通知字段）：

```json
{
  "type": "sync",
  "payload": {
    "unread_conversations": [
      {
        "id": 5001,
        "type": "direct",
        "peer_id": 1002,
        "peer_name": "李四",
        "peer_avatar": "",
        "name": "",
        "avatar": "",
        "member_count": 2,
        "last_message": "你好",
        "last_message_at": "2026-01-02T15:04:05Z",
        "unread_count": 2,
        "online": true
      }
    ],
    "unread_conversation_count": 1
  }
}
```

### 5.2 帧格式

所有 WS 帧统一为：

```json
{
  "type": "<帧类型>",
  "payload": {}
}
```

### 5.3 入站帧（客户端 → 服务端）

| type | payload | 说明 |
|------|---------|------|
| `message` | `{conversation_id?, receiver_id?, message_type, content, media_url, media_meta, client_msg_id}` | 发送消息；`message_type` 支持 `text`/`image`/`voice`/`video`/`note`。单聊使用 `receiver_id`，群聊使用 `conversation_id`（`receiver_id` 可留空）。成功后向发送者回 `ack` 帧，并向单聊对端或群聊其他全部成员推送 `message` 帧 |
| `read` | `{conversation_id}` | 标记会话已读；向单聊对端或群聊其他全部成员推送 `read_sync` 帧 |
| `typing` | `{conversation_id}` | 输入中状态；校验参与者后向单聊对端或群聊其他全部成员推送 `typing` 帧 |
| `recall` | `{conversation_id, message_id}` | 撤回消息（仅发送者 2 分钟内）；向单聊对端或群聊其他全部成员推送 `recall` 帧 |
| `ping` | `{}` | 应用层心跳；服务端回 `pong` 帧 |

处理失败时服务端回 `error` 帧（`{"type":"error","payload":{"message":"..."}}`）；发送消息触发限流时回 `rate_limit` 帧（`{"type":"rate_limit","payload":{"message":"..."}}`）。

### 5.4 出站帧（服务端 → 客户端）

| type | payload | 说明 |
|------|---------|------|
| `sync` | `{unread_conversations, unread_conversation_count}` | 连接建立后的未读会话同步 |
| `message` | `OutgoingMessage` | 新消息推送；payload 同时包含 `type` 与 `message_type`（值相同）以兼容客户端 |
| `ack` | `{message_id, conversation_id, seq, created_at, client_msg_id?}` | WS 入站 `message` 发送成功的确认 |
| `read_sync` | `{conversation_id, reader_id, last_read_seq}` | 单聊对端/群聊其他成员的已读回执 |
| `recall` | `{message_id, conversation_id}` | 单聊对端/群聊其他成员的撤回消息通知 |
| `typing` | `{conversation_id, sender_id}` | 单聊对端/群聊其他成员输入中 |
| `pong` | `{}` | 心跳响应 |
| `notif` | 任意 JSON（由 `POST /api/im/v1/push` 指定） | 实时通知（仅在线，不持久化） |
| `group_event` | `{type, group_id, operator_uid?, uid?, uids?, role?, old_owner_uid?, owner_uid?, name?, avatar?, member_count?}` | 群生命周期实时通知；`type` 为 `group.created` / `group.updated` / `group.member_joined` / `group.member_left` / `group.role_changed` / `group.deleted`（转让群主使用 `group.role_changed`，`role=owner` 且带 `old_owner_uid`、`owner_uid`） |
| `rate_limit` | `{message}` | 发送触发限流 |
| `error` | `{message}` | 错误提示 |

`message` 帧的 `OutgoingMessage` 结构：

```json
{
  "id": 10002,
  "conversation_id": 5001,
  "sender_id": 1001,
  "sender_name": "张三",
  "sender_avatar": "https://cdn.example.com/a.png",
  "seq": 4,
  "type": "text",
  "message_type": "text",
  "content": "你好",
  "media_url": "",
  "media_meta": {},
  "recalled_at": "",
  "read_at": "",
  "created_at": "2026-01-02T15:06:00Z"
}
```

`recalled_at`、`read_at` 为 `omitempty`，无值时省略。

### 5.5 连接保障与背压

- 单帧最大 64KB，超过限制服务端断开连接。
- 服务端每 54 秒发送 WebSocket Ping；客户端 60 秒内无响应（含 Pong/数据）则连接超时关闭。
- 写超时 10 秒。
- 每个连接发送缓冲 256 帧；缓冲满时服务端主动关闭连接，促使客户端重连并通过 `sync` 补齐未读。
- 入站消息进入有界队列（默认容量 1024），由 worker 池异步处理；队列满时向该连接下发 `error` 帧 `服务器繁忙，请稍后重试`。
- 旧连接被新连接替换后，旧连接的清理逻辑不会误删新连接的在线状态。

## 6. 错误码速查

| HTTP 状态码 | 场景 |
|-------------|------|
| 400 | 请求体 JSON 格式错误、参数无效、消息类型不支持、搜索关键词为空、禁言时间格式错误、撤回超时、群聊参数/成员/角色校验失败等 |
| 401 | 服务端 API 缺少/错误应用凭证；客户端 token 缺失/无效/过期（`code=1000`） |
| 403 | 应用已禁用、用户被禁用、跨用户/跨租户访问、被禁言、被拉黑、群聊非成员/无权操作、WS Origin 不允许 |
| 404 | 路由不存在（`msg="接口不存在"`）、应用/用户/会话/群聊不存在 |
| 413 | 请求体超过 1MB 上限 |
| 429 | 客户端发送消息触发限流；管理端登录或服务端鉴权失败次数过多被锁定 |
| 500 | 服务器内部错误（`msg="服务器内部错误"`） |
| 503 | 健康检查时 MongoDB 异常；内部接口未配置鉴权令牌 |

## 7. 内置监控面板与管理 API

### 7.1 监控面板

- `GET /`、`GET /admin`：302 跳转到 `/admin/`。
- `GET /admin/*filepath`：返回内嵌的 `admin-web` Vite 构建产物（`index.html`、`assets/*`）；无扩展名的前端路由（如 `/admin/overview`）回退到 `index.html` 交由 React Router 处理，缺失的静态资源或目录路径返回 404。
- 面板页面：登录、总览、在线用户、集群节点、会话监控（消息抽屉）、**群聊管理**（列表/搜索、成员管理、群资料编辑、历史消息、解散群聊）、用户管理、事件流、**运行日志**、限流配置。

### 7.2 登录

`POST /api/admin/v1/login`（无需鉴权）

支持两种请求体：

```json
{"username": "admin", "password": "<IM_ADMIN_PASSWORD>"}
```

```json
{"app_id": "heart", "app_key": "<IM_BOOTSTRAP_APP_KEY>"}
```

响应 `data`：

```json
{
  "token": "<admin_jwt>",
  "expires_at": "2026-01-03T03:00:00Z",
  "role": "admin",
  "app_id": "",
  "username": "admin"
}
```

- `role`：`admin`（管理员账号，可查看所有应用并可传 `app_id` 切换）或 `app`（应用凭证，固定只能查看自身 `app_id`）。
- 管理端 token 使用独立的 `auth.admin_token_secret` 以 HS256 签名（与客户端 `auth.token_secret` 必须不同），默认有效期 `admin.token_ttl`（12h）；后续管理 API 需携带 `Authorization: Bearer <token>`。
- `role=app` 的管理端 token 每次请求都会校验对应应用存在且未禁用；禁用后返回 403。
- 登录失败按账号/应用与客户端 IP 维度计数，连续 5 次失败锁定 15 分钟（MongoDB 跨节点共享，异常时降级内存），锁定期间返回 HTTP 429。
- 错误：管理员账号密码错误 401；未配置管理员密码时使用账号登录返回 400；应用不存在/密钥错误 401；应用已禁用 403；缺少凭证 400；失败次数过多 429。

### 7.3 管理 API

以下接口均需管理端 token。`app_id` 参数规则：`role=app` 时忽略该参数并强制使用 token 内 `app_id`；`role=admin` 时可选，除 `/logs` 外省略则取第一个应用（无应用返回 404 `暂无应用`，指定应用不存在返回 404 `应用不存在`）；`/logs` 在 `role=admin` 省略 `app_id` 时返回全部日志。

| 方法与路径 | 说明 |
|------------|------|
| `GET /api/admin/v1/apps` | 应用列表（`role=app` 仅返回自身应用），项字段：`id,name,disabled,created_at,rate_limit{per_minute,per_day}` |
| `GET /api/admin/v1/overview?app_id=` | 监控总览（见下） |
| `GET /api/admin/v1/online-users?app_id=&q=&limit=&offset=` | 在线用户列表：`{items:[{app_id,uid,nickname,avatar,instances,local}],total}`；`q` 匹配 uid 或昵称 |
| `GET /api/admin/v1/nodes` | 集群节点：`{items:[{instance_id,status,started_at,last_heartbeat,online_connections,public_url,grpc_address,gossip_address,hostname,local,version}],total,alive}`；`status` 为 `alive` 或 `stale` |
| `GET /api/admin/v1/cluster/seeds` | 仅超级管理员：集群 Seed 列表 `{items:[{address,created_by,created_at}],total}`；Seed 持久化在共享 MongoDB `cluster_seeds` 集合，所有节点每 5 秒同步并自动加入 |
| `POST /api/admin/v1/cluster/seeds` | 仅超级管理员：新增 Seed，请求体 `{address}`（`host:port`，如 `192.168.1.21:17946`），返回 Seed 记录；当前节点立即尝试加入 |
| `DELETE /api/admin/v1/cluster/seeds?address=` | 仅超级管理员：删除 Seed（不存在返回 404）；停止后续自动加入重试，已建立连接的节点仍由 memberlist 自行探测失效 |
| `GET /api/admin/v1/conversations?app_id=&uid=&limit=&offset=` | 会话列表：`{items:[{id,app_id,type,name,avatar,owner_uid,member_count,user_a_uid,user_a_name,user_b_uid,user_b_name,last_message,last_message_at,last_seq,user_a_unread,user_b_unread,user_a_last_read_seq,user_b_last_read_seq,created_at,updated_at}],total}`；`uid` 筛选参与用户（群聊按成员匹配）；群聊 `type=group`，`member_count` 为成员数，单聊 `member_count=2` |
| `GET /api/admin/v1/conversations/:id/messages?app_id=&cursor=&page_size=` | 会话消息分页，返回结构同客户端消息列表 `{messages,next_cursor,has_more}`；`id` 非法 400，会话不存在 404 |
| `GET /api/admin/v1/groups?app_id=&q=&limit=&offset=` | 群聊列表：`{items:[{id,app_id,name,avatar,owner_uid,owner_name,member_count,last_message,last_message_at,last_seq,created_at,updated_at}],total}`；`q` 匹配群名称或群主 UID |
| `GET /api/admin/v1/groups/:id?app_id=` | 群聊详情：在列表项基础上增加 `members:[{uid,nickname,avatar,role,unread,last_read_seq,joined_at}]`；非群聊或不存在返回 404 |
| `PUT /api/admin/v1/groups/:id?app_id=` | 更新群名称/头像，请求体 `{name?,avatar?}`；返回更新后的群聊详情，并写入审计日志与事件流 |
| `DELETE /api/admin/v1/groups/:id?app_id=` | 解散群聊（事务删除会话及全部群消息），写入审计日志/事件流并推送 `group_event`；返回 `data=null` |
| `DELETE /api/admin/v1/groups/:id/members/:uid?app_id=` | 管理端移除群成员（不能移除群主），返回更新后的群聊详情；写入审计日志与事件流 |
| `GET /api/admin/v1/users?app_id=&q=&limit=&offset=` | 用户列表：`{items:[{uid,nickname,avatar,status,created_at,updated_at}],total}`；`q` 匹配 uid 或昵称 |
| `POST /api/admin/v1/users/:uid/logout?app_id=` | 强制下线用户：吊销其全部客户端 token 并断开在线连接；写入审计日志 |
| `GET /api/admin/v1/events?app_id=&limit=` | 最近事件（事件 ID 倒序）：`{items:[{id,type,payload,created_at}]}`，默认 50，最大 200 |
| `GET /api/admin/v1/logs?level=&q=&limit=&offset=&app_id=` | 运行日志（内存环形缓冲最近 1000 条）：`{items:[{id,time,level,message,attrs}],total}`；`level` 为最低级别（`debug`/`info`/`warn`/`error`），`q` 匹配消息与属性值；管理员默认查看全部日志，传 `app_id` 时按应用过滤；`role=app` 强制仅返回本应用日志。 |
| `GET /api/admin/v1/rate-limit?app_id=` | 读取限流配置 `{per_minute,per_day}` |
| `PUT /api/admin/v1/rate-limit?app_id=` | 更新限流配置，请求体 `{per_minute,per_day}` |

分页参数：`limit`/`offset`/`cursor`/`page_size` 必须为非负整数，否则 400；`limit` 缺省或为 0 时使用默认值（在线用户 50/最大 500，会话与用户 20/最大 100，群聊 20/最大 100，事件 50/最大 200，消息 50/最大 100，日志 100/最大 500）。

说明：
- 总览计数与 7 日趋势做 10 秒本地短缓存，降低管理端自动刷新压力。
- 管理端写操作（登录成功/失败、限流配置、群聊资料更新/移除成员/解散、强制下线）输出结构化审计日志；访问日志（`category=access`）、审计日志（`category=audit`）、错误与 panic 日志同时写入进程内日志缓冲，可在管理端“运行日志”页面实时查看与按级别/关键词检索。

`overview` 响应 `data`：

```json
{
  "app": {"id": "heart", "name": "Heart", "disabled": false, "created_at": "2026-01-01T00:00:00Z", "rate_limit": {"per_minute": 30, "per_day": 500}},
  "stats": {
    "online_users": 12,
    "local_connections": 8,
    "cluster_connections": 20,
    "online_nodes": 2,
    "total_nodes": 2,
    "total_users": 1000,
    "total_conversations": 320,
    "total_messages": 56000,
    "messages_today": 120,
    "messages_last_24h": 300
  },
  "trend": [{"date": "2026-01-01", "count": 0}, "... 共 7 天（含今天，升序）"],
  "runtime": {
    "goroutines": 42,
    "heap_alloc_mb": 18.5,
    "heap_sys_mb": 64.2,
    "num_gc": 120,
    "go_version": "go1.26.2",
    "uptime_seconds": 3600,
    "instance_id": "im-1",
    "started_at": "2026-01-02T00:00:00Z",
    "version": "0.1.0"
  },
  "dependencies": {
    "mongo": {"ok": true, "latency_ms": 1}
  },
  "nodes": {"total": 2, "alive": 2}
}
```

说明：
- `messages_today` 以 `server.timezone` 的本地零点为界；`trend` 按同一时区聚合最近 7 天（含今天）每日消息数。
- `online_users` 来自集群 MongoDB `presence` 与本地连接合并；`local_connections` 为本实例连接数；`cluster_connections` 为各存活节点上报连接数之和。
- 未启用 cluster 时 `nodes.total=1`（仅本机节点）；启用 cluster 后 `online_users` 来自 MongoDB `presence` 集合，`nodes` 来自 memberlist 成员列表。
- 内置监控面板由 `admin-web/`（Vite + React Router + shadcn/ui）构建后嵌入二进制，页面直接请求同源 `/api/admin/v1` 接口。

## 8. 节点间内部接口

仅在启用 `cluster` 时使用。启用 `cluster` 时必须配置 `cluster.internal_token`（至少 16 字符）；HTTP 接口需携带 `X-Internal-Token: <token>` 或 `Authorization: Bearer <token>`，gRPC 接口需携带 metadata `x-internal-token: <token>`（或 `authorization: Bearer <token>`）。未配置令牌时内部接口返回 503 / gRPC `Unavailable`，鉴权失败返回 401 / gRPC `Unauthenticated`。

节点间投递、强制下线广播、节点监控信息均通过 gRPC 完成（proto：`api/node/v1/node.proto`），HTTP 仅保留节点列表接口供主程序按用户哈希选择节点。

### GET `/internal/v1/cluster/nodes`

返回当前存活的完整 IM 节点列表，任意节点均可调用。

```json
{
  "code": 0,
  "msg": "ok",
  "data": {
    "nodes": [
      {
        "node_id": "im-1",
        "grpc_addr": "im-1:9090",
        "internal_url": "http://10.0.0.11:8081",
        "public_base_url": "https://im-1.example.com",
        "public_ws_url": "wss://im-1.example.com/ws",
        "version": "0.1.0",
        "status": "alive",
        "local": true
      }
    ]
  }
}
```

### gRPC `aurosk.node.v1.NodeService`

服务端默认监听 `cluster.grpc_addr`（含主机部分，例如 `127.0.0.1:9090` 仅监听回环；Docker 中 `im-1:9090` 绑定容器地址），也可通过 `cluster.grpc_listen_addr` 显式分离监听地址与对外宣告地址；对外宣告地址通过 memberlist 元数据（`grpc_addr`）传播。

- **安全**：默认内网明文 gRPC；生产建议配置 `cluster.grpc_tls_cert_file` + `cluster.grpc_tls_key_file` 启用 TLS，再配置 `cluster.grpc_tls_ca_file` 启用 mTLS（客户端可用 `cluster.grpc_tls_server_name` 指定校验名称），并通过安全组仅放行节点间 9090 端口。
- **健康检查与 keepalive**：注册标准 `grpc.health.v1.Health/Check`（返回 `SERVING`，不要求内部令牌；内部令牌为空时服务整体 `Unavailable`）；服务端/客户端启用 30 秒 keepalive 与 10 秒超时，服务端允许 10 秒以上 ping。
- **鉴权**：除健康检查外，所有 RPC 需携带 metadata `x-internal-token: <token>`（或 `authorization: Bearer <token>`）；常量时间比较，错误令牌返回 `Unauthenticated`。

| 方法 | 说明 |
|---|---|
| `Deliver(DeliverRequest) returns (DeliverResponse)` | 向本节点上的在线 WS 连接投递原始帧，不继续跨节点转发（避免循环）。`app_id`、`uid` 必填，`data` 为 WS 帧 JSON 字节。用户不在本节点或本地无连接时 `delivered=false`，消息已落库，由客户端重连 `sync` 补齐。 |
| `Disconnect(DisconnectRequest) returns (DisconnectResponse)` | 强制断开本节点连接，用于管理端踢下线/禁用应用时跨节点并发广播。`action` 支持 `disconnect_user`（需 `uid`）与 `disconnect_app`（仅需 `app_id`）。 |
| `GetNodeInfo(GetNodeInfoRequest) returns (GetNodeInfoResponse)` | 返回本节点监控信息（状态、启动时间、心跳、连接数、主机名、版本、gRPC 地址等）。 |
| `ListNodes(ListNodesRequest) returns (ListNodesResponse)` | 返回当前存活节点列表（memberlist 视图）。 |

节点客户端连接池按 target 复用 `grpc.ClientConn`，节点离开集群后自动清理（30 秒周期及广播/监控路径触发），`Hub.Close` 时统一关闭。

原 HTTP 内部接口 `POST /internal/v1/deliver`、`POST /internal/v1/disconnect`、`GET /internal/v1/node/info` 已移除，统一由上述 gRPC 服务替代；该切换与旧版本节点不兼容，升级前请阅读 [docs/deployment.md 第 14 节](deployment.md#14-滚动升级与演练)。
