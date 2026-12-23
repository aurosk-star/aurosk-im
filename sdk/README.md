# aurosk-IM SDKs

本目录统一收录 aurosk-IM 的 4 个官方 SDK 副本；每个 SDK 同时维护独立 GitHub 仓库，**独立仓库为发布源**，本目录通过 `scripts/sync-sdks.sh` 定期同步。

## SDK 总览

| SDK | 目录 | GitHub 仓库 | 包名 / 模块 | 安装方式 | 当前版本 | 生产包（GitHub Release） |
|---|---|---|---|---|---|---|
| Go 服务端 SDK | [`sdk/go`](go/) | https://github.com/aurosk-star/im-sdk-go | `github.com/aurosk-star/im-sdk-go` | `go get github.com/aurosk-star/im-sdk-go@v1.0.0` | `v1.0.0` | `im-sdk-go-1.0.0.tar.gz` |
| Node.js/TypeScript 服务端 SDK | [`sdk/node`](node/) | https://github.com/aurosk-star/im-sdk-node | `@aurosk-star/im-sdk-node` | GitHub Packages：`npm install @aurosk-star/im-sdk-node` | `1.0.0` | `im-sdk-node-1.0.0.tgz` |
| PHP 服务端 SDK | [`sdk/php`](php/) | https://github.com/aurosk-star/im-sdk-php | `aurosk-star/im-sdk-php` | `composer require aurosk-star/im-sdk-php` | `1.0.0` | `im-sdk-php-1.0.0.tar.gz` |
| 客户端 JS/TS SDK | [`sdk/js`](js/) | https://github.com/aurosk-star/im-sdk-js | `@aurosk-star/im-sdk-js` | GitHub Packages：`npm install @aurosk-star/im-sdk-js` | `2.0.0` | `im-sdk-js-2.0.0.tgz` |

所有 SDK 统一：

- 许可证：Apache-2.0
- 版本策略：语义化版本；各 SDK 独立升级，当前 Go/Node/PHP 为 `v1.0.0`，JS/TS 为 `v2.0.0`（WS 握手协议变更），不兼容变更升级主版本号
- README 徽标：CI、Release、Downloads、License，均指向对应 GitHub 仓库
- 包元数据：`repository` / `homepage` / `bugs` 均指向对应 GitHub 仓库
- 生产包校验：GitHub Release 同时提供 `SHA256SUMS`

## 目录约定

```text
sdk/
├── README.md      # 本总览
├── go/            # 对应 aurosk-star/im-sdk-go
├── node/          # 对应 aurosk-star/im-sdk-node
├── php/           # 对应 aurosk-star/im-sdk-php
└── js/            # 对应 aurosk-star/im-sdk-js
```

每个子目录包含源码、测试、`README.md`、`LICENSE`、包配置及 CI/Release workflow（`.github/workflows/`）。

## 开发与测试

```bash
# Go
cd sdk/go && go test ./... && go vet ./...

# Node.js / TypeScript
cd sdk/node && npm ci && npm test

# PHP
php sdk/php/tests/run.php

# 客户端 JS/TS
cd sdk/js && npm ci && npm test
```

## 同步独立 SDK 仓库

独立 GitHub 仓库是发布源，monorepo 的 `sdk/` 仅作为统一副本与索引：

```bash
bash scripts/sync-sdks.sh
```

脚本会从 `https://github.com/aurosk-star/im-sdk-{go,node,php,js}.git` 拉取最新 `main` 并同步到 `sdk/{go,node,php,js}`（排除 `.git`、`node_modules`、`dist` 与生产包）。

## 发版流程（由 CI 完成）

1. **普通 push / PR 不发版**：只运行 CI 测试、类型检查与构建。
2. **正式发版必须显式触发**：
   - 在对应 SDK 独立仓库修改版本号并提交；
   - 推送版本 tag，例如 `git tag v1.0.1 && git push origin v1.0.1`；
   - 或在 GitHub Actions 手动触发 `Release` workflow 并填写版本号（不含 `v`）。
3. **CI 自动完成**：
   - 校验 tag/输入版本与 `package.json` / `composer.json` 版本一致（Go 校验 SemVer）；
   - 运行测试；
   - 构建生产包并生成 `SHA256SUMS`；
   - 创建/更新 GitHub Release 并上传生产包与校验和；
   - Node/JS：使用内置 `GITHUB_TOKEN` 自动发布到 GitHub Packages（`https://npm.pkg.github.com`），无需额外 secret；消费方 `.npmrc` 需配置 `@aurosk-star:registry=https://npm.pkg.github.com` 与 `read:packages` token；
   - PHP：Packagist 通过 GitHub tag 自动更新；配置 `PACKAGIST_TOKEN` 时 CI 额外调用更新 API；
   - Go：tag 同时作为 Go 模块版本。
4. **禁止手工发版**：不再手工 `npm pack`、手工上传 Release 或手工移动 tag。

## 相关仓库

- 服务端主仓库：https://github.com/aurosk-star/aurosk-im
- Go SDK：https://github.com/aurosk-star/im-sdk-go
- Node SDK：https://github.com/aurosk-star/im-sdk-node
- PHP SDK：https://github.com/aurosk-star/im-sdk-php
- JS SDK：https://github.com/aurosk-star/im-sdk-js
