# aurosk-IM 架构设计

## 1. 定位与服务边界

aurosk-IM 是一个**独立部署、多租户**的 IM 服务。它只负责即时通讯能力（会话、消息、未读、在线状态、WebSocket 推送），不承担用户注册、动态、推荐等主业务逻辑。

```mermaid
flowchart LR
    subgraph Client["客户端（App / Web）"]
        C1[聊天页面]
        C2[通知/其它业务页面]
    end

    subgraph Main["主程序（现有后端）"]
        M1[业务 API]
        M2[imclient SDK]
    end

    subgraph IM["aurosk-IM 独立服务"]
        I1[HTTP API /api/im/v1]
        I2[HTTP API /api/v1]
        I3[WebSocket /ws]
        I4[Hub 连接管理]
        I5[Service / Store]
        I6[(MongoDB heart_im<br/>副本集必需)]
    end

    C1 -->|业务 API + 获取 IM 地址与 token| M1
    C2 -->|业务 API| M1
    M1 --> M2
    M2 -->|单向 HTTPS 调用服务端 API<br/>X-App-Id / X-App-Key| I1
    C1 -->|REST 客户端 API<br/>Bearer token| I2
    C1 -->|WS 聊天帧| I3
    C2 -->|WS 通知帧（notif）| I3
    I1 --> I5
    I2 --> I5
    I3 --> I4
    I4 --> I5
    I5 --> I6
```

关键边界约束：

- **主程序只配置 IM API 地址 + APP ID + APP KEY**（`im.mode` / `im.base_url` / `im.ws_url` / `im.app_id` / `im.app_key`），通过 `imclient` 单向调用 IM 服务端 API。
- **客户端从主程序获取 IM 地址与 token 后直连 IM**，REST 走 `/api/v1/conversations*`，WebSocket 走 `/ws`。
- **所有 WebSocket（聊天 + 通知）由 IM 单一连接承载**：聊天消息、已读回执、输入中、撤回与业务通知（`notif` 帧）复用同一条连接。
- **IM 不回调主程序**，不共享主程序的数据库、Redis 或内网。主程序负责把用户资料、拉黑、禁言、限流配置通过服务端 API 单向同步到 IM。
- **IM 自带 MongoDB**（数据库默认 `heart_im`），**必须运行在副本集模式**（多文档事务依赖）；多节点部署时副本集一主多从，所有 IM 节点通过副本集连接串由驱动自动路由写入主库。
- **去中心化 IM 节点**：启用 `cluster` 后，节点间通过 memberlist（SWIM）互相发现，任意节点都能返回完整存活节点列表；跨节点 WS 投递使用节点间 gRPC `NodeService.Deliver`（支持可选 TLS/mTLS 与标准健康检查），在线状态存 MongoDB `presence` 集合（TTL 60 秒）；消息限流与登录失败锁定使用 MongoDB 原子计数与 TTL，不依赖 Redis。
- 部署上无需与主程序共享网络或入站端口，只需主程序能通过 HTTPS 访问 IM 的服务端 API，客户端能访问 IM 的 HTTP/WS 地址。

## 2. 多租户模型

所有业务数据都以 `app_id` 作为租户隔离维度：

- 应用凭证存于 `apps` 集合（`_id = app_id`），保存 `app_key` 的 SHA-256 哈希；禁用应用通过 `disabled` 标记。
- 用户、会话、消息、拉黑、禁言、事件的所有查询与唯一索引均包含 `app_id`。
- 客户端 JWT 的 claims 携带 `app_id` 与 `uid`；HTTP 客户端鉴权与 WS 鉴权均从 token 中解析 `app_id`，后续所有数据访问都限定在该 `app_id`。
- 文档 `_id` 对用户/拉黑/禁言使用 `app_id:...` 复合字符串，避免跨租户冲突；会话/消息/事件使用全局自增 ID，但查询强制附带 `app_id` 条件。
- Hub 内连接键为 `app_id + "\x00" + uid`。

## 3. 数据模型（MongoDB `heart_im`）

启动时 `EnsureIndexes` 幂等创建以下集合索引与计数器文档。

### 3.1 `apps`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | string | `app_id` |
| `name` | string | 应用名称 |
| `api_key_hash` | string | `app_key` 的 SHA-256 hex |
| `disabled` | bool | 是否禁用 |
| `rate_limit` | object | 可选，`{per_minute, per_day}` |
| `created_at` / `updated_at` | datetime | 时间戳 |

启动时若配置了 `auth.bootstrap_app_id` 与 `auth.bootstrap_app_key`，会幂等插入应用；已存在时**不覆盖**已有密钥（通过唯一键重复错误忽略实现）。

### 3.2 `users`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | string | `app_id:uid` |
| `app_id` / `uid` | string | 租户与用户 ID（uid 为字符串） |
| `nickname` / `avatar` / `status` | string | 资料字段，`status` 空值默认 `active`；非 `active` 时鉴权拒绝并断开在线连接 |
| `token_version` | int64 | token 版本号，强制登出/吊销时 `$inc`；客户端 JWT `ver` 必须与之一致 |
| `created_at` / `updated_at` | datetime | 时间戳 |

索引：

- 唯一索引 `(app_id, uid)`

### 3.3 `conversations`

单聊与群聊复用同一集合，通过 `type` 区分：`direct` 使用 `user_a_uid`/`user_b_uid` 与各自的已读/未读字段；`group` 使用 `name`/`avatar`/`owner_uid` 与 `members` 数组（每个成员维护自己的 `role`、`unread`、`last_read_seq`、`joined_at`）。

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | int64 | 会话 ID（`counters.conversation` 分配） |
| `app_id` | string | 租户 |
| `type` | string | 会话类型：`direct`（单聊）或 `group`（群聊）；历史文档缺少时按 `direct` 处理并在启动时回填 |
| `name` / `avatar` | string | 群名称 / 群头像（仅群聊） |
| `owner_uid` | string | 群主 uid（仅群聊） |
| `members` | array | 群成员列表 `{uid, role, unread, last_read_seq, joined_at}`，`role` 为 `owner`/`admin`/`member`（仅群聊） |
| `user_a_uid` / `user_b_uid` | string | 单聊两端 uid，按字符串字典序规范化（`user_a_uid < user_b_uid`） |
| `last_message` | string | 最后消息预览（媒体类型显示 `[图片]`/`[语音]`/`[视频]`/`[推文]`，文本截断 50 字符） |
| `last_message_at` | datetime | 最后消息时间（可空） |
| `last_seq` | int64 | 会话当前最大消息序号 |
| `user_a_last_read_seq` / `user_b_last_read_seq` | int64 | 单聊各自已读到的序号 |
| `user_a_unread` / `user_b_unread` | int | 单聊各自未读数 |
| `created_at` / `updated_at` | datetime | 时间戳 |

索引：

- 部分唯一索引 `(app_id, user_a_uid, user_b_uid)`，仅包含 `user_a_uid` 字段的单聊文档生效（索引名 `uniq_direct_pair`；群聊文档不写入该字段），保证同一对用户只有一个单聊会话，同时允许多个群聊
- `(app_id, user_a_uid, last_message_at desc)`
- `(app_id, user_b_uid, last_message_at desc)`
- `(app_id, members.uid, last_message_at desc)`（群聊成员查询，索引名 `idx_group_members`）

启动时 `EnsureIndexes` 会执行带分布式锁与迁移标记（`migrations._id = conversations-type-direct-v2`）的一次性迁移：回填缺少 `type` 的历史会话为 `direct` 并删除旧的 `(app_id, user_a_uid, user_b_uid)` 全量唯一索引；多实例滚动升级时通过 `lock:conversations-type-direct-v2`（30 秒过期）互斥，完成后写入标记，后续启动直接跳过。另创建 `(app_id, type, last_message_at desc)` 供管理端群聊列表查询；`cmd/im-migrate` 使用相同迁移逻辑并写入 `type=direct`。

会话列表按 `last_message_at` 倒序、`_id` 倒序查询，条件为 `user_a_uid=uid OR user_b_uid=uid OR (type=group AND members.uid=uid)`，无消息会话（`last_message_at` 为空）自然排在后面。

### 3.4 `messages`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | int64 | 消息 ID（`counters.message` 分配） |
| `app_id` | string | 租户 |
| `conversation_id` | int64 | 会话 ID |
| `sender_uid` | string | 发送者 uid |
| `seq` | int64 | 会话内递增序号 |
| `type` | string | `text`/`image`/`voice`/`video`/`note`/`system` |
| `content` / `media_url` / `media_meta` | string/object | 消息内容与媒体信息 |
| `read_at` | datetime | 已读时间（可空） |
| `recalled_at` | datetime | 撤回时间（可空） |
| `created_at` | datetime | 创建时间 |
| `client_msg_id` | string | 客户端消息 ID（可空） |
| `idempotency_key` | string | 幂等键（可空） |

索引：

- 唯一索引 `(app_id, conversation_id, seq)`
- `(app_id, conversation_id, created_at)`
- `(app_id, sender_uid)`
- `(app_id, created_at)`（消息计数、今日/24 小时统计与趋势聚合）
- 唯一部分索引 `(app_id, idempotency_key)`，仅当 `idempotency_key` 为字符串时生效
- 唯一部分索引 `(app_id, sender_uid, client_msg_id)`，仅当 `client_msg_id` 为字符串时生效（客户端消息幂等）

### 3.5 `blocks`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | string | `app_id:blocker:blocked` |
| `app_id` / `blocker_uid` / `blocked_uid` | string | 租户与拉黑关系 |
| `created_at` | datetime | 创建时间 |

索引：唯一索引 `(app_id, blocker_uid, blocked_uid)`。

### 3.6 `mutes`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | string | `app_id:uid` |
| `app_id` / `uid` | string | 租户与用户 |
| `muted_until` | datetime | 禁言截止时间 |
| `reason` | string | 原因 |
| `created_at` / `updated_at` | datetime | 时间戳 |

索引：唯一索引 `(app_id, uid)`。是否禁言按 `muted_until > now` 判断。

### 3.7 `events`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | int64 | 事件 ID（`counters.event` 分配） |
| `app_id` | string | 租户 |
| `type` | string | `message.created`、`group.created`、`group.updated`、`group.member_joined`、`group.member_left`、`group.role_changed`、`group.deleted` |
| `payload` | object | `message.created` 含 `conversation_id`、`message_id`、`from_uid`、`created_at`，单聊另有 `to_uid`，群聊另有 `group_id`、`member_count`；群事件含 `group_id` 及对应操作字段 |
| `created_at` | datetime | 创建时间 |

索引：

- `(app_id, _id)`
- `created_at` TTL 索引，过期时间 7 天

### 3.8 `counters`

| 字段 | 类型 | 说明 |
|------|------|------|
| `_id` | string | `conversation` / `message` / `event` |
| `seq` | int64 | 当前已分配的最大序号 |

启动时以 `$setOnInsert` 幂等初始化为 `0`；分配时使用 `FindOneAndUpdate` + `$inc: {seq: 1}`（upsert，返回更新后文档），保证全局单调递增。消息/事件 ID 在发送事务**之外**预先分配，允许空洞，事务内不再竞争全局计数器单文档。

### 3.9 `presence`

启用 `cluster` 后用于记录用户当前在哪个 IM 节点在线（多节点/多端可有多条记录）。

| 字段 | 类型 | 说明 |
|------|------|------|
| `app_id` / `uid` / `node_id` | string | 租户、用户、所在 IM 节点 |
| `updated_at` | datetime | 最后心跳时间 |

索引：

- 唯一索引 `(app_id, uid, node_id)`
- `updated_at` TTL 索引（60 秒）；查询时同时过滤 `updated_at >= now - 60s`，节点每 20 秒批量刷新本节点在线用户

## 4. 核心流程

### 4.1 发送消息事务

`Store.SendMessage` 在 MongoDB 多文档事务（`session.WithTransaction`，驱动自动重试瞬时冲突）内完成：

1. 事务外预检查 `Idempotency-Key` 与 `client_msg_id`：命中已存在消息时直接返回原结果（`created=false`，不重复投递/计未读/限流）。
2. 事务外分配消息 ID（`counters.message`）与事件 ID（`counters.event`），消除事务内全局计数器写冲突热点。
3. 读取会话并校验发送者是参与者（单聊校验 `user_a_uid`/`user_b_uid`，群聊校验 `members`）。
4. 更新会话（`FindOneAndUpdate`，返回更新后文档）：
   - 单聊：`$inc` `last_seq + 1` 与对端未读字段 `+ 1`（发送者为 `user_a_uid` 时递增 `user_b_unread`，否则递增 `user_a_unread`）
   - 群聊：`$inc` `last_seq + 1` 与 `members.$[m].unread + 1`，`arrayFilters` 排除发送者 `m.uid != from_uid`
   - `$set`：`last_message` 预览、`last_message_at`、`updated_at`
5. 插入消息文档，`seq` 取更新后的 `last_seq`。
6. 插入预先分配 ID 的 `message.created` 事件：单聊 payload 含 `conversation_id`、`message_id`、`from_uid`、`to_uid`、`created_at`；群聊含 `conversation_id`、`group_id`、`member_count`、`message_id`、`from_uid`、`created_at`。
7. 提交事务。

事务提交后，`Service` 向 `conv.Recipients(sender)` 投递 WS `message` 帧（单聊为对端，群聊为除发送者外全部成员）；若为 WS 入站发送（`Ack=true`），再向发送者下发 `ack` 帧。REST 发送不额外下发 `ack`。群聊发送跳过拉黑校验，仍受禁言与限流约束；WS 群聊发送通过 `conversation_id` 指定群会话。

若事务因 `idempotency_key` 或 `client_msg_id` 唯一索引冲突失败，会回查已存在消息并返回，保证重试幂等。`Service.SendMessage` 仅在 `created=true` 时投递 WS 并更新发送指标；发送前校验消息类型、正文长度/控制字符、媒体 URL 协议与长度、媒体元数据大小及单聊接收方存在性。

### 4.2 已读事务

`Store.MarkRead` 在事务内完成：

单聊：

1. 读取会话并校验参与者。
2. 查询对端发送消息的最大 `seq`。
3. 若存在对端消息，将该会话中 `sender_uid = 对端` 且 `read_at` 为空的全部消息批量标记 `read_at = now`。
4. 使用聚合管道更新会话（`FindOneAndUpdate`）：
   - `$set` 当前用户的未读字段为 `0`
   - `$set` 当前用户的 `*_last_read_seq` 为 `$max(当前值, 对端最大 seq)`，只推进不回退
   - `$set` `updated_at = now`
5. 提交事务。

群聊：

1. 读取会话并校验当前用户是群成员。
2. 不写消息 `read_at`（群聊已读是成员维度状态）。
3. 用 `FindOneAndUpdate` + `arrayFilters(m.uid = uid)` 将当前成员的 `unread` 置 `0`、`last_read_seq` 推进到 `max(当前值, last_seq)`（只增不减），更新 `updated_at`。

事务后若 `lastRead > 0`，向 `conv.Recipients(reader)`（单聊对端 / 群聊其他全部成员）推送 `read_sync` 帧（含 `conversation_id`、`reader_id`、`last_read_seq`）。撤回与输入中通知同样按 `Recipients` 投递。

### 4.3 撤回

- 仅发送者本人、消息创建后 2 分钟内、且尚未撤回时可撤回。
- 在 MongoDB 事务内完成：带条件更新消息 `recalled_at`，并在同一事务内读取会话，仅当被撤回消息的 `seq == last_seq` 时更新会话 `last_message` 为 `[消息已撤回]`、`last_message_at` 为当前时间，避免并发新消息导致预览覆盖。
- 未匹配到时返回 `消息不存在或无权撤回`；向对端/群成员在线连接推送 `recall` 帧。

### 4.4 消息搜索

`Store.SearchMessages` 使用 `regexp.QuoteMeta(query)` 转义关键词中的正则元字符，再以 `$regex` + `$options: "i"` 对 `content` 做大小写不敏感的**字面量**子串匹配；过滤条件包含 `recalled_at: nil`，因此已撤回消息不会出现在搜索结果中。查询按 `seq` 倒序、`seq < cursor` 游标分页，多取一条判断 `has_more`。

### 4.5 群聊管理

群聊管理接口位于 `/api/v1/groups`，全部使用客户端 Bearer Token 鉴权，仅群成员可访问群详情与消息：

- 创建群聊：校验群名称/头像/成员列表、群主与成员用户存在性，创建者写入为 `owner`，其余成员为 `member`，写入 `group.created` 事件并推送 `group_event` WS 帧。
- 群资料更新与成员添加：仅 `owner`/`admin` 可操作；添加时过滤已在群成员，校验用户存在与 500 人上限（更新语句使用 `$expr` 原子校验 `$size`，并发添加不会突破上限），写入 `group.updated`/`group.member_joined` 事件并推送 `group_event`。
- 移除成员/退群：成员可移除自己（群主需先转让群主）；`owner` 可移除 `admin`/`member`；`admin` 仅可移除 `member`；写入 `group.member_left` 事件并推送 `group_event`（被移除成员也会收到）。
- 角色设置/转让群主：仅 `owner` 可操作；`role=owner` 在事务内将目标成员设为 `owner`、原群主降为 `admin` 并更新 `owner_uid`；写入 `group.role_changed` 事件并推送 `group_event`。
- 管理端群聊管理：`/api/admin/v1/groups` 提供列表/搜索、详情与成员、资料更新、移除成员（不能移除群主）、解散（事务删除会话及消息）；写操作记录审计日志、事件流并推送 `group_event`。
- 群聊消息复用 `messages` 集合与现有会话消息接口（`conversation_id` 为群会话 ID），`Store.SendMessage`/`MarkRead` 按会话类型分支处理。
- 服务端不做 HTML 剥离，群名称与消息正文原样存储；校验长度、控制字符与头像 URL 长度。

## 5. WebSocket Hub 设计

### 5.1 连接管理

- 每个用户在同一应用下只保留一条有效连接：`Hub.Register` 发现已有旧连接时先关闭旧连接，再替换为新连接。
- `Hub.Unregister` 仅当「当前注册连接 == 被注销连接」时才删除映射并清理在线状态；旧连接退出时不会误删新连接状态。
- 所有长生命周期 goroutine（worker、读/写循环、presence 刷新）均有 `recover` 保护并记录堆栈。
- 连接包装 `Client` 使用 `done` channel 表示关闭，`closeOnce` 保证关闭逻辑幂等；**不关闭 `send` channel**，避免并发发送时 panic。
- `Enqueue` 为非阻塞写入容量 256 的缓冲；缓冲满时异步关闭连接，促使客户端重连并通过 `sync` 补齐未读数据。
- 读循环 `ReadPump` 限制单帧 64KB，设置 60 秒读超时并处理 Pong；写循环 `WritePump` 每 54 秒发送 Ping，写超时 10 秒。
- 入站帧不直接在连接协程处理，而是投递到 Hub 的有界队列（默认容量 1024），由有界 worker 池消费（worker 数 = `队列容量 / 128`，下限 1、上限 8，默认 8 个）；队列满时向该用户下发 `error` 帧 `服务器繁忙，请稍后重试`。
- `Hub.Start` 通过 `startOnce` 保证只启动一次；`Hub.Close` 通过 `closeOnce` 保证只关闭一次，取消上下文、关闭所有连接、等待所有协程退出。

### 5.2 在线状态与集群节点

- 在线状态：启用 `cluster` 时写入 MongoDB `presence` 集合（唯一索引 `(app_id, uid, node_id)`，`updated_at` TTL 60 秒）；节点每 20 秒批量刷新本节点在线用户。`IsOnline` 先查本地连接，再查 `presence`；`OnlineStatus` 批量查询 `presence`。
- 跨节点投递：`SendToUser` 先尝试本地连接；本地未命中时从 `presence` 查询目标节点，通过 gRPC `NodeService.Deliver` 并发投递，共享 2 秒超时窗口。
- 集群节点：启用 `cluster` 后由 memberlist 成员列表提供节点信息，并向远端节点 gRPC `NodeService.GetNodeInfo` 拉取心跳、连接数等监控数据；未启用 cluster 时仅返回本机节点。
- 强制下线/应用禁用：启用 cluster 时并发调用各节点 gRPC `NodeService.Disconnect`；单实例直接关闭本地连接。

## 6. 限流

### 6.1 限流配置读取与缓存

`RateLimitStore` 按 `app_id` 读取配置，优先级：

1. 进程内本地缓存（TTL 2 秒）
2. MongoDB `apps.rate_limit`，缺省时使用默认值 `per_minute=30`、`per_day=500`

更新配置时写 MongoDB 并刷新当前节点本地缓存；其他节点在本地缓存与 Store 应用缓存过期后读取新配置（最多约 4 秒）。

### 6.2 限流执行

`RateLimiter.Allow`：

- `per_minute <= 0 && per_day <= 0` 时直接放行（`0` 表示不限制）。
- 使用 MongoDB `rate_limit_counters` 集合，每个 `app_id:uid` 一条文档，通过单文档 aggregation pipeline 原子完成：按分钟/天 bucket 重置计数、计算是否同时满足分钟与日限额、仅允许时累加计数并刷新 `expires_at`（TTL 48 小时）。
- 多个 IM 节点共享同一文档，MongoDB 单文档更新串行化，保证并发下不超发；固定窗口语义（分钟/日）。
- MongoDB 执行失败时记录告警并降级到进程内滑动窗口实现；内存限流器每 60 秒或达到 200000 个窗口时清理过期条目。
- 被拒绝的请求会在当前节点做 1 秒短缓存（仅缓存拒绝结果，不缓存放行），热点用户持续刷请求时避免反复触发 MongoDB 单文档冲突；缓存过期后重新按 MongoDB 原子计数判断。

系统消息（`POST /api/im/v1/messages/system`）跳过限流、禁言与拉黑检查；客户端 REST 与 WS 发送都会经过限流、禁言、双向拉黑校验。

## 7. 鉴权与 Origin 校验

- **应用密钥**：`apps.api_key_hash` 为 `app_key` 的 SHA-256 hex，校验时用常量时间比较。
- **客户端 JWT**：HS256，仅接受 HS256；必须包含 `app_id`、`uid`、`ver` 与过期时间（`exp` 必需）；默认 TTL 24 小时。每次请求校验应用未禁用、用户状态为 `active` 且 `ver == users.token_version`。
- **管理端 JWT**：使用独立 `auth.admin_token_secret` 签名；`role=app` 的 token 每次请求校验应用未禁用。
- **强制下线/吊销**：`POST /api/im/v1/users/{uid}/logout` 与 `POST /api/admin/v1/users/{uid}/logout` 递增 `token_version` 并通过 Hub 断开全部实例连接。
- **登录防爆破**：`LoginGuard` 对管理端登录、应用凭证登录按账号/应用+IP 计数，5 次失败锁定 15 分钟（MongoDB 跨节点共享，异常时降级内存）。
- **请求安全**：统一 1MB 请求体上限、安全响应头（CSP/X-Frame-Options/nosniff/Referrer-Policy/Permissions-Policy）、请求 ID 与结构化访问日志。
- **Origin 白名单**：`OriginMatcher` 解析每条规则（scheme + host + 可选端口），支持 `http://localhost:*` 形式的端口通配符。匹配规则：
  - Origin 为空（非浏览器客户端）始终允许；
  - 白名单为空时允许所有 Origin；
  - 端口通配符规则要求 Origin 显式带合法端口；
  - 未指定端口的规则要求 Origin 未显式带端口。
- CORS 中间件仅在 Origin 命中白名单时返回 `Access-Control-Allow-*` 头；预检 `OPTIONS` 在 Origin 不被允许时返回 403，否则返回 204。
- WS 升级前同样执行 Origin 校验，不通过返回 HTTP 403 `origin not allowed`。

## 8. 启动与优雅退出

`cmd/im/main.go` 启动流程：

1. 解析 `-config`（默认取环境变量 `IM_CONFIG`，否则 `config/im.yaml`；配置文件缺失时允许仅使用环境变量），加载配置并校验（`server.port`、`mongo.uri`、`mongo.database`、`auth.token_secret`（≥32 且非弱默认值）、`auth.admin_token_secret`（≥32、非弱默认值且与客户端 secret 不同）、`bootstrap_app_key`（≥16）、`admin.password`（≥8）、`auth.token_ttl`、`mongo.connect_timeout`、`server.timezone`、`admin.token_ttl`）。
2. 非 `IM_GIN_MODE=debug` 时设置 Gin Release 模式。
3. 以 `mongo.connect_timeout`（默认 10 秒）为超时连接 MongoDB，ping 校验后执行 `hello` 命令校验 `setName` 非空——**非副本集直接启动失败**。
4. 15 秒超时内幂等创建索引与计数器，并在配置了 bootstrap 应用时幂等创建应用。
6. 初始化 Hub、Auth、AdminAuth（独立 secret）、RateLimitStore、RateLimiter、Service、LoginGuard、Metrics、OriginMatcher 与路由，启动 Hub worker 池与集群 presence 刷新。
7. 启动 HTTP 服务（`ReadHeaderTimeout` 5 秒、`ReadTimeout` 15 秒、`WriteTimeout` 30 秒、`IdleTimeout` 60 秒、`MaxHeaderBytes` 1MB）。
8. 监听 `SIGINT`/`SIGTERM`：收到信号后以 10 秒超时优雅关闭 HTTP 服务，再调用 `Hub.Close()` 关闭所有连接与后台协程；最后关闭 MongoDB 连接（5 秒超时）。

## 9. 内置监控面板

- 静态资源位于 `internal/adminui/dist`（`index.html`、`assets/*`），通过 `go:embed` 编进二进制；`adminui.FileServer()` 提供静态服务，无扩展名的前端路由回退 `index.html`，由 React Router 处理。
- 路由：`/` 与 `/admin` 302 跳转到 `/admin/`；`/admin/*filepath` 由内嵌文件服务提供 `admin-web` 的 Vite 构建产物（`index.html`、`assets/*`），缺失静态资源返回 404，不依赖外部 CDN 或 Node 进程。
- 鉴权：
  - 管理员登录：`admin.username` + `admin.password`（常量时间比较；`password` 为空时禁用该方式）；
  - 应用登录：`app_id` + `app_key`（复用 `VerifyAppKey` 哈希校验）。
  - 登录成功后签发管理端 HS256 JWT（`role=admin|app`，默认 12 小时），使用独立的 `auth.admin_token_secret`，客户端 token 无法访问管理 API。
  - 登录失败受 `LoginGuard` 防爆破保护（5 次/15 分钟），锁定返回 429；登录成功/失败与管理端写操作记录审计日志。
- 数据隔离：`role=app` 的 token 强制固定到登录时的 `app_id`，忽略查询参数中的 `app_id`；`role=admin` 可查看全部应用，未传 `app_id` 时默认取第一个应用。
- 监控查询：
  - 总览：用户/会话/消息计数、今日消息（按 `server.timezone` 计算的本地零点）、近 24 小时消息、在线用户/连接数、节点数、7 日趋势（MongoDB `$dateToString` 按配置时区聚合）、Go 运行时指标、MongoDB 健康与延迟。
  - 在线用户：集群模式合并 MongoDB `presence` 与本地连接表，支持 `uid`/昵称筛选与分页。
  - 集群节点：读取 memberlist 节点列表与远端 gRPC `NodeService.GetNodeInfo`，展示状态、启动时间、心跳时间、连接数、地址、主机名与版本。
  - 会话/消息/用户/事件：分页查询会话与用户（`regexp.QuoteMeta` 转义搜索词）、按会话查看消息分页、倒序查看最近事件。
  - 群聊管理：独立页面与 `/api/admin/v1/groups` 接口，支持群聊搜索、详情/成员、群资料编辑、移除成员与解散群聊。
  - 运行日志：`LogHandler` 将 `slog` 同时写入 stdout 与内存环形缓冲区 `LogStore`（默认 1000 条）；访问日志（`category=access`）、审计日志（`category=audit`）、panic 与错误日志均可通过 `GET /api/admin/v1/logs` 按级别/关键词/应用分页查询；`role=app` 仅能查看本应用日志。
  - 限流配置：复用服务端限流配置读写（MongoDB + 本地缓存刷新）。
- 监控面板源码位于 `admin-web/`（Vite + React Router + shadcn/ui）：通过 `scripts/build-adminui.sh` 执行 `npm run build` 并复制到 `internal/adminui/dist`，由 `go:embed` 打包进 IM 二进制，运行时无需 Node.js；页面请求同源 `/api/admin/v1`。列表统一使用 shadcn Base Data Table（TanStack Table v9），滚动区域使用 shadcn ScrollArea。
