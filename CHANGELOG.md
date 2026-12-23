# 版本记录

aurosk-IM 服务端、admin-web 与全部 SDK 统一使用 `0.0.x` 版本号。

## 0.0.2 (2026-12-24)

### 不兼容变更

- WebSocket 鉴权不再接受 URL query `?token=`，改为从 `Sec-WebSocket-Protocol: heart-im, token.<jwt>` 或 `Authorization: Bearer <jwt>` 读取 token。
- 握手阶段服务端回显子协议 `heart-im`；缺少 token 返回 HTTP 401 `{"code":1000,"msg":"missing token"}`。
- 客户端（含 JS/TS SDK）需与服务端同步升级。

### 服务端与后台

- IM 服务端、admin-web、Go/Node/PHP/JS SDK 版本号统一为 `0.0.2`。
- 更新集成测试与 WebSocket 连接文档（README、`docs/api.md`、`docs/deployment.md`）。
- 部署示例镜像标签更新为 `ghcr.io/aurosk-star/aurosk-im:0.0.2`。

### SDK

- JS/TS SDK：连接改用 `Sec-WebSocket-Protocol: heart-im, token.<token>`，移除 URL query token。
- Go / Node / PHP SDK：版本号同步为 `0.0.2`，协议接口无变更。

## 历史版本（旧编号，已由 0.0.2 统一取代）

- `1.0.2` (2026-12-23)：开源发布后的修复版本（部署自动宣告地址、MongoDB 端口可配置）。
- `1.0.1` (2026-12-23)：开源发布后的修复版本。
- `1.0.0` (2026-12-23)：首次开源发布，包含 IM 服务端、admin-web 与 Go/Node/PHP/JS SDK。
