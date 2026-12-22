#!/usr/bin/env bash
# scripts/doctor.sh 的状态测试（O8b / R17）
#
# 全部使用**隔离的临时目录 + 本地临时端口 stub**：不起真实网关、不连宿主 PG（14509/15432）、
# 不写宿主 runtime 库，也不读 /home/autoai 下的真实服务。覆盖四种状态：
#   1) 正常（全 PASS，exit 0）
#   2) 缺 runtime / 缺 token（中文修法，exit 1）
#   3) 端口被其它进程占用（exit 1）
#   4) 旧 schema 需要迁移（exit 1）
# 另外校验 --json 结构可机读、退出码 2 用于用法错误、--help 为 0、脚本只读不改文件。
#
# 用法：bash scripts/test-doctor.sh
# 退出码：0 全部断言通过；1 有断言失败。
#
# 说明：stub 只监听 127.0.0.1 的临时空闲端口，跑完立刻 kill；临时目录在退出时删除。

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DOCTOR="$ROOT/scripts/doctor.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/r17-test-doctor.XXXXXX")"
PIDS=()

cleanup() {
  local rc=$?
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  pkill -f "$TMP/stub.py" 2>/dev/null || true
  rm -rf "$TMP"
  exit "$rc"
}
trap cleanup EXIT INT TERM

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf 'PASS  %s\n' "$*"; }
bad() { FAIL=$((FAIL + 1)); printf 'FAIL  %s\n' "$*"; }
check() { if "$@" >/dev/null 2>&1; then ok "$DESC"; else bad "$DESC"; fi; }
desc() { DESC="$*"; }

free_port() {
  python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
}

wait_port() { # port
  local i
  for i in $(seq 1 50); do
    if python3 - "$1" <<'PY'
import socket, sys
s = socket.socket(); s.settimeout(0.2)
try:
    s.connect(("127.0.0.1", int(sys.argv[1])))
except Exception:
    raise SystemExit(1)
finally:
    s.close()
PY
    then return 0; fi
    sleep 0.1
  done
  return 1
}

# ---------- fixtures ----------
mkdir -p "$TMP/good" "$TMP/ws" "$TMP/bin"

cat >"$TMP/bin/runtime-good" <<'SH'
#!/usr/bin/env bash
case "${1:-}" in
  --version) echo "autoai-runtime 2.0.0-test-stub"; exit 0 ;;
  --v2-doctor)
    echo "[PASS] config: loaded stub"
    echo "[PASS] db: stub ok"
    echo "[PASS] workspace: writable"
    echo "[PASS] curl: ok"
    echo "[PASS] llm: stub"
    echo "[PASS] lock: absent"
    echo "[PASS] credentialExpiry: stub"
    echo "[PASS] outboxBacklog: 0"
    echo "doctor: 8 passed, 0 failed"
    exit 0 ;;
  --v2-status)
    cat <<'JSON'
{"schemaVersion": 9, "counts": {"bots": 1, "sessions": 2, "messages": 3, "outbox": 0, "wakeRuns": 0}}
JSON
    exit 0 ;;
  *) echo "stub: unsupported $*" >&2; exit 1 ;;
esac
SH

cat >"$TMP/bin/runtime-old-schema" <<'SH'
#!/usr/bin/env bash
case "${1:-}" in
  --version) echo "autoai-runtime 2.0.0-test-stub-old"; exit 0 ;;
  --v2-doctor)
    echo "[PASS] config: loaded stub"
    echo "[FAIL] db: schemaVersion=3, expected 9 (run --v2-daemon or --v2-selftest to migrate)"
    echo "doctor: 7 passed, 1 failed"
    exit 1 ;;
  --v2-status)
    echo "autoai-runtime: --v2-status 读取本地库失败: db: db schema version 3 needs migration to 9 (run --v2-daemon or --v2-selftest)" >&2
    exit 1 ;;
  *) echo "stub: unsupported $*" >&2; exit 1 ;;
esac
SH
chmod +x "$TMP/bin/runtime-good" "$TMP/bin/runtime-old-schema"

printf 'r17-test-token\n' >"$TMP/good/node.token"
chmod 600 "$TMP/good/node.token"

cat >"$TMP/good/config.json" <<JSON
{"v2bot":{"enabled":true,"dbPath":"$TMP/good/v2bot.sqlite","workspaceRoot":"$TMP/ws",
 "llm":{"baseUrl":"https://api.example.com/v1","model":"gpt-4o-mini"},
 "node":{"enabled":false,"tokenFile":"$TMP/good/node.token"}}}
JSON

cat >"$TMP/missing-token.json" <<JSON
{"v2bot":{"enabled":true,"dbPath":"$TMP/good/v2bot.sqlite","workspaceRoot":"$TMP/ws",
 "llm":{"baseUrl":"https://api.example.com/v1","model":"gpt-4o-mini"},
 "node":{"enabled":true,"tokenFile":"$TMP/good/does-not-exist.token"}}}
JSON

cat >"$TMP/stub.py" <<'PY'
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

port = int(sys.argv[1])
mode = sys.argv[2]

MODULES = ["auth", "llmconfig", "bots", "session", "runtimepkg", "runtime", "channel"]
METRICS = "".join(
    "# HELP autobot_v2_node_%s test\n# TYPE autobot_v2_node_%s gauge\nautobot_v2_node_%s 0\n" % (n, n, n)
    for n in ["connections", "turns_total", "events_total", "event_lag_seconds",
              "outbox_pending", "rate_limited_total", "permission_pending", "relay_pending"]
)

class H(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def _send(self, code, body, ctype="application/json"):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body.encode())))
        self.end_headers()
        self.wfile.write(body.encode())

    def do_GET(self):
        if mode == "plain404":
            self._send(404, '{"ok":false,"error":"not autobot"}')
            return
        if self.path.startswith("/healthz"):
            mods = [{"name": m, "ok": not (mode == "badmodule" and m == "runtime")} for m in MODULES]
            self._send(200, json.dumps({"ok": True, "data": {"modules": mods}}))
            return
        if self.path.startswith("/metrics"):
            if mode == "metrics401":
                self._send(401, '{"ok":false,"error":"unauthorized"}')
                return
            self.send_response(200)
            self.send_header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
            self.send_header("Content-Length", str(len(METRICS.encode())))
            self.end_headers()
            self.wfile.write(METRICS.encode())
            return
        self._send(404, '{"ok":false,"error":"not found"}')

HTTPServer(("127.0.0.1", port), H).serve_forever()
PY

# 必须在**当前 shell**里起 stub 并登记 PID：不能用 $(...) 包起来，
# 否则 PIDS 只记在子 shell 里，退出时 kill 不到，会留下监听进程。
start_stub() { # mode outvar
  local mode="$1" __var="$2" port
  port="$(free_port)"
  python3 "$TMP/stub.py" "$port" "$mode" >"$TMP/stub-$mode.log" 2>&1 &
  PIDS+=("$!")
  wait_port "$port" || { echo "stub 启动失败（$mode）" >&2; return 1; }
  printf -v "$__var" '%s' "$port"
}

# ---------- helpers: JSON 断言 ----------
json_status() { # file id → "STATUS" or "MISSING"
  python3 - "$1" "$2" <<'PY'
import json, sys
try:
    j = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    print("BADJSON"); raise SystemExit
for c in j.get("checks", []):
    if c.get("id") == sys.argv[2]:
        print(c.get("status", "MISSING")); raise SystemExit
print("MISSING")
PY
}

json_field() { # file expr(python over j) → prints
  python3 - "$1" "$2" <<'PY'
import json, sys
j = json.load(open(sys.argv[1], encoding="utf-8"))
print(eval(sys.argv[2], {"j": j}))
PY
}

assert_status() { # file id want
  local got
  got="$(json_status "$1" "$2")"
  if [ "$got" = "$3" ]; then ok "$4：$2=$got"; else bad "$4：$2 期望 $3 实际 $got"; fi
}

assert_field() { # file expr want label
  local got
  got="$(json_field "$1" "$2")"
  if [ "$got" = "$3" ]; then ok "$4（$2=$got）"; else bad "$4：$2 期望 $3 实际 $got"; fi
}

assert_contains() { # file needle label
  if grep -qF -- "$2" "$1"; then ok "$3"; else bad "$3：未找到「$2」"; fi
}

run_doctor() { # out-json args... → rc
  local out="$1"; shift
  set +e
  bash "$DOCTOR" "$@" >"$out" 2>"$out.err"
  local rc=$?
  set -e
  echo "$rc"
}

mkdir -p "$TMP/out"

# ---------- 0) --help 与用法错误 ----------
desc "--help 退出码 0 且中文"
set +e; bash "$DOCTOR" --help >"$TMP/out/help.txt" 2>&1; rc=$?; set -e
[ "$rc" -eq 0 ] && grep -q "一键自检" "$TMP/out/help.txt" && ok "--help 退出码 0 且含中文说明" || bad "--help 行为异常（rc=$rc）"
desc "未知参数退出码 2"
set +e; bash "$DOCTOR" --nonsense >/dev/null 2>"$TMP/out/bad-usage.err"; rc=$?; set -e
[ "$rc" -eq 2 ] && grep -q "未知参数" "$TMP/out/bad-usage.err" && ok "未知参数退出码 2 且中文报错" || bad "未知参数未按约定退出（rc=$rc）"

# ---------- 1) 正常：全 PASS / WARN，exit 0 ----------
start_stub ok PORT_OK
CFG_SHA_BEFORE="$(sha256sum "$TMP/good/config.json" | awk '{print $1}')"
rc="$(run_doctor "$TMP/out/normal.json" --json \
  --config "$TMP/good/config.json" --runtime-bin "$TMP/bin/runtime-good" \
  --gateway-url "http://127.0.0.1:$PORT_OK" --metrics-token "test-token" --timeout 3)"
[ "$rc" -eq 0 ] && ok "正常场景退出码 0" || bad "正常场景退出码应为 0，实际 $rc"
for pair in "runtime-bin PASS" "runtime-config PASS" "runtime-doctor PASS" "runtime-schema PASS" \
            "node-token PASS" "gateway-healthz PASS" "gateway-port PASS" "gateway-metrics PASS"; do
  set -- $pair
  assert_status "$TMP/out/normal.json" "$1" "$2" "正常场景"
done
assert_field "$TMP/out/normal.json" 'j.get("ok")' "True" "正常场景 ok=true"
assert_field "$TMP/out/normal.json" 'j.get("exitCode")' "0" "正常场景 exitCode=0"
assert_field "$TMP/out/normal.json" 'len(j.get("checks") or [])' "8" "正常场景 JSON 8 项"
CFG_SHA_AFTER="$(sha256sum "$TMP/good/config.json" | awk '{print $1}')"
[ "$CFG_SHA_BEFORE" = "$CFG_SHA_AFTER" ] && ok "只读：配置未被修改（sha256 不变）" || bad "只读：配置被改动"
[ ! -e "$TMP/good/v2bot.sqlite.lock" ] && ok "只读：未创建 runtime 锁文件" || bad "只读：出现了锁文件"

# ---------- 2) 缺 runtime + 缺 token：exit 1 且中文修法 ----------
rc="$(run_doctor "$TMP/out/missing.json" --json \
  --config "$TMP/missing-token.json" --runtime-bin "$TMP/bin/no-such-runtime" \
  --gateway-url "http://127.0.0.1:$PORT_OK" --timeout 3)"
[ "$rc" -eq 1 ] && ok "缺 runtime/缺 token 退出码 1" || bad "缺 runtime/缺 token 退出码应为 1，实际 $rc"
assert_status "$TMP/out/missing.json" runtime-bin FAIL "缺 runtime"
assert_status "$TMP/out/missing.json" node-token FAIL "缺 token"
assert_status "$TMP/out/missing.json" gateway-healthz PASS "缺 runtime 但网关仍应 PASS"
assert_contains "$TMP/out/missing.json" "runtime-artifacts" "缺 runtime 的修法含 runtime-artifacts 下载指引"
assert_contains "$TMP/out/missing.json" "chmod 600" "缺 token 的修法含 chmod 600"
assert_field "$TMP/out/missing.json" 'j.get("exitCode")' "1" "缺 runtime/缺 token exitCode=1"

# ---------- 3) 端口被其它进程占用：exit 1 ----------
start_stub plain404 PORT_FOREIGN
rc="$(run_doctor "$TMP/out/foreign.json" --json \
  --config "$TMP/good/config.json" --runtime-bin "$TMP/bin/runtime-good" \
  --gateway-url "http://127.0.0.1:$PORT_FOREIGN" --timeout 3)"
[ "$rc" -eq 1 ] && ok "端口占用场景退出码 1" || bad "端口占用场景退出码应为 1，实际 $rc"
assert_status "$TMP/out/foreign.json" gateway-healthz FAIL "端口占用：healthz FAIL"
assert_status "$TMP/out/foreign.json" gateway-port FAIL "端口占用：port FAIL"
assert_contains "$TMP/out/foreign.json" "被其它进程占用" "端口占用的提示为中文"

# ---------- 4) 旧 schema：exit 1 且有迁移修法 ----------
rc="$(run_doctor "$TMP/out/oldschema.json" --json \
  --config "$TMP/good/config.json" --runtime-bin "$TMP/bin/runtime-old-schema" \
  --gateway-url "http://127.0.0.1:$PORT_OK" --timeout 3)"
[ "$rc" -eq 1 ] && ok "旧 schema 场景退出码 1" || bad "旧 schema 场景退出码应为 1，实际 $rc"
assert_status "$TMP/out/oldschema.json" runtime-schema FAIL "旧 schema：schema FAIL"
assert_status "$TMP/out/oldschema.json" runtime-doctor FAIL "旧 schema：runtime-doctor FAIL"
assert_contains "$TMP/out/oldschema.json" "--v2-daemon" "旧 schema 修法提示跑 --v2-daemon 迁移"

# ---------- 5) 指标未启用（不传 token）：WARN 且仍 exit 0 ----------
rc="$(run_doctor "$TMP/out/nometrics.json" --json \
  --config "$TMP/good/config.json" --runtime-bin "$TMP/bin/runtime-good" \
  --gateway-url "http://127.0.0.1:$PORT_OK" --timeout 3)"
[ "$rc" -eq 0 ] && ok "无指标令牌时退出码 0（WARN 不算失败）" || bad "无指标令牌时退出码应为 0，实际 $rc"
assert_status "$TMP/out/nometrics.json" gateway-metrics WARN "无令牌：metrics WARN"

# ---------- 6) metrics 401：FAIL ----------
start_stub metrics401 PORT_401
rc="$(run_doctor "$TMP/out/metrics401.json" --json \
  --config "$TMP/good/config.json" --runtime-bin "$TMP/bin/runtime-good" \
  --gateway-url "http://127.0.0.1:$PORT_401" --metrics-token "wrong" --timeout 3)"
[ "$rc" -eq 1 ] && ok "metrics 401 退出码 1" || bad "metrics 401 退出码应为 1，实际 $rc"
assert_status "$TMP/out/metrics401.json" gateway-metrics FAIL "metrics 401"
assert_contains "$TMP/out/metrics401.json" "WS_METRICS_TOKEN" "401 修法含 WS_METRICS_TOKEN"

# ---------- 7) 文本模式输出人性化 ----------
set +e
bash "$DOCTOR" --config "$TMP/good/config.json" --runtime-bin "$TMP/bin/runtime-good" \
  --gateway-url "http://127.0.0.1:$PORT_OK" --metrics-token "test-token" --timeout 3 \
  >"$TMP/out/normal.txt" 2>&1; rc=$?
set -e
[ "$rc" -eq 0 ] && grep -q "全部 PASS" "$TMP/out/normal.txt" && ok "文本模式 exit 0 且有结论行" || bad "文本模式输出异常（rc=$rc）"
grep -q "doctor.sh: 8 passed, 0 warn, 0 failed" "$TMP/out/normal.txt" && ok "文本模式汇总计数正确" || bad "文本模式汇总计数不符"

echo
echo "test-doctor: ${PASS} passed, ${FAIL} failed"
[ "$FAIL" -eq 0 ] || exit 1
