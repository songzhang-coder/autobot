#!/usr/bin/env bash
# v2bot 范围 rustfmt 门禁（M2.1 起）。
# 不跑全仓 `cargo fmt --check`：apps/runtime 其它历史文件仍有 2 空格风格，全仓格式化会
# 产生与 v2 无关的大 diff。这里只检查 v2bot 模块（mod.rs 递归覆盖全部子模块）与
# v2 集成测试；新增 v2bot 子模块只要在 mod.rs 声明即自动纳入。
set -euo pipefail
cd "$(dirname "$0")/../apps/runtime"
if ! command -v rustfmt >/dev/null 2>&1; then
  echo "rustfmt not found (install the stable Rust toolchain with rustfmt)" >&2
  exit 1
fi
files=(src/v2bot/mod.rs)
for f in tests/common/mod.rs tests/v2bot_*.rs; do
  [ -f "$f" ] && files+=("$f")
done
rustfmt --check --edition 2021 "${files[@]}"
echo "v2bot rustfmt check: OK (${#files[@]} entry files)"
