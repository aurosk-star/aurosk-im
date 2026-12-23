# aurosk-star/im-sdk-php（PHP）

[![CI](https://img.shields.io/github/actions/workflow/status/aurosk-star/im-sdk-php/ci.yml?branch=main&label=CI)](https://github.com/aurosk-star/im-sdk-php/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/aurosk-star/im-sdk-php?label=release&color=orange)](https://github.com/aurosk-star/im-sdk-php/releases)
[![Downloads](https://img.shields.io/github/downloads/aurosk-star/im-sdk-php/total?label=downloads&color=blue)](https://github.com/aurosk-star/im-sdk-php/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[aurosk-IM](https://github.com/aurosk-star/aurosk-im) 服务端 API（`/api/im/v1`）的 PHP SDK，要求 PHP >= 7.4，无第三方依赖（优先 cURL，缺失时回退 stream context）。

- 仓库地址：https://github.com/aurosk-star/im-sdk-php
- 当前版本：`1.0.0`（Apache-2.0）
- 相关仓库：[aurosk-im](https://github.com/aurosk-star/aurosk-im) · [im-sdk-go](https://github.com/aurosk-star/im-sdk-go) · [im-sdk-node](https://github.com/aurosk-star/im-sdk-node) · [im-sdk-js](https://github.com/aurosk-star/im-sdk-js)

## 安装

```bash
composer require aurosk-star/im-sdk-php
# 或直接从仓库安装
composer require aurosk-star/im-sdk-php:dev-main
# 本地开发时也可配置 PSR-4 映射 Aurosk\\IM\\ => 本仓库 src/
```

## 使用

```php
<?php

use Aurosk\IM\IMClient;
use Aurosk\IM\IMException;

$im = new IMClient(
    'http://127.0.0.1:8081',
    getenv('IM_APP_ID'),
    getenv('IM_APP_KEY'),
    [
        'timeout' => 10,        // 秒，默认 10
        'retries' => 2,         // 幂等请求失败重试次数，默认 2
        'retry_delay_ms' => 200 // 重试基础延迟，指数退避
    ]
);

// 同步用户资料
$im->upsertUser('1001', ['nickname' => '张三', 'avatar' => 'https://cdn/a.png', 'status' => 'active']);

// 签发客户端连接 token
$token = $im->issueToken('1001'); // ['token' => ..., 'expires_at' => ...]

// 强制登出 / 吊销 token
$im->revokeToken('1001');

// 发送系统消息（可带幂等键）
$im->sendSystemMessage(
    ['from_uid' => 'system', 'to_uid' => '1001', 'type' => 'text', 'content' => '欢迎使用 IM'],
    'welcome-1001'
);

// 实时通知推送，返回是否已投递（离线返回 false）
$delivered = $im->push('1001', ['type' => 'like', 'post_id' => 123]);

// 拉黑 / 禁言同步
$im->setBlock('1001', '1002');
$im->deleteBlock('1001', '1002');
$im->setMute('1001', ['muted_until' => '2026-01-03T00:00:00Z', 'reason' => '违规发言']);
$im->deleteMute('1001');

// 限流配置
$cfg = $im->getRateLimitConfig(); // ['per_minute' => 30, 'per_day' => 500]
$im->updateRateLimitConfig(['per_minute' => 30, 'per_day' => 500]);

// 事件拉取（用于异步消费 / 对账）
$res = $im->pullEvents(0, 100); // ['events' => [...], 'next_cursor' => ..., 'has_more' => ...]

// 健康检查（2xx 即健康）
$im->health();
```

## 接口清单

| 方法 | 服务端接口 |
|---|---|
| `upsertUser($uid, array $profile)` | `PUT /api/im/v1/users/{uid}` |
| `issueToken($uid)` | `POST /api/im/v1/users/{uid}/token` |
| `revokeToken($uid)` | `POST /api/im/v1/users/{uid}/logout` |
| `sendSystemMessage(array $req, string $idempotencyKey = '')` | `POST /api/im/v1/messages/system` |
| `push($uid, $payload = null)` | `POST /api/im/v1/push` |
| `setBlock($blocker, $blocked)` | `PUT /api/im/v1/blocks/{blocker}/{blocked}` |
| `deleteBlock($blocker, $blocked)` | `DELETE /api/im/v1/blocks/{blocker}/{blocked}` |
| `setMute($uid, array $req)` | `PUT /api/im/v1/mutes/{uid}` |
| `deleteMute($uid)` | `DELETE /api/im/v1/mutes/{uid}` |
| `getRateLimitConfig()` | `GET /api/im/v1/config/rate-limit` |
| `updateRateLimitConfig(array $config)` | `PUT /api/im/v1/config/rate-limit` |
| `pullEvents(int $after = 0, int $limit = 100)` | `GET /api/im/v1/events?after=&limit=` |
| `health()` | `GET /api/im/v1/health` |

## 错误处理

所有错误统一抛出 `Aurosk\IM\IMException`：

- `getHttpStatus()`：HTTP 状态码，网络错误/超时为 `0`
- `getErrorCode()`：业务码（响应包中的 `code`），非业务错误为 `-1`
- `getResponseBody()`：原始响应体
- `isRetryable()`：是否适合重试（`status === 0 || 429 || >= 500`）

重试策略：`GET` / `PUT` / `DELETE` 以及带 `Idempotency-Key` 的 `POST` 自动重试（指数退避）；普通 `POST` 不重试，避免重复写入。

## 测试

```bash
php tests/run.php
# 或
composer test
```

## 生产包、版本与发版

- 当前版本 `1.0.0`，遵循语义化版本；协议不兼容变更升级主版本号。
- **普通 push / PR 只运行 CI 测试与构建，不会发版。**
- 发版由 CI 完成：推送 `vX.Y.Z` 标签（或在 Actions 手动触发 `Release` 并填写版本号），CI 校验 tag 与 `composer.json` 版本一致后执行测试、打包、生成 `SHA256SUMS`，创建/更新 GitHub Release 并上传资产。
- 生产包：GitHub Release 资产 `im-sdk-php-X.Y.Z.tar.gz`；本地可用 `tar -czf im-sdk-php-1.0.0.tar.gz composer.json README.md LICENSE src` 验证。
- 发布 Packagist：在 Packagist 提交 `https://github.com/aurosk-star/im-sdk-php` 后，GitHub tag 触发自动更新；若配置 `PACKAGIST_TOKEN`，CI 发版时会额外调用更新 API。
