#!/usr/bin/env bash
# write-runtime-manifest.sh 回归测试：覆盖 R23b I0 的 Windows 前缀反斜杠缺陷。
# 用法：scripts/test-write-runtime-manifest.sh
# 断言：
#   1) 正常 sha256sum/shasum 输出 → 合法 JSON、sha256 为 64 位 hex 且等于实际文件哈希；
#   2) 模拟 Windows（Git Bash/`D:\a\...` 路径）导致工具输出以 `\` 开头 → 仍写出合法 JSON，
#      sha256 为剥离前缀后的 64 位 hex（修复前会写出 65 字节 `\`+hex 的非法 JSON）；
#   3) 工具输出不是哈希 → 脚本非 0 退出且不写出 .json（拒绝坏产物）。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail=0
pass=0
ok() { pass=$((pass + 1)); echo "PASS  $1"; }
bad() { fail=$((fail + 1)); echo "FAIL  $1"; }

# 被测二进制：名字带 .exe 以覆盖 windows 的 os/arch 解析分支。
BIN="$TMP/autoai-runtime-windows-x64.exe"
printf 'autoai runtime fixture\n' >"$BIN"
REAL_SHA="$(sha256sum "$BIN" | awk '{print $1}')"
REAL_SIZE="$(wc -c <"$BIN" | tr -d ' ')"

check_json() {
  # check_json <json> <expect_sha> <expect_size> <label>
  python3 - "$1" "$2" "$3" "$4" <<'PY'
import json, re, sys
path, want_sha, want_size, label = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4]
try:
    d = json.load(open(path, encoding="utf-8"))
except Exception as exc:  # noqa: BLE001
    print(f"FAIL  {label}: invalid JSON: {exc}")
    sys.exit(1)
errs = []
if d.get("clientKind") != "autoai-runtime":
    errs.append(f"clientKind={d.get('clientKind')!r}")
if d.get("version") != "2.0.0-alpha.6":
    errs.append(f"version={d.get('version')!r}")
if d.get("os") != "windows" or d.get("arch") != "x64":
    errs.append(f"os/arch={d.get('os')!r}/{d.get('arch')!r}")
if d.get("size") != want_size:
    errs.append(f"size={d.get('size')!r} want {want_size}")
sha = d.get("sha256")
if not isinstance(sha, str) or not re.fullmatch(r"[0-9a-f]{64}", sha):
    errs.append(f"sha256 not 64-hex: {sha!r} ({len(sha) if isinstance(sha, str) else 'n/a'} bytes)")
elif sha != want_sha:
    errs.append(f"sha256={sha} want {want_sha}")
if not isinstance(d.get("publishedAt"), str) or not d["publishedAt"].endswith("Z"):
    errs.append(f"publishedAt={d.get('publishedAt')!r}")
if errs:
    print(f"FAIL  {label}: " + "; ".join(errs))
    sys.exit(1)
print(f"PASS  {label}")
PY
}

# 1) 正常工具链
rm -f "$BIN.json"
if "$ROOT/scripts/write-runtime-manifest.sh" "$BIN" windows x64 2.0.0-alpha.6 >"$TMP/normal.log" 2>&1; then
  if check_json "$BIN.json" "$REAL_SHA" "$REAL_SIZE" "normal sha256 output"; then ok "case1 normal"; else bad "case1 normal"; fi
else
  bad "case1 normal: script failed: $(cat "$TMP/normal.log")"
fi

# 2) 模拟 Windows：工具输出以 `\` 开头（GNU coreutils 对含反斜杠文件名的转义前缀）
FAKE="$TMP/fake-bin"
mkdir -p "$FAKE"
cat >"$FAKE/shasum" <<'SH'
#!/usr/bin/env bash
# 模拟 Windows/Git Bash 下文件名含反斜杠时 GNU coreutils 的 `\hash  name` 输出。
set -euo pipefail
f="${!#}"
h="$(/usr/bin/sha256sum "$f" | awk '{print $1}')"
printf '\\%s  %s\n' "$h" "$f"
SH
chmod +x "$FAKE/shasum"
rm -f "$BIN.json"
if PATH="$FAKE:$PATH" "$ROOT/scripts/write-runtime-manifest.sh" "$BIN" windows x64 2.0.0-alpha.6 >"$TMP/escaped.log" 2>&1; then
  if check_json "$BIN.json" "$REAL_SHA" "$REAL_SIZE" "escaped sha256 output"; then ok "case2 escaped"; else bad "case2 escaped"; fi
else
  bad "case2 escaped: script failed: $(cat "$TMP/escaped.log")"
fi

# 3) 工具输出异常 → 必须失败且不写 json
cat >"$FAKE/shasum" <<'SH'
#!/usr/bin/env bash
echo "not-a-sha  $1"
SH
chmod +x "$FAKE/shasum"
rm -f "$BIN.json"
set +e
PATH="$FAKE:$PATH" "$ROOT/scripts/write-runtime-manifest.sh" "$BIN" windows x64 2.0.0-alpha.6 >"$TMP/garbage.log" 2>&1
rc=$?
set -e
if [ "$rc" -ne 0 ] && [ ! -f "$BIN.json" ]; then
  ok "case3 garbage rejected (rc=$rc, no json)"
else
  bad "case3 garbage: rc=$rc exists=$([ -f "$BIN.json" ] && echo yes || echo no)"
fi

echo "----"
echo "PASS=$pass FAIL=$fail"
[ "$fail" -eq 0 ]
