#!/usr/bin/env bash
# 依赖边界检查：IM 服务与客户端 SDK 不得依赖主服务内部包或 ent。
set -euo pipefail

cd "$(dirname "$0")/.."

bad="$(go list -deps ./cmd/im ./internal/im ./internal/imapi ./internal/imclient 2>/dev/null | grep -E '^(github\.com/heart-app/heart|entgo\.io/ent)' || true)"
if [[ -n "$bad" ]]; then
  echo "发现禁止的依赖：" >&2
  echo "$bad" >&2
  exit 1
fi
echo "依赖边界检查通过：未发现主服务内部包或 ent 依赖"
