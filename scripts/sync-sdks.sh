#!/usr/bin/env bash
# 将独立 SDK GitHub 仓库同步到 monorepo 的 sdk/ 目录（独立仓库为发布源）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

if ! command -v rsync >/dev/null 2>&1; then
  echo "sync-sdks.sh 需要 rsync" >&2
  exit 1
fi

sync_one() {
  local lang="$1" repo="$2"
  local dest="$ROOT/sdk/$lang"
  echo "sync $repo -> sdk/$lang"
  git clone --depth 1 "https://github.com/aurosk-star/$repo.git" "$TMP/$repo" >/dev/null 2>&1
  mkdir -p "$dest"
  rsync -a --delete \
    --exclude '.git' \
    --exclude 'node_modules' \
    --exclude 'dist' \
    --exclude '*.tgz' \
    --exclude '*.tar.gz' \
    "$TMP/$repo/" "$dest/"
}

sync_one go im-sdk-go
sync_one node im-sdk-node
sync_one php im-sdk-php
sync_one js im-sdk-js

echo "SDK sync complete."
