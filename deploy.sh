#!/usr/bin/env bash
# ============================================================
# aurosk-IM 交互式部署引导脚本
# 用法:
#   bash deploy.sh
#   bash <(curl -sSL https://raw.githubusercontent.com/<owner>/<repo>/main/deploy.sh)
# 环境变量:
#   AUROSK_IM_DIR        指定本地仓库目录
#   AUROSK_IM_REPO_URL   远程执行时自动克隆的仓库地址
#   AUROSK_IM_BRANCH     分支名（默认 main）
#   AUROSK_IM_SKIP_GIT_PULL=1  跳过已有仓库自动拉取
#   AUROSK_IMAGE_MODE    镜像来源：1=GHCR 预构建（默认），2=本地源码构建
#   IM_IMAGE             指定镜像地址（默认 ghcr.io/aurosk-star/aurosk-im:latest）
# ============================================================
set -euo pipefail

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; BOLD='\033[1m'; NC='\033[0m'
info()    { printf "${CYAN}▸ %s${NC}\n" "$*"; }
success() { printf "${GREEN}✔ %s${NC}\n" "$*"; }
warn()    { printf "${YELLOW}⚠ %s${NC}\n" "$*"; }
error()   { printf "${RED}✘ %s${NC}\n" "$*" >&2; exit 1; }

banner() {
  printf "\n${BOLD}${CYAN}"
  cat <<'EOF'
   _   _  _  _ ____   ____ _  __    ___ __  __
  / \ | || |/ /|  _ \ / ___| |/ /   |_ _|  \/  |
 / _ \| || ' / | |_) | |   | ' /     | || |\/| |
/_/ \_\_,_|_\_\ |____/ \___|_|\_\    |___|_|  |_|
EOF
  printf "${NC}"
  echo "  aurosk-IM 交互式部署引导脚本"
  echo "  ────────────────────────────────────────"
  echo ""
}

# 兼容 bash <(curl ...) 场景，优先从终端读取输入
INPUT_FD="/dev/stdin"
if (exec < /dev/tty) 2>/dev/null; then
  INPUT_FD="/dev/tty"
fi

ask() {
  local prompt="$1" default="${2:-}" __var="$3" input=""
  if [[ -n "$default" ]]; then
    printf "${BOLD}%s${NC} [${GREEN}%s${NC}]: " "$prompt" "$default"
  else
    printf "${BOLD}%s${NC}: " "$prompt"
  fi
  read -r input < "$INPUT_FD" || true
  printf -v "$__var" "%s" "${input:-$default}"
}

ask_secret() {
  local prompt="$1" default="${2:-}" __var="$3" input=""
  if [[ -n "$default" ]]; then
    printf "${BOLD}%s${NC} [${GREEN}(已设置，回车保留)${NC}]: " "$prompt"
  else
    printf "${BOLD}%s${NC} (留空自动生成): " "$prompt"
  fi
  read -rs input < "$INPUT_FD" || true
  echo ""
  printf -v "$__var" "%s" "${input:-$default}"
}

ask_secret_optional() {
  local prompt="$1" default="${2:-}" __var="$3" input=""
  if [[ -n "$default" ]]; then
    printf "${BOLD}%s${NC} [${GREEN}(已设置，回车保留)${NC}]: " "$prompt"
  else
    printf "${BOLD}%s${NC}（留空表示不启用）: " "$prompt"
  fi
  read -rs input < "$INPUT_FD" || true
  echo ""
  printf -v "$__var" "%s" "${input:-$default}"
}

ask_yes_no() {
  local prompt="$1" default="${2:-y}" __var="$3" input=""
  local hint="[Y/n]"
  [[ "$default" == "n" ]] && hint="[y/N]"
  printf "${BOLD}%s${NC} %s: " "$prompt" "$hint"
  read -r input < "$INPUT_FD" || true
  input="${input:-$default}"
  case "${input,,}" in
    y|yes) printf -v "$__var" "1" ;;
    *)     printf -v "$__var" "0" ;;
  esac
}

ask_choice() {
  local prompt="$1" default="$2" __var="$3" input=""
  printf "${BOLD}%s${NC} [${GREEN}%s${NC}]: " "$prompt" "$default"
  read -r input < "$INPUT_FD" || true
  printf -v "$__var" "%s" "${input:-$default}"
}

gen_secret() {
  local bytes="${1:-32}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes"
  elif command -v od >/dev/null 2>&1; then
    od -An -N "$bytes" -tx1 /dev/urandom | tr -d ' \n'
  else
    error "无法生成随机密钥，请安装 openssl"
  fi
}

valid_port() { [[ "$1" =~ ^[0-9]+$ ]] && (( $1 >= 1 && $1 <= 65535 )); }
valid_url()  { [[ "$1" =~ ^https?:// ]] || [[ "$1" =~ ^wss?:// ]]; }
valid_mongo() { [[ "$1" == mongodb://* || "$1" == mongodb+srv://* ]]; }
valid_duration() { [[ "$1" =~ ^[0-9]+(s|m|h)$ ]]; }

# 转义写入 YAML 双引号字符串的用户输入，防止引号/反斜杠/换行破坏结构。
yaml_quote() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  s="${s//$'\n'/\\n}"
  s="${s//$'\r'/\\r}"
  s="${s//$'\t'/\\t}"
  printf '%s' "$s"
}

env_default() {
  local key="$1" fallback="${2:-}" value=""
  if [[ -f "$ENV_FILE" ]]; then
    value="$(awk -v target="$key" '
      /^[[:space:]]*($|#)/ { next }
      {
        line=$0
        sub(/^[[:space:]]*export[[:space:]]+/, "", line)
        pos=index(line, "=")
        if (pos == 0) next
        key=substr(line, 1, pos - 1)
        gsub(/^[[:space:]]+|[[:space:]]+$/, "", key)
        if (key != target) next
        value=substr(line, pos + 1)
        sub(/\r$/, "", value)
        gsub(/^[[:space:]]+|[[:space:]]+$/, "", value)
        first=substr(value, 1, 1)
        last=substr(value, length(value), 1)
        if ((first == "\"" && last == "\"") || (first == sprintf("%c", 39) && last == sprintf("%c", 39))) {
          value=substr(value, 2, length(value) - 2)
        }
        print value
        exit
      }
    ' "$ENV_FILE")"
  fi
  printf "%s" "${value:-$fallback}"
}

env_quote() {
  local v="$1"
  v="${v//\'/\'\\\'\'}"
  printf "'%s'" "$v"
}

write_env_var() {
  local key="$1" value="$2"
  printf "%s=%s\n" "$key" "$(env_quote "$value")" >> "$ENV_FILE.tmp"
}

is_im_repo() {
  [[ -f "deploy/docker-compose.im.yml" && -f "cmd/im/main.go" ]]
}

bootstrap_repo() {
  if is_im_repo; then
    REPO_DIR="$(pwd)"
    success "检测到 aurosk-IM 仓库: $REPO_DIR"
    return 0
  fi
  local target="${AUROSK_IM_DIR:-$PWD/aurosk-im}"
  local repo_url="${AUROSK_IM_REPO_URL:-https://github.com/aurosk-star/aurosk-im.git}"
  local branch="${AUROSK_IM_BRANCH:-main}"
  if [[ -f "$target/deploy/docker-compose.im.yml" ]]; then
    REPO_DIR="$(cd "$target" && pwd)"
    success "复用已有仓库: $REPO_DIR"
    if [[ "${AUROSK_IM_SKIP_GIT_PULL:-0}" != "1" ]] && [[ -d "$REPO_DIR/.git" ]]; then
      info "尝试更新代码 (${branch})..."
      (cd "$REPO_DIR" && git fetch --depth=1 origin "$branch" && git reset --hard "origin/$branch") \
        || warn "更新失败，继续使用现有代码"
    fi
    return 0
  fi
  warn "当前目录不是 aurosk-IM 仓库，准备克隆"
  info "仓库地址: $repo_url ($branch)"
  command -v git >/dev/null 2>&1 || error "未找到 git，请先安装 git"
  if [[ -e "$target" && ! -d "$target/.git" ]]; then
    error "目录 $target 已存在但不是 git 仓库，请先处理或设置 AUROSK_IM_DIR"
  fi
  if [[ ! -d "$target/.git" ]]; then
    git clone --depth=1 --branch "$branch" "$repo_url" "$target" \
      || error "git clone 失败，请检查网络或设置 AUROSK_IM_REPO_URL"
  fi
  REPO_DIR="$(cd "$target" && pwd)"
  cd "$REPO_DIR"
  is_im_repo || error "克隆后仍未识别到 aurosk-IM 仓库"
  success "已切换到 $REPO_DIR"
}

preflight_docker() {
  command -v docker >/dev/null 2>&1 || error "未找到 docker，请先安装 Docker"
  if docker compose version >/dev/null 2>&1; then
    COMPOSE_CMD=(docker compose)
  elif command -v docker-compose >/dev/null 2>&1; then
    COMPOSE_CMD=(docker-compose)
  else
    error "未找到 docker compose，请安装 Docker Compose v2+"
  fi
  success "Docker 环境就绪: ${COMPOSE_CMD[*]}"
}

print_summary() {
  echo ""
  printf "${BOLD}${GREEN}━━━ 部署配置完成 ━━━${NC}\n"
  echo ""
  echo "  配置文件: $1"
  echo "  部署模式: $DEPLOY_MODE"
  if [[ "$DEPLOY_MODE" != "config-only" ]]; then
    if [[ "$IMAGE_MODE" == "pull" ]]; then
      echo "  镜像来源: GHCR 预构建（$IM_IMAGE）"
    else
      echo "  镜像来源: 本地源码构建（$IM_IMAGE）"
    fi
  fi
  echo "  管理后台: ${PUBLIC_BASE_URL}/admin/"
  echo "  登录账号: ${ADMIN_USERNAME}"
  echo "  登录密码: 已写入配置文件（终端不回显，请查看 $1）"
  echo ""
}

# ============================================================
banner
bootstrap_repo
cd "$REPO_DIR"
ENV_FILE="$REPO_DIR/.env"
COMPOSE_ENV_ARGS=(--env-file "$ENV_FILE")

echo ""
printf "${BOLD}${CYAN}━━━ 1/9 部署模式 ━━━${NC}\n"
echo "  1) Docker Compose 单实例（内置 MongoDB 单节点副本集 + IM）"
echo "  2) Docker Compose 多节点集群（内置 3 节点 MongoDB 副本集 + 3 个 IM 节点）"
echo "  3) 仅生成配置文件（本地二进制或自定义部署，不启动 Docker）"
echo ""
ask_choice "请选择部署模式" "$(env_default AUROSK_DEPLOY_MODE "1")" DEPLOY_MODE_CHOICE
case "$DEPLOY_MODE_CHOICE" in
  1) DEPLOY_MODE="compose-single"; COMPOSE_FILE="deploy/docker-compose.im.yml" ;;
  2) DEPLOY_MODE="compose-cluster"; COMPOSE_FILE="deploy/docker-compose.cluster.yml" ;;
  3) DEPLOY_MODE="config-only"; COMPOSE_FILE="" ;;
  *) error "无效选择: $DEPLOY_MODE_CHOICE" ;;
esac
if [[ "$DEPLOY_MODE" != "config-only" ]]; then
  preflight_docker
fi

IMAGE_MODE="build"
IMAGE_MODE_CHOICE="1"
IM_IMAGE="$(env_default IM_IMAGE "ghcr.io/aurosk-star/aurosk-im:latest")"
if [[ "$DEPLOY_MODE" != "config-only" ]]; then
  echo ""
  printf "${BOLD}${CYAN}━━━ 1/9 镜像来源 ━━━${NC}\n"
  echo "  1) 使用 GHCR 预构建镜像（推荐，CI 自动发布，支持 amd64/arm64）"
  echo "  2) 本地源码构建（docker compose up --build）"
  echo ""
  ask_choice "请选择镜像来源" "$(env_default AUROSK_IMAGE_MODE "1")" IMAGE_MODE_CHOICE
  case "$IMAGE_MODE_CHOICE" in
    1)
      IMAGE_MODE="pull"
      ask "GHCR 镜像地址" "$IM_IMAGE" IM_IMAGE
      [[ -n "$IM_IMAGE" ]] || error "镜像地址不能为空"
      ;;
    2)
      IMAGE_MODE="build"
      IM_IMAGE="ghcr.io/aurosk-star/aurosk-im:local"
      ;;
    *) error "无效选择: $IMAGE_MODE_CHOICE" ;;
  esac
fi

echo ""
printf "${BOLD}${CYAN}━━━ 2/9 服务与访问地址 ━━━${NC}\n"
if [[ "$DEPLOY_MODE" == "compose-cluster" ]]; then
  ask "IM-1 宿主机端口" "$(env_default IM1_HOST_PORT "8081")" IM1_HOST_PORT
  ask "IM-2 宿主机端口" "$(env_default IM2_HOST_PORT "8082")" IM2_HOST_PORT
  ask "IM-3 宿主机端口" "$(env_default IM3_HOST_PORT "8083")" IM3_HOST_PORT
  for p in "$IM1_HOST_PORT" "$IM2_HOST_PORT" "$IM3_HOST_PORT"; do
    valid_port "$p" || error "无效端口: $p"
  done
  [[ "$IM1_HOST_PORT" != "$IM2_HOST_PORT" && "$IM1_HOST_PORT" != "$IM3_HOST_PORT" && "$IM2_HOST_PORT" != "$IM3_HOST_PORT" ]] \
    || error "三个节点宿主机端口不能重复"
  HOST_PORT="$IM1_HOST_PORT"
  ask "IM-1 对外 API 地址" "$(env_default IM1_PUBLIC_BASE_URL "http://localhost:${IM1_HOST_PORT}")" IM1_PUBLIC_BASE_URL
  ask "IM-1 对外 WS 地址" "$(env_default IM1_PUBLIC_WS_URL "ws://localhost:${IM1_HOST_PORT}/ws")" IM1_PUBLIC_WS_URL
  ask "IM-2 对外 API 地址" "$(env_default IM2_PUBLIC_BASE_URL "http://localhost:${IM2_HOST_PORT}")" IM2_PUBLIC_BASE_URL
  ask "IM-2 对外 WS 地址" "$(env_default IM2_PUBLIC_WS_URL "ws://localhost:${IM2_HOST_PORT}/ws")" IM2_PUBLIC_WS_URL
  ask "IM-3 对外 API 地址" "$(env_default IM3_PUBLIC_BASE_URL "http://localhost:${IM3_HOST_PORT}")" IM3_PUBLIC_BASE_URL
  ask "IM-3 对外 WS 地址" "$(env_default IM3_PUBLIC_WS_URL "ws://localhost:${IM3_HOST_PORT}/ws")" IM3_PUBLIC_WS_URL
  for u in "$IM1_PUBLIC_BASE_URL" "$IM2_PUBLIC_BASE_URL" "$IM3_PUBLIC_BASE_URL"; do
    valid_url "$u" || error "API 地址必须以 http:// 或 https:// 开头: $u"
  done
  for u in "$IM1_PUBLIC_WS_URL" "$IM2_PUBLIC_WS_URL" "$IM3_PUBLIC_WS_URL"; do
    valid_url "$u" || error "WS 地址必须以 ws:// 或 wss:// 开头: $u"
  done
  PUBLIC_BASE_URL="$IM1_PUBLIC_BASE_URL"
  PUBLIC_WS_URL="$IM1_PUBLIC_WS_URL"
else
  ask "IM 宿主机端口" "$(env_default IM_HOST_PORT "$(env_default IM_PORT "8081")")" HOST_PORT
  valid_port "$HOST_PORT" || error "无效端口: $HOST_PORT"
  ask "对外 API 地址" "$(env_default IM_PUBLIC_BASE_URL "http://localhost:${HOST_PORT}")" PUBLIC_BASE_URL
  ask "对外 WS 地址" "$(env_default IM_PUBLIC_WS_URL "ws://localhost:${HOST_PORT}/ws")" PUBLIC_WS_URL
  valid_url "$PUBLIC_BASE_URL" || error "API 地址必须以 http:// 或 https:// 开头"
  valid_url "$PUBLIC_WS_URL" || error "WS 地址必须以 ws:// 或 wss:// 开头"
fi
ask "统计时区" "$(env_default IM_TIMEZONE "Asia/Shanghai")" TIMEZONE
ask_secret_optional "Metrics Token（用于保护 /metrics）" "$(env_default IM_METRICS_TOKEN "")" METRICS_TOKEN
ask "CORS Origin 白名单（逗号分隔，* 端口通配）" "$(env_default IM_ORIGIN_WHITELIST "http://localhost:*")" ORIGIN_WHITELIST

echo ""
printf "${BOLD}${CYAN}━━━ 3/9 MongoDB ━━━${NC}\n"
if [[ "$DEPLOY_MODE" == "compose-cluster" ]]; then
  default_uri="mongodb://im-mongo-1:27017,im-mongo-2:27017,im-mongo-3:27017/heart_im?replicaSet=rs0"
elif [[ "$DEPLOY_MODE" == "compose-single" ]]; then
  default_uri="mongodb://im-mongo:27017/heart_im?replicaSet=rs0"
else
  default_uri="mongodb://127.0.0.1:27017/heart_im?replicaSet=rs0"
fi
ask "MongoDB 连接串（必须为副本集）" "$(env_default IM_MONGO_URI "$default_uri")" MONGO_URI
valid_mongo "$MONGO_URI" || error "MongoDB URI 必须以 mongodb:// 或 mongodb+srv:// 开头"
ask "MongoDB 数据库名" "$(env_default IM_MONGO_DATABASE "heart_im")" MONGO_DATABASE
ask "MongoDB 连接超时" "$(env_default IM_MONGO_CONNECT_TIMEOUT "10s")" MONGO_CONNECT_TIMEOUT
valid_duration "$MONGO_CONNECT_TIMEOUT" || error "MongoDB 连接超时格式无效（如 10s）"
MONGO_HOST_PORT="$(env_default IM_MONGO_HOST_PORT "27017")"
if [[ "$DEPLOY_MODE" == "compose-single" ]]; then
  ask "MongoDB 宿主机端口（仅绑定 127.0.0.1）" "$MONGO_HOST_PORT" MONGO_HOST_PORT
  valid_port "$MONGO_HOST_PORT" || error "无效端口: $MONGO_HOST_PORT"
fi

echo ""
printf "${BOLD}${CYAN}━━━ 4/9 鉴权密钥 ━━━${NC}\n"
ask_secret "客户端 JWT 密钥 token_secret（>=32 字符）" "$(env_default IM_TOKEN_SECRET "")" TOKEN_SECRET
[[ -n "$TOKEN_SECRET" ]] || TOKEN_SECRET="$(gen_secret 32)"
(( ${#TOKEN_SECRET} >= 32 )) || error "token_secret 至少 32 字符"
ask_secret "管理端 JWT 密钥 admin_token_secret（>=32 字符且不能与客户端相同）" "$(env_default IM_ADMIN_TOKEN_SECRET "")" ADMIN_TOKEN_SECRET
[[ -n "$ADMIN_TOKEN_SECRET" ]] || ADMIN_TOKEN_SECRET="$(gen_secret 32)"
(( ${#ADMIN_TOKEN_SECRET} >= 32 )) || error "admin_token_secret 至少 32 字符"
[[ "$TOKEN_SECRET" != "$ADMIN_TOKEN_SECRET" ]] || error "admin_token_secret 必须与 token_secret 不同"
ask "客户端 Token 有效期" "$(env_default IM_TOKEN_TTL "24h")" TOKEN_TTL
valid_duration "$TOKEN_TTL" || error "Token 有效期格式无效（如 24h）"

echo ""
printf "${BOLD}${CYAN}━━━ 5/9 默认应用 ━━━${NC}\n"
ask "Bootstrap 应用 ID" "$(env_default IM_BOOTSTRAP_APP_ID "heart")" BOOTSTRAP_APP_ID
ask_secret "Bootstrap 应用密钥（>=16 字符）" "$(env_default IM_BOOTSTRAP_APP_KEY "")" BOOTSTRAP_APP_KEY
[[ -n "$BOOTSTRAP_APP_KEY" ]] || BOOTSTRAP_APP_KEY="$(gen_secret 24)"
(( ${#BOOTSTRAP_APP_KEY} >= 16 )) || error "bootstrap_app_key 至少 16 字符"
ask "Bootstrap 应用名称" "$(env_default IM_BOOTSTRAP_APP_NAME "Heart")" BOOTSTRAP_APP_NAME

echo ""
printf "${BOLD}${CYAN}━━━ 6/9 管理后台账号 ━━━${NC}\n"
ask "管理员用户名" "$(env_default IM_ADMIN_USERNAME "admin")" ADMIN_USERNAME
ask_secret "管理员密码（>=8 字符）" "$(env_default IM_ADMIN_PASSWORD "")" ADMIN_PASSWORD
[[ -n "$ADMIN_PASSWORD" ]] || ADMIN_PASSWORD="$(gen_secret 12)"
(( ${#ADMIN_PASSWORD} >= 8 )) || error "管理员密码至少 8 字符"
ask "管理端 Token 有效期" "$(env_default IM_ADMIN_TOKEN_TTL "12h")" ADMIN_TOKEN_TTL
valid_duration "$ADMIN_TOKEN_TTL" || error "管理端 Token 有效期格式无效（如 12h）"

# 集群参数
CLUSTER_ENABLED="false"
CLUSTER_NODE_ID="im-1"
CLUSTER_BIND_ADDR="0.0.0.0"
CLUSTER_BIND_PORT="7946"
CLUSTER_ADVERTISE_ADDR=""
CLUSTER_ADVERTISE_PORT="7946"
CLUSTER_GRPC_ADDR="127.0.0.1:9090"
CLUSTER_INTERNAL_URL="http://127.0.0.1:8081"
CLUSTER_SEEDS=""
CLUSTER_SECRET_KEY=""
INTERNAL_TOKEN=""

if [[ "$DEPLOY_MODE" == "compose-cluster" || "$DEPLOY_MODE" == "compose-single" || "$DEPLOY_MODE" == "config-only" ]]; then
  echo ""
  printf "${BOLD}${CYAN}━━━ 7/9 集群参数 ━━━${NC}\n"
  if [[ "$DEPLOY_MODE" == "config-only" ]]; then
    ask_yes_no "是否启用去中心化集群（cluster，单节点也可直接启用）" "y" ENABLE_CLUSTER
    CLUSTER_ENABLED=$([[ "$ENABLE_CLUSTER" == "1" ]] && echo "true" || echo "false")
  else
    CLUSTER_ENABLED="true"
    if [[ "$DEPLOY_MODE" == "compose-single" ]]; then
      success "单机 Compose 默认启用单节点集群（cluster.enabled=true，seeds 留空，后续可加节点）"
    else
      success "Compose 集群模式已自动启用 cluster"
    fi
  fi
  if [[ "$CLUSTER_ENABLED" == "true" ]]; then
    if [[ "$DEPLOY_MODE" == "compose-cluster" ]]; then
      info "Compose 集群模板固定为 im-1 / im-2 / im-3，Gossip 端口 7946，节点间自动组成集群（advertise 地址由容器网络自动探测）"
      CLUSTER_NODE_ID="im-1"
      CLUSTER_ADVERTISE_ADDR=""
      CLUSTER_GRPC_ADDR="im-1:9090"
      CLUSTER_INTERNAL_URL="http://im-1:8081"
    elif [[ "$DEPLOY_MODE" == "compose-single" ]]; then
      info "单机 Compose 服务名为 im，节点自身即单节点集群（1 个成员，advertise 地址由容器网络自动探测）"
      CLUSTER_NODE_ID="im-1"
      CLUSTER_BIND_ADDR="0.0.0.0"
      CLUSTER_BIND_PORT="7946"
      CLUSTER_ADVERTISE_ADDR=""
      CLUSTER_ADVERTISE_PORT="7946"
      CLUSTER_GRPC_ADDR="im:9090"
      CLUSTER_INTERNAL_URL="http://im:8081"
      CLUSTER_SEEDS=""
    else
      ask "节点 ID（每个节点唯一）" "$(env_default IM_CLUSTER_NODE_ID "im-1")" CLUSTER_NODE_ID
      ask "Gossip 监听地址" "$(env_default IM_CLUSTER_BIND_ADDR "0.0.0.0")" CLUSTER_BIND_ADDR
      ask "Gossip 监听端口" "$(env_default IM_CLUSTER_BIND_PORT "7946")" CLUSTER_BIND_PORT
      valid_port "$CLUSTER_BIND_PORT" || error "无效 Gossip 端口: $CLUSTER_BIND_PORT"
      ask "Gossip 对外宣告地址（多机部署填本机内网 IP/主机名）" "$(env_default IM_CLUSTER_ADVERTISE_ADDR "127.0.0.1")" CLUSTER_ADVERTISE_ADDR
      ask "Gossip 对外宣告端口" "$(env_default IM_CLUSTER_ADVERTISE_PORT "$CLUSTER_BIND_PORT")" CLUSTER_ADVERTISE_PORT
      valid_port "$CLUSTER_ADVERTISE_PORT" || error "无效 Gossip 宣告端口"
      ask "节点间 gRPC 地址（host:port，供其他节点直连投递）" "$(env_default IM_CLUSTER_GRPC_ADDR "${CLUSTER_ADVERTISE_ADDR:-127.0.0.1}:9090")" CLUSTER_GRPC_ADDR
      ask "节点内部 HTTP 地址（仅用于节点列表兼容字段，可留空）" "$(env_default IM_CLUSTER_INTERNAL_URL "http://127.0.0.1:${HOST_PORT}")" CLUSTER_INTERNAL_URL
      ask "Bootstrap Seed 列表（逗号分隔 host:port，可留空后在后台添加）" "$(env_default IM_CLUSTER_SEEDS "")" CLUSTER_SEEDS
    fi
    ask_secret "Gossip 加密密钥 secret_key（16/24/32 字节）" "$(env_default IM_CLUSTER_SECRET_KEY "")" CLUSTER_SECRET_KEY
    [[ -n "$CLUSTER_SECRET_KEY" ]] || CLUSTER_SECRET_KEY="$(gen_secret 16)"
    case "${#CLUSTER_SECRET_KEY}" in
      16|24|32) ;;
      *) error "cluster.secret_key 长度必须为 16/24/32 字节，当前 ${#CLUSTER_SECRET_KEY}" ;;
    esac
    ask_secret "内部接口鉴权 Token（>=16 字符）" "$(env_default IM_INTERNAL_TOKEN "")" INTERNAL_TOKEN
    [[ -n "$INTERNAL_TOKEN" ]] || INTERNAL_TOKEN="$(gen_secret 24)"
    (( ${#INTERNAL_TOKEN} >= 16 )) || error "internal_token 至少 16 字符"
  fi
else
  echo ""
  printf "${BOLD}${CYAN}━━━ 7/9 集群参数 ━━━${NC}\n"
  success "单实例模式无需集群参数"
fi

if [[ "$DEPLOY_MODE" == "config-only" ]]; then
  echo ""
  printf "${BOLD}${CYAN}━━━ 8/9 生成配置文件 ━━━${NC}\n"
  YAML_FILE="$REPO_DIR/config/im.generated.yaml"
  mkdir -p "$REPO_DIR/config"
  YAML_SEEDS=""
  if [[ -n "$CLUSTER_SEEDS" ]]; then
    IFS=',' read -ra _seed_list <<< "$CLUSTER_SEEDS"
    for _s in "${_seed_list[@]}"; do
      _s="$(echo "$_s" | xargs)"
      [[ -n "$_s" ]] || continue
      [[ -n "$YAML_SEEDS" ]] && YAML_SEEDS+=", "
      YAML_SEEDS+="\"$(yaml_quote "$_s")\""
    done
  fi
  cat > "$YAML_FILE" <<EOF
# 由 deploy.sh 生成，请妥善保管（含密钥）
server:
  port: ${HOST_PORT}
  public_base_url: "$(yaml_quote "$PUBLIC_BASE_URL")"
  public_ws_url: "$(yaml_quote "$PUBLIC_WS_URL")"
  timezone: "$(yaml_quote "$TIMEZONE")"
  metrics_token: "$(yaml_quote "$METRICS_TOKEN")"

mongo:
  uri: "$(yaml_quote "$MONGO_URI")"
  database: "$(yaml_quote "$MONGO_DATABASE")"
  connect_timeout: "$(yaml_quote "$MONGO_CONNECT_TIMEOUT")"

cluster:
  enabled: ${CLUSTER_ENABLED}
  node_id: "$(yaml_quote "$CLUSTER_NODE_ID")"
  bind_addr: "$(yaml_quote "$CLUSTER_BIND_ADDR")"
  bind_port: ${CLUSTER_BIND_PORT}
  advertise_addr: "$(yaml_quote "$CLUSTER_ADVERTISE_ADDR")"
  advertise_port: ${CLUSTER_ADVERTISE_PORT}
  grpc_addr: "$(yaml_quote "$CLUSTER_GRPC_ADDR")"
  internal_url: "$(yaml_quote "$CLUSTER_INTERNAL_URL")"
  seeds: [${YAML_SEEDS}]
  secret_key: "$(yaml_quote "$CLUSTER_SECRET_KEY")"
  internal_token: "$(yaml_quote "$INTERNAL_TOKEN")"

auth:
  token_secret: "$(yaml_quote "$TOKEN_SECRET")"
  admin_token_secret: "$(yaml_quote "$ADMIN_TOKEN_SECRET")"
  token_ttl: "$(yaml_quote "$TOKEN_TTL")"
  bootstrap_app_id: "$(yaml_quote "$BOOTSTRAP_APP_ID")"
  bootstrap_app_key: "$(yaml_quote "$BOOTSTRAP_APP_KEY")"
  bootstrap_app_name: "$(yaml_quote "$BOOTSTRAP_APP_NAME")"

admin:
  username: "$(yaml_quote "$ADMIN_USERNAME")"
  password: "$(yaml_quote "$ADMIN_PASSWORD")"
  token_ttl: "$(yaml_quote "$ADMIN_TOKEN_TTL")"

cors:
  origin_whitelist:
$(if [[ -n "$ORIGIN_WHITELIST" ]]; then
  IFS=',' read -ra _origins <<< "$ORIGIN_WHITELIST"
  for _o in "${_origins[@]}"; do
    _o="$(echo "$_o" | xargs)"
    [[ -n "$_o" ]] && printf '    - "%s"\n' "$(yaml_quote "$_o")"
  done
else
  printf '    []\n'
fi)
EOF
  chmod 600 "$YAML_FILE"
  print_summary "$YAML_FILE"
  echo "  启动命令:"
  echo "    go run ./cmd/im -config config/im.generated.yaml"
  echo "    或: ./aurosk-im -config config/im.generated.yaml"
  echo ""
  exit 0
fi

echo ""
printf "${BOLD}${CYAN}━━━ 8/9 生成 .env ━━━${NC}\n"
if [[ -f "$ENV_FILE" ]]; then
  cp "$ENV_FILE" "$ENV_FILE.bak.$(date +%Y%m%d%H%M%S)"
  info "已备份原 .env"
fi
: > "$ENV_FILE.tmp"
write_env_var AUROSK_DEPLOY_MODE "$DEPLOY_MODE_CHOICE"
if [[ "$DEPLOY_MODE" == "compose-cluster" ]]; then
  write_env_var IM1_HOST_PORT "$IM1_HOST_PORT"
  write_env_var IM2_HOST_PORT "$IM2_HOST_PORT"
  write_env_var IM3_HOST_PORT "$IM3_HOST_PORT"
  write_env_var IM1_PUBLIC_BASE_URL "$IM1_PUBLIC_BASE_URL"
  write_env_var IM1_PUBLIC_WS_URL "$IM1_PUBLIC_WS_URL"
  write_env_var IM2_PUBLIC_BASE_URL "$IM2_PUBLIC_BASE_URL"
  write_env_var IM2_PUBLIC_WS_URL "$IM2_PUBLIC_WS_URL"
  write_env_var IM3_PUBLIC_BASE_URL "$IM3_PUBLIC_BASE_URL"
  write_env_var IM3_PUBLIC_WS_URL "$IM3_PUBLIC_WS_URL"
else
  write_env_var IM_HOST_PORT "$HOST_PORT"
  write_env_var IM_PUBLIC_BASE_URL "$PUBLIC_BASE_URL"
  write_env_var IM_PUBLIC_WS_URL "$PUBLIC_WS_URL"
fi
if [[ "$DEPLOY_MODE" == "compose-single" ]]; then
  write_env_var IM_MONGO_HOST_PORT "$MONGO_HOST_PORT"
fi
write_env_var AUROSK_IMAGE_MODE "$IMAGE_MODE_CHOICE"
write_env_var IM_IMAGE "$IM_IMAGE"
write_env_var IM_MONGO_URI "$MONGO_URI"
write_env_var IM_MONGO_DATABASE "$MONGO_DATABASE"
write_env_var IM_MONGO_CONNECT_TIMEOUT "$MONGO_CONNECT_TIMEOUT"
write_env_var IM_TIMEZONE "$TIMEZONE"
write_env_var IM_METRICS_TOKEN "$METRICS_TOKEN"
write_env_var IM_ORIGIN_WHITELIST "$ORIGIN_WHITELIST"
write_env_var IM_TOKEN_SECRET "$TOKEN_SECRET"
write_env_var IM_ADMIN_TOKEN_SECRET "$ADMIN_TOKEN_SECRET"
write_env_var IM_TOKEN_TTL "$TOKEN_TTL"
write_env_var IM_BOOTSTRAP_APP_ID "$BOOTSTRAP_APP_ID"
write_env_var IM_BOOTSTRAP_APP_KEY "$BOOTSTRAP_APP_KEY"
write_env_var IM_BOOTSTRAP_APP_NAME "$BOOTSTRAP_APP_NAME"
write_env_var IM_ADMIN_USERNAME "$ADMIN_USERNAME"
write_env_var IM_ADMIN_PASSWORD "$ADMIN_PASSWORD"
write_env_var IM_ADMIN_TOKEN_TTL "$ADMIN_TOKEN_TTL"
if [[ "$CLUSTER_ENABLED" == "true" ]]; then
  write_env_var IM_CLUSTER_ENABLED "true"
  write_env_var IM_CLUSTER_NODE_ID "$CLUSTER_NODE_ID"
  write_env_var IM_CLUSTER_BIND_ADDR "$CLUSTER_BIND_ADDR"
  write_env_var IM_CLUSTER_BIND_PORT "$CLUSTER_BIND_PORT"
  write_env_var IM_CLUSTER_ADVERTISE_ADDR "$CLUSTER_ADVERTISE_ADDR"
  write_env_var IM_CLUSTER_ADVERTISE_PORT "$CLUSTER_ADVERTISE_PORT"
  write_env_var IM_CLUSTER_GRPC_ADDR "$CLUSTER_GRPC_ADDR"
  write_env_var IM_CLUSTER_INTERNAL_URL "$CLUSTER_INTERNAL_URL"
  write_env_var IM_CLUSTER_SEEDS "$CLUSTER_SEEDS"
  write_env_var IM_CLUSTER_SECRET_KEY "$CLUSTER_SECRET_KEY"
  write_env_var IM_INTERNAL_TOKEN "$INTERNAL_TOKEN"
fi
mv "$ENV_FILE.tmp" "$ENV_FILE"
chmod 600 "$ENV_FILE"
success "已写入 $ENV_FILE（权限 600）"

echo ""
printf "${BOLD}${CYAN}━━━ 9/9 启动服务 ━━━${NC}\n"
ask_yes_no "是否立即构建并启动 Docker Compose 服务" "y" START_NOW
print_summary "$ENV_FILE"
if [[ "$START_NOW" == "1" ]]; then
  if [[ "$IMAGE_MODE" == "pull" ]]; then
    info "执行: ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE pull"
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" "${COMPOSE_ENV_ARGS[@]}" pull
    info "执行: ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE up -d"
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" "${COMPOSE_ENV_ARGS[@]}" up -d
  else
    info "执行: ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE up -d --build"
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" "${COMPOSE_ENV_ARGS[@]}" up -d --build
  fi
  echo ""
  info "等待健康检查..."
  for i in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:${HOST_PORT}/health" >/dev/null 2>&1; then
      success "服务已就绪: http://127.0.0.1:${HOST_PORT}/health"
      echo "  管理后台: ${PUBLIC_BASE_URL}/admin/"
      echo ""
      exit 0
    fi
    sleep 2
  done
  warn "健康检查超时，请执行以下命令查看日志："
  echo "  ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE logs -f"
else
  echo "  稍后手动启动:"
  if [[ "$IMAGE_MODE" == "pull" ]]; then
    echo "    ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE pull"
    echo "    ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE up -d"
  else
    echo "    ${COMPOSE_CMD[*]} -f $COMPOSE_FILE --env-file $ENV_FILE up -d --build"
  fi
  echo ""
fi
