#!/usr/bin/env bash
# R21：publish-runtime-artifact.sh 的特性覆盖与干跑自检（不编译、不写制品）。
# 用法：bash scripts/publish-runtime-artifact-dryrun.test.sh
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="$ROOT/scripts/publish-runtime-artifact.sh"
PASS=0
FAIL=0

check() {
  local name="$1" needle="$2" out="$3"
  if grep -qF -- "$needle" <<<"$out"; then
    echo "PASS $name"
    PASS=$((PASS + 1))
  else
    echo "FAIL $name (missing: $needle)"
    echo "$out" | sed 's/^/  | /'
    FAIL=$((FAIL + 1))
  fi
}

reject() {
  local name="$1" needle="$2" out="$3"
  if grep -qF -- "$needle" <<<"$out"; then
    echo "FAIL $name (unexpected: $needle)"
    echo "$out" | sed 's/^/  | /'
    FAIL=$((FAIL + 1))
  else
    echo "PASS $name"
    PASS=$((PASS + 1))
  fi
}

# 1) 覆盖：AUTOAI_RUNTIME_FEATURES 整体覆盖平台默认
OUT="$(AUTOAI_RUNTIME_FEATURES=headless,v2-bot,v2-node PUBLISH_DRY_RUN=1 bash "$SCRIPT")"
check "override prints build command" "--features headless,v2-bot,v2-node --manifest-path" "$OUT"
check "override prints published features" "(features=headless,v2-bot,v2-node)" "$OUT"

# 2) 默认（未设置 env）：按平台保持原默认，不引入 v2 特性
OUT_DEFAULT="$(env -u AUTOAI_RUNTIME_FEATURES PUBLISH_DRY_RUN=1 bash "$SCRIPT")"
if [ "$(uname -s | tr '[:upper:]' '[:lower:]')" = "linux" ]; then
  check "default linux features" "--features headless,x11,linux-audio --manifest-path" "$OUT_DEFAULT"
else
  check "default non-linux features" "--features headless,audio --manifest-path" "$OUT_DEFAULT"
fi
reject "default does not include v2 features" "v2-bot" "$OUT_DEFAULT"

# 3) 空字符串回退默认
OUT_EMPTY="$(AUTOAI_RUNTIME_FEATURES= PUBLISH_DRY_RUN=1 bash "$SCRIPT")"
if [ "$(uname -s | tr '[:upper:]' '[:lower:]')" = "linux" ]; then
  check "empty env falls back to linux default" "--features headless,x11,linux-audio --manifest-path" "$OUT_EMPTY"
else
  check "empty env falls back to non-linux default" "--features headless,audio --manifest-path" "$OUT_EMPTY"
fi
reject "empty env does not include v2 features" "v2-bot" "$OUT_EMPTY"

# 4) 干跑不触发 cargo（stub cargo 若被调用会打印 UNEXPECTED 并 exit 99）
STUB_DIR="$(mktemp -d)"
trap 'rm -rf "$STUB_DIR"' EXIT
cat > "$STUB_DIR/cargo" <<'STUB'
#!/usr/bin/env bash
echo "UNEXPECTED cargo call: $*" >&2
exit 99
STUB
chmod +x "$STUB_DIR/cargo"
OUT_STUB="$(PATH="$STUB_DIR:$PATH" AUTOAI_RUNTIME_FEATURES=headless,v2-bot PUBLISH_DRY_RUN=1 bash "$SCRIPT")"
reject "dry-run never invokes cargo" "UNEXPECTED cargo call" "$OUT_STUB"
check "dry-run prints requested features" "(features=headless,v2-bot)" "$OUT_STUB"

echo "-- publish-runtime-artifact dryrun test: PASS=$PASS FAIL=$FAIL"
[ "$FAIL" -eq 0 ]
