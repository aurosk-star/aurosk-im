#!/usr/bin/env bash
# aurosk-IM 冒烟测试脚本
# 用法：
#   BASE_URL=http://localhost:8081 IM_APP_ID=heart IM_APP_KEY=change-me bash scripts/smoke.sh
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8081}"
APP_ID="${IM_APP_ID:-heart}"
APP_KEY="${IM_APP_KEY:-change-me}"
UID_A="${SMOKE_UID_A:-1001}"
UID_B="${SMOKE_UID_B:-1002}"
SEARCH_KEYWORD="${SEARCH_KEYWORD:-smoke}"
MESSAGE_CONTENT="${MESSAGE_CONTENT:-hello from smoke test}"

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "缺少命令: $1" >&2
    exit 1
  }
}

need_cmd curl

# 从 JSON 中读取字段，优先 jq，其次 python3，都没有时直接输出原始 JSON
json_field() {
  local path="$1"
  if command -v jq >/dev/null 2>&1; then
    jq -r ".${path} // empty"
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import json, sys
data = json.load(sys.stdin)
for key in sys.argv[1].split("."):
    if isinstance(data, list):
        data = data[int(key)]
    elif isinstance(data, dict):
        data = data.get(key)
    else:
        data = None
        break
print("" if data is None else data)' "$path"
  else
    # 无 jq/python3 时的兜底：按字段名从紧凑 JSON 中粗略提取，无法提取时原样输出
    local key="${path##*.}"
    local raw extracted=""
    raw=$(cat)
    case "$key" in
      status)
        extracted=$(printf '%s' "$raw" | sed -n 's/.*"status":"\([^"]*\)".*/\1/p')
        ;;
      token)
        extracted=$(printf '%s' "$raw" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
        ;;
      id)
        extracted=$(printf '%s' "$raw" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
        ;;
      message_id)
        extracted=$(printf '%s' "$raw" | sed -n 's/.*"message_id":\([0-9][0-9]*\).*/\1/p')
        ;;
    esac
    if [[ -n "$extracted" ]]; then
      printf '%s' "$extracted"
    else
      printf '%s' "$raw"
    fi
  fi
}

api_server() {
  local method="$1"
  local path="$2"
  local body="${3:-}"
  if [[ -n "$body" ]]; then
    curl -fsS -X "$method" "$BASE_URL$path" \
      -H "X-App-Id: $APP_ID" \
      -H "X-App-Key: $APP_KEY" \
      -H "Content-Type: application/json" \
      -d "$body"
  else
    curl -fsS -X "$method" "$BASE_URL$path" \
      -H "X-App-Id: $APP_ID" \
      -H "X-App-Key: $APP_KEY"
  fi
}

api_client() {
  local token="$1"
  local method="$2"
  local path="$3"
  local body="${4:-}"
  if [[ -n "$body" ]]; then
    curl -fsS -X "$method" "$BASE_URL$path" \
      -H "Authorization: Bearer $token" \
      -H "Content-Type: application/json" \
      -d "$body"
  else
    curl -fsS -X "$method" "$BASE_URL$path" \
      -H "Authorization: Bearer $token"
  fi
}

echo "==> 1. 健康检查 $BASE_URL/health"
HEALTH_RESP=$(curl -fsS "$BASE_URL/health")
echo "$HEALTH_RESP"
if [[ "$HEALTH_RESP" != *'"status":"ok"'* ]]; then
  echo "健康检查失败: $HEALTH_RESP" >&2
  exit 1
fi

echo "==> 2. 同步用户资料（$UID_A、$UID_B）"
USER_A_RESP=$(api_server PUT "/api/im/v1/users/$UID_A" "{\"nickname\":\"冒烟用户A\",\"avatar\":\"\",\"status\":\"active\"}")
echo "$USER_A_RESP"
USER_B_RESP=$(api_server PUT "/api/im/v1/users/$UID_B" "{\"nickname\":\"冒烟用户B\",\"avatar\":\"\",\"status\":\"active\"}")
echo "$USER_B_RESP"

echo "==> 3. 签发客户端 token"
TOKEN_A_RESP=$(api_server POST "/api/im/v1/users/$UID_A/token")
TOKEN_A=$(printf '%s' "$TOKEN_A_RESP" | json_field data.token)
if [[ -z "$TOKEN_A" ]]; then
  echo "签发 token 失败: $TOKEN_A_RESP" >&2
  exit 1
fi
echo "token 已签发（用户 $UID_A）"

echo "==> 4. 创建/进入会话（$UID_A -> $UID_B）"
CONV_RESP=$(api_client "$TOKEN_A" POST "/api/v1/conversations" "{\"peer_id\":\"$UID_B\"}")
echo "$CONV_RESP"
CONV_ID=$(printf '%s' "$CONV_RESP" | json_field data.id)
if [[ -z "$CONV_ID" ]]; then
  echo "创建会话失败: $CONV_RESP" >&2
  exit 1
fi

echo "==> 5. 发送消息（会话 $CONV_ID）"
SEND_RESP=$(api_client "$TOKEN_A" POST "/api/v1/conversations/$CONV_ID/messages" \
  "{\"receiver_id\":\"$UID_B\",\"message_type\":\"text\",\"content\":\"$MESSAGE_CONTENT\",\"client_msg_id\":\"smoke-1\"}")
echo "$SEND_RESP"
MESSAGE_ID=$(printf '%s' "$SEND_RESP" | json_field data.message_id)
if [[ -z "$MESSAGE_ID" ]]; then
  echo "发送消息失败: $SEND_RESP" >&2
  exit 1
fi

echo "==> 6. 搜索消息（关键词: $SEARCH_KEYWORD）"
SEARCH_RESP=$(curl -fsS -G "$BASE_URL/api/v1/conversations/$CONV_ID/messages/search" \
  -H "Authorization: Bearer $TOKEN_A" \
  --data-urlencode "q=$SEARCH_KEYWORD" \
  --data-urlencode "page_size=10")
echo "$SEARCH_RESP"

echo "==> 7. 拉取事件（GET /api/im/v1/events）"
EVENTS_RESP=$(api_server GET "/api/im/v1/events?after=0&limit=10")
echo "$EVENTS_RESP"

echo "==> 冒烟测试完成：会话 ID=$CONV_ID，消息 ID=$MESSAGE_ID"
