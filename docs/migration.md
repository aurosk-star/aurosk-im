# aurosk-IM 数据迁移指南

`cmd/im-migrate` 用于将主程序 PostgreSQL 中的 IM 数据（用户、会话、消息、拉黑）以及可选的主程序 Redis 禁言记录，一次性迁移到 IM 独立的 MongoDB（默认数据库 `heart_im`）。

迁移工具是**幂等**的：可重复执行、可只读校验，不会修改源 PostgreSQL 或源 Redis。

## 1. 前置条件

- 目标 MongoDB 已启动并完成副本集初始化（`im-migrate` 本身只做 ping 校验，但迁移后的目标库需供 IM 服务使用，而 IM 强制要求副本集）。
- 源 PostgreSQL 可访问，包含 `users`、`conversations`、`messages`、`blocks` 表。
- 可选：源 Redis 可访问，用于迁移 `mute:user:*` 禁言键（通常为主程序使用的 DB，例如 DB 1）。
- 目标应用的 `app_id` 已确定（默认 `heart`）。迁移工具**不会**创建 `apps` 集合中的应用记录；请确保 IM 服务启动时通过 `auth.bootstrap_app_id` / `auth.bootstrap_app_key` 创建应用，或已通过其他方式写入应用。

## 2. 命令行参数与环境变量

| 参数 | 默认值 | 环境变量回退 | 说明 |
|------|--------|--------------|------|
| `-pg-dsn` | 无（必填） | `IM_MIGRATE_PG_DSN` | 源 PostgreSQL DSN |
| `-mongo-uri` | 无（必填） | `IM_MIGRATE_MONGO_URI` | 目标 MongoDB URI |
| `-mongo-db` | `heart_im` | `IM_MIGRATE_MONGO_DB` | 目标 MongoDB 数据库名 |
| `-app-id` | `heart` | `IM_MIGRATE_APP_ID` | 目标应用 ID（写入所有文档的 `app_id`） |
| `-redis-addr` | 空 | `IM_REDIS_ADDR` | 源 Redis 地址（可选，用于迁移禁言 TTL）；为空则跳过禁言迁移 |
| `-redis-password` | 空 | `IM_REDIS_PASSWORD` | 源 Redis 密码 |
| `-redis-db` | `0` | `IM_REDIS_DB` | 源 Redis DB 编号 |
| `-verify-only` | `false` | 无 | 只读校验，不写入 MongoDB |
| `-batch-size` | `1000` | `IM_MIGRATE_BATCH_SIZE` | 消息流式读取/写入批大小 |

环境变量回退规则：

- 字符串参数：环境变量去除首尾空白后非空时作为默认值，命令行参数显式传入时以命令行参数为准。
- `-redis-db`：若环境变量不是合法整数，会向 stderr 输出中文警告并回退默认值 `0`。
- `-pg-dsn` 或 `-mongo-uri` 缺失时，向 stderr 输出错误并以退出码 1 结束。

## 3. 迁移内容与转换规则

迁移数据来源：

- PostgreSQL：`users`、`conversations`、`blocks` 按 `id` 升序读取；`messages` 使用主键 keyset 分页（`WHERE id > last_id ORDER BY id LIMIT batch_size`）**流式读取并分批写入**，不在内存中保留全部消息。
- Redis（可选）：扫描 `mute:user:*` 键，读取剩余 TTL。

### 3.1 `users`

- `uid` 为源表 `id` 的**十进制字符串**（如 `123` → `"123"`）。
- `_id` 为 `app_id + ":" + uid`。
- `nickname` 取 `COALESCE(nickname, '')`；`avatar` 为 NULL 时写空字符串；`status` 取 `COALESCE(status, '')`；时间统一转为 UTC。

### 3.2 `conversations`

- `_id` 保留源表会话 ID。
- 两端 uid 转十进制字符串后按**字符串字典序**规范化：`user_a_uid < user_b_uid`（若源表 `user_a_id`/`user_b_id` 不满足则交换）。
- `last_message`、`last_message_at` 保留源表值。
- 基于已迁移消息重新计算会话统计：
  - `last_seq`：该会话所有消息的最大 `seq`（无消息为 0）。
  - 未读/已读回填规则：
    - 发送者 uid 等于 `user_a_uid` 的消息：若 `read_at` 非空，则 `user_b_last_read_seq = max(user_b_last_read_seq, seq)`；否则 `user_b_unread += 1`。
    - 发送者 uid 等于 `user_b_uid` 的消息：若 `read_at` 非空，则 `user_a_last_read_seq = max(user_a_last_read_seq, seq)`；否则 `user_a_unread += 1`。
    - 发送者不属于该会话两端的消息不参与统计。
  - 源会话表中不存在对应会话 ID 的消息不会计入任何会话统计（但消息本身仍会迁移）。

### 3.3 `messages`

- `_id` 保留源表消息 ID。
- `sender_uid` 为源 `sender_id` 的十进制字符串。
- `seq`、`type`、`content`、`media_url` 原样保留。
- `media_meta`：源字段非空且不为 `null` 时解析为 JSON 对象写入；否则省略。
- `read_at`、`recalled_at`：保留可空时间并转为 UTC。
- `created_at` 转为 UTC。
- 源表若不存在 `client_msg_id` / `idempotency_key` 字段，不迁移这两项。

### 3.4 `blocks`

- `blocker_uid`、`blocked_uid` 为源 ID 的十进制字符串。
- `_id` 为 `app_id + ":" + blocker + ":" + blocked`。
- `created_at` 转为 UTC。

### 3.5 `mutes`（可选，依赖 `-redis-addr`）

- 仅当指定了 `-redis-addr` 时执行；未指定则跳过，`mutes` 集合不写入。
- 使用 `SCAN` 匹配 `mute:user:*`（批量 100）：
  - 读取每个键的 `TTL`，`TTL <= 0`（无过期时间或键已不存在）的键跳过；
  - `uid` 为键名去掉 `mute:user:` 前缀后的部分；
  - `muted_until = 当前时间 + TTL`（UTC）；
  - `reason` 为 `migrated`；
  - `_id = app_id + ":" + uid`，`created_at` / `updated_at` 为迁移执行时间；
  - 结果按 `uid` 排序。
- 源 Redis 通常为主程序的 Redis（例如 DB 1），请通过 `-redis-db` 指定正确 DB。

### 3.6 `counters` 与索引

- 写入前幂等创建与 IM 运行时一致的索引（users、conversations、messages、blocks、mutes、events）；迁移写入的会话文档带 `type: "direct"`，并会移除旧的全量单聊唯一索引、创建仅对单聊生效的部分唯一索引 `uniq_direct_pair` 与群成员索引 `idx_group_members`。
- 迁移后通过 `$max` 推进计数器（只增不减）：
  - `conversation`：至少为最大会话 ID；
  - `message`：至少为最大消息 ID；
  - `event`：至少为 0（不存在时以 upsert 创建）。

## 4. 幂等性与并发

- 所有集合使用按 `_id` 的 `ReplaceOne` + `upsert` 分批写入（批大小由 `-batch-size` 控制，默认 1000，有序执行），重复执行会用相同文档覆盖，不会产生重复数据。
- 消息流式迁移：每读到一批源消息即在内存中累计会话统计并写入 MongoDB（`verify-only` 时只累计不写入），内存占用与消息总量无关。
- **断点续跑**：由于按 `_id` upsert 幂等且源读取按主键游标推进，迁移中断（网络/进程异常）后直接重新执行同一条命令即可继续完成；已写入文档会被同内容覆盖，计数器只增不减。
- 计数器仅通过 `$max` 单调推进，不会因重跑而回退。
- 若源数据中存在重复的会话 pair（规范化后相同）或重复的 `(app_id, conversation_id, seq)`，创建唯一索引或写入时会返回中文错误并以非零退出码结束。
- 迁移期间建议暂停主程序对相关数据的写入，或接受迁移快照之后的新增量由 IM 服务端 API 同步补齐。

## 5. 校验与退出码

`migrate.Run` 在写入（或 `-verify-only` 时跳过写入）后执行校验，检查项：

1. `users`、`conversations`、`messages`、`blocks` 在 MongoDB 中按 `app_id` 统计的数量与源数据构建的文档数量一致（`mutes` 不参与数量校验，仅在报告中统计）。
2. 每个会话在 MongoDB 中的最大消息 `seq` 与源数据计算的 `last_seq` 一致；校验通过一次 `$match + $group` 聚合批量获取所有会话最大 `seq`，不再逐会话 N+1 查询。
3. 计数器检查：
   - `conversation` 计数器存在且 `>= max(源最大会话 ID, Mongo 中该 app 最大会话 _id)`；
   - `message` 计数器存在且 `>= max(源最大消息 ID, Mongo 中该 app 最大消息 _id)`；
   - `event` 计数器存在且 `>= 0`。

校验失败时：

- 返回 `VerifyError`，差异明细以中文列出（例如 `messages 数量不一致: 源=100 mongo=99`、`会话 5 最大 seq 不一致: 源=12 mongo=11`、`计数器 message 偏小: 当前=100 实际最大消息ID=105`）。
- `cmd/im-migrate` 会先把迁移报告打印到标准输出，再把 `迁移失败: ...` 打印到 stderr，并以退出码 1 结束。
- 其他错误（连接失败、SQL 查询失败、唯一索引冲突等）同样以退出码 1 结束。

### 报告（Report）字段

迁移报告（`Report.String()` 中文输出）包含：

| 字段 | 说明 |
|------|------|
| `AppID` | 应用 ID |
| `Database` | 目标 MongoDB 数据库 |
| `VerifyOnly` | 是否为仅校验模式 |
| `Users` | 迁移/源用户数 |
| `Conversations` | 迁移/源会话数 |
| `Messages` | 迁移/源消息数 |
| `Blocks` | 迁移/源拉黑数 |
| `Mutes` | 迁移禁言数（未配置 Redis 时为 0） |
| `MaxConversationID` | 源最大会话 ID |
| `MaxMessageID` | 源最大消息 ID |
| `UnreadTotal` | 所有会话未读总数（`user_a_unread + user_b_unread` 汇总） |
| `Counters` | 迁移后读取的 `conversation`/`message`/`event` 计数器值 |
| `Verified` | 校验是否通过 |
| `Diffs` | 校验差异明细列表 |
| `Duration` | 执行耗时 |

## 6. 示例命令

### 6.1 本地执行

```bash
# 1. 只读预检（目标库应为已迁移状态；首次迁移前可先跳过此步）
go run ./cmd/im-migrate \
  -pg-dsn "postgres://heart:heart123@127.0.0.1:5433/heart?sslmode=disable" \
  -mongo-uri "mongodb://127.0.0.1:27017/heart_im?replicaSet=rs0" \
  -mongo-db heart_im \
  -app-id heart \
  -redis-addr 127.0.0.1:6380 \
  -redis-db 1 \
  -verify-only

# 2. 正式迁移
go run ./cmd/im-migrate \
  -pg-dsn "postgres://heart:heart123@127.0.0.1:5433/heart?sslmode=disable" \
  -mongo-uri "mongodb://127.0.0.1:27017/heart_im?replicaSet=rs0" \
  -mongo-db heart_im \
  -app-id heart \
  -redis-addr 127.0.0.1:6380 \
  -redis-db 1

# 3. 再次只读校验（幂等确认）
go run ./cmd/im-migrate \
  -pg-dsn "postgres://heart:heart123@127.0.0.1:5433/heart?sslmode=disable" \
  -mongo-uri "mongodb://127.0.0.1:27017/heart_im?replicaSet=rs0" \
  -verify-only
```

### 6.2 使用环境变量

```bash
export IM_MIGRATE_PG_DSN="postgres://heart:heart123@127.0.0.1:5433/heart?sslmode=disable"
export IM_MIGRATE_MONGO_URI="mongodb://127.0.0.1:27017/heart_im?replicaSet=rs0"
export IM_MIGRATE_MONGO_DB="heart_im"
export IM_MIGRATE_APP_ID="heart"
export IM_REDIS_ADDR="127.0.0.1:6380"
export IM_REDIS_PASSWORD=""
export IM_REDIS_DB="1"

go run ./cmd/im-migrate
```

### 6.3 在 Compose 网络中执行

```bash
# 假设主程序 PostgreSQL/Redis 已通过 compose 网络可达
docker compose -f deploy/docker-compose.im.yml run --rm --entrypoint /usr/local/bin/im-migrate im \
  -pg-dsn "postgres://heart:heart123@postgres:5432/heart?sslmode=disable" \
  -mongo-uri "mongodb://im-mongo:27017/heart_im?replicaSet=rs0" \
  -mongo-db heart_im \
  -app-id heart
```

迁移完成并校验通过后，按 `docs/deployment.md` 的灰度步骤切换主程序 `im.mode` 为 `im` 并让客户端直连 IM。

### 6.4 大数据量演练建议

- 百万级消息建议将 `-batch-size` 设为 500~2000，观察 MongoDB 写入延迟与磁盘水位；
- 正式迁移前先用 `-verify-only` 确认源数据可读取与统计口径；
- 迁移期间如中断可直接重跑，必要时配合 `-batch-size 500` 降低单批内存与写入压力。
