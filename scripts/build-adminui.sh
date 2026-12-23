#!/usr/bin/env bash
# 构建 admin-web 前端并复制到 Go 内嵌目录 internal/adminui/dist。
set -euo pipefail

cd "$(dirname "$0")/../admin-web"
npm run build

dist_dir="../internal/adminui/dist"
rm -rf "$dist_dir"
mkdir -p "$dist_dir"
cp -a dist/. "$dist_dir/"
echo "admin-web 静态资源已更新到 internal/adminui/dist"
