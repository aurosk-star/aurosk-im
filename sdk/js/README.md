# @aurosk-star/im-sdk-js

[![CI](https://img.shields.io/github/actions/workflow/status/aurosk-star/im-sdk-js/ci.yml?branch=main&label=CI)](https://github.com/aurosk-star/im-sdk-js/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/aurosk-star/im-sdk-js?label=release&color=orange)](https://github.com/aurosk-star/im-sdk-js/releases)
[![Downloads](https://img.shields.io/github/downloads/aurosk-star/im-sdk-js/total?label=downloads&color=blue)](https://github.com/aurosk-star/im-sdk-js/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[aurosk-IM](https://github.com/aurosk-star/aurosk-im) 客户端 SDK（TypeScript），适用于浏览器、React Native 与 Node.js 18+。封装会话获取与缓存、REST 请求、WebSocket 连接、心跳回复与断线重连。

- 仓库地址：https://github.com/aurosk-star/im-sdk-js
- 当前版本：`2.0.0`（Apache-2.0）
- 相关仓库：[aurosk-im](https://github.com/aurosk-star/aurosk-im) · [im-sdk-go](https://github.com/aurosk-star/im-sdk-go) · [im-sdk-node](https://github.com/aurosk-star/im-sdk-node) · [im-sdk-php](https://github.com/aurosk-star/im-sdk-php)

- 零运行时依赖
- 通过 `fetchSession` 注入主程序会话接口，SDK 不依赖具体应用状态管理
- 收到 401 / 业务码 `1000` 时自动强制刷新会话并重试一次，仍失败则触发 `onAuthError`
- WebSocket 握手通过 `Sec-WebSocket-Protocol: heart-im, token.<token>` 传递凭证，不再使用 URL query；需搭配 IM 服务端 `v2.0.0+`

## 安装

```bash
npm install @aurosk-star/im-sdk-js
# 或直接从仓库安装
npm install github:aurosk-star/im-sdk-js
```

## 快速开始

```ts
import { IMClient, type IMWSFrame } from '@aurosk-star/im-sdk-js';

const im = new IMClient({
  // 向主程序获取 IM 会话（如 GET /api/v1/im/session），force=true 时强制刷新 token
  fetchSession: async (force) => {
    const res = await fetch(`/api/v1/im/session${force ? '?refresh=1' : ''}`, {
      headers: { Authorization: `Bearer ${appToken}` },
    });
    return (await res.json()).data;
  },
  onAuthError: () => {
    // 刷新后仍鉴权失败：跳转登录页
  },
});

// REST
const conversations = await im.listConversations({ limit: 20 });
const { messages } = await im.getMessages(conversations[0].id);
await im.sendMessage(conversations[0].id, {
  receiver_id: 1002,
  message_type: 'text',
  content: '你好',
  client_msg_id: crypto.randomUUID(),
});
await im.markRead(conversations[0].id);

// WebSocket（聊天 + 通知统一一条连接）
im.onStateChange((state) => console.log('im state:', state));
const unsubscribe = im.subscribe((frame: IMWSFrame) => {
  if (frame.type === 'message') console.log('new message', frame.payload);
});
await im.connect();

// 通过 WS 发送
im.sendMessageFrame({ conversation_id: 1, message_type: 'text', content: 'hi' });
im.markReadFrame(1);
im.typingFrame(1);
im.recallFrame(1, 42);

// 退出登录
im.reset();
```

## 能力概览

**会话与消息**
- `listConversations({ limit, offset })`、`enterConversation(peerID)`
- `getMessages(convID, cursor, pageSize)`、`searchMessages(convID, keyword, cursor, pageSize)`
- `sendMessage(convID, input, { idempotencyKey })`（默认以 `client_msg_id` 作为幂等键）
- `markRead(convID)`、`recallMessage(convID, messageID)`

**群聊**
- `listGroups()`、`createGroup(input)`、`getGroup(groupID)`、`updateGroup(groupID, input)`
- `addGroupMembers(groupID, uids)`、`removeGroupMember(groupID, uid)`、`leaveGroup(groupID)`
- `setGroupMemberRole(groupID, uid, role)`（`role=owner` 时转让群主）

**WebSocket**
- `connect()` / `disconnect()` / `reset()`
- `subscribe(listener)`、`unsubscribe(listener)`、`onStateChange(listener)`
- `send(frame)`、`sendMessageFrame`、`markReadFrame`、`typingFrame`、`recallFrame`
- 自动回复 `ping` → `pong`；断线指数退避重连（`1.5s * 1.6^n`，上限 30s，默认 12 次），重连时强制刷新会话 token
- 可通过 `WebSocketImpl` 注入自定义 WebSocket 实现（测试或特殊运行环境）

**数据归一化**
- 会话、消息、群成员、群详情字段统一转数值类型并补默认值，兼容服务端字符串/数字两种形式

## 会话接口约定

`fetchSession` 返回结构：

```ts
interface IMSession {
  mode: 'legacy' | 'im';
  im_base_url?: string; // mode=im 时必填
  ws_url?: string;      // mode=im 连接 WebSocket 时必填
  uid?: string;
  token?: string;       // mode=im 时必填
  expires_at?: string;  // ISO 时间；到期前 60 秒内自动刷新
  sync?: IMSessionSync;
}
```

## 构建与测试

```bash
npm ci          # 按 package-lock.json 安装依赖
npm run build
npm test
```

## 生产包、版本与发版

- 当前版本 `2.0.0`，遵循语义化版本；协议不兼容变更升级主版本号（2.0.0：WS 握手 token 从 query 迁移到子协议）。
- **普通 push / PR 只运行 CI 测试与构建，不会发版。**
- 发版由 CI 完成：推送 `vX.Y.Z` 标签（或在 Actions 手动触发 `Release` 并填写版本号），CI 校验 tag 与 `package.json` 版本一致后执行测试、打包、生成 `SHA256SUMS`，创建/更新 GitHub Release 并上传资产。
- 生产包：GitHub Release 资产 `im-sdk-js-X.Y.Z.tgz`；本地可用 `npm pack` 验证。
- 发布 GitHub Packages：CI 使用内置 `GITHUB_TOKEN`（`packages: write`）自动发布到 `https://npm.pkg.github.com`，无需额外 secret。
- 安装 GitHub Packages 包：在项目 `.npmrc` 配置：
  ```ini
  @aurosk-star:registry=https://npm.pkg.github.com
  //npm.pkg.github.com/:_authToken=${GITHUB_TOKEN}
  ```
  然后执行 `npm install @aurosk-star/im-sdk-js`（token 需要 `read:packages`）。

## 相关仓库

- 服务端：[aurosk-star/aurosk-im](https://github.com/aurosk-star/aurosk-im)
- 服务端 SDK：[Go](https://github.com/aurosk-star/im-sdk-go) · [Node.js](https://github.com/aurosk-star/im-sdk-node) · [PHP](https://github.com/aurosk-star/im-sdk-php)
