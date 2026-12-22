#!/usr/bin/env bash
# R4/O5b：prompt injection 红队用例本地一键 runner（离线 mock 模型，无外网、无真实密钥）。
#
# 用法：
#   bash scripts/v2-redteam.sh                     # 全量（v2-node 构建，17 条：13 wake + 4 approval gate）
#   bash scripts/v2-redteam.sh --wake-only         # 仅 v2-bot 构建（13 条 wake 路径；approval 用例留给 v2-node）
#   bash scripts/v2-redteam.sh --negative-control  # 负对照（**预期失败**）：证明断言能抓越权
#
# 环境变量：
#   V2_REDTEAM_FEATURES  覆盖 cargo feature 列表（默认 headless,v2-bot,v2-node）
#   CARGO_TARGET_DIR     透传 cargo 目标目录
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
if [ -f "${HOME:-}/.local/env.sh" ]; then
  # 本机无 sudo 私有工具链（可选；CI 环境不存在该文件时走系统 cargo）。
  # shellcheck disable=SC1091
  . "${HOME}/.local/env.sh"
fi
if ! command -v cargo >/dev/null 2>&1; then
  echo "[v2-redteam] cargo not found：请先安装 Rust stable（含 rustfmt）或加载工具链环境" >&2
  exit 2
fi

FEATURES="${V2_REDTEAM_FEATURES:-headless,v2-bot,v2-node}"
MODE="green"
for arg in "$@"; do
  case "$arg" in
    --negative-control) MODE="negative" ;;
    --wake-only) FEATURES="headless,v2-bot" ;;
    -h|--help)
      sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "[v2-redteam] unknown arg: $arg（支持 --wake-only / --negative-control / --help）" >&2
      exit 2
      ;;
  esac
done

cd "$ROOT/apps/runtime"

if [ "$MODE" = "negative" ]; then
  echo "[v2-redteam] negative controls: features=$FEATURES（预期 FAILED：放宽策略后断言必须报警）"
  set +e
  cargo test --features "$FEATURES" --test v2bot_redteam -- --ignored --nocapture
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    echo "[v2-redteam] ERROR: negative controls unexpectedly passed（检测器失效）" >&2
    exit 1
  fi
  echo "[v2-redteam] negative controls FAILED as expected (rc=$rc)：断言能捕获越权（先红证据）"
  exit 0
fi

echo "[v2-redteam] running redteam corpus: features=$FEATURES"
cargo test --features "$FEATURES" --test v2bot_redteam -- --nocapture
echo "[v2-redteam] ALL REDTEAM CASES PASS"