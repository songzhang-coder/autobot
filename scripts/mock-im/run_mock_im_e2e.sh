#!/usr/bin/env bash
# R12 第一方 IM（Telegram mock）离线全链路验收入口。
#
# 一次性完成：临时 PostgreSQL + 临时网关 + mock Telegram + 通道插件骨架，
# 校验配对码 → 白名单批准 → accepted → 幂等 → 撤销 → 限流 → 审计 → 出站 sendMessage。
# 不连真实 Telegram，不碰宿主网关/PG，不需要 Docker。
#
# 用法：
#   scripts/mock-im/run_mock_im_e2e.sh [--evidence-dir DIR] [--keep-work]
#   R12_EVIDENCE_DIR=/home/autoai/v2-r12-evidence/mock-im-e2e scripts/mock-im/run_mock_im_e2e.sh
#
# 依赖：python3、go、PostgreSQL 14+（initdb/pg_ctl/createdb/psql）。
# 私有工具链可用 R12_PG_BIN 指定 bin 目录；脚本会把该目录加入 PATH 并把 libpq 目录加入 LD_LIBRARY_PATH。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

if [ -z "${R12_PG_BIN:-}" ]; then
  for candidate in \
    "${AUTOAI_PREFIX:-}/usr/lib/postgresql/14/bin" \
    "/home/autoai/.local/usr/usr/lib/postgresql/14/bin"; do
    if [ -x "$candidate/initdb" ]; then
      R12_PG_BIN="$candidate"
      break
    fi
  done
fi
if [ -z "${R12_PG_BIN:-}" ]; then
  echo "run_mock_im_e2e: 找不到 PostgreSQL 工具（initdb/pg_ctl），请设置 R12_PG_BIN" >&2
  exit 2
fi
export R12_PG_BIN
export PATH="$R12_PG_BIN:$PATH"
PG_LIB_ROOT="$(cd "$R12_PG_BIN/../../.." && pwd)"
for libdir in "$PG_LIB_ROOT/x86_64-linux-gnu" "$PG_LIB_ROOT"; do
  if [ -d "$libdir" ]; then
    export LD_LIBRARY_PATH="$libdir:${LD_LIBRARY_PATH:-}"
  fi
done

EVIDENCE="${R12_EVIDENCE_DIR:-}"
exec python3 "$ROOT/scripts/mock-im/run_mock_im_e2e.py" \
  --evidence-dir "${EVIDENCE:-/tmp/r12-im-evidence}" "$@"
