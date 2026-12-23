# aurosk-IM 部署文档

## 1. 部署形态概览

aurosk-IM 是一个独立服务，运行所需组件：

| 组件 | 是否必需 | 说明 |
|------|----------|------|
| `im` 服务 | 必需 | 默认监听 8081，提供 HTTP API 与 WebSocket |
| MongoDB 7（副本集） | 必需 | 数据库默认 `heart_im`，**必须为副本集**（事务依赖） |
| `admin-web`（内嵌） | 内置于 IM | Vite + React Router + shadcn/ui 监控面板源码，构建后嵌入 IM 二进制 `/admin/`，无需单独部署 |

与主程序的关系：

- 主程序只需配置 IM 的 `base_url`、`ws_url`、`app_id`、`app_key`，通过 `imclient` 单向调用 IM 服务端 API。
- IM **不回调主程序**，不共享主程序的 PostgreSQL、Redis 或内网。
- 部署上无需与主程序共享网络或入站端口；只需保证主程序可访问 IM 的 HTTPS 服务端 API，客户端可访问 IM 的 HTTPS/WSS 地址。

## 2. 使用 Docker Compose 启动

### 2.0 交互式部署脚本（推荐）

仓库根目录提供 `deploy.sh`，可逐项引导全部配置（端口、对外地址、时区、Metrics Token、CORS、MongoDB、JWT 密钥、默认应用、管理员账号、集群参数与镜像来源），生成权限为 600 的 `.env`，并可立即启动服务：

```bash
bash deploy.sh
# 或远程执行（需仓库可公开访问，或通过 AUROSK_IM_REPO_URL 指定可克隆地址）：
bash <(curl -sSL https://raw.githubusercontent.com/aurosk-star/aurosk-im/main/deploy.sh)
```

脚本支持三种部署模式：Docker Compose 单机（默认单节点集群）、Docker Compose 3 节点集群、仅生成 `config/im.generated.yaml`（本地二进制/自定义部署）；Compose 模式还可选择镜像来源：

- **GHCR 预构建镜像（默认）**：`docker compose pull` 后 `docker compose up -d`，默认镜像 `ghcr.io/aurosk-star/aurosk-im:latest`，支持 `amd64/arm64`，可通过 `IM_IMAGE` 指定版本（如 `ghcr.io/aurosk-star/aurosk-im:0.0.2`）。
- **本地源码构建**：`docker compose up -d --build`，由 `deploy/Dockerfile` 构建本地镜像。

重复运行会读取现有 `.env` 作为默认值并备份旧文件；`AUROSK_IMAGE_MODE=1|2` 可预设镜像来源，`IM_IMAGE` 可指定镜像地址。脚本执行 `docker compose` 时会自动传入 `--env-file .env`；若之后在仓库根目录手动复跑 compose，请同样加上 `--env-file .env`（或显式导出环境变量）。

仓库提供 `deploy/docker-compose.im.yml`，包含：

- `im-mongo`：`mongo:7`，单节点副本集 `rs0`，`--bind_ip_all`，`ulimit nofile 65536`，数据卷 `im_mongo_data`；宿主机调试端口由 `IM_MONGO_HOST_PORT` 控制（默认 `127.0.0.1:27017`，冲突时可改端口或删除该映射）
- `im-mongo-init`：一次性初始化容器，等待 `im-mongo` 健康后执行 `rs.initiate({_id:"rs0",members:[{_id:0,host:"im-mongo:27017"}]})`，并等待主节点就绪
- `im`：默认使用 `${IM_IMAGE:-ghcr.io/aurosk-star/aurosk-im:latest}` 预构建镜像，同时保留 `build` 配置用于本地源码构建；暴露 `8081:8081`，通过环境变量注入配置；各服务已配置 `deploy.resources.limits`（Mongo 2C/2G、IM 1C/1G），生产可按压测结果调整

### 2.1 启动

```bash
cd /path/to/aurosk-IM
# 生产环境必须通过环境变量注入强随机密钥（服务启动时会拒绝弱值/过短值）
export IM_TOKEN_SECRET="$(openssl rand -hex 32)"
export IM_ADMIN_TOKEN_SECRET="$(openssl rand -hex 32)"   # 必须与 IM_TOKEN_SECRET 不同
export IM_BOOTSTRAP_APP_KEY="$(openssl rand -hex 24)"     # 至少 16 字符
export IM_ADMIN_PASSWORD="$(openssl rand -hex 12)"        # 至少 8 字符
export IM_PUBLIC_BASE_URL="https://im.example.com"
export IM_PUBLIC_WS_URL="wss://im.example.com/ws"
export IM_ORIGIN_WHITELIST="https://heart.example.com,http://localhost:*"

# 方式 A：使用 GHCR 预构建镜像（推荐）
export IM_IMAGE="ghcr.io/aurosk-star/aurosk-im:0.0.2"   # 或 :latest
docker compose -f deploy/docker-compose.im.yml pull
docker compose -f deploy/docker-compose.im.yml up -d

# 方式 B：本地源码构建
docker compose -f deploy/docker-compose.im.yml up -d --build
```

发版 tag `v*` 会由 GitHub Actions 自动构建并推送多架构镜像到 `ghcr.io/aurosk-star/aurosk-im`（标签：版本号、`latest`、`sha-<commit>`），并生成 GitHub Release 二进制包与 `SHA256SUMS`。

### 2.2 验证

```bash
curl -fsS http://localhost:8081/health
# {"status":"ok","service":"aurosk-im","mongo":"ok"}
curl -fsS http://localhost:8081/ready
curl -fsS http://localhost:8081/metrics | head

docker compose -f deploy/docker-compose.im.yml ps
docker compose -f deploy/docker-compose.im.yml logs -f im
```

可运行冒烟脚本验证完整链路（需本机有 `curl`、`jq` 或 `python3`）：

```bash
IM_APP_KEY="$IM_BOOTSTRAP_APP_KEY" bash scripts/smoke.sh
```

### 2.3 单机部署说明（默认单节点集群）

单机部署默认以**单节点集群**形态运行：`cluster.enabled=true`、`seeds: []`，节点自身即集群中唯一的成员（1 个 memberlist 成员 + 本机 gRPC 服务），部署形态与多节点完全一致，后续只需配置 `seeds` 或在管理后台添加节点即可平滑扩容，无需改变配置结构或启动方式。

单机部署仅需 MongoDB 副本集与 IM 服务，不依赖 Redis；消息限流、登录失败锁定使用 MongoDB 原子计数，异常时自动降级到进程内实现。若不需要集群组件，可将 `cluster.enabled` 显式设为 `false` 退回纯单实例模式（不启动 memberlist 与 gRPC 服务）。

### 2.4 停止与清理

```bash
docker compose -f deploy/docker-compose.im.yml down
# 同时删除数据卷（会清空 MongoDB 数据，慎用）
docker compose -f deploy/docker-compose.im.yml down -v
```

## 3. Dockerfile 说明

`deploy/Dockerfile` 采用多阶段构建，支持通过 Buildx 交叉编译多架构镜像：

- 构建阶段：`FROM --platform=$BUILDPLATFORM golang:1.26-alpine`，使用 `TARGETOS`/`TARGETARCH` 在构建机原生平台交叉编译，`CGO_ENABLED=0` 静态编译 `/out/im` 与 `/out/im-migrate`（支持 `linux/amd64`、`linux/arm64`，避免 QEMU 编译过慢）。
- 运行阶段：`alpine:3.22`，执行 `apk upgrade --no-cache` 获取安全补丁并安装 `ca-certificates` 与 `tzdata`，创建非 root 用户 `im`，复制二进制到 `/usr/local/bin/`，并将 `config/im.example.yaml` 复制为 `/etc/im/im.yaml`。
- 暴露 `8081`，入口为 `ENTRYPOINT ["/usr/local/bin/im"]`，默认 `CMD ["-config","/etc/im/im.yaml"]`。
- CI 发版（`v*` tag）自动构建并推送 `ghcr.io/aurosk-star/aurosk-im:<version>`、`:latest` 与 `:sha-<commit>`。

内置面板已构建为静态资源并嵌入 IM 二进制，不需要额外容器或 Node.js 进程。

仅运行迁移工具时可直接使用镜像中的 `/usr/local/bin/im-migrate`：

```bash
docker run --rm --network deploy_default \
  -e IM_MIGRATE_PG_DSN="postgres://..." \
  -e IM_MIGRATE_MONGO_URI="mongodb://im-mongo:27017/heart_im?replicaSet=rs0" \
  aurosk-im /usr/local/bin/im-migrate
```

（若使用 compose 构建，镜像名可通过 `docker compose -f deploy/docker-compose.im.yml images` 查看。）

## 4. 本地开发

### 4.1 方式一：Compose 启动全部服务

```bash
cd /path/to/aurosk-IM
docker compose -f deploy/docker-compose.im.yml up -d --build
curl http://localhost:8081/health
```

修改代码后重新构建 IM 镜像：

```bash
docker compose -f deploy/docker-compose.im.yml up -d --build im
```

### 4.2 方式二：本地 Mongo 副本集 + `go run`

本地直接运行 Go 进程时，建议单独启动一个以 `127.0.0.1:27017` 为成员地址的 Mongo 副本集：

```bash
docker run -d --name im-mongo-local \
  -p 127.0.0.1:27017:27017 \
  -v im_mongo_local_data:/data/db \
  mongo:7 --replSet rs0 --bind_ip_all

docker exec im-mongo-local mongosh --quiet --eval '
  rs.initiate({_id: "rs0", members: [{_id: 0, host: "127.0.0.1:27017"}]})
'
```

然后复制本地配置并启动：

```bash
cp config/im.local.example.yaml config/im.local.yaml
go run ./cmd/im -config config/im.local.yaml
curl http://localhost:8081/health
```

> 说明：`deploy/docker-compose.im.yml` 中的 `im-mongo-init` 将副本集成员地址设为 `im-mongo:27017`（供容器内 IM 使用）。若宿主机上的 `go run` 直接连接 compose 启动的 `im-mongo`，驱动会按副本集配置发现 `im-mongo:27017`，需要在宿主机 `/etc/hosts` 中将 `im-mongo` 指向 `127.0.0.1`，或改用上面单独启动的本地副本集。

本地调试时可用 `IM_GIN_MODE=debug` 开启 Gin 调试模式，并可通过环境变量覆盖任意配置项（见第 6 节）。

## 5. 反向代理（HTTPS / WSS）

生产环境建议在 IM 前放置 Nginx 或 Caddy 终止 TLS，并转发 WebSocket。IM 本身不处理 TLS，`public_base_url` / `public_ws_url` 填写代理后的公网地址。

### 5.1 Nginx 示例

```nginx
upstream im_backend {
    server 127.0.0.1:8081;
    keepalive 32;
}

server {
    listen 443 ssl http2;
    server_name im.example.com;

    ssl_certificate     /etc/letsencrypt/live/im.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/im.example.com/privkey.pem;

    # 普通 HTTP API 与健康检查
    location / {
        proxy_pass http://im_backend;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # WebSocket 专用：必须传递 Upgrade/Connection 头并放宽读超时
    location /ws {
        proxy_pass http://im_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

### 5.2 Caddy 示例

```caddyfile
im.example.com {
    reverse_proxy 127.0.0.1:8081
}
```

Caddy 默认会自动处理 WebSocket 的 `Upgrade`/`Connection` 头与长连接超时；如代理多实例，可写为 `reverse_proxy im1:8081 im2:8081`。

## 6. 配置说明

配置文件示例见 `config/im.example.yaml`（容器/生产）与 `config/im.local.example.yaml`（本地开发）。配置文件路径通过 `-config` 指定，默认取环境变量 `IM_CONFIG`，否则为 `config/im.yaml`；文件不存在时允许纯环境变量运行。

### 6.1 YAML 配置项

| 配置项 | 默认值 | 说明 |
|--------|--------|------|
| `server.port` | `8081` | HTTP 监听端口 |
| `server.public_base_url` | 空 | 对外 API 基础地址（仅记录日志/供参考） |
| `server.public_ws_url` | 空 | 对外 WebSocket 地址 |
| `server.timezone` | `Asia/Shanghai` | 监控统计时区（“今日消息”与 7 日趋势分组） |
| `mongo.uri` | 无（必填） | MongoDB URI，需带副本集参数 |
| `mongo.database` | `heart_im` | MongoDB 数据库名 |
| `mongo.connect_timeout` | `10s` | 连接 MongoDB 超时 |
| `cluster.enabled` | 示例/编排默认 `true`（代码未配置时 `false`） | 是否启用 memberlist 去中心化节点发现与节点间 gRPC 直连投递；默认即单节点集群，`seeds` 留空时为 1 个成员 |
| `cluster.node_id` | 空 | 节点唯一 ID；启用 cluster 时必填 |
| `cluster.bind_addr` / `cluster.bind_port` | `0.0.0.0` / `7946` | memberlist gossip TCP/UDP 监听地址与端口 |
| `cluster.advertise_addr` / `cluster.advertise_port` | 空 / `7946` | 对其他节点宣告的 gossip 地址；留空使用 bind 地址，`auto` 自动探测非回环 IPv4（容器集群推荐） |
| `cluster.grpc_addr` | 空 | 节点间 gRPC 服务对外宣告地址（`host:port`）；启用 cluster 时必填。未配置 `grpc_listen_addr` 时直接监听该地址（含主机部分，如 `127.0.0.1:9090` 仅监听回环） |
| `cluster.grpc_listen_addr` | 空 | 可选：显式指定 gRPC 监听地址（`host:port`），用于监听地址与对外宣告地址分离（如 `0.0.0.0:9090`） |
| `cluster.grpc_tls_cert_file` / `grpc_tls_key_file` | 空 | 可选：gRPC 服务端/客户端证书与私钥文件，成对配置后启用 TLS |
| `cluster.grpc_tls_ca_file` | 空 | 可选：CA 证书文件；与 cert/key 同时配置时启用 mTLS（校验客户端证书），客户端用于校验服务端 |
| `cluster.grpc_tls_server_name` | 空 | 可选：客户端校验服务端证书使用的 ServerName（默认使用连接目标主机名） |
| `cluster.internal_url` | 空 | 兼容字段，仅用于 `/internal/v1/cluster/nodes` 返回，可留空 |
| `cluster.seeds` | 空列表 | 首次启动的 bootstrap gossip 地址列表（`host:7946`）；数据库初始化后以共享 MongoDB 中后台管理的 Seed 列表为准 |
| `cluster.secret_key` | 无（启用 cluster 时必填） | gossip 加密密钥，长度必须为 16/24/32 字节 |
| `cluster.internal_token` | 空 | 启用 cluster 时必填，至少 16 字符，用于 gRPC 内部服务（`x-internal-token`）与 `/internal/v1/cluster/nodes` 鉴权 |
| `auth.token_secret` | 无（必填） | 客户端 JWT HS256 签名密钥；至少 32 字符，拒绝 `change-me`/`secret`/`password` 等弱默认值 |
| `auth.admin_token_secret` | 无（必填） | 管理端 JWT HS256 签名密钥；至少 32 字符、非弱值且必须与 `auth.token_secret` 不同 |
| `auth.token_ttl` | `24h` | 客户端 token 有效期 |
| `auth.bootstrap_app_id` | 空 | 启动时幂等创建的应用 ID |
| `auth.bootstrap_app_key` | 空 | 启动时幂等创建的应用密钥（已存在不覆盖）；配置时至少 16 字符 |
| `auth.bootstrap_app_name` | 空 | 应用名称（空时默认等于 app_id） |
| `admin.username` | `admin` | 监控面板管理员用户名 |
| `admin.password` | 空 | 监控面板管理员密码；配置时至少 8 字符；为空时禁用用户名密码登录，仅可使用应用凭证登录 |
| `admin.token_ttl` | `12h` | 监控面板登录 token 有效期 |
| `cors.origin_whitelist` | 空列表 | Origin 白名单，支持 `http://localhost:*` 端口通配符 |

### 6.2 环境变量覆盖

环境变量优先级高于 YAML 文件：

| 环境变量 | 对应配置 |
|----------|----------|
| `IM_CONFIG` | 默认配置文件路径（`-config` 未指定时使用） |
| `IM_PORT` | `server.port` |
| `IM_PUBLIC_BASE_URL` | `server.public_base_url` |
| `IM_PUBLIC_WS_URL` | `server.public_ws_url` |
| `IM_TIMEZONE` | `server.timezone` |
| `IM_MONGO_URI` | `mongo.uri` |
| `IM_MONGO_DATABASE` | `mongo.database` |
| `IM_MONGO_CONNECT_TIMEOUT` | `mongo.connect_timeout` |
| `IM_CLUSTER_ENABLED` | `cluster.enabled` |
| `IM_CLUSTER_NODE_ID` | `cluster.node_id` |
| `IM_CLUSTER_BIND_ADDR` | `cluster.bind_addr` |
| `IM_CLUSTER_BIND_PORT` | `cluster.bind_port` |
| `IM_CLUSTER_ADVERTISE_ADDR` | `cluster.advertise_addr` |
| `IM_CLUSTER_ADVERTISE_PORT` | `cluster.advertise_port` |
| `IM_CLUSTER_GRPC_ADDR` | `cluster.grpc_addr` |
| `IM_CLUSTER_GRPC_LISTEN_ADDR` | `cluster.grpc_listen_addr` |
| `IM_CLUSTER_GRPC_TLS_CERT_FILE` | `cluster.grpc_tls_cert_file` |
| `IM_CLUSTER_GRPC_TLS_KEY_FILE` | `cluster.grpc_tls_key_file` |
| `IM_CLUSTER_GRPC_TLS_CA_FILE` | `cluster.grpc_tls_ca_file` |
| `IM_CLUSTER_GRPC_TLS_SERVER_NAME` | `cluster.grpc_tls_server_name` |
| `IM_CLUSTER_INTERNAL_URL` | `cluster.internal_url` |
| `IM_CLUSTER_SEEDS` | `cluster.seeds`（逗号分隔的 `host:7946`） |
| `IM_CLUSTER_SECRET_KEY` | `cluster.secret_key` |
| `IM_INTERNAL_TOKEN` | `cluster.internal_token` |
| `IM_TOKEN_SECRET` | `auth.token_secret` |
| `IM_ADMIN_TOKEN_SECRET` | `auth.admin_token_secret` |
| `IM_TOKEN_TTL` | `auth.token_ttl` |
| `IM_BOOTSTRAP_APP_ID` | `auth.bootstrap_app_id` |
| `IM_BOOTSTRAP_APP_KEY` | `auth.bootstrap_app_key` |
| `IM_BOOTSTRAP_APP_NAME` | `auth.bootstrap_app_name` |
| `IM_ADMIN_USERNAME` | `admin.username` |
| `IM_ADMIN_PASSWORD` | `admin.password`（显式置空可禁用账号密码登录） |
| `IM_ADMIN_TOKEN_TTL` | `admin.token_ttl` |
| `IM_ORIGIN_WHITELIST` | `cors.origin_whitelist`（逗号分隔） |
| `IM_GIN_MODE` | 值为 `debug` 时启用 Gin 调试模式，否则 Release |

## 7. CORS 与 Origin 白名单

- `cors.origin_whitelist` 同时作用于 HTTP CORS 响应头与 WebSocket 升级校验。
- 规则格式为 `scheme://host[:port]`，支持端口通配符 `scheme://host:*`；不允许携带 path、query、userinfo。
- 匹配细节：
  - Origin 为空（非浏览器客户端，如移动 App、服务端调用）始终允许；
  - 白名单为空时允许所有 Origin；
  - `http://localhost:*` 匹配任意显式端口的 `http://localhost:xxxx`，但不匹配不带端口的 `http://localhost`；
  - 规则未写端口时，要求 Origin 也不带端口。
- 浏览器跨域时，只有 Origin 命中白名单才会返回 `Access-Control-Allow-Origin`；预检请求 `OPTIONS` 若 Origin 不被允许返回 403。
- 生产环境请按实际前端域名配置，例如：

```yaml
cors:
  origin_whitelist:
    - "https://heart.example.com"
    - "https://admin.example.com"
```

## 8. MongoDB 认证

开发/内网环境可使用无认证的单节点副本集。生产环境建议开启认证：

1. 生成副本集内部认证 keyfile：

```bash
openssl rand -base64 756 > mongo-keyfile
chmod 400 mongo-keyfile
```

2. 首次部署先在无认证模式下完成副本集初始化（`rs.initiate`），再创建管理员与业务用户：

```javascript
// 在 mongosh 中执行
use admin
db.createUser({
  user: "im_admin",
  pwd: "替换为强密码",
  roles: [{ role: "root", db: "admin" }]
})
use heart_im
db.createUser({
  user: "im_app",
  pwd: "替换为强密码",
  roles: [{ role: "readWrite", db: "heart_im" }]
})
```

3. 随后以认证模式重启 MongoDB，并挂载 keyfile：

```yaml
im-mongo:
  image: mongo:7
  command: ["--replSet", "rs0", "--bind_ip_all", "--auth", "--keyFile", "/data/configdb/keyfile"]
  volumes:
    - im_mongo_data:/data/db
    - ./mongo-keyfile:/data/configdb/keyfile:ro
```

4. IM 使用带认证信息的 URI：

```text
mongodb://im_app:强密码@im-mongo:27017/heart_im?replicaSet=rs0&authSource=heart_im
```

或使用管理员账号：`mongodb://im_admin:强密码@im-mongo:27017/heart_im?replicaSet=rs0&authSource=admin`。

> 开启 `--auth` 后副本集内部节点通信同样需要认证，因此 `--keyFile` 必须配置；`im-mongo-init` 连接时需要相应的管理员凭证或改用 `localhost` 例外完成初始化。生产环境建议在初始化阶段一次性完成副本集与用户创建后再开启认证。

## 9. 多实例部署

多实例使用去中心化节点 + MongoDB 一主多从（不依赖 Redis）：

每个 IM 节点对等，没有主从角色；MongoDB 副本集一主多从负责数据复制与自动选主。仓库提供 `deploy/docker-compose.cluster.yml` 作为 3 节点 MongoDB 副本集 + 3 个 IM 节点的示例编排（不依赖 Redis）。

1. **所有实例共享同一个 MongoDB 副本集**（同一 `mongo.uri` 与 `mongo.database`，例如 `mongodb://mongo-1:27017,mongo-2:27017,mongo-3:27017/heart_im?replicaSet=rs0`）；每个节点可运行本地 `mongod` 作为副本集成员，写入统一由驱动路由到当前 Primary。
2. **启用 `cluster` 配置**：每个节点设置唯一 `node_id`、`bind_port`（gossip TCP/UDP）、`grpc_addr`（节点间 gRPC 服务地址 `host:port`，默认同时作为监听地址，可用 `grpc_listen_addr` 分离）、`secret_key`（16/24/32 字节 gossip 加密密钥）、`internal_token`（内部接口鉴权，至少 16 字符）；Seed 可在管理后台「集群节点」页动态添加/删除，并持久化到共享 MongoDB。
   - **安全建议**：生产环境应限制安全组仅放行节点间 gossip 端口（默认 7946 TCP/UDP）与 gRPC 端口（默认 9090）；建议配置 `grpc_tls_cert_file` / `grpc_tls_key_file` / `grpc_tls_ca_file` 启用 mTLS（并可用 `grpc_tls_server_name` 指定校验名称），未启用 TLS 时节点间为内网明文 gRPC。
3. **节点发现**：节点启动后通过 memberlist（SWIM）加入集群，节点元数据携带 `grpc_addr`；任意节点的 `GET /internal/v1/cluster/nodes` 都返回当前完整存活节点列表，主程序问任意一个节点即可。
4. **跨节点投递**：节点收到消息并写主库后，从 MongoDB `presence` 集合查询目标用户所在节点，再通过 gRPC `NodeService.Deliver` 推给目标节点；`disconnect_user` / `disconnect_app` 同样遍历节点调用 `NodeService.Disconnect`；监控数据通过 `NodeService.GetNodeInfo` 拉取。
5. **在线状态**：存 MongoDB `presence` 集合（唯一索引 `(app_id, uid, node_id)` + `updated_at` TTL 60 秒），节点每 20 秒批量刷新本节点在线用户心跳；不再依赖 Redis `im:online:*`。
6. **Redis**：IM 不使用 Redis；消息限流使用 MongoDB `rate_limit_counters` 单文档原子计数，登录失败锁定使用 `login_guards` 集合（TTL 清理），限流配置使用本地 2 秒缓存。
7. **主程序侧**：配置 `im.cluster_seeds`（任意可达节点地址）与 `im.internal_token`（与 IM 一致）；主程序调用任意节点的节点列表接口，按 `uid` 一致性哈希选节点，在 `/api/v1/im/session` 返回该节点的 `public_base_url` / `public_ws_url`。
8. **已知限制**：
   - 节点间投递使用 2 秒超时的 gRPC 调用，失败不阻塞消息落库，客户端重连后通过 `sync` 与 REST 补齐；
   - presence 是最终一致且有 TTL，目标节点返回未投递时按离线处理；
   - memberlist 故障检测通常秒级收敛，节点异常退出后节点列表和 presence 最迟约 30~60 秒收敛。

### 9.0 兼容性说明

单机部署默认以单节点集群运行（`cluster.enabled=true`、`seeds` 留空）；也可显式设置 `cluster.enabled=false` 退回纯单实例模式。不再支持基于 Redis Pub/Sub 的多实例兼容模式。

### 9.1 内置监控面板

服务内置监控面板，无需单独部署前端：

- 访问 `http://<host>:<port>/admin/`（`/` 与 `/admin` 会自动跳转）。
- 登录方式：
  - 管理员账号：配置 `admin.username` / `admin.password`（或 `IM_ADMIN_USERNAME` / `IM_ADMIN_PASSWORD`），默认用户名 `admin`；`password` 为空时禁用该方式。
  - 应用凭证：使用 `app_id` + `app_key` 登录，只能查看对应应用的数据。
- 页面：总览（指标卡、7 日消息趋势、运行时、依赖健康、节点摘要）、在线用户、集群节点、会话监控（可下钻查看消息）、**群聊管理**（列表/搜索、成员管理、群资料编辑、群历史消息、解散群聊）、用户管理、事件流、**运行日志**、限流配置。
- 安全建议：生产环境务必设置强 `IM_ADMIN_PASSWORD`，并通过反向代理为 `/admin/` 与 `/api/admin/v1/` 增加访问控制（如 IP 白名单或统一认证）；管理端 token 使用独立 `auth.admin_token_secret` 签名，与客户端 token 隔离；登录失败 5 次锁定 15 分钟。
- 反向代理示例：Nginx 将 `/admin/`、`/api/admin/v1/`、`/api/`、`/ws`、`/health`、`/ready`、`/metrics` 一并转发到 IM 实例即可；WebSocket 需配置 `Upgrade`/`Connection` 头（见第 5 节）。`/metrics` 未配置 `server.metrics_token`（`IM_METRICS_TOKEN`）时仅允许本机回环访问，生产环境请配置令牌并携带 `Authorization: Bearer <token>` / `X-Metrics-Token` 访问。

### 9.2 监控面板源码与构建（admin-web）

内置 `/admin/` 面板源码位于 `admin-web/`（Vite + React Router + shadcn/ui），构建后嵌入 Go 二进制，运行时不需要 Node.js 进程：

```bash
# 修改 admin-web 后重新生成内嵌静态资源
./scripts/build-adminui.sh
# 等价于：cd admin-web && npm run build，再将 dist/ 复制到 internal/adminui/dist/

# 重新编译 IM 二进制
go build ./cmd/im
```

本地开发调试：

```bash
cd admin-web
npm ci
npm run dev
# 访问 http://localhost:5173/admin/（Vite 已配置 /admin/ base 与 /api 代理到 127.0.0.1:18081）
```

说明：

- Vite `base` 固定为 `/admin/`，页面资源为 `/admin/assets/*`，API 请求同源 `/api/admin/v1`。
- IM 侧 `internal/adminui/embed.go` 使用 `//go:embed all:dist` 打包，无扩展名的前端路由（如 `/admin/overview`）回退到 `index.html` 由 React Router 处理，缺失静态资源返回 404。
- 列表统一使用 shadcn Base Data Table（TanStack Table v9），滚动区域使用 shadcn ScrollArea。
- 安全响应头由 IM 中间件统一设置；生产仍建议通过 HTTPS 反向代理保护 `/admin/` 与 `/api/admin/v1/`。

## 10. 主程序侧配置与 imclient 使用

主程序只需保存 IM 的地址与应用凭证：

```yaml
im:
  base_url: https://im-1.example.com
  ws_url: wss://im-1.example.com/ws
  app_id: heart
  app_key: ${IM_APP_KEY}
  # 可选：配置任意可达 IM 节点后启用集群节点分配（与 IM cluster.internal_token 一致）
  cluster_seeds:
    - https://im-1.example.com
    - https://im-2.example.com
  internal_token: ${IM_INTERNAL_TOKEN}
```

主程序通过 `imclient` 调用 IM 服务端 API（单向 HTTPS，携带 `X-App-Id` / `X-App-Key`）：

```go
package main

import (
	"context"
	"log"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
	"github.com/aurosk-star/aurosk-im/internal/imclient"
)

func main() {
	ctx := context.Background()
	client := imclient.NewClient(
		"https://im.example.com",
		"heart",
		"your-app-key",
		imclient.WithTimeout(5*time.Second),
	)

	// 1. 健康检查
	if err := client.Health(ctx); err != nil {
		log.Fatalf("IM 不可用: %v", err)
	}

	// 2. 同步用户资料
	if err := client.UpsertUser(ctx, "1001", imapi.UserProfile{
		Nickname: "张三",
		Avatar:   "https://cdn.example.com/a.png",
		Status:   "active",
	}); err != nil {
		log.Fatal(err)
	}

	// 3. 签发客户端 token（主程序下发给客户端，客户端据此直连 IM）
	tok, err := client.IssueToken(ctx, "1001")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("token=%s expires_at=%s", tok.Token, tok.ExpiresAt)

	// 4. 发送系统消息（可选 Idempotency-Key 保证幂等）
	res, err := client.SendSystemMessage(ctx, imapi.SystemMessageRequest{
		ToUID:   "1001",
		Type:    "system",
		Content: "欢迎使用 IM",
	}, "welcome:1001")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("message_id=%d seq=%d", res.MessageID, res.Seq)

	// 5. 实时通知推送（离线不持久化）
	delivered, err := client.Push(ctx, "1001", map[string]any{
		"type":    "like",
		"post_id": 123,
	})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("delivered=%v", delivered)

	// 6. 同步拉黑/禁言/限流配置
	_ = client.SetBlock(ctx, "1001", "1002")
	_ = client.DeleteBlock(ctx, "1001", "1002")
	_ = client.SetMute(ctx, "1002", imapi.MuteRequest{
		MutedUntil: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		Reason:     "违规发言",
	})
	_ = client.DeleteMute(ctx, "1002")
	_, _ = client.UpdateRateLimitConfig(ctx, imapi.RateLimitConfig{PerMinute: 30, PerDay: 500})

	// 7. 拉取事件（用于对账/异步消费）
	ev, err := client.PullEvents(ctx, 0, 100)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("events=%d next_cursor=%d has_more=%v", len(ev.Events), ev.NextCursor, ev.HasMore)
}
```

> 说明：`internal/imclient` 遵循 Go 的 `internal` 包可见性规则，仅能被模块路径前缀为 `github.com/aurosk-star/aurosk-im` 的代码直接导入。若主程序位于其他模块（例如 `github.com/heart-app/heart`），可在主程序侧按 `docs/api.md` 的协议实现薄封装，或在同一构建模块中引入该包。

客户端拿到主程序返回的 IM 地址与 token 后：

- REST 请求 `https://im.example.com/api/v1/conversations*`，请求头 `Authorization: Bearer <token>`；
- WebSocket 连接 `wss://im.example.com/ws`，通过子协议 `Sec-WebSocket-Protocol: heart-im, token.<token>` 传递凭证（或 `Authorization: Bearer`），聊天帧与 `notif` 通知帧复用同一连接。

## 11. 灰度切换（legacy → im）与回滚

建议按以下步骤平滑切换：

1. **部署 IM**：启动 MongoDB 副本集与 IM 服务，配置 `bootstrap_app_id` / `bootstrap_app_key` 与 `auth.token_secret`，确认 `/health` 返回 200。
2. **数据迁移**：使用 `im-migrate` 将主库 PostgreSQL 中的 IM 数据迁移到 MongoDB，先 `-verify-only` 预检，再正式迁移并确认校验通过（详见 `docs/migration.md`）。
3. **同步基础关系**：主程序在用户资料变更、拉黑、禁言、限流配置变更时通过 `imclient` 同步到 IM（此阶段 IM 可先不承载客户端流量，保持单向双写）。
4. **灰度放量**：主程序按用户/版本维度返回 IM 连接信息（`im.base_url` / `im.ws_url` / token），`im.mode` 从 `legacy` 切到 `im`；客户端从主程序获取 IM 地址与 token 后直连 IM。可通过灰度名单先让内部用户验证聊天、通知、已读、撤回、搜索等功能。
5. **全量切换**：确认 IM 侧无异常后全量切换，主程序停止旧聊天链路写入（或保留只读）。

回滚方案：

- 将主程序 `im.mode` 切回 `legacy`（或关闭灰度开关），客户端重新从主程序获取旧链路连接信息并重连。
- IM 不写入主程序数据库，回滚不会污染主库；切换期间在 IM 产生的新消息如需回补到旧链路，可通过服务端 `GET /api/im/v1/events` 按 `after` 游标拉取 `message.created` 事件进行补偿处理。
- 回滚后 IM 服务与数据可保留，待问题修复后再次切换；无需重新迁移已存在数据（迁移工具支持幂等重跑与仅校验模式）。


## 12. 备份、恢复与数据保留

### 12.1 备份策略

- **MongoDB**：生产使用至少 3 节点副本集（跨可用区），开启 `--auth` 与 keyfile；每日 `mongodump --uri="mongodb://im_app:密码@host:27017/heart_im?replicaSet=rs0&authSource=heart_im" --archive --gzip > heart_im-$(date +%F).gz` 全量备份并上传对象存储，保留至少 14 天；对核心集合可结合 oplog 做时间点恢复（PITR）。备份后定期在隔离环境执行恢复演练。
- **配置与密钥**：`config/im*.yaml` 与密钥通过密钥管理/环境变量注入，不纳入镜像或 Git；变更留审计记录。

### 12.2 恢复流程

1. 停止 IM 写入流量（从负载均衡摘除实例或切换维护页）。
2. 恢复 MongoDB：`mongorestore --uri="..." --archive --gzip < heart_im-YYYY-MM-DD.gz`（PITR 场景按 oplog 回放至目标时间点）。
3. 校验集合计数、索引与计数器：`go run ./cmd/im-migrate ... -verify-only` 可校验数量与 `last_seq`。
4. 启动 IM 实例，确认 `/ready` 返回 200；再恢复流量。
5. 回滚后客户端重连并通过 `sync` / REST 拉取补齐未读。

### 12.3 离线推送边界

IM 仅提供**在线实时**投递：`/api/im/v1/push` 与聊天消息只向在线 WS 连接推送，离线不持久化、不接入 APNs/FCM/厂商通道。若业务需要 App 退后台/被杀后的触达，请由主程序或独立推送服务管理设备 token 并发送离线通知；客户端上线后通过会话未读与消息分页补偿。

## 13. 容量规划与告警阈值

### 13.1 容量规划要点

- **连接数**：单实例 WS 连接数受文件描述符与内存限制（compose 已设置 `nofile: 65536`）；在线用户状态存 MongoDB presence，连接数与内存按实例规划。
- **消息吞吐**：消息 ID 与事件 ID 在事务外分配，事务内只更新会话文档与插入消息/事件；按会话分片写入可水平扩展。上线前按目标峰值 QPS 做发送压测并观察 MongoDB WriteConflict 与延迟。
- **存储**：`messages` 占主要空间，`events` 7 天 TTL 自动清理；按单条消息平均大小 × 日消息量 × 保留天数估算磁盘，并预留 30% 余量。管理端总览计数与趋势做 10 秒短缓存。
- **容器资源**：compose 默认限制 Mongo 2C/2G、IM 1C/1G，可按压测调整；生产建议将 IM 无状态实例水平扩展并独立部署 3 节点 MongoDB。

### 13.2 监控与告警建议

- 采集 `/metrics`（Prometheus 文本）：关注 `aurosk_im_http_errors_total`、`aurosk_im_message_send_failures_total`、`aurosk_im_delivery_failures_total`、`aurosk_im_rate_limit_hits_total`、`aurosk_im_admin_login_failures_total` 与 WS 连接数。
- 建议阈值示例：
  - `/ready` 连续 3 次失败（30 秒）→ P1 告警；
  - HTTP 5xx 比例 > 1%（5 分钟）或 P99 延迟 > 1s → P1；
  - `aurosk_im_message_send_failures_total` / `aurosk_im_delivery_failures_total` 5 分钟增量 > 100 → P2；
  - `aurosk_im_admin_login_failures_total` 突增 → 安全告警（可能存在爆破）；
  - MongoDB 磁盘使用率 > 80%、副本集复制延迟 > 10s → P1。
- 结构化访问日志、管理端审计日志与错误日志同时输出到 stdout 并写入进程内 1000 条环形缓冲，可在管理端“运行日志”页面实时查看；stdout 日志由容器日志驱动收集并配置日志轮转（如 json-file `max-size=100m`、`max-file=3`）。

## 14. 滚动升级与演练

1. **兼容性**：新版本启动时 `EnsureIndexes` 使用迁移标记与 30 秒分布式锁执行一次性会话索引迁移，多实例并发启动不会重复删除/创建索引；后续版本继续使用新的迁移标记。
2. **升级不兼容（gRPC 切换版本）**：
   - 本版本已移除 `POST /internal/v1/deliver`、`POST /internal/v1/disconnect`、`GET /internal/v1/node/info`，节点间统一改用 gRPC `NodeService`。新旧版本节点无法互相投递/踢人，**不能新旧节点混跑**；需全量替换所有节点，或安排短暂停写窗口后再升级，或先引入双栈过渡版本。
   - 单机 compose 现在默认 `IM_CLUSTER_ENABLED=true`，并强制要求 `IM_CLUSTER_SECRET_KEY`（16/24/32 字节）、`IM_INTERNAL_TOKEN`（至少 16 字符）与 `IM_CLUSTER_GRPC_ADDR`（默认 `im:9090`）。已有单机 `.env` 直接升级会因缺少变量启动失败：请升级前补齐这些变量（`deploy.sh` 会自动生成），或显式设置 `IM_CLUSTER_ENABLED=false` 退回纯单实例模式。
   - 节点间需放行 gRPC 端口（默认 9090）；建议启用 mTLS 或至少通过安全组限制仅集群节点可达。
3. **滚动顺序**：先升级 MongoDB 兼容版本（如需），再逐台替换 IM 实例；每台启动后等待 `/ready` 返回 200 并观察错误率与消息投递指标 5–10 分钟，再继续下一台。若跨 gRPC 不兼容版本升级，请先完成全量替换或停写窗口，不适用逐台混跑。
4. **配置变更**：密钥（`IM_TOKEN_SECRET` / `IM_ADMIN_TOKEN_SECRET`）轮换会导致旧 token 失效，需与客户端/管理端登录刷新窗口配合，建议先在低峰期执行。
5. **升级演练**：在预发环境使用与生产同规模数据执行一次升级、回滚、MongoDB 备份恢复与 `im-migrate` 大数据量（百万级消息）演练，记录耗时与容量水位；gRPC 版本需额外演练三节点投递/踢人/监控、单节点默认集群启动与回滚。
