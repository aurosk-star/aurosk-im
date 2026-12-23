# @aurosk-star/im-sdk-node（Node.js / TypeScript）

[![CI](https://img.shields.io/github/actions/workflow/status/aurosk-star/im-sdk-node/ci.yml?branch=main&label=CI)](https://github.com/aurosk-star/im-sdk-node/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/aurosk-star/im-sdk-node?label=release&color=orange)](https://github.com/aurosk-star/im-sdk-node/releases)
[![Downloads](https://img.shields.io/github/downloads/aurosk-star/im-sdk-node/total?label=downloads&color=blue)](https://github.com/aurosk-star/im-sdk-node/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[aurosk-IM](https://github.com/aurosk-star/aurosk-im) 服务端 API（`/api/im/v1`）的 Node.js/TypeScript SDK，零运行时依赖，要求 Node.js >= 18。

- 仓库地址：https://github.com/aurosk-star/im-sdk-node
- 当前版本：`1.0.0`（Apache-2.0）
- 相关仓库：[aurosk-im](https://github.com/aurosk-star/aurosk-im) · [im-sdk-go](https://github.com/aurosk-star/im-sdk-go) · [im-sdk-php](https://github.com/aurosk-star/im-sdk-php) · [im-sdk-js](https://github.com/aurosk-star/im-sdk-js)

## 安装

```bash
npm install @aurosk-star/im-sdk-node
# 或直接从仓库安装
npm install github:aurosk-star/im-sdk-node
```

## 使用

```ts
import { IMClient, IMError } from '@aurosk-star/im-sdk-node';

const im = new IMClient({
  baseURL: 'http://127.0.0.1:8081',
  appID: process.env.IM_APP_ID!,
  appKey: process.env.IM_APP_KEY!,
  timeoutMs: 10_000, // 可选，默认 10s
  retries: 2,        // 可选，幂等请求失败重试次数，默认 2
});

// 同步用户资料
await im.upsertUser('1001', { nickname: '张三', avatar: 'https://cdn/a.png', status: 'active' });

// 签发客户端连接 token
const { token, expires_at } = await im.issueToken('1001');

// 强制登出 / 吊销 token
await im.revokeToken('1001');

// 发送系统消息（可带幂等键）
await im.sendSystemMessage(
  { from_uid: 'system', to_uid: '1001', type: 'text', content: '欢迎使用 IM' },
  { idempotencyKey: 'welcome-1001' }
);

// 实时通知推送，返回是否已投递（离线返回 false）
const delivered = await im.push('1001', { type: 'like', post_id: 123 });

// 拉黑 / 禁言同步
await im.setBlock('1001', '1002');
await im.deleteBlock('1001', '1002');
await im.setMute('1001', { muted_until: '2026-01-03T00:00:00Z', reason: '违规发言' });
await im.deleteMute('1001');

// 限流配置
const cfg = await im.getRateLimitConfig(); // { per_minute, per_day }
await im.updateRateLimitConfig({ per_minute: 30, per_day: 500 });

// 事件拉取（用于异步消费 / 对账）
const { events, next_cursor, has_more } = await im.pullEvents({ after: 0, limit: 100 });

// 健康检查（2xx 即健康）
await im.health();
```

## 接口清单

| 方法 | 服务端接口 |
|---|---|
| `upsertUser(uid, profile)` | `PUT /api/im/v1/users/{uid}` |
| `issueToken(uid)` | `POST /api/im/v1/users/{uid}/token` |
| `revokeToken(uid)` | `POST /api/im/v1/users/{uid}/logout` |
| `sendSystemMessage(req, { idempotencyKey })` | `POST /api/im/v1/messages/system` |
| `push(uid, payload)` | `POST /api/im/v1/push` |
| `setBlock(blocker, blocked)` | `PUT /api/im/v1/blocks/{blocker}/{blocked}` |
| `deleteBlock(blocker, blocked)` | `DELETE /api/im/v1/blocks/{blocker}/{blocked}` |
| `setMute(uid, { muted_until, reason })` | `PUT /api/im/v1/mutes/{uid}` |
| `deleteMute(uid)` | `DELETE /api/im/v1/mutes/{uid}` |
| `getRateLimitConfig()` | `GET /api/im/v1/config/rate-limit` |
| `updateRateLimitConfig(cfg)` | `PUT /api/im/v1/config/rate-limit` |
| `pullEvents({ after, limit })` | `GET /api/im/v1/events?after=&limit=` |
| `health()` | `GET /api/im/v1/health` |

## 错误处理

所有错误统一抛出 `IMError`：

- `status`：HTTP 状态码，网络错误/超时为 `0`
- `code`：业务码（响应包中的 `code`），非业务错误为 `-1`
- `body`：原始响应体
- `retryable`：是否适合重试（`status === 0 || 429 || >= 500`）

重试策略：`GET` / `PUT` / `DELETE` 以及带 `Idempotency-Key` 的 `POST` 自动重试（指数退避）；普通 `POST` 不重试，避免重复写入。

## 开发与测试

```bash
npm ci          # 按 package-lock.json 安装依赖
npm run build   # 编译到 dist/
npm test        # 编译并运行 node --test
```

## 生产包、版本与发版

- 当前版本 `1.0.0`，遵循语义化版本；协议不兼容变更升级主版本号。
- **普通 push / PR 只运行 CI 测试与构建，不会发版。**
- 发版由 CI 完成：推送 `vX.Y.Z` 标签（或在 Actions 手动触发 `Release` 并填写版本号），CI 校验 tag 与 `package.json` 版本一致后执行测试、打包、生成 `SHA256SUMS`，创建/更新 GitHub Release 并上传资产。
- 生产包：GitHub Release 资产 `im-sdk-node-X.Y.Z.tgz`；本地可用 `npm pack` 验证。
- 发布 GitHub Packages：CI 使用内置 `GITHUB_TOKEN`（`packages: write`）自动发布到 `https://npm.pkg.github.com`，无需额外 secret。
- 安装 GitHub Packages 包：在项目 `.npmrc` 配置：
  ```ini
  @aurosk-star:registry=https://npm.pkg.github.com
  //npm.pkg.github.com/:_authToken=${GITHUB_TOKEN}
  ```
  然后执行 `npm install @aurosk-star/im-sdk-node`（token 需要 `read:packages`）。
