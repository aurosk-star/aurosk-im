# Aurosk IM 管理后台

基于 Vite + React Router + shadcn/ui（Base UI）+ TanStack Table 的 IM 管理后台，构建为静态资源后由 Go 内嵌到 `internal/adminui/dist`，统一通过 `/admin/` 访问。

## 本地开发

```bash
cd admin-web
npm ci
npm run dev
```

开发服务器默认把 `/api` 代理到 `http://127.0.0.1:18081`，可通过环境变量覆盖：

```bash
VITE_PROXY_TARGET=http://127.0.0.1:18083 npm run dev
```

## 检查与构建

```bash
npm run lint
npm run typecheck
npm run build
```

更新 Go 内嵌资源（构建 `admin-web/dist` 并复制到 `internal/adminui/dist`）：

```bash
./scripts/build-adminui.sh
```

构建产物使用 `base: /admin/`，路由为 SPA 客户端路由；Go 端 `internal/adminui` 对无扩展名路径回退到 `index.html`，缺失静态资源返回 404。

## 目录说明

- `src/pages/`：各监控页面（总览、在线用户、集群节点、会话、群聊、用户、事件、日志、限流）
- `src/components/ui/`：shadcn/ui 基础组件
- `src/components/data-table.tsx`：统一的 Base Data Table 封装
- `src/hooks/use-async-data.ts`：按 key 的异步数据与分页查询 Hook
- `src/lib/`：API 客户端、类型与格式化工具
