#!/usr/bin/env bash
# 校验每个 Go 包的语句覆盖率是否达到阈值（默认 80%）。
# 用法：scripts/check-coverage.sh coverage.out [threshold]
set -euo pipefail

profile="${1:-coverage.out}"
threshold="${2:-80}"

if [[ ! -f "$profile" ]]; then
  echo "coverage profile not found: $profile" >&2
  exit 1
fi

awk -v threshold="$threshold" '
/^mode:/ { next }
{
  split($1, loc, ":")
  file = loc[1]
  n = split(file, parts, "/")
  pkg = ""
  for (i = 1; i < n; i++) pkg = pkg (i > 1 ? "/" : "") parts[i]
  # 仅门禁 internal/* 包（cmd 入口不计入覆盖率要求）
  if (index(pkg, "/internal/") == 0) next
  # 跳过 protoc 生成代码（.pb.go / nodev1），不对生成代码设置覆盖率要求
  if (file ~ /\.pb\.go$/ || pkg ~ /\/internal\/nodegrpc\/nodev1$/) next
  stmts = $2 + 0
  cnt = $3 + 0
  total[pkg] += stmts
  if (cnt > 0) covered[pkg] += stmts
}
END {
  fail = 0
  for (p in total) {
    if (total[p] == 0) continue
    pct = covered[p] * 100 / total[p]
    printf "%-70s %6.1f%%\n", p, pct
    if (pct + 0.000001 < threshold) fail = 1
  }
  if (fail) {
    printf "coverage gate failed: threshold %.1f%%\n", threshold > "/dev/stderr"
    exit 1
  }
  printf "coverage gate passed: all packages >= %.1f%%\n", threshold
}
' "$profile"
