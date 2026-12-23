#!/usr/bin/env bash
# v2-node 隔离环境端到端验收（M3.6）
#
# 在完全隔离的环境里真实跑通 v2-node 全链路，不触碰任何线上/宿主网关或数据库：
#   - 独立 PostgreSQL 实例：127.0.0.1:${E2E_PG_PORT:-15439}，临时 data dir + 临时库 agent_v2_e2e
#   - 独立网关（开启）：127.0.0.1:${E2E_GATEWAY_PORT:-18082}，WS_V2_NODE=1 + WS_LOCAL_LOGIN=1
#   - M5.2 /metrics 验收：主网关显式开 WS_METRICS_TOKEN + 独立 loopback 监听器 127.0.0.1:${E2E_METRICS_PORT:-18086}
#   - M5.3 / S1 mTLS 验收：独立网关 127.0.0.1:${E2E_TLS_GATEWAY_PORT:-18085} +
#     mTLS WS 监听 127.0.0.1:${E2E_TLS_PORT:-18087}（内置自签 CA；required / optional 两轮）
#   - 独立网关（反向开关）：127.0.0.1:${E2E_GATEWAY_OFF_PORT:-18084}，未设置 WS_V2_NODE
#   - M4.6 运维补强验收：复用反向开关端口起短间隔 env 网关（限流 / outbox 清理 / 过期 token 吊销），
#     测完停掉并释放端口，再由反向开关小节在该端口重新起网关。
#   - runtime --v2-node：独立 HOME / dbPath / workspace，node token 放 0600 文件
#   - 旧 runtime 默认模式：连接 /ws/device 做 v0.2.x 兼容冒烟
#   - loopback mock LLM：OpenAI 兼容 /chat/completions（只记录 model/鉴权类别/标记，不记录凭据）
#
# 输出：逐项 PASS/FAIL 计数 + 原始日志（脚本自身不打印 token/key 明文）。
# 收尾：trap 清理全部临时进程、临时 PG 与临时库；可用 E2E_KEEP_WORK=1 保留工作目录。
#
# 可调环境变量：
#   E2E_EVIDENCE_DIR     证据/日志目录（默认 /tmp/v2-node-e2e-evidence-<run>）
#   E2E_WORKDIR          临时工作目录（默认 mktemp -d /tmp/v2-node-e2e.XXXXXX）
#   E2E_PG_PORT / E2E_GATEWAY_PORT / E2E_GATEWAY_OFF_PORT / E2E_MOCK_LLM_PORT / E2E_METRICS_PORT
#   E2E_TLS_GATEWAY_PORT / E2E_TLS_PORT  mTLS 验收网关 HTTP 端口与 mTLS WS 端口
#   E2E_SERVER_BIN / E2E_RUNTIME_BIN  复用已构建二进制（跳过编译）
#   E2E_CARGO_TARGET_DIR cargo 构建目录（默认 $WORK/cargo-target）
#   E2E_KEEP_WORK=1      退出后保留临时工作目录（默认清理）
#
# 依赖：bash、python3、curl、jq、go（构建网关）、cargo/rustc（构建 runtime）、
#       PostgreSQL 14+ 的 initdb/pg_ctl/psql/createdb（PATH 或 $AUTOAI_PREFIX 私有工具链）。
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RUN_ID="$(date +%Y%m%d-%H%M%S)-$$"
WORK="${E2E_WORKDIR:-$(mktemp -d /tmp/v2-node-e2e.XXXXXX)}"
EVIDENCE_DIR="${E2E_EVIDENCE_DIR:-/tmp/v2-node-e2e-evidence-$RUN_ID}"
PG_PORT="${E2E_PG_PORT:-15439}"
GW_PORT="${E2E_GATEWAY_PORT:-18082}"
GW_OFF_PORT="${E2E_GATEWAY_OFF_PORT:-18084}"
MOCK_PORT="${E2E_MOCK_LLM_PORT:-18083}"
METRICS_ADDR_PORT="${E2E_METRICS_PORT:-18086}"
TLS_GW_PORT="${E2E_TLS_GATEWAY_PORT:-18085}"
TLS_LISTEN_PORT="${E2E_TLS_PORT:-18087}"
PG_DB="agent_v2_e2e"
DB_URL="postgres://autoai@127.0.0.1:${PG_PORT}/${PG_DB}?sslmode=disable"
KEEP_LD="${LD_LIBRARY_PATH:-}"

mkdir -p "$WORK"/{bin,logs,secrets,web,agents,gw-home,runtime/workspace,runtime-home/.config/autoai,legacy-home/.config/autoai,legacy2-home/.config/autoai,mock} "$EVIDENCE_DIR" "$EVIDENCE_DIR/checks"
chmod 700 "$WORK/secrets" "$WORK/logs" "$WORK/runtime" "$WORK/runtime-home" "$WORK/legacy-home" "$WORK/legacy2-home"
printf '%s\n' '<!doctype html><html><body>v2-node-e2e</body></html>' > "$WORK/web/index.html"

ASSERT_LOG="$EVIDENCE_DIR/assertions.log"
BUILD_LOG="$EVIDENCE_DIR/build.log"
GW_LOG="$EVIDENCE_DIR/gateway-v2node.log"
GW_OFF_LOG="$EVIDENCE_DIR/gateway-disabled.log"
M53_GW_LOG="$EVIDENCE_DIR/gateway-mtls.log"
M53_NODE_LOG="$EVIDENCE_DIR/runtime-node-mtls.log"
M53_MISMATCH_LOG="$EVIDENCE_DIR/runtime-node-mtls-mismatch.log"
NODE_LOG="$EVIDENCE_DIR/runtime-node.log"
LEGACY_LOG="$EVIDENCE_DIR/runtime-legacy.log"
LEGACY2_LOG="$EVIDENCE_DIR/runtime-legacy-disabled-gw.log"
MOCK_LOG="$EVIDENCE_DIR/mock-llm.log"
PG_LOG="$EVIDENCE_DIR/postgres.log"
for f in "$ASSERT_LOG" "$BUILD_LOG" "$GW_LOG" "$GW_OFF_LOG" "$NODE_LOG" "$LEGACY_LOG" "$LEGACY2_LOG" "$MOCK_LOG" "$PG_LOG" "$M53_GW_LOG" "$M53_NODE_LOG" "$M53_MISMATCH_LOG"; do : > "$f"; done

PASS=0
FAIL=0
GW_PID=""
GW_OFF_PID=""
M46_GW_PID=""
M47_GW_PID=""
M47_LISTEN_PID=""
M53_GW_PID=""
M53_NODE_PID=""
M53_MISMATCH_PID=""
M57_GW_PID=""
M57_NETEM_PID=""
NODE_PID=""
LEGACY_PID=""
LEGACY2_PID=""
MOCK_PID=""
PG_STARTED=0
NODE_UUID=""
PROVIDER_ID=""

log() { printf '[e2e %s] %s\n' "$(date +%H:%M:%S)" "$*" | tee -a "$ASSERT_LOG" >&2; }
note() { printf 'DETAIL %s\n' "$*" >> "$ASSERT_LOG"; }
ok() { PASS=$((PASS + 1)); printf 'PASS %02d %s\n' "$((PASS + FAIL))" "$*" | tee -a "$ASSERT_LOG"; }
bad() { FAIL=$((FAIL + 1)); printf 'FAIL %02d %s\n' "$((PASS + FAIL))" "$*" | tee -a "$ASSERT_LOG"; }
check() { # check "描述" <命令...>
  local desc="$1"; shift
  if "$@" >/dev/null 2>&1; then ok "$desc"; else bad "$desc"; fi
}

kill_pid() {
  local pid="$1" child
  [ -n "$pid" ] || return 0
  # `cmd &` 起的是 bash 子 shell，真正进程是其子进程：先杀子进程，避免其被 reparent 成孤儿。
  for child in $(pgrep -P "$pid" 2>/dev/null || true); do
    kill "$child" 2>/dev/null || true
  done
  kill "$pid" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.2
  done
  kill -9 "$pid" 2>/dev/null || true
}

cleanup() {
  trap - EXIT INT TERM
  kill_pid "$NODE_PID"
  kill_pid "$LEGACY_PID"
  kill_pid "$LEGACY2_PID"
  kill_pid "$GW_PID"
  kill_pid "$GW_OFF_PID"
  kill_pid "$M46_GW_PID"
  kill_pid "$M47_GW_PID"
  kill_pid "$M47_LISTEN_PID"
  kill_pid "$M53_GW_PID"
  kill_pid "$M53_NODE_PID"
  kill_pid "$M53_MISMATCH_PID"
  kill_pid "$M57_NETEM_PID"
  kill_pid "$M57_GW_PID"
  kill_pid "$MOCK_PID"
  # 兜底：任何 cmdline 仍引用本次临时工作目录的进程（含被杀子 shell 的孤儿）一并清理。
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    pgrep -f "$WORK/" >/dev/null 2>&1 || break
    pkill -TERM -f "$WORK/" 2>/dev/null || true
    sleep 0.3
  done
  pkill -KILL -f "$WORK/" 2>/dev/null || true
  if [ "$PG_STARTED" = "1" ] && [ -n "${PG_BIN:-}" ] && [ -d "$WORK/pgdata" ]; then
    "$PG_BIN/pg_ctl" -D "$WORK/pgdata" -m immediate stop >/dev/null 2>&1 || true
  fi
  if [ "${E2E_KEEP_WORK:-0}" != "1" ]; then
    # 证据目录若放在 WORK 内则保留目录（避免删掉证据）；否则整目录删除（含临时库/密钥）。
    case "$EVIDENCE_DIR" in
      "$WORK"/*) ;;
      *) rm -rf "$WORK" ;;
    esac
  fi
  log "cleanup done (evidence=$EVIDENCE_DIR)"
}
trap cleanup EXIT INT TERM

port_open() {
  python3 - "$1" <<'PY'
import socket, sys
s = socket.socket()
s.settimeout(0.3)
try:
    s.connect(("127.0.0.1", int(sys.argv[1])))
except OSError:
    sys.exit(1)
finally:
    s.close()
sys.exit(0)
PY
}
port_closed() { ! port_open "$1"; }

wait_for() { # wait_for <秒> <命令...>
  local timeout="$1"; shift
  local deadline=$(( $(date +%s) + timeout ))
  while [ "$(date +%s)" -le "$deadline" ]; do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 0.3
  done
  return 1
}

log "run=$RUN_ID repo=$REPO_ROOT work=$WORK evidence=$EVIDENCE_DIR"
log "ports: pg=$PG_PORT gateway=$GW_PORT gateway-off=$GW_OFF_PORT mock-llm=$MOCK_PORT metrics=$METRICS_ADDR_PORT tls-gw=$TLS_GW_PORT tls-ws=$TLS_LISTEN_PORT"

# ---------- 0. 端口占用检查（可重复执行：上次异常退出留下的进程会在此明确报错） ----------
for p in "$PG_PORT" "$GW_PORT" "$GW_OFF_PORT" "$MOCK_PORT" "$METRICS_ADDR_PORT" "$TLS_GW_PORT" "$TLS_LISTEN_PORT"; do
  if ! port_closed "$p"; then
    echo "v2-node-e2e: 端口 $p 已被占用，拒绝使用（请先清理残留进程）" >&2
    exit 2
  fi
done

# ---------- 1. 查找 PostgreSQL 二进制并启动隔离实例 ----------
PG_BIN=""
if command -v initdb >/dev/null 2>&1; then
  PG_BIN="$(dirname "$(command -v initdb)")"
else
  for d in "${AUTOAI_PREFIX:-$HOME/.local}"/usr/usr/lib/postgresql/*/bin /usr/lib/postgresql/*/bin; do
    if [ -x "$d/initdb" ]; then PG_BIN="$d"; break; fi
  done
fi
if [ -z "$PG_BIN" ]; then
  echo "v2-node-e2e: 找不到 initdb/pg_ctl（请确保 PostgreSQL 工具在 PATH 或 \$AUTOAI_PREFIX 下）" >&2
  exit 2
fi
log "pg bin: $PG_BIN"
# 私有工具链（$HOME/.local/usr）里的 initdb 需要同前缀下的 libpq 等共享库。
for d in "${AUTOAI_PREFIX:-$HOME/.local}"/usr/usr/lib/x86_64-linux-gnu "${AUTOAI_PREFIX:-$HOME/.local}"/usr/usr/lib; do
  if [ -d "$d" ]; then
    LD_LIBRARY_PATH="$d${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
  fi
done
export LD_LIBRARY_PATH="${LD_LIBRARY_PATH:-}"
KEEP_LD="${LD_LIBRARY_PATH:-}"

"$PG_BIN/initdb" -D "$WORK/pgdata" -U autoai --auth=trust --encoding=UTF8 > "$EVIDENCE_DIR/checks/initdb.log" 2>&1 || { echo "initdb failed" >&2; exit 2; }
"$PG_BIN/pg_ctl" -D "$WORK/pgdata" -l "$PG_LOG" -o "-p $PG_PORT -h 127.0.0.1 -k $WORK" -w start >/dev/null 2>&1 || { echo "pg_ctl start failed" >&2; exit 2; }
PG_STARTED=1
"$PG_BIN/createdb" -h 127.0.0.1 -p "$PG_PORT" -U autoai "$PG_DB" >> "$PG_LOG" 2>&1 || { echo "createdb failed" >&2; exit 2; }

pg_sql() { "$PG_BIN/psql" "$DB_URL" -X -q -At -F $'\t' -c "$1"; }

# ---------- 2. 构建（或复用）网关与 runtime 二进制 ----------
SERVER_BIN="${E2E_SERVER_BIN:-$WORK/bin/agent-go}"
RUNTIME_BIN="${E2E_RUNTIME_BIN:-$WORK/bin/autoai-runtime}"
if [ -z "${E2E_SERVER_BIN:-}" ]; then
  log "building gateway (go build) ..."
  if ! (cd "$REPO_ROOT/apps/server" && go build -o "$SERVER_BIN" ./cmd/agent) >> "$BUILD_LOG" 2>&1; then
    echo "v2-node-e2e: gateway 构建失败，见 $BUILD_LOG" >&2
    exit 2
  fi
fi
if [ -z "${E2E_RUNTIME_BIN:-}" ]; then
  CARGO_TARGET_DIR="${E2E_CARGO_TARGET_DIR:-$WORK/cargo-target}"
  log "building runtime (cargo build --features headless,v2-bot,v2-node) ..."
  if ! (cd "$REPO_ROOT/apps/runtime" && CARGO_TARGET_DIR="$CARGO_TARGET_DIR" cargo build --features headless,v2-bot,v2-node --bin autoai-runtime) >> "$BUILD_LOG" 2>&1; then
    echo "v2-node-e2e: runtime 构建失败，见 $BUILD_LOG" >&2
    exit 2
  fi
  RUNTIME_BIN="$CARGO_TARGET_DIR/debug/autoai-runtime"
fi
[ -x "$SERVER_BIN" ] && [ -x "$RUNTIME_BIN" ] || { echo "v2-node-e2e: 二进制缺失" >&2; exit 2; }

# ---------- 3. 生成隔离凭据（全部落 0600 文件，不打印） ----------
python3 - "$WORK/secrets" <<'PY'
import base64, os, sys
d = sys.argv[1]
def put(name, data):
    p = os.path.join(d, name)
    fd = os.open(p, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(data)
put("secretbox.key", base64.b64encode(os.urandom(32)).decode())
put("provider.key", "e2e-fake-provider-key-value-0001")
put("fallback.key", "e2e-fake-local-fallback-key-0002")
put("node-machine-id", "e2e-v2-node-machine-id-m36")
put("legacy-machine-id", "e2e-legacy-runtime-machine-id-m36")
put("legacy2-machine-id", "e2e-legacy2-runtime-machine-id-m36")
put("metrics.token", "e2e-metrics-token-value-0001")
PY
SECRET_KEY="$(cat "$WORK/secrets/secretbox.key")"
METRICS_TOKEN="$(cat "$WORK/secrets/metrics.token")"
printf '%s\n' "$(cat "$WORK/secrets/node-machine-id")" > "$WORK/runtime-home/.config/autoai/machine-id"
printf '%s\n' "$(cat "$WORK/secrets/legacy-machine-id")" > "$WORK/legacy-home/.config/autoai/machine-id"
printf '%s\n' "$(cat "$WORK/secrets/legacy2-machine-id")" > "$WORK/legacy2-home/.config/autoai/machine-id"

node_id_from_file() {
  python3 - "$1" <<'PY'
import hashlib, sys
raw = open(sys.argv[1], encoding="utf-8").read().strip()
print("rt-" + hashlib.sha256(raw.encode()).hexdigest()[:16])
PY
}
NODE_ID="$(node_id_from_file "$WORK/secrets/node-machine-id")"
LEGACY_ID="$(node_id_from_file "$WORK/secrets/legacy-machine-id")"
LEGACY2_ID="$(node_id_from_file "$WORK/secrets/legacy2-machine-id")"
note "computed nodeId=$NODE_ID legacy1=$LEGACY_ID legacy2=$LEGACY2_ID (machine-id hash)"
chmod 600 "$WORK/runtime-home/.config/autoai/machine-id" "$WORK/legacy-home/.config/autoai/machine-id" "$WORK/legacy2-home/.config/autoai/machine-id"

# ---------- 4. 写 mock LLM 与辅助脚本 ----------
cat > "$WORK/mock_llm.py" <<'PY'
#!/usr/bin/env python3
"""Loopback OpenAI-compatible mock LLM for v2-node e2e.

Never prints credentials: Authorization is compared in memory with the two
expected fake keys and only an auth kind ("provider"/"local_fallback"/"other")
is logged. Request bodies are only mined for non-sensitive test markers.
"""
import json
import os
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(os.environ.get("MOCK_PORT", "18083"))
LOG = os.environ["MOCK_LOG"]
SLOW_WAIT = os.environ["MOCK_SLOW_WAIT_FILE"]
RELEASE = os.environ["MOCK_RELEASE_FILE"]
PROVIDER_KEY_FILE = os.environ["MOCK_PROVIDER_KEY_FILE"]
FALLBACK_KEY_FILE = os.environ["MOCK_FALLBACK_KEY_FILE"]
ln = threading.Lock()
counter = {"n": 0}


def read_key(path):
    try:
        return open(path, encoding="utf-8").read().strip()
    except OSError:
        return ""


def record(rec):
    with ln:
        with open(LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps(rec, ensure_ascii=False) + "\n")


def read_body(r):
    te = r.headers.get("Transfer-Encoding", "").lower()
    if "chunked" in te:
        out = b""
        while True:
            line = r.rfile.readline()
            if not line:
                break
            size = int(line.strip().split(b";")[0] or b"0", 16)
            if size == 0:
                r.rfile.readline()
                break
            out += r.rfile.read(size)
            r.rfile.read(2)
        raw = out
    else:
        length = int(r.headers.get("Content-Length") or "0")
        raw = r.rfile.read(length) if length > 0 else b"{}"
    try:
        return json.loads(raw.decode("utf-8", "replace"))
    except Exception:
        return {}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        return

    def do_POST(self):
        body = read_body(self)
        auth = self.headers.get("Authorization", "")
        tok = auth[7:].strip() if auth.lower().startswith("bearer ") else ""
        provider = read_key(PROVIDER_KEY_FILE)
        fallback = read_key(FALLBACK_KEY_FILE)
        if tok and provider and tok == provider:
            auth_kind = "provider"
        elif tok and fallback and tok == fallback:
            auth_kind = "local_fallback"
        elif tok:
            auth_kind = "other"
        else:
            auth_kind = "none"
        msgs = body.get("messages") or []
        # 只看最后一条消息：同会话历史里已有 "slow-marker" 时，若按整段文本判定，
        # 后续每一轮都会被当成慢请求而阻塞（M4.2 浏览器 prompt 曾因此等不到终态）。
        last = msgs[-1] if msgs else {}
        text = str(last.get("content", "")) if isinstance(last, dict) else ""
        markers = []
        for name, needle in (
            ("hello", "hello e2e marker"),
            ("rebuild", "after-rebuild-marker"),
            ("slow", "slow-marker"),
            ("offline", "offline queued e2e"),
            ("perm_allow", "perm-allow-marker"),
            ("perm_deny", "perm-deny-marker"),
            ("perm_timeout", "perm-timeout-marker"),
            ("perm_nobrowser", "perm-nobrowser-marker"),
            ("relayfail", "relay-fail-marker"),
        ):
            if needle in text:
                markers.append(name)
        slow = "slow" in markers
        # M4.5：只记录“历史消息里是否带回了恢复出的 mock 文本”布尔/计数，不落原始内容。
        hist_assistant_count = 0
        for item in msgs:
            if not isinstance(item, dict) or item.get("role") != "assistant":
                continue
            content = item.get("content")
            if isinstance(content, str) and "e2e-mock-reply-" in content:
                hist_assistant_count += 1
        hist_user_hello = any(
            isinstance(item, dict)
            and item.get("role") == "user"
            and isinstance(item.get("content"), str)
            and "hello e2e marker" in item["content"]
            for item in msgs
        )
        hist_user_after_rebuild = any(
            isinstance(item, dict)
            and item.get("role") == "user"
            and isinstance(item.get("content"), str)
            and "after-rebuild-marker" in item["content"]
            for item in msgs
        )
        with ln:
            counter["n"] += 1
            n = counter["n"]
        record(
            {
                "event": "request",
                "n": n,
                "path": self.path,
                "model": body.get("model", ""),
                "auth": auth_kind,
                "messages": len(msgs),
                "tools": len(body.get("tools") or []),
                "markers": markers,
                "slow": slow,
                "hist_assistant_count": hist_assistant_count,
                "hist_user_hello": hist_user_hello,
                "hist_user_after_rebuild": hist_user_after_rebuild,
            }
        )
        if slow:
            with open(SLOW_WAIT, "w", encoding="utf-8") as f:
                f.write(f"{n}\n")
            deadline = time.time() + 180
            while not os.path.exists(RELEASE) and time.time() < deadline:
                time.sleep(0.2)
            record({"event": "slow_released", "n": n, "released": os.path.exists(RELEASE)})
        if "relayfail" in markers:
            # M4.7：渠道 relay 失败场景（mock 上游 500 → runtime terminal failed）。
            err_body = json.dumps(
                {"error": {"message": "mock upstream failure", "type": "server_error"}}
            ).encode()
            self.send_response(500)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(err_body)))
            self.end_headers()
            self.wfile.write(err_body)
            return
        reply = {
            "id": f"chatcmpl-e2e-{n}",
            "object": "chat.completion",
            "choices": [
                {
                    "index": 0,
                    "message": {"role": "assistant", "content": f"e2e-mock-reply-{n}"},
                    "finish_reason": "stop",
                }
            ],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
        }
        perm_paths = {
            "perm_allow": "perm-allow.txt",
            "perm_deny": "perm-deny.txt",
            "perm_timeout": "perm-timeout.txt",
            "perm_nobrowser": "perm-nobrowser.txt",
        }
        perm_hit = next((k for k in perm_paths if k in markers), None)
        if perm_hit:
            # M4.4：首轮返回 write_file 工具调用（ask 策略下触发 permission.request）；
            # 第二轮最后一条为 tool 结果（不含 marker），走普通文本回复结束本轮。
            reply["choices"][0]["message"] = {
                "role": "assistant",
                "content": None,
                "tool_calls": [
                    {
                        "id": f"call_perm_{n}",
                        "type": "function",
                        "function": {
                            "name": "write_file",
                            "arguments": json.dumps(
                                {"path": perm_paths[perm_hit], "content": "hello perm e2e"},
                                separators=(",", ":"),
                            ),
                        },
                    }
                ],
            }
            reply["choices"][0]["finish_reason"] = "tool_calls"
        raw = json.dumps(reply).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
PY

cat > "$WORK/e2e_util.py" <<'PY'
#!/usr/bin/env python3
"""Small helpers for scripts/v2-node-e2e.sh (no secrets printed)."""
import json
import os
import sys

USAGE = "usage: e2e_util.py extract|write-node-config|write-legacy-config ..."


def dotted(obj, path):
    cur = obj
    for part in path.split("."):
        if part == "":
            continue
        if isinstance(cur, list):
            cur = cur[int(part)]
        elif isinstance(cur, dict):
            cur = cur.get(part)
        else:
            return None
        if cur is None:
            return None
    return cur


def write_private(path, text):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(text)
    os.chmod(path, 0o600)


def main():
    if len(sys.argv) < 2:
        sys.exit(USAGE)
    cmd = sys.argv[1]
    if cmd == "extract":
        src, path, dst = sys.argv[2], sys.argv[3], sys.argv[4]
        data = json.load(open(src, encoding="utf-8"))
        val = dotted(data, path)
        if val is None or (isinstance(val, str) and val == ""):
            print("missing")
            sys.exit(1)
        text = val if isinstance(val, str) else json.dumps(val)
        write_private(dst, text)
        print(f"<saved len={len(text)} mode=600>")
    elif cmd == "write-node-config":
        dst, ws_url, mock_url, token_file, db_path, workspace, fallback_key_file = sys.argv[2:9]
        fallback_key = open(fallback_key_file, encoding="utf-8").read().strip()
        cfg = {
            "v2bot": {
                "enabled": True,
                "dbPath": db_path,
                "workspaceRoot": workspace,
                "tzOffsetMinutes": 480,
                "historyLimit": 40,
                "toolRounds": 2,
                "llm": {
                    "baseUrl": mock_url,
                    "apiKey": fallback_key,
                    "model": "local-fallback-model",
                    "timeoutSec": 120,
                },
                "node": {
                    "enabled": True,
                    "url": ws_url,
                    "tokenFile": token_file,
                    "protocolVersion": 2,
                    "features": ["bot.host", "provider.push", "session.sync"],
                    "heartbeatSec": 5,
                    "reconnectMinMs": 500,
                    "reconnectMaxMs": 8000,
                    "reportSchedule": True,
                    "leaseGraceSec": 15,
                    "permissionPolicy": "ask",
                    "permissionTimeoutSec": 5,
                },
            }
        }
        write_private(dst, json.dumps(cfg, indent=2) + "\n")
    elif cmd == "write-node-tls-config":
        (dst, ws_url, mock_url, token_file, db_path, workspace, fallback_key_file,
         tls_mode, ca_file, cert_file, key_file, server_name) = sys.argv[2:14]
        fallback_key = open(fallback_key_file, encoding="utf-8").read().strip()
        cfg = {
            "v2bot": {
                "enabled": True,
                "dbPath": db_path,
                "workspaceRoot": workspace,
                "tzOffsetMinutes": 480,
                "historyLimit": 40,
                "toolRounds": 2,
                "llm": {
                    "baseUrl": mock_url,
                    "apiKey": fallback_key,
                    "model": "local-fallback-model",
                    "timeoutSec": 120,
                },
                "node": {
                    "enabled": True,
                    "url": ws_url,
                    "tokenFile": token_file,
                    "protocolVersion": 2,
                    "features": ["bot.host", "provider.push", "session.sync"],
                    "heartbeatSec": 5,
                    "reconnectMinMs": 500,
                    "reconnectMaxMs": 8000,
                    "reportSchedule": True,
                    "leaseGraceSec": 15,
                    "permissionPolicy": "ask",
                    "permissionTimeoutSec": 5,
                    "tls": {
                        "mode": tls_mode,
                        "caFile": ca_file,
                        "certFile": cert_file,
                        "keyFile": key_file,
                        "serverName": server_name,
                    },
                },
            }
        }
        write_private(dst, json.dumps(cfg, indent=2) + "\n")
    elif cmd == "write-legacy-config":
        dst, url, token_file, workspace = sys.argv[2:6]
        token = open(token_file, encoding="utf-8").read().strip()
        cfg = {"url": url, "token": token, "workspaceRoot": workspace}
        write_private(dst, json.dumps(cfg, indent=2) + "\n")
    else:
        sys.exit(USAGE)


if __name__ == "__main__":
    main()
PY
chmod 700 "$WORK/mock_llm.py" "$WORK/e2e_util.py"
UTIL="$WORK/e2e_util.py"

rt_sql() { # rt_sql <sql> [params...] -> JSON array (rows) via python sqlite3 read-only
  python3 - "$RT_DB" "$@" <<'PY'
import json, sqlite3, sys
db, sql, params = sys.argv[1], sys.argv[2], sys.argv[3:]
conn = sqlite3.connect(f"file:{db}?mode=ro", uri=True, timeout=5)
conn.row_factory = sqlite3.Row
rows = [dict(r) for r in conn.execute(sql, params).fetchall()]
print(json.dumps(rows, ensure_ascii=False))
PY
}

# ---------- 5. 启动 mock LLM ----------
MOCK_URL="http://127.0.0.1:${MOCK_PORT}"
env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 \
  MOCK_PORT="$MOCK_PORT" MOCK_LOG="$MOCK_LOG" \
  MOCK_SLOW_WAIT_FILE="$WORK/mock/slow.waiting" MOCK_RELEASE_FILE="$WORK/mock/release.flag" \
  MOCK_PROVIDER_KEY_FILE="$WORK/secrets/provider.key" MOCK_FALLBACK_KEY_FILE="$WORK/secrets/fallback.key" \
  python3 "$WORK/mock_llm.py" >> "$EVIDENCE_DIR/mock-llm.stderr.log" 2>&1 &
MOCK_PID=$!
if wait_for 10 port_open "$MOCK_PORT"; then ok "mock LLM 已监听 127.0.0.1:$MOCK_PORT"; else bad "mock LLM 未监听"; fi

start_gateway() { # start_gateway <port> <v2node 1|0> <log> [extra env=value ...] ; sets STARTED_PID
  local port="$1" v2="$2" logfile="$3"; shift 3
  local common=(env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=$KEEP_LD"
    DATABASE_URL="$DB_URL" WS_STATIC_DIR="$WORK/web" WS_AGENTS_ROOT="$WORK/agents"
    WS_LISTEN=127.0.0.1 WS_PORT="$port" AUTH_PUBLIC_URL="http://127.0.0.1:$port"
    WS_LOCAL_LOGIN=1 AUTOBOT_SECRET_KEY="$SECRET_KEY" WS_CLOUD_DESKTOP=0)
  if [ "$v2" = "1" ]; then
    common+=("WS_V2_NODE=1")
    # M5.6 / S8：v2 节点网关默认按「全量 runtime」注入灰度环境，保持既有 relay 断言口径；
    # 需要验证默认值/灰度分档时用 `E2E_GRAY_ENV=off start_gateway ...` 关闭注入。
    if [ "${E2E_GRAY_ENV:-on}" = "on" ]; then
      common+=("WS_BOT_HOST=runtime" "WS_V2_GRAY_PERCENT=100" "WS_V2_GRAY_BOTS=" "WS_V2_GRAY_USERS=")
    fi
  fi
  "${common[@]}" "$@" "$SERVER_BIN" >> "$logfile" 2>&1 &
  STARTED_PID=$!
}
runtime_env() { # runtime_env <home> <command...>
  local home="$1"; shift
  env -i PATH="$PATH" HOME="$home" LANG=C.UTF-8 "LD_LIBRARY_PATH=$KEEP_LD" "$@"
}

gateway_healthz() { curl -sS --max-time 3 "http://127.0.0.1:$1/healthz" | jq -e '.ok == true' >/dev/null 2>&1; }
login_gateway() { # login_gateway <port>
  local port="$1" jar="$WORK/cookie-$1.jar" code
  code="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -c "$jar" "http://127.0.0.1:$port/api/auth/local/login")"
  [ "$code" = "302" ] || return 1
  curl -sS --max-time 5 -b "$jar" "http://127.0.0.1:$port/api/auth/me" \
    | jq -e '.data.localLogin == true and .data.user.id == "local"' >/dev/null 2>&1
}
gw_api() { # gw_api <port> <method> <path> [body-file] -> stdout
  local port="$1" method="$2" path="$3" body="${4:-}"
  if [ -n "$body" ]; then
    curl -sS --max-time 15 -b "$WORK/cookie-$port.jar" -H 'Content-Type: application/json' \
      -X "$method" --data-binary @"$body" "http://127.0.0.1:$port$path"
  else
    curl -sS --max-time 15 -b "$WORK/cookie-$port.jar" -X "$method" "http://127.0.0.1:$port$path"
  fi
}

# ---------- 6. 启动隔离网关（WS_V2_NODE=1）并做基础检查 ----------
start_gateway "$GW_PORT" 1 "$GW_LOG" \
  WS_METRICS_TOKEN="$METRICS_TOKEN" \
  WS_METRICS_ADDR="127.0.0.1:${METRICS_ADDR_PORT}"
GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$GW_PORT"; then ok "隔离网关 /healthz 200（独立 PG 迁移完成）"; else bad "隔离网关 /healthz 未就绪"; fi
DB_USED="$(pg_sql "SELECT current_database() || '@' || inet_server_port()")"
check "隔离库生效（current_database=$PG_DB, port=$PG_PORT）" test "$DB_USED" = "${PG_DB}@${PG_PORT}"
check "隔离网关本地登录 302 + /api/auth/me localLogin=true" login_gateway "$GW_PORT"
curl -sS --max-time 3 "http://127.0.0.1:$GW_PORT/healthz" > "$EVIDENCE_DIR/checks/healthz.json"
check "healthz 返回模块列表（>=7 项，含 nodes 模块）" jq -e '.data.modules | length >= 7' "$EVIDENCE_DIR/checks/healthz.json"

# ---------- 7. 签发 node token（只写 0600 文件，不打印） ----------
printf '{"nodeId":"%s","name":"e2e-node"}' "$NODE_ID" > "$WORK/req-node.json"
gw_api "$GW_PORT" POST /api/runtime/nodes "$WORK/req-node.json" > "$WORK/resp-node.json"
check "POST /api/runtime/nodes 返回 node + 一次性 token" jq -e --arg nid "$NODE_ID" '.ok == true and .data.node.nodeId == $nid and (.data.token.token | length > 20) and .data.token.tokenPrefix != ""' "$WORK/resp-node.json"
NODE_UUID="$(jq -r '.data.node.id' "$WORK/resp-node.json")"
"$UTIL" extract "$WORK/resp-node.json" data.token.token "$WORK/secrets/node.token" > /dev/null
check "node token 写入 0600 文件" bash -c '[ "$(stat -c %a "$0")" = "600" ]' "$WORK/secrets/node.token"
NODE_TOKEN_SHA="$(python3 - "$WORK/secrets/node.token" <<'PY'
import hashlib, sys
print(hashlib.sha256(open(sys.argv[1], encoding="utf-8").read().strip().encode()).hexdigest())
PY
)"
NODE_TOKEN_PREFIX="$(python3 - "$WORK/secrets/node.token" <<'PY'
import sys
print(open(sys.argv[1], encoding="utf-8").read().strip()[:8])
PY
)"
# 列表接口不应再次返回 token 明文
gw_api "$GW_PORT" GET /api/runtime/nodes > "$WORK/resp-node-list.json"
check "GET /api/runtime/nodes 不返回 token 明文" bash -c '! grep -qF -f "$0" "$1"' "$WORK/secrets/node.token" "$WORK/resp-node-list.json"

# ---------- 8. 启动 runtime --v2-node ----------
"$UTIL" write-node-config "$WORK/runtime-config.json" "ws://127.0.0.1:${GW_PORT}/ws/v2/node" "$MOCK_URL" \
  "$WORK/secrets/node.token" "$WORK/runtime/v2bot.sqlite" "$WORK/runtime/workspace" "$WORK/secrets/fallback.key"
RT_DB="$WORK/runtime/v2bot.sqlite"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 15 grep -q "v2-node starting nodeId=" "$NODE_LOG"; then ok "runtime --v2-node 启动并打印 nodeId（token=configured，不打印令牌）"; else bad "runtime --v2-node 未启动"; fi
check "runtime 日志含计算出的 nodeId=$NODE_ID" grep -q "v2-node starting nodeId=$NODE_ID" "$NODE_LOG"

node_online() {
  gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID" \
    | jq -e '.ok == true and .data.online == true and .data.status == "online" and .data.protocolVersion == 2 and (.data.capabilities | index("bot.host") != null) and (.data.version | length > 0)' >/dev/null 2>&1
}
if wait_for 25 node_online; then ok "node.hello → node.welcome：节点 online（protocolVersion=2、能力协商含 bot.host）"; else bad "node.hello/welcome 握手未完成"; fi
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID" > "$WORK/resp-node-online.json"
NODE_ROW="$(pg_sql "SELECT node_id || '|' || owner_user_id || '|' || status || '|' || protocol_version || '|' || platform FROM agent.runtime_nodes WHERE node_id='$NODE_ID'")"
note "runtime_nodes row: $NODE_ROW"
check "PG runtime_nodes 有行（online/protocol=2/owner=local）" bash -c '[[ "$1" == "$2|local|online|2|"* ]]' bash "$NODE_ROW" "$NODE_ID"
TOK_ROW="$(pg_sql "SELECT token_hash || '|' || token_prefix || '|' || (last_used_at IS NOT NULL)::text FROM agent.runtime_node_tokens WHERE node_id='$NODE_ID' AND revoked_at IS NULL")"
TOK_HASH_DB="${TOK_ROW%%|*}"
TOK_PREFIX_DB="${TOK_ROW#*|}"; TOK_PREFIX_DB="${TOK_PREFIX_DB%%|*}"
TOK_USED_DB="${TOK_ROW##*|}"
note "token hash match=$([ "$TOK_HASH_DB" = "$NODE_TOKEN_SHA" ] && echo yes || echo no) prefix_match=$([ "$TOK_PREFIX_DB" = "$NODE_TOKEN_PREFIX" ] && echo yes || echo no) last_used=$TOK_USED_DB"
check "PG runtime_node_tokens token_hash 命中 SHA-256(token)" test "$TOK_HASH_DB" = "$NODE_TOKEN_SHA"
check "PG runtime_node_tokens token_prefix 命中（前 8 字符）" test "$TOK_PREFIX_DB" = "$NODE_TOKEN_PREFIX"
check "token last_used_at 已更新" test "$TOK_USED_DB" = "true"
check "网关日志记录 v2 node connected 且只含前缀" grep -q "v2 node connected.*tokenPrefix=$NODE_TOKEN_PREFIX" "$GW_LOG"

# ---------- 9. 创建 provider（经 API，密文由网关 secretbox 存储）与 bot fixture ----------
python3 - "$WORK/secrets" "$WORK/req-provider.json" "$MOCK_URL" <<'PY'
import json, os, sys
secrets, dst, base_url = sys.argv[1], sys.argv[2], sys.argv[3]
key = open(os.path.join(secrets, "provider.key"), encoding="utf-8").read().strip()
body = {"name": "e2e-mock", "protocol": "openai", "baseUrl": base_url, "model": "e2e-mock-model", "apiKey": key}
fd = os.open(dst, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    json.dump(body, f)
PY
gw_api "$GW_PORT" POST /api/llm/providers "$WORK/req-provider.json" > "$WORK/resp-provider.json"
rm -f "$WORK/req-provider.json"
if jq -e '.ok == true and .data.hasApiKey == true' "$WORK/resp-provider.json" >/dev/null 2>&1 \
  && ! grep -qF -f "$WORK/secrets/provider.key" "$WORK/resp-provider.json"; then
  ok "POST /api/llm/providers 创建成功（响应不回显 apiKey）"
else
  bad "POST /api/llm/providers 创建失败或回显了 apiKey"
fi
PROVIDER_ID="$(jq -r '.data.id' "$WORK/resp-provider.json")"
note "providerId=$PROVIDER_ID"
PG_ENC="$(pg_sql "SELECT (api_key LIKE 'enc:v1:%')::text FROM agent.llm_providers WHERE id='$PROVIDER_ID'")"
check "PG llm_providers 中 apiKey 为 enc:v1: 静态加密（非明文）" test "$PG_ENC" = "true"
PG_PROV_KEY_COUNT="$(pg_sql "SELECT count(*) FROM agent.llm_providers WHERE id='$PROVIDER_ID' AND position('$(cat "$WORK/secrets/provider.key")' in api_key) > 0")"
check "PG llm_providers.api_key 不含明文 provider key" test "$PG_PROV_KEY_COUNT" = "0"

NOW_TS="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
pg_sql "INSERT INTO agent.bots (id, owner_user_id, title, session_id, created_at, updated_at, status, wake_text, wake_cron, config_version)
        VALUES ('bot-e2e', 'local', 'E2E Bot', 'sess-e2e-1', '$NOW_TS', '$NOW_TS', 'running', '', '', 1)
        ON CONFLICT (id) DO NOTHING" >/dev/null
pg_sql "INSERT INTO agent.session_overrides (session_id, owner_user_id, env_json, created_at, updated_at)
        VALUES ('sess-e2e-1', 'local', '{\"LLM_PROVIDER_ID\":\"$PROVIDER_ID\"}'::jsonb, '$NOW_TS', '$NOW_TS')
        ON CONFLICT (session_id) DO UPDATE SET env_json = EXCLUDED.env_json" >/dev/null
printf '{"botId":"bot-e2e"}' > "$WORK/req-assign.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/bots" "$WORK/req-assign.json" > "$WORK/resp-assign.json"
check "POST /api/runtime/nodes/<uuid>/bots 分配 bot-e2e（ownerNodeId 匹配）" jq -e --arg nid "$NODE_ID" '.ok == true and .data.assigned[0].botId == "bot-e2e" and .data.assigned[0].ownerNodeId == $nid' "$WORK/resp-assign.json"
# 分配会把 bots.config_version 自增（插入时 1 → 分配后 2），断言以网关返回值为准。
ASSIGNED_VER="$(jq -r '.data.assigned[0].configVersion // empty' "$WORK/resp-assign.json" 2>/dev/null || true)"

bot_applied() {
  [ -f "$RT_DB" ] || return 1
  [ -n "$ASSIGNED_VER" ] || return 1
  rt_sql "SELECT count(*) AS c FROM bots WHERE bot_id='bot-e2e' AND source='gateway' AND name='E2E Bot' AND config_version=${ASSIGNED_VER} AND owner_node_id=? AND lease_expires_at IS NOT NULL" "$NODE_ID" \
    | jq -e '.[0].c == 1' >/dev/null 2>&1
}
provider_applied() {
  [ -f "$RT_DB" ] || return 1
  rt_sql "SELECT count(*) AS c FROM providers WHERE provider_id=? AND protocol='openai-chat' AND base_url=? AND model='e2e-mock-model' AND sealed_api_key LIKE 'nv1:%' AND (sealed_auth_token = '' OR sealed_auth_token LIKE 'nv1:%') AND enabled=1 AND config_version=1" "$PROVIDER_ID" "$MOCK_URL" \
    | jq -e '.[0].c == 1' >/dev/null 2>&1
}
if wait_for 15 bot_applied; then ok "收到 bot.assign/bot.config 并写入本地 bots（source='gateway', lease 已设）"; else bad "bot.assign/bot.config 未应用"; fi
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/provider-sync" > "$WORK/resp-provider-sync.json"
check "POST /provider-sync 在线推送 provider=$PROVIDER_ID" jq -e --arg pid "$PROVIDER_ID" '.ok == true and (.data.pushed | index($pid) != null)' "$WORK/resp-provider-sync.json"
if wait_for 15 provider_applied; then ok "收到加密 provider.config 并解密→二次加密落本地 providers（nv1: 密文）"; else bad "provider.config 未应用"; fi
note "runtime bots row: $(rt_sql 'SELECT bot_id,source,name,config_version,owner_node_id,lease_expires_at FROM bots WHERE bot_id=?' bot-e2e)"
note "runtime providers row: $(rt_sql 'SELECT provider_id,protocol,base_url,model,key_version,config_version,enabled,substr(sealed_api_key,1,4) AS sealed_prefix,length(sealed_api_key) AS sealed_len FROM providers' | jq -c .)"
GW_AUDIT_PROV="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='provider.push' AND detail::jsonb->>'providerId'='$PROVIDER_ID' AND detail::jsonb->>'mode'='online'")"
check "网关审计 provider.push（providerId=$PROVIDER_ID, mode=online）" test "$GW_AUDIT_PROV" = "1"

# bot 配置与 provider 已落本地后再发 turn.prompt，避免顺序竞态。
printf '{"botId":"bot-e2e","text":"hello e2e marker","idempotencyKey":"e2e-turn-1"}' > "$WORK/req-prompt1.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$WORK/req-prompt1.json" > "$WORK/resp-prompt1.json"
check "在线 POST /prompt 返回 idempotencyKey=e2e-turn-1 且 queued=false" jq -e '.ok == true and .data.idempotencyKey == "e2e-turn-1" and .data.queued == false' "$WORK/resp-prompt1.json"

# ---------- 10. turn.prompt → turn.event（在线） ----------
turn_done() { # turn_done <idempotencyKey>
  python3 - "$RT_DB" "$1" <<'PY' || return 1
import json, sqlite3, sys
db, key = sys.argv[1], sys.argv[2]
conn = sqlite3.connect(f"file:{db}?mode=ro", uri=True, timeout=5)
rows = conn.execute("SELECT payload FROM outbox WHERE type='turn.event' AND status='sent'").fetchall()
found = False
for (payload,) in rows:
    try:
        p = json.loads(payload)
    except Exception:
        continue
    data = p.get("data") or {}
    if p.get("kind") == "terminal" and data.get("promptIdempotencyKey") == key and data.get("status") == "ok":
        found = True
sys.exit(0 if found else 1)
PY
}
prompt_acked() {
  [ "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE idempotency_key='$1' AND status='acked' AND acked_at IS NOT NULL")" = "1" ]
}
if wait_for 30 turn_done e2e-turn-1; then ok "turn.prompt → turn.event：runtime 执行完成（terminal status=ok）"; else bad "turn.prompt 未产生 terminal"; fi
if wait_for 15 prompt_acked e2e-turn-1; then ok "网关收到 turn.event 并 ack node_outbox（e2e-turn-1 status=acked）"; else bad "e2e-turn-1 未被网关 ack"; fi

jq -s 'map(select(.event=="request"))' "$MOCK_LOG" > "$WORK/mock-reqs-1.json"
cp "$WORK/mock-reqs-1.json" "$EVIDENCE_DIR/checks/mock-llm-requests-turn1.json"
check "mock LLM 收到请求且路径为 OpenAI chat/completions" jq -e 'length >= 1 and (.[0].path | endswith("/chat/completions"))' "$WORK/mock-reqs-1.json"
check "mock LLM 以 gateway providerId 作为 model 且 auth=provider（解密凭据生效，非本地兜底）" jq -e --arg pid "$PROVIDER_ID" 'all(.[]; .model == $pid and .auth == "provider")' "$WORK/mock-reqs-1.json"
check "mock LLM 收到 hello 标记（turn.prompt#1）" jq -e 'any(.[]; (.markers | index("hello")) != null)' "$WORK/mock-reqs-1.json"

rt_sql "SELECT id,event_id,status,payload FROM outbox WHERE type='turn.event' ORDER BY id" > "$WORK/runtime-turn1-rows.json"
python3 - "$WORK/runtime-turn1-rows.json" "$RT_DB" > "$EVIDENCE_DIR/checks/turn1-events-summary.txt" <<'PY'
import json, sqlite3, sys
rows = json.load(open(sys.argv[1], encoding="utf-8"))
events = [json.loads(r["payload"]) for r in rows]
for r, p in zip(rows, events):
    assert r["status"] == "sent", f"outbox row {r['id']} status={r['status']}"
    for f in ("eventId", "runId", "seq", "kind", "type", "data"):
        assert f in p, f"missing {f}"
    assert p["kind"] in ("snapshot", "delta", "terminal")
by_run = {}
for p in events:
    by_run.setdefault(p["runId"], []).append(p)
for rid, evs in by_run.items():
    seqs = sorted(e["seq"] for e in evs)
    assert seqs == list(range(1, len(seqs) + 1)), f"seq not contiguous for {rid}: {seqs}"
    assert len({e["eventId"] for e in evs}) == len(evs), f"dup eventId in {rid}"
    assert any(e["kind"] == "terminal" and e["type"] == "turn.terminal" for e in evs), f"no terminal in {rid}"
print(f"events={len(events)} runs={len(by_run)} seq_contiguous=true eventids_unique=true terminal_complete=true")
PY
check "runtime outbox turn.event 形状/seq 连续/eventId 唯一/terminal 完整" test -s "$EVIDENCE_DIR/checks/turn1-events-summary.txt"
ASSIST_OK="$(rt_sql "SELECT count(*) AS c FROM messages WHERE role='assistant' AND content LIKE 'e2e-mock-reply-%'")"
check "runtime 本地 messages 写入 assistant 回复（mock LLM 内容落库）" test "$(printf '%s' "$ASSIST_OK" | jq -r '.[0].c')" -ge 1

pg_sql "SELECT detail FROM agent.node_audit WHERE event_type='turn.event' ORDER BY id" \
  | jq -R -s 'split("\n") | map(select(length>0) | fromjson)' > "$EVIDENCE_DIR/checks/gateway-turn-events.json"
check "网关 node_audit 收到 turn.event（含 terminal / runId / eventId / seq）" jq -e 'length >= 2 and any(.[]; .kind == "terminal" and .type == "turn.terminal") and all(.[]; (.eventId | length > 0) and (.runId | length > 0) and (.seq >= 1))' "$EVIDENCE_DIR/checks/gateway-turn-events.json"
GW_PROMPT_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.prompt' AND detail::jsonb->>'idempotencyKey'='e2e-turn-1' AND detail::jsonb->>'mode'='online'")"
check "网关审计有 turn.prompt（mode=online, idempotencyKey=e2e-turn-1）" test "$GW_PROMPT_AUDIT" = "1"
GW_ACK_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.prompt.ack' AND detail::jsonb->>'idempotencyKey'='e2e-turn-1'")"
check "网关审计有 turn.prompt.ack（terminal 带幂等键触发 ack）" test "$GW_ACK_AUDIT" = "1"

# ---------- 10.1 M4.1 网关事件持久化、会话绑定与回放 ----------
EVENT_ROWS="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
check "M4.1 v2_node_events 6 行（一次 turn 的事件全部落库）" test "$EVENT_ROWS" = "6"
DELTA_ROWS="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e' AND kind='delta'")"
NON_DELTA_ROWS="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e' AND kind<>'delta'")"
PROJ_ROWS="$(pg_sql "SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND id LIKE 'v2:%'")"
note "event rows: total=$EVENT_ROWS delta=$DELTA_ROWS non_delta=$NON_DELTA_ROWS projection=$PROJ_ROWS"
check "M4.2 live-only：session_events 只投影非 delta 事件（投影 $PROJ_ROWS = 非 delta $NON_DELTA_ROWS，delta $DELTA_ROWS 只推 WS）" \
  test "$PROJ_ROWS" = "$NON_DELTA_ROWS" -a "$DELTA_ROWS" -ge 1
SESSION_OWNER="$(pg_sql "SELECT owner_user_id || '|' || bot_id FROM agent.sessions WHERE id='sess-e2e-1'")"
check "M4.1 会话绑定 sessions 行（owner|botId）" test "$SESSION_OWNER" = "local|bot-e2e"
V2_SESSION_ROWS="$(pg_sql "SELECT count(*) FROM agent.v2_node_sessions WHERE session_id='sess-e2e-1' AND node_id='$NODE_ID' AND bot_id='bot-e2e' AND runtime_session_id='sess-e2e-1'")"
check "M4.1 v2_node_sessions 绑定行（node/bot/runtime_session_id）" test "$V2_SESSION_ROWS" = "1"
BOT_SEQ_MAX="$(pg_sql "SELECT max(bot_seq)::text || '|' || count(DISTINCT bot_seq)::text FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
check "M4.1 bot_seq 连续（1..6 无重复）" test "$BOT_SEQ_MAX" = "6|6"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID/events?botId=bot-e2e&sessionId=sess-e2e-1&limit=100" > "$EVIDENCE_DIR/checks/m4.1-replay.json"
check "M4.1 回放 API 返回 6 条、seq 连续、terminal status=ok、无敏感串" python3 - "$EVIDENCE_DIR/checks/m4.1-replay.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc.get("ok") is True, doc
data = doc["data"]
items = data["items"]
assert len(items) == 6, len(items)
assert [i["seq"] for i in items] == [1, 2, 3, 4, 5, 6], [i["seq"] for i in items]
assert [i["botSeq"] for i in items] == [1, 2, 3, 4, 5, 6], [i["botSeq"] for i in items]
term = [i for i in items if i["kind"] == "terminal"]
assert len(term) == 1 and term[0]["type"] == "turn.terminal" and term[0]["data"].get("status") == "ok", term
assert data["nextSeq"] == 6 and data["hasMore"] is False, data
assert all(i["eventId"] and i["runId"] and i["sessionId"] == "sess-e2e-1" for i in items)
raw = json.dumps(doc)
assert "nt_" not in raw and "nv1:" not in raw and "sk-" not in raw
PY
gw_api "$GW_PORT" GET "/api/sessions/replay?sessionId=sess-e2e-1&compact=0" > "$EVIDENCE_DIR/checks/m4.1-session-replay.json"
check "M4.2 会话历史接口只读到非 delta 的 $NON_DELTA_ROWS 条 v2: 事件（source=db，delta 只推 WS 不落库）" python3 - "$EVIDENCE_DIR/checks/m4.1-session-replay.json" "$NON_DELTA_ROWS" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
want = int(sys.argv[2])
assert doc.get("ok") is True, doc
data = doc["data"]
envs = data.get("envelopes") or []
assert len(envs) == want, (len(envs), want)
assert data.get("compact") is False and data.get("envelopeCount") == want, data
assert data.get("source") == "db" and data.get("messageCount") == want, data
assert not any(e.get("type") == "item.delta" for e in envs), [e.get("type") for e in envs]
seqs = [e.get("seq") for e in envs]
assert all(isinstance(x, int) and x >= 1 for x in seqs), seqs
assert seqs == sorted(set(seqs)), seqs
assert all(e.get("eventId") and e.get("sessionId") == "sess-e2e-1" for e in envs), envs
assert any(e.get("kind") == "terminal" and (e.get("data") or {}).get("status") == "ok" for e in envs), envs
PY

# 幂等：重复 idempotencyKey 不重复执行
MOCK_BEFORE="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$WORK/req-prompt1.json" > "$WORK/resp-prompt1-dup.json"
check "重复 idempotencyKey 返回 duplicate=true" jq -e '.ok == true and .data.duplicate == true' "$WORK/resp-prompt1-dup.json"
sleep 2
MOCK_AFTER="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
check "重复幂等键未再次调用 mock LLM" test "$MOCK_BEFORE" = "$MOCK_AFTER"

# 状态/诊断输出不含凭据
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-status --json --config "$WORK/runtime-config.json" > "$EVIDENCE_DIR/checks/runtime-status.json" 2>> "$NODE_LOG"
check "--v2-status JSON：node.enabled/tokenConfigured=true、providers 含 $PROVIDER_ID" jq -e --arg pid "$PROVIDER_ID" '.node.enabled == true and .node.tokenConfigured == true and (.llm.providers | index($pid) != null)' "$EVIDENCE_DIR/checks/runtime-status.json"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-check-config --config "$WORK/runtime-config.json" > "$EVIDENCE_DIR/checks/runtime-check-config.txt" 2>> "$NODE_LOG"
check "--v2-check-config 输出脱敏摘要（node token=configured）" grep -q "node: enabled=true .*token=configured" "$EVIDENCE_DIR/checks/runtime-check-config.txt"

# 明文扫描：runtime DB 原始字节 / runtime 日志 / status / check-config
python3 - "$RT_DB" "$WORK/secrets/node.token" "$WORK/secrets/provider.key" "$WORK/secrets/fallback.key" \
  "$NODE_LOG" "$EVIDENCE_DIR/checks/runtime-status.json" "$EVIDENCE_DIR/checks/runtime-check-config.txt" \
  > "$EVIDENCE_DIR/checks/plaintext-scan-runtime.txt" <<'PY'
import os, sys
db = sys.argv[1]
secrets = {
    "node_token": open(sys.argv[2], encoding="utf-8").read().strip(),
    "provider_key": open(sys.argv[3], encoding="utf-8").read().strip(),
    "fallback_key": open(sys.argv[4], encoding="utf-8").read().strip(),
}
targets = [("runtime_db", db)] + [(os.path.basename(p), p) for p in sys.argv[5:]]
bad = 0
for name, path in targets:
    data = open(path, "rb").read()
    for key, val in secrets.items():
        if val and val.encode() in data:
            print(f"HIT {name} contains {key}")
            bad += 1
print("plaintext_hits=" + str(bad))
sys.exit(1 if bad else 0)
PY
check "runtime DB/日志/status/check-config 无 token/provider key/fallback key 明文" grep -q "plaintext_hits=0" "$EVIDENCE_DIR/checks/plaintext-scan-runtime.txt"

# ---------- 11. 断线约 30s → 重连按游标续传（断线期间生成事件 + 网关离线队列补发） ----------
CURSOR_BEFORE="$(rt_sql "SELECT COALESCE(MAX(last_sent_id),0) AS c FROM node_cursor" | jq -r '.[0].c')"
MAX_OUTBOX_BEFORE="$(rt_sql "SELECT COALESCE(MAX(id),0) AS c FROM outbox WHERE type='turn.event'" | jq -r '.[0].c')"
note "cursor before disconnect: node_cursor=$CURSOR_BEFORE max_turn_event_outbox_id=$MAX_OUTBOX_BEFORE"
check "turn.prompt#1 已 ack 后游标推进（node_cursor >= 已发送最大 outbox id）" test "$CURSOR_BEFORE" -ge "$MAX_OUTBOX_BEFORE"

# 发慢请求 #2：mock 卡住直到 release 文件出现
printf '{"botId":"bot-e2e","text":"slow-marker e2e turn","idempotencyKey":"e2e-turn-2"}' > "$WORK/req-prompt2.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$WORK/req-prompt2.json" > "$WORK/resp-prompt2.json"
check "慢请求 e2e-turn-2 已在线投递（queued=false）" jq -e '.ok == true and .data.queued == false' "$WORK/resp-prompt2.json"
if wait_for 20 test -f "$WORK/mock/slow.waiting"; then ok "mock LLM 收到慢请求并阻塞（断线期间事件尚未产生）"; else bad "mock LLM 未收到慢请求"; fi

# 停网关（模拟断线），确认端口关闭
DISCONNECT_AT="$(date +%s)"
kill_pid "$GW_PID"
GW_PID=""
if wait_for 10 port_closed "$GW_PORT"; then ok "网关已停止（端口 $GW_PORT 关闭，模拟断线）"; else bad "网关端口未关闭"; fi
# 断线期间等待约 30s
sleep 30
DISCONNECTED_SECS=$(( $(date +%s) - DISCONNECT_AT ))
note "gateway downtime seconds=$DISCONNECTED_SECS (>=30 expected)"
check "断线时长约 30s（>=30s）" test "$DISCONNECTED_SECS" -ge 30
check "断线期间端口仍不可达" port_closed "$GW_PORT"

# 断线期间网关侧有一条离线排队的 turn.prompt（与在线接口写入同一 node_outbox 表/字段）
OFFLINE_PAYLOAD='{"botId":"bot-e2e","text":"offline queued e2e","trigger":"web","idempotencyKey":"e2e-turn-3"}'
psql_ins="$(pg_sql "INSERT INTO agent.node_outbox (node_id, bot_id, kind, idempotency_key, payload_json, status) VALUES ('$NODE_ID', 'bot-e2e', 'turn.prompt', 'e2e-turn-3', '$OFFLINE_PAYLOAD', 'pending') RETURNING id")"
check "断线期间写入离线排队 turn.prompt（e2e-turn-3, status=pending）" test -n "$psql_ins"

# 重启网关（同一隔离库），等待 runtime 重连
start_gateway "$GW_PORT" 1 "$GW_LOG" \
  WS_METRICS_TOKEN="$METRICS_TOKEN" \
  WS_METRICS_ADDR="127.0.0.1:${METRICS_ADDR_PORT}"
GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$GW_PORT"; then ok "网关重启完成（/healthz 200）"; else bad "网关重启失败"; fi
if wait_for 60 node_online; then ok "runtime 断线约 30s 后自动重连（node 再次 online）"; else bad "runtime 未重连"; fi
check "网关日志出现第二次 v2 node connected（重连 hello/welcome）" bash -c '[ "$(grep -c "v2 node connected" "$0")" -ge 2 ]' "$GW_LOG"
check "runtime 进程在断线重连后仍存活" kill -0 "$NODE_PID"
# 释放慢响应：断线期间开始的 turn 继续完成，事件落 outbox；离线排队的 #3 也在重连后被补发
touch "$WORK/mock/release.flag"

if wait_for 45 turn_done e2e-turn-2; then ok "断线期间开始的慢 turn 完成（e2e-turn-2 terminal status=ok）"; else bad "e2e-turn-2 未完成"; fi
if wait_for 30 turn_done e2e-turn-3; then ok "重连后补发离线排队 turn.prompt（e2e-turn-3 terminal status=ok）"; else bad "e2e-turn-3 未完成"; fi
if wait_for 20 prompt_acked e2e-turn-2 && wait_for 20 prompt_acked e2e-turn-3; then ok "网关 ack e2e-turn-2 与 e2e-turn-3（node_outbox status=acked）"; else bad "e2e-turn-2/3 未全部 ack"; fi
if wait_for 20 prompt_acked e2e-turn-1; then ok "e2e-turn-1 保持 acked（未回退）"; else bad "e2e-turn-1 ack 状态异常"; fi
all_outbox_sent() {
    rt_sql "SELECT count(*) AS c FROM outbox WHERE type='turn.event' AND status != 'sent'" | jq -e '.[0].c == 0' >/dev/null 2>&1
}
if wait_for 20 all_outbox_sent; then ok "runtime 本地 turn.event outbox 全部 sent（无 pending 残留）"; else bad "runtime outbox 存在未发送行"; fi

# 全量一致性：runtime 已发送事件集合 == 网关审计收到的 eventId 集合；无重复/无丢失
pg_sql "SELECT detail FROM agent.node_audit WHERE event_type='turn.event' ORDER BY id" > "$WORK/gateway-audit-events.jsonl"
python3 - "$RT_DB" "$WORK/gateway-audit-events.jsonl" > "$EVIDENCE_DIR/checks/reconnect-consistency.txt" <<'PY'
import json, sqlite3, sys
db, audit_path = sys.argv[1], sys.argv[2]
conn = sqlite3.connect(f"file:{db}?mode=ro", uri=True, timeout=5)
rows = conn.execute("SELECT id,event_id,status,payload FROM outbox WHERE type='turn.event' ORDER BY id").fetchall()
rt = {}
by_run = {}
for oid, eid, status, payload in rows:
    p = json.loads(payload)
    assert status == "sent", f"outbox row {oid} not sent"
    rt[eid] = p
    by_run.setdefault(p["runId"], []).append(p)
gw = {}
gw_all = 0
for line in open(audit_path, encoding="utf-8"):
    line = line.strip()
    if not line:
        continue
    d = json.loads(line)
    gw_all += 1
    eid = d["eventId"]
    if eid in gw:
        print(f"DUPLICATE gateway audit eventId={eid}")
    gw[eid] = d
missing_in_gw = sorted(set(rt) - set(gw))
extra_in_gw = sorted(set(gw) - set(rt))
dup_in_rt = len(rows) - len({r[1] for r in rows})
print(f"runtime_events={len(rows)} runtime_unique={len(rt)} gateway_audit_events={gw_all} gateway_unique={len(gw)} dup_in_rt={dup_in_rt} missing_in_gw={len(missing_in_gw)} extra_in_gw={len(extra_in_gw)}")
for rid, evs in sorted(by_run.items()):
    seqs = sorted(e["seq"] for e in evs)
    contiguous = seqs == list(range(1, len(seqs) + 1))
    terminals = [e for e in evs if e["kind"] == "terminal"]
    keys = sorted({(t.get("data") or {}).get("promptIdempotencyKey", "") for t in terminals})
    statuses = sorted({(t.get("data") or {}).get("status", "") for t in terminals})
    reasons = sorted({str((t.get("data") or {}).get("reason", "")) for t in terminals})
    print(f"run={rid} events={len(evs)} seq_contiguous={contiguous} terminal_keys={keys} terminal_statuses={statuses} terminal_reasons={reasons}")
    assert contiguous, f"run {rid} seq gap"
    assert terminals, f"run {rid} no terminal"
for key in ("e2e-turn-1", "e2e-turn-2", "e2e-turn-3"):
    oks = [e for e in rt.values() if e["kind"] == "terminal" and (e.get("data") or {}).get("promptIdempotencyKey") == key and (e.get("data") or {}).get("status") == "ok"]
    assert len(oks) == 1, f"{key} ok terminal count {len(oks)}"
    print(f"{key} ok_terminal_runs={[e['runId'] for e in oks]}")
# 慢 turn #2 在断线重连时被网关补发一次（delivered-but-unacked）：runtime processed_prompts 幂等去重，
# 回一条 status=duplicate 的 terminal（预期行为，eventId 全新、不算重复上送）。
dup_terms = [e for e in rt.values() if e["kind"] == "terminal" and (e.get("data") or {}).get("promptIdempotencyKey") == "e2e-turn-2" and (e.get("data") or {}).get("status") == "duplicate"]
print(f"turn2_duplicate_terminals={len(dup_terms)}")
assert len(dup_terms) >= 1, "expected duplicate terminal from re-delivered delivered-but-unacked prompt"
sys.exit(0 if not missing_in_gw and not extra_in_gw and dup_in_rt == 0 else 1)
PY
check "重连一致性：eventId 无重复/无丢失（runtime sent 集合 == 网关审计集合, seq 连续, 3 个 turn 均 ok）" grep -q "missing_in_gw=0 extra_in_gw=0" "$EVIDENCE_DIR/checks/reconnect-consistency.txt"
check "重连后无 turn.event.duplicate 审计（旧事件未重复上送）" test "$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.event.duplicate'")" = "0"

# ---------- 11.1 M4.1 网关重启后重复 sync.push：DB 幂等（accepted=0 duplicate=N，行数不变） ----------
printf '{"nodeId":"rt-00000000000000a1","name":"m41-sync-dup"}' > "$WORK/req-node2.json"
gw_api "$GW_PORT" POST /api/runtime/nodes "$WORK/req-node2.json" > "$WORK/resp-node2.json"
NODE2_ID="$(jq -r '.data.node.nodeId // empty' "$WORK/resp-node2.json")"
jq -r '.data.token.token // empty' "$WORK/resp-node2.json" > "$WORK/secrets/node2.token"
chmod 600 "$WORK/secrets/node2.token"
check "M4.1 创建第二个节点用于重复 sync.push（rt-00000000000000a1）" test -n "$NODE2_ID"
EVENT_COUNT_BEFORE="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
BOT_SEQ_BEFORE="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
pg_sql "SELECT json_agg(json_build_object('eventId',event_id,'type','turn.event','seq',seq,'payload',payload_json) ORDER BY bot_seq) FROM agent.v2_node_events WHERE bot_id='bot-e2e'" > "$WORK/m41-events.json"
python3 - "$WORK/secrets/node2.token" "$GW_PORT" "$WORK/m41-events.json" > "$EVIDENCE_DIR/checks/m4.1-duplicate-sync-ack.json" <<'PY'
import base64, json, os, socket, struct, sys

token = open(sys.argv[1], encoding="utf-8").read().strip()
port = int(sys.argv[2])
events = json.load(open(sys.argv[3], encoding="utf-8"))
node_id = "rt-00000000000000a1"
CRLF = "\r\n"

sock = socket.create_connection(("127.0.0.1", port), timeout=20)
sock.settimeout(20)
key = base64.b64encode(os.urandom(16)).decode()
req = CRLF.join([
    "GET /ws/v2/node HTTP/1.1",
    f"Host: 127.0.0.1:{port}",
    "Upgrade: websocket",
    "Connection: Upgrade",
    f"Sec-WebSocket-Key: {key}",
    "Sec-WebSocket-Version: 13",
    f"Authorization: Bearer {token}",
    "",
    "",
])
sock.sendall(req.encode())
buf = b""
while b"\r\n\r\n" not in buf:
    chunk = sock.recv(4096)
    if not chunk:
        raise SystemExit("handshake closed")
    buf += chunk
head, rest = buf.split(b"\r\n\r\n", 1)
assert head.startswith(b"HTTP/1.1 101"), head[:200]
pending = bytearray(rest)

def read_exact(n):
    while len(pending) < n:
        chunk = sock.recv(4096)
        if not chunk:
            raise SystemExit("socket closed")
        pending.extend(chunk)
    out = bytes(pending[:n])
    del pending[:n]
    return out

def send_text(text):
    data = text.encode()
    header = bytearray([0x81])
    n = len(data)
    if n < 126:
        header.append(0x80 | n)
    elif n < 65536:
        header.append(0x80 | 126)
        header.extend(struct.pack("!H", n))
    else:
        header.append(0x80 | 127)
        header.extend(struct.pack("!Q", n))
    mask = os.urandom(4)
    header.extend(mask)
    sock.sendall(bytes(header) + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

def recv_text():
    while True:
        b1, b2 = read_exact(2)
        opcode = b1 & 0x0F
        n = b2 & 0x7F
        masked = bool(b2 & 0x80)
        if n == 126:
            n = struct.unpack("!H", read_exact(2))[0]
        elif n == 127:
            n = struct.unpack("!Q", read_exact(8))[0]
        mask = read_exact(4) if masked else b""
        data = read_exact(n)
        if masked:
            data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
        if opcode == 1:
            return json.loads(data.decode())
        if opcode == 8:
            raise SystemExit("server closed")
        if opcode == 9:
            pong = bytearray([0x8A])
            if len(data) < 126:
                pong.append(0x80 | len(data))
            else:
                pong.append(0x80 | 126)
                pong.extend(struct.pack("!H", len(data)))
            mask = os.urandom(4)
            pong.extend(mask)
            sock.sendall(bytes(pong) + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

hello = {
    "v": 2, "type": "node.hello", "id": "hello-m41-dup", "ts": "2026-12-21T22:00:00Z",
    "nodeId": node_id,
    "data": {"protocolVersion": 2, "nodeVersion": "e2e", "platform": "linux-x64", "capabilities": ["bot.host"], "bots": []},
}
send_text(json.dumps(hello, separators=(",", ":")))
welcome = recv_text()
assert welcome.get("type") == "node.welcome", welcome
push = {
    "v": 2, "type": "sync.push", "id": "sync-m41-dup", "ts": "2026-12-21T22:00:00Z",
    "nodeId": node_id,
    "data": {"botId": "bot-e2e", "cursor": 0, "events": events},
}
send_text(json.dumps(push, separators=(",", ":")))
ack = None
for _ in range(10):
    frame = recv_text()
    if frame.get("type") == "sync.ack":
        ack = frame
        break
assert ack is not None, "no sync.ack"
print(json.dumps(ack, ensure_ascii=False))
sock.close()
PY
ACCEPTED_DUP="$(jq -r '.data.accepted' "$EVIDENCE_DIR/checks/m4.1-duplicate-sync-ack.json")"
DUPLICATE_DUP="$(jq -r '.data.duplicate' "$EVIDENCE_DIR/checks/m4.1-duplicate-sync-ack.json")"
EVENT_COUNT_AFTER="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
BOT_SEQ_AFTER="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
note "M4.1 duplicate sync.push: accepted=$ACCEPTED_DUP duplicate=$DUPLICATE_DUP rows_before=$EVENT_COUNT_BEFORE rows_after=$EVENT_COUNT_AFTER bot_seq_before=$BOT_SEQ_BEFORE bot_seq_after=$BOT_SEQ_AFTER"
check "M4.1 网关重启后重复 sync.push accepted=0 且全部 duplicate（N=$EVENT_COUNT_BEFORE）" test "$ACCEPTED_DUP" = "0" -a "$DUPLICATE_DUP" = "$EVENT_COUNT_BEFORE"
check "M4.1 重复事件不新增行、不消耗 bot_seq" test "$EVENT_COUNT_AFTER" = "$EVENT_COUNT_BEFORE" -a "$BOT_SEQ_AFTER" = "$BOT_SEQ_BEFORE"
check "M4.1 重复上送审计记录 turn.event.duplicate（N 条）" test "$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.event.duplicate'")" = "$EVENT_COUNT_BEFORE"
CURSOR_AFTER="$(rt_sql "SELECT COALESCE(MAX(last_sent_id),0) AS c FROM node_cursor" | jq -r '.[0].c')"
note "cursor after reconnect: before=$CURSOR_BEFORE after=$CURSOR_AFTER"
check "重连后 node_cursor 单调推进（after >= before）" test "$CURSOR_AFTER" -ge "$CURSOR_BEFORE"
jq -s 'map(select(.event=="request"))' "$MOCK_LOG" > "$EVIDENCE_DIR/checks/mock-llm-requests-final.json"
check "mock LLM 收到 3 个标记请求且全部 auth=provider/model=providerId" jq -e --arg pid "$PROVIDER_ID" 'length >= 3 and any(.[]; (.markers | index("hello")) != null) and any(.[]; (.markers | index("slow")) != null) and any(.[]; (.markers | index("offline")) != null) and all(.[]; .model == $pid and .auth == "provider")' "$EVIDENCE_DIR/checks/mock-llm-requests-final.json"
check "mock 慢请求已释放并返回（slow_released=true）" bash -c 'jq -s "any(.[]; .event == \"slow_released\" and .released == true)" "$0" | grep -q true' "$MOCK_LOG"

# 网关审计 detail 不得含明文凭据（写临时文件后用 python 扫描，不经 argv 传密钥）
pg_sql "SELECT detail FROM agent.node_audit" > "$WORK/audit-details.txt"
python3 - "$WORK/audit-details.txt" "$WORK/secrets/node.token" "$WORK/secrets/provider.key" "$WORK/secrets/fallback.key" > "$EVIDENCE_DIR/checks/plaintext-scan-audit.txt" <<'PY'
import sys
data = open(sys.argv[1], "rb").read()
bad = 0
for name, path in zip(("node_token", "provider_key", "fallback_key"), sys.argv[2:]):
    val = open(path, encoding="utf-8").read().strip()
    if val and val.encode() in data:
        print("HIT audit detail contains " + name)
        bad += 1
print("audit_plaintext_hits=" + str(bad))
sys.exit(1 if bad else 0)
PY
check "网关 node_audit detail 无 token/provider key/fallback key 明文" grep -q "audit_plaintext_hits=0" "$EVIDENCE_DIR/checks/plaintext-scan-audit.txt"

# ---------- 11.1.5 旧 runtime /ws/device 上线（为浏览器入口提供可解析的工作环境） ----------
# 隔离网关 WS_CLOUD_DESKTOP=0 且无 Docker，浏览器 attach 会回退到「用户自己添加且在线」的终端；
# 这里先起一个旧 runtime 设备（/ws/device，与 v2 节点无关），让 M4.2 的浏览器等价 WS 客户端能真正附着会话。
printf '{"label":"e2e-legacy","osHint":"linux"}' > "$WORK/req-device1.json"
gw_api "$GW_PORT" POST /api/runtime/devices "$WORK/req-device1.json" > "$WORK/resp-device1.json"
check "POST /api/runtime/devices 签发旧设备令牌" jq -e '.ok == true and (.data.token | length > 10)' "$WORK/resp-device1.json"
"$UTIL" extract "$WORK/resp-device1.json" data.token "$WORK/secrets/legacy1.token" > /dev/null
"$UTIL" write-legacy-config "$WORK/legacy-config.json" "ws://127.0.0.1:${GW_PORT}/ws/device?userId=local" "$WORK/secrets/legacy1.token" "$WORK/legacy-workspace"
mkdir -p "$WORK/legacy-workspace"
runtime_env "$WORK/legacy-home" "$RUNTIME_BIN" --config "$WORK/legacy-config.json" >> "$LEGACY_LOG" 2>&1 &
LEGACY_PID=$!
if wait_for 20 grep -q "connected deviceId=$LEGACY_ID" "$LEGACY_LOG"; then ok "旧 runtime 默认模式连接新网关 /ws/device 成功（connected deviceId=$LEGACY_ID）"; else bad "旧 runtime /ws/device 连接失败"; fi
legacy_bound() {
  gw_api "$GW_PORT" GET /api/runtime/devices | jq -e --arg id "$LEGACY_ID" '.ok == true and any(.data.devices[]; .deviceId == $id)' >/dev/null 2>&1
}
if wait_for 15 legacy_bound; then ok "旧设备经 /ws/device 完成 register+claim（设备列表含 deviceId=$LEGACY_ID）"; else bad "旧设备未在网关登记"; fi

# ---------- 11.2 M4.2 浏览器等价 WS 客户端：实时桥接 v4 ↔ v2 / 重复幂等 / 重连历史 / abort 取消 ----------
# 用 python3 标准库裸 WebSocket（同浏览器 /ws 握手：Cookie + 同源 Origin），不引入外部依赖。
WS_PROMPT_CLIENT_ID="ws-browser-1"
WS_ABORT_CLIENT_ID="ws-abort-1"
WS_JSON="$EVIDENCE_DIR/checks/m4.2-browser-ws.json"
WS_DEBUG="$EVIDENCE_DIR/checks/m4.2-browser-ws-debug.txt"
: > "$WS_DEBUG"
BOT_SEQ_BEFORE_WS="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
REPLAY_BEFORE_WS="$(pg_sql "SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND id LIKE 'v2:%'")"
MOCK_BEFORE_WS="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
rm -f "$WORK/mock/release.flag" "$WORK/mock/slow.waiting"
WS_STDERR="$EVIDENCE_DIR/checks/m4.2-browser-ws-stderr.txt"
: > "$WS_STDERR"
if python3 - "$GW_PORT" "$WORK/cookie-$GW_PORT.jar" "$WS_PROMPT_CLIENT_ID" "$WS_ABORT_CLIENT_ID" \
  "$MOCK_LOG" "$WORK/mock/slow.waiting" "$WORK/mock/release.flag" "$WS_JSON" "$WS_DEBUG" <<'PY' >/dev/null 2>"$WS_STDERR"
import base64, json, os, socket, struct, sys, time

port = int(sys.argv[1])
jar = sys.argv[2]
prompt_client_id = sys.argv[3]
abort_client_id = sys.argv[4]
mock_log = sys.argv[5]
slow_wait = sys.argv[6]
release_flag = sys.argv[7]
out_path = sys.argv[8]
debug_path = sys.argv[9]
SESSION = "sess-e2e-1"
BOT = "bot-e2e"
PROMPT_TEXT = "ws-browser e2e turn"
ABORT_TEXT = "slow-marker ws abort e2e"
CRLF = "\r\n"
BOT_TYPES = ("item.started", "item.delta", "item.completed", "turn.terminal")
state = {"phase": "init"}


def debug(msg):
    with open(debug_path, "a", encoding="utf-8") as f:
        f.write(f"[{state['phase']}] {msg}\n")


try:
    jar_text = open(jar, encoding="utf-8").read()
except OSError as exc:
    debug("cookie jar unreadable: %s" % type(exc).__name__)
    raise
debug("cookie jar path=" + jar + " bytes=" + str(len(jar_text)))
cookies = []
for raw in jar_text.splitlines(True):
    line = raw.rstrip("\r\n")
    if line.startswith("#HttpOnly_"):
        line = line[len("#HttpOnly_"):]
    elif line.startswith("#") or not line.strip():
        continue
    parts = line.split("\t")
    if len(parts) >= 7:
        cookies.append(parts[5] + "=" + parts[6])
assert cookies, "login cookie jar empty"


def count_requests():
    n = 0
    with open(mock_log, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                rec = json.loads(line)
            except Exception:
                continue
            if rec.get("event") == "request":
                n += 1
    return n


class WS:
    def __init__(self):
        self.pending = bytearray()
        self.sock = socket.create_connection(("127.0.0.1", port), timeout=30)
        key = base64.b64encode(os.urandom(16)).decode()
        req = CRLF.join([
            "GET /ws?userId=local&channel=web HTTP/1.1",
            "Host: 127.0.0.1:%d" % port,
            "Origin: http://127.0.0.1:%d" % port,
            "Upgrade: websocket",
            "Connection: Upgrade",
            "Sec-WebSocket-Key: " + key,
            "Sec-WebSocket-Version: 13",
            "Cookie: " + "; ".join(cookies),
            "",
            "",
        ])
        self.sock.sendall(req.encode())
        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise AssertionError("ws handshake closed")
            buf += chunk
        head, rest = buf.split(b"\r\n\r\n", 1)
        assert head.startswith(b"HTTP/1.1 101"), head[:160]
        self.pending.extend(rest)

    def _read(self, n, deadline):
        while len(self.pending) < n:
            remaining = deadline - time.time()
            if remaining <= 0:
                raise socket.timeout("deadline")
            self.sock.settimeout(remaining)
            chunk = self.sock.recv(4096)
            if not chunk:
                raise AssertionError("ws closed")
            self.pending.extend(chunk)
        out = bytes(self.pending[:n])
        del self.pending[:n]
        return out

    def _send(self, obj):
        data = json.dumps(obj, separators=(",", ":")).encode()
        header = bytearray([0x81])
        if len(data) < 126:
            header.append(0x80 | len(data))
        elif len(data) < 65536:
            header.append(0x80 | 126)
            header.extend(struct.pack("!H", len(data)))
        else:
            header.append(0x80 | 127)
            header.extend(struct.pack("!Q", len(data)))
        mask = os.urandom(4)
        header.extend(mask)
        self.sock.sendall(bytes(header) + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def recv(self, timeout):
        deadline = time.time() + timeout
        while True:
            b1, b2 = self._read(2, deadline)
            opcode = b1 & 0x0F
            n = b2 & 0x7F
            masked = bool(b2 & 0x80)
            if n == 126:
                n = struct.unpack("!H", self._read(2, deadline))[0]
            elif n == 127:
                n = struct.unpack("!Q", self._read(8, deadline))[0]
            mask = self._read(4, deadline) if masked else b""
            data = self._read(n, deadline)
            if masked:
                data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
            if opcode == 1:
                return json.loads(data.decode())
            if opcode == 8:
                raise AssertionError("server closed ws")
            if opcode == 9:
                pong = bytearray([0x8A])
                pong.append(0x80 | len(data))
                pong.extend(struct.pack("!B", 0))
                self.sock.sendall(bytes(pong))
            continue

    def close(self):
        try:
            self.sock.close()
        except OSError:
            pass


def collect(ws, stop, idle=20.0, total=120.0):
    got = []
    deadline = time.time() + total
    while time.time() < deadline:
        try:
            env = ws.recv(min(idle, max(0.1, deadline - time.time())))
        except socket.timeout:
            break
        if env is None:
            continue
        got.append(env)
        if stop(env):
            return got, True
    return got, False


def attach(ws):
    ready, okready = collect(ws, lambda e: e.get("type") == "channel.ready", idle=15, total=20)
    if not okready:
        debug("ready frames=" + json.dumps(ready, ensure_ascii=False)[:1200])
        raise AssertionError("no channel.ready")
    assert any(e.get("protocolVersion") == 4 for e in ready), "channel.ready not v4"
    ws._send({"type": "listen", "sessionId": SESSION})
    att, okatt = collect(
        ws,
        lambda e: e.get("type") == "session.ready" and e.get("sessionId") == SESSION,
        idle=20, total=25,
    )
    if not okatt:
        debug("attach frames=" + json.dumps(att, ensure_ascii=False)[:1200])
        raise AssertionError("no session.ready for " + SESSION)
    snap = [e for e in ready + att if e.get("type") == "session.snapshot" and e.get("sessionId") == SESSION]
    assert snap, "no session.snapshot on attach"
    return ready + att


def bot_events(envs):
    return [e for e in envs if e.get("sessionId") == SESSION and e.get("type") in BOT_TYPES]


def check_stream(evs, want_prompt_key):
    assert evs, "no bot events"
    pv = sorted({e.get("protocolVersion") for e in evs})
    assert pv == [4], pv
    assert all(e.get("sessionId") == SESSION for e in evs)
    run_ids = sorted({e.get("runId") for e in evs})
    assert len(run_ids) == 1, run_ids
    run_id = run_ids[0]
    assert run_id.startswith("gw-"), run_id
    seqs = [e.get("seq") for e in evs]
    assert all(isinstance(s, int) and s >= 1 for s in seqs), seqs
    assert seqs == sorted(set(seqs)), seqs
    event_ids = [e.get("eventId") for e in evs]
    assert len(event_ids) == len(set(event_ids)), "dup eventId"
    types = [e.get("type") for e in evs]
    assert "item.started" in types and "item.completed" in types, types
    assert "item.delta" in types, types
    assert all((e.get("kind") == "delta") == (e.get("type") == "item.delta") for e in evs), [
        (e.get("type"), e.get("kind")) for e in evs
    ]
    terms = [e for e in evs if e.get("type") == "turn.terminal"]
    assert len(terms) == 1, types
    tdata = terms[0].get("data") or {}
    key = tdata.get("promptIdempotencyKey") or tdata.get("idempotencyKey")
    assert key == want_prompt_key, (key, want_prompt_key)
    return run_id, seqs, types, tdata


doc = {"session": SESSION, "bot": BOT}
try:
    # --- A. prompt → v4 实时帧（runId 一致、seq 单调、terminal status=ok） ---
    state["phase"] = "prompt"
    ws = WS()
    attach(ws)
    want_key = f"{BOT}:{SESSION}:{prompt_client_id}"
    ws._send({"type": "prompt", "sessionId": SESSION, "text": PROMPT_TEXT, "clientMsgId": prompt_client_id})
    envs, done = collect(
        ws, lambda e: e.get("type") == "turn.terminal" and e.get("sessionId") == SESSION, idle=30, total=120
    )
    state["frames"] = envs
    assert done, "prompt turn.terminal timeout"
    evs = bot_events(envs)
    run_id, seqs, types, tdata = check_stream(evs, want_key)
    assert (tdata.get("status") or "") == "ok", tdata
    errors = [e for e in envs if e.get("type") == "session.error"]
    assert not errors, [e.get("data") for e in errors]
    doc["prompt"] = {
        "clientMsgId": prompt_client_id,
        "runId": run_id,
        "protocolVersions": sorted({e.get("protocolVersion") for e in evs}),
        "seqs": seqs,
        "types": types,
        "kinds": [e.get("kind") for e in evs],
        "eventIds": [e.get("eventId") for e in evs],
        "count": len(evs),
        "started": types.count("item.started"),
        "completed": types.count("item.completed"),
        "delta": types.count("item.delta"),
        "terminalStatus": tdata.get("status"),
        "terminalReason": str(tdata.get("reason") or ""),
        "promptKey": tdata.get("promptIdempotencyKey") or tdata.get("idempotencyKey"),
    }

    # --- B. 客户端重复发送同一 prompt（同一 clientMsgId）不再触发模型调用、不再推帧 ---
    state["phase"] = "duplicate"
    mock_before = count_requests()
    ws._send({"type": "prompt", "sessionId": SESSION, "text": PROMPT_TEXT, "clientMsgId": prompt_client_id})
    dup_envs = []
    deadline = time.time() + 5
    while time.time() < deadline:
        try:
            env = ws.recv(min(2.0, max(0.1, deadline - time.time())))
        except socket.timeout:
            break
        if env is None:
            continue
        if env.get("sessionId") == SESSION and env.get("type") in BOT_TYPES + ("session.error",):
            dup_envs.append(env)
    mock_after = count_requests()
    assert not dup_envs, [e.get("type") for e in dup_envs]
    assert mock_before == mock_after, (mock_before, mock_after)
    doc["duplicate"] = {"mockBefore": mock_before, "mockAfter": mock_after, "newEvents": len(dup_envs)}
    ws.close()

    # --- C. 刷新/重连：新连接重新 attach，会话历史（replay 由 bash 侧断言）仍可读 ---
    state["phase"] = "reconnect"
    ws2 = WS()
    attach(ws2)
    ws2.close()

    # --- D. abort：慢 turn 在跑时取消，terminal status=cancelled（协作式取消 + release 释放） ---
    state["phase"] = "abort"
    for p in (release_flag, slow_wait):
        try:
            os.remove(p)
        except OSError:
            pass
    ws3 = WS()
    attach(ws3)
    ws3._send({"type": "prompt", "sessionId": SESSION, "text": ABORT_TEXT, "clientMsgId": abort_client_id})
    seen = []
    deadline = time.time() + 60
    blocked = False
    while time.time() < deadline:
        if os.path.exists(slow_wait):
            blocked = True
            break
        try:
            env = ws3.recv(0.3)
        except socket.timeout:
            env = None
        if env is not None:
            seen.append(env)
    assert blocked, "mock slow request never blocked (abort race)"
    ws3._send({"type": "abort", "sessionId": SESSION})
    prog, got_cancel = collect(
        ws3,
        lambda e: e.get("type") == "turn.progress" and (e.get("data") or {}).get("phase") == "cancelling",
        idle=15, total=25,
    )
    assert got_cancel, [e.get("type") for e in prog]
    with open(release_flag, "w", encoding="utf-8") as f:
        f.write("ws-browser\n")
    tail, done = collect(
        ws3, lambda e: e.get("type") == "turn.terminal" and e.get("sessionId") == SESSION, idle=30, total=120
    )
    assert done, "abort terminal timeout"
    avs = bot_events(seen + prog + tail)
    abort_run = sorted({e.get("runId") for e in avs})
    assert len(abort_run) == 1 and abort_run[0].startswith("gw-"), abort_run
    abort_run = abort_run[0]
    assert abort_run != run_id, (abort_run, run_id)
    aterms = [e for e in avs if e.get("type") == "turn.terminal"]
    assert len(aterms) == 1, [e.get("type") for e in avs]
    adata = aterms[0].get("data") or {}
    assert (adata.get("status") or "") == "cancelled", adata
    assert str(adata.get("reason") or "") == "cancelled", adata
    assert all((e.get("kind") == "delta") == (e.get("type") == "item.delta") for e in avs)
    aseq = [e.get("seq") for e in avs]
    assert all(isinstance(s, int) and s >= 1 for s in aseq) and aseq == sorted(set(aseq)), aseq
    offline = [
        e for e in seen + prog + tail
        if e.get("type") == "session.error" and (e.get("data") or {}).get("code") == "v2_node_offline"
    ]
    assert not offline, "unexpected v2_node_offline"
    doc["abort"] = {
        "clientMsgId": abort_client_id,
        "runId": abort_run,
        "cancellingProgress": True,
        "progressRunId": next(
            (e.get("runId") for e in prog if e.get("type") == "turn.progress"), None
        ),
        "types": [e.get("type") for e in avs],
        "seqs": aseq,
        "eventCount": len(avs),
        "terminalStatus": adata.get("status"),
        "terminalReason": str(adata.get("reason") or ""),
        "promptKey": adata.get("promptIdempotencyKey") or adata.get("idempotencyKey"),
    }
    ws3.close()
    doc["ok"] = True
except Exception as exc:  # noqa: BLE001 - 失败时写调试摘要（不含凭据/正文）
    doc["ok"] = False
    doc["error"] = f"{type(exc).__name__}: {exc}"
    debug("FAILED " + doc["error"] + " phase=" + str(state.get("phase")))
    frames = state.get("frames") or []
    doc["frames"] = [
        {
            "type": f.get("type"),
            "kind": f.get("kind"),
            "sessionId": f.get("sessionId"),
            "runId": f.get("runId"),
            "seq": f.get("seq"),
            "error": f.get("error"),
            "message": (f.get("message") or "")[:200] if isinstance(f.get("message"), str) else f.get("message"),
            "code": (f.get("data") or {}).get("code") if isinstance(f.get("data"), dict) else None,
        }
        for f in frames[-40:]
    ]
    debug("frames=" + json.dumps(doc["frames"], ensure_ascii=False)[:4000])
    try:
        with open(out_path, "w", encoding="utf-8") as f:
            json.dump(doc, f, ensure_ascii=False, indent=2)
    except OSError:
        pass
    raise SystemExit(1)

with open(out_path, "w", encoding="utf-8") as f:
    json.dump(doc, f, ensure_ascii=False, indent=2)
PY
then
  ok "M4.2 浏览器等价 WS 全链路（prompt 实时帧 / 重复幂等 / 重连历史 / abort 取消）"
else
  bad "M4.2 浏览器等价 WS 全链路（prompt 实时帧 / 重复幂等 / 重连历史 / abort 取消）"
fi

WS_RUN_ID="$(jq -r '.prompt.runId // ""' "$WS_JSON" 2>/dev/null || true)"
ABORT_RUN_ID="$(jq -r '.abort.runId // ""' "$WS_JSON" 2>/dev/null || true)"
note "M4.2 browser ws: prompt_run=$WS_RUN_ID abort_run=$ABORT_RUN_ID prompt_seq=$(jq -c '.prompt.seqs' "$WS_JSON" 2>/dev/null || echo null)"
check "M4.2 浏览器 prompt 帧均为 v4、runId 以 gw- 开头（网关生成下发）" jq -e '.ok == true and (.prompt.protocolVersions == [4]) and (.prompt.runId | startswith("gw-"))' "$WS_JSON"
check "M4.2 prompt 收到 item.delta（kind=delta，只推 WS）与 item.started/item.completed 快照" jq -e '.prompt.delta >= 1 and .prompt.started >= 1 and .prompt.completed >= 1 and .prompt.terminalStatus == "ok"' "$WS_JSON"
check "M4.2 prompt 的 6 条 turn.event 全部落 v2_node_events（同一 runId）" test "$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE run_id='$WS_RUN_ID'")" = "6"
WS_PROMPT_ND="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE run_id='$WS_RUN_ID' AND kind<>'delta'")"
WS_PROMPT_PROJ="$(pg_sql "SELECT count(*) FROM agent.session_events se JOIN agent.v2_node_events e ON se.id='v2:'||e.event_id WHERE e.run_id='$WS_RUN_ID' AND e.kind<>'delta'")"
WS_PROMPT_DELTA_PROJ="$(pg_sql "SELECT count(*) FROM agent.session_events se JOIN agent.v2_node_events e ON se.id='v2:'||e.event_id WHERE e.run_id='$WS_RUN_ID' AND e.kind='delta'")"
note "M4.2 prompt projection: non_delta=$WS_PROMPT_ND projected=$WS_PROMPT_PROJ delta_projected=$WS_PROMPT_DELTA_PROJ"
check "M4.2 prompt 的非 delta 事件全部投影到 session_events（delta 一条都不落库）" test "$WS_PROMPT_PROJ" = "$WS_PROMPT_ND" -a "$WS_PROMPT_DELTA_PROJ" = "0" -a "$WS_PROMPT_ND" -ge 3
check "M4.2 重复 prompt（同一 clientMsgId）不触发第二次模型调用、不推新帧" jq -e '.duplicate.newEvents == 0 and .duplicate.mockBefore == .duplicate.mockAfter' "$WS_JSON"
check "M4.2 重复 prompt 未重复下发节点（node_audit turn.prompt 计数=1）" test "$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.prompt' AND detail::jsonb->>'idempotencyKey'='bot-e2e:sess-e2e-1:$WS_PROMPT_CLIENT_ID'")" = "1"
REPLAY_AFTER_WS="$(pg_sql "SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND id LIKE 'v2:%'")"
gw_api "$GW_PORT" GET "/api/sessions/replay?sessionId=sess-e2e-1&compact=0" > "$EVIDENCE_DIR/checks/m4.2-session-replay.json"
check "M4.2 重连后会话历史可读（replay 含本次 terminal status=ok/runId，source=db，无 delta）" python3 - "$EVIDENCE_DIR/checks/m4.2-session-replay.json" "$WS_RUN_ID" "$REPLAY_AFTER_WS" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
run_id = sys.argv[2]
want = int(sys.argv[3])
assert doc.get("ok") is True, doc
data = doc["data"]
envs = data.get("envelopes") or []
assert len(envs) == want, (len(envs), want)
assert data.get("source") == "db" and data.get("compact") is False, data
assert not any(e.get("type") == "item.delta" for e in envs)
hit = [e for e in envs if e.get("runId") == run_id and e.get("kind") == "terminal" and (e.get("data") or {}).get("status") == "ok"]
assert len(hit) == 1, hit
raise SystemExit(0)
PY
WS_PROJECTED_TOTAL="$(pg_sql "SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND id LIKE 'v2:%'")"
ABORT_ND_PRE="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE run_id='$ABORT_RUN_ID' AND kind<>'delta'")"
check "M4.2 重连后历史投影行数 = 前值 + prompt 非 delta + abort 非 delta（前值 $REPLAY_BEFORE_WS）" test "$WS_PROJECTED_TOTAL" = "$((REPLAY_BEFORE_WS + WS_PROMPT_PROJ + ABORT_ND_PRE))"
ABORT_TERM="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE run_id='$ABORT_RUN_ID' AND kind='terminal' AND payload_json->'data'->>'status'='cancelled' AND payload_json->'data'->>'reason'='cancelled'")"
check "M4.2 abort 的 terminal 落 v2_node_events（status=cancelled, reason=cancelled）" test "$ABORT_TERM" = "1"
ABORT_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.cancel' AND detail::jsonb->>'runId'='$ABORT_RUN_ID' AND (detail::jsonb->>'sent')='true'")"
check "M4.2 abort 转发的 turn.cancel 审计带正确 runId 且 sent=true" test "$ABORT_AUDIT" = "1"
ABORT_ND="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE run_id='$ABORT_RUN_ID' AND kind<>'delta'")"
ABORT_PROJ="$(pg_sql "SELECT count(*) FROM agent.session_events se JOIN agent.v2_node_events e ON se.id='v2:'||e.event_id WHERE e.run_id='$ABORT_RUN_ID'")"
check "M4.2 abort run 的非 delta 事件同样投影进 session_events" test "$ABORT_PROJ" = "$ABORT_ND" -a "$ABORT_ND" -ge 2
BOT_SEQ_AFTER_WS="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
ABORT_ROWS="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE run_id='$ABORT_RUN_ID'")"
check "M4.2 bot_seq 只被两条浏览器 turn 推进（+6 与 +$ABORT_ROWS，重复 prompt 0 条）" test "$BOT_SEQ_AFTER_WS" = "$((BOT_SEQ_BEFORE_WS + 6 + ABORT_ROWS))"
MOCK_AFTER_WS="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
check "M4.2 浏览器两次真实开口共 2 次模型调用（重复 prompt 0 次）" test "$((MOCK_AFTER_WS - MOCK_BEFORE_WS))" = "2"
check "M4.2 abort 路径无 v2_node_offline 误报、turn.progress(phase=cancelling) 已推给浏览器" jq -e '.abort.cancellingProgress == true and .abort.terminalStatus == "cancelled" and .abort.terminalReason == "cancelled"' "$WS_JSON"

# ---------- 11.3. M4.3 审计查询 API + PATCH 改名 + 令牌轮换（先红后绿） ----------
# Web 节点管理页（/settings/nodes）走的就是这组接口：列表 online/assignedBotCount、审计分页与读时脱敏、
# PATCH 改名、token 轮换（旧令牌立即失效、新令牌可重连）。本段只用网关 API + 库内断言，不打印任何令牌明文。
gw_status() { # gw_status <method> <path> [body-file] -> HTTP 状态码（不输出响应体）
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -sS --max-time 15 -o /dev/null -w '%{http_code}' -b "$WORK/cookie-$GW_PORT.jar" \
      -H 'Content-Type: application/json' -X "$method" --data-binary @"$body" \
      "http://127.0.0.1:$GW_PORT$path"
  else
    curl -sS --max-time 15 -o /dev/null -w '%{http_code}' -b "$WORK/cookie-$GW_PORT.jar" \
      -X "$method" "http://127.0.0.1:$GW_PORT$path"
  fi
}
M43_CHECKS="$EVIDENCE_DIR/checks"

# --- 列表：online 来自 hub 连接表，assignedBotCount 来自 bots.owner_node_id ---
M43_NODE_LIST="$M43_CHECKS/m4.3-node-list.json"
gw_api "$GW_PORT" GET /api/runtime/nodes > "$M43_NODE_LIST"
check "M4.3 节点列表 online=true 且 assignedBotCount>=1（$NODE_ID）" jq -e --arg nid "$NODE_ID" \
  '.ok == true and any(.data[]; .nodeId == $nid and .online == true and .assignedBotCount >= 1)' "$M43_NODE_LIST"
check "M4.3 节点列表仍不返回 token 明文" bash -c '! grep -qF -f "$0" "$1"' "$WORK/secrets/node.token" "$M43_NODE_LIST"

# --- 审计查询：默认倒序 + provider.push / turn.event 都在 ---
M43_AUDIT_ALL="$M43_CHECKS/m4.3-audit-all.json"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID/audit?limit=200" > "$M43_AUDIT_ALL"
check "M4.3 审计查询返回 items 且含 provider.push / turn.event" jq -e '
  .ok == true and (.data.items | length) > 0
  and any(.data.items[]; .eventType == "provider.push")
  and any(.data.items[]; .eventType == "turn.event")' "$M43_AUDIT_ALL"
check "M4.3 审计行按 id 倒序（id DESC）" jq -e '[.data.items[].id] as $ids | ($ids == ($ids | sort | reverse))' "$M43_AUDIT_ALL"
check "M4.3 审计 detail 的敏感键一律脱敏为 ***" jq -e '
  [.data.items[].detail | objects | to_entries[]
   | select((.key | test("(?i)(token|secret|password|api_?key|authorization)")) and (.value != "***"))] | length == 0' "$M43_AUDIT_ALL"
python3 - "$WORK/secrets" "$M43_AUDIT_ALL" > "$M43_CHECKS/m4.3-audit-sanitized.txt" <<'PY'
import os, re, sys
secrets_dir, paths = sys.argv[1], sys.argv[2:]
needles = {}
for name in ("node.token", "provider.key", "fallback.key", "secretbox.key"):
    p = os.path.join(secrets_dir, name)
    if os.path.exists(p):
        val = open(p, encoding="utf-8").read().strip()
        if val:
            needles[name] = val
patterns = [re.compile(r"nt_[A-Za-z0-9_\-]{16,}"), re.compile(r"nv1:[A-Za-z0-9+/=_\-]+")]
hits = []
for path in paths:
    data = open(path, encoding="utf-8").read()
    for name, val in needles.items():
        if val in data:
            hits.append(f"{os.path.basename(path)}:{name}")
    for pat in patterns:
        if pat.search(data):
            hits.append(f"{os.path.basename(path)}:pattern")
for h in hits:
    print("HIT " + h)
print(f"audit_plaintext_hits={len(hits)}")
sys.exit(1 if hits else 0)
PY
check "M4.3 审计响应无 token/密钥明文与 nt_/nv1: 字面量" grep -q "audit_plaintext_hits=0" "$M43_CHECKS/m4.3-audit-sanitized.txt"

# --- 审计分页：limit / beforeId / eventType / 上限收敛 / 参数校验 ---
M43_PAGE1="$M43_CHECKS/m4.3-audit-page1.json"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID/audit?limit=3" > "$M43_PAGE1"
check "M4.3 审计分页 limit=3 返回 3 行且 nextBeforeId>0" jq -e '(.data.items | length) == 3 and (.data.nextBeforeId > 0)' "$M43_PAGE1"
M43_NEXT_BEFORE="$(jq -r '.data.nextBeforeId' "$M43_PAGE1")"
M43_PAGE2="$M43_CHECKS/m4.3-audit-page2.json"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID/audit?limit=3&beforeId=$M43_NEXT_BEFORE" > "$M43_PAGE2"
check "M4.3 beforeId 续页只返回更早的行（id < $M43_NEXT_BEFORE）" jq -e --argjson before "$M43_NEXT_BEFORE" \
  '(.data.items | length) > 0 and all(.data.items[]; .id < $before)' "$M43_PAGE2"
M43_AUDIT_TURN="$M43_CHECKS/m4.3-audit-turn-event.json"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID/audit?limit=200&eventType=turn.event" > "$M43_AUDIT_TURN"
check "M4.3 eventType=turn.event 过滤生效（无其它事件混入）" jq -e \
  '(.data.items | length) > 0 and all(.data.items[]; .eventType == "turn.event")' "$M43_AUDIT_TURN"
M43_AUDIT_MAX="$M43_CHECKS/m4.3-audit-max.json"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID/audit?limit=500" > "$M43_AUDIT_MAX"
check "M4.3 limit=500 收敛到上限 200 且不报错" jq -e '.ok == true and (.data.items | length) <= 200' "$M43_AUDIT_MAX"
check "M4.3 limit 非整数返回 400" test "$(gw_status GET "/api/runtime/nodes/$NODE_UUID/audit?limit=abc")" = "400"
check "M4.3 beforeId 非整数返回 400" test "$(gw_status GET "/api/runtime/nodes/$NODE_UUID/audit?beforeId=abc")" = "400"
check "M4.3 POST 审计路径返回 405" test "$(gw_status POST "/api/runtime/nodes/$NODE_UUID/audit")" = "405"
M43_UNAUTH_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
  "http://127.0.0.1:$GW_PORT/api/runtime/nodes/$NODE_UUID/audit")"
check "M4.3 未登录审计查询返回 401（HTTP $M43_UNAUTH_CODE）" test "$M43_UNAUTH_CODE" = "401"
check "M4.3 未知/他人节点审计返回 404" test "$(gw_status GET "/api/runtime/nodes/00000000-0000-0000-0000-000000000000/audit")" = "404"

# --- PATCH 改名：成功 + 边界（65 字符 / 全空白 / 非法 JSON / 集合路径 / 未知节点） ---
printf '{"name":"e2e-node-m43"}' > "$WORK/req-rename.json"
M43_RENAME="$M43_CHECKS/m4.3-rename.json"
gw_api "$GW_PORT" PATCH "/api/runtime/nodes/$NODE_UUID" "$WORK/req-rename.json" > "$M43_RENAME"
check "M4.3 PATCH 改名成功（name=e2e-node-m43）" jq -e '.ok == true and .data.name == "e2e-node-m43"' "$M43_RENAME"
M43_RENAME_ID="$(jq -r '.data.id' "$M43_RENAME")"
gw_api "$GW_PORT" GET "/api/runtime/nodes/$M43_RENAME_ID" > "$M43_CHECKS/m4.3-node-after-rename.json"
check "M4.3 PATCH 后详情接口名称同步" jq -e '.ok == true and .data.name == "e2e-node-m43"' "$M43_CHECKS/m4.3-node-after-rename.json"
python3 - "$WORK/req-rename-long.json" <<'PY'
import json, sys
json.dump({"name": "n" * 65}, open(sys.argv[1], "w", encoding="utf-8"))
PY
check "M4.3 改名 65 字符返回 400" test "$(gw_status PATCH "/api/runtime/nodes/$NODE_UUID" "$WORK/req-rename-long.json")" = "400"
printf '{"name":"   "}' > "$WORK/req-rename-blank.json"
check "M4.3 改名全空白返回 400" test "$(gw_status PATCH "/api/runtime/nodes/$NODE_UUID" "$WORK/req-rename-blank.json")" = "400"
printf '{"name":' > "$WORK/req-rename-bad.json"
check "M4.3 改名非法 JSON 返回 400" test "$(gw_status PATCH "/api/runtime/nodes/$NODE_UUID" "$WORK/req-rename-bad.json")" = "400"
check "M4.3 PATCH 集合路径返回 405" test "$(gw_status PATCH /api/runtime/nodes "$WORK/req-rename.json")" = "405"
check "M4.3 改名未知节点返回 404" test "$(gw_status PATCH "/api/runtime/nodes/00000000-0000-0000-0000-000000000000" "$WORK/req-rename.json")" = "404"
printf '{"name":"e2e-node"}' > "$WORK/req-rename-restore.json"
gw_api "$GW_PORT" PATCH "/api/runtime/nodes/$NODE_UUID" "$WORK/req-rename-restore.json" > "$M43_CHECKS/m4.3-rename-restore.json"
check "M4.3 改回原名 e2e-node（不影响后续口径）" jq -e '.ok == true and .data.name == "e2e-node"' "$M43_CHECKS/m4.3-rename-restore.json"

# --- 令牌轮换：旧令牌 401、新令牌可重连；新明文不进审计/日志/证据目录 ---
cp "$WORK/secrets/node.token" "$WORK/secrets/node.token.old"
printf '{"rotate":true}' > "$WORK/req-token-rotate.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/tokens" "$WORK/req-token-rotate.json" > "$WORK/resp-token-rotate.json"
check "M4.3 轮换令牌返回一次性明文与新前缀（响应不落证据目录）" jq -e \
  '(.data.token.token | length) > 20 and (.data.token.tokenPrefix | length) > 0 and .data.token.rotatedFrom != null' "$WORK/resp-token-rotate.json"
"$UTIL" extract "$WORK/resp-token-rotate.json" data.token.token "$WORK/secrets/node.token" > /dev/null
M43_NEW_PREFIX="$(python3 - "$WORK/secrets/node.token" <<'PY'
import sys
print(open(sys.argv[1], encoding="utf-8").read().strip()[:8])
PY
)"
check "M4.3 新令牌前缀与旧令牌不同" test "$M43_NEW_PREFIX" != "$NODE_TOKEN_PREFIX"
python3 - "$WORK/secrets/node.token.old" "$WORK/secrets/old-auth.header" <<'PY'
import os, sys
tok = open(sys.argv[1], encoding="utf-8").read().strip()
fd = os.open(sys.argv[2], os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
os.write(fd, ("Authorization: Bearer %s\n" % tok).encode())
os.close(fd)
PY
M43_OLD_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
  -H @"$WORK/secrets/old-auth.header" -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
  "http://127.0.0.1:${GW_PORT}/ws/v2/node" || true)"
check "M4.3 轮换后旧令牌在 Upgrade 前返回 401（HTTP $M43_OLD_CODE）" test "$M43_OLD_CODE" = "401"
rm -f "$WORK/secrets/old-auth.header"
M43_REVOKED="$(pg_sql "SELECT count(*) FROM agent.runtime_node_tokens WHERE node_id='$NODE_ID' AND revoked_at IS NOT NULL")"
check "M4.3 旧令牌在库中已吊销（revoked_at 非空，$M43_REVOKED 行）" test "$M43_REVOKED" -ge 1
M43_ACTIVE_NEW="$(pg_sql "SELECT count(*) FROM agent.runtime_node_tokens WHERE node_id='$NODE_ID' AND revoked_at IS NULL AND token_prefix='$M43_NEW_PREFIX'")"
check "M4.3 新令牌在库中有效且前缀匹配（active=$M43_ACTIVE_NEW）" test "$M43_ACTIVE_NEW" = "1"
# 轮换会 Kick 当前连接（close 4002），因此重连一次，验证新令牌真实可用且节点恢复在线。
kill_pid "$NODE_PID"; NODE_PID=""
"$UTIL" write-node-config "$WORK/runtime-config.json" "ws://127.0.0.1:${GW_PORT}/ws/v2/node" "$MOCK_URL" \
  "$WORK/secrets/node.token" "$WORK/runtime/v2bot.sqlite" "$WORK/runtime/workspace" "$WORK/secrets/fallback.key"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 20 grep -q "v2 node connected.*tokenPrefix=$M43_NEW_PREFIX" "$GW_LOG"; then
  ok "M4.3 新令牌重连成功（网关日志只记录新前缀 $M43_NEW_PREFIX）"
else
  bad "M4.3 新令牌未能重连"
fi
if wait_for 25 node_online; then ok "M4.3 轮换+重连后节点恢复 online=true（protocolVersion=2）"; else bad "M4.3 重连后节点未恢复 online"; fi
gw_api "$GW_PORT" GET /api/runtime/nodes > "$M43_CHECKS/m4.3-node-list-after-rotate.json"
check "M4.3 轮换重连后列表仍 online=true" jq -e --arg nid "$NODE_ID" \
  '.ok == true and any(.data[]; .nodeId == $nid and .online == true)' "$M43_CHECKS/m4.3-node-list-after-rotate.json"
pg_sql "SELECT detail FROM agent.node_audit" > "$WORK/audit-details-m43.txt"
check "M4.3 新 token 明文未进入 node_audit 与网关日志" bash -c \
  '! grep -qF -f "$0" "$1" && ! grep -qF -f "$0" "$2"' \
  "$WORK/secrets/node.token" "$WORK/audit-details-m43.txt" "$GW_LOG"
# runtime 本地 provider 密文由节点 token 派生密钥封装；轮换 token 后需用 provider-sync 重新下发（新 token 现加密文）。
# 与真实运维路径一致：轮换 → 更新本机 token → 重连 → provider-sync（或由网关后续 provider 变更触发）。
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/provider-sync" > "$WORK/resp-provider-sync-after-rotate.json"
check "M4.3 轮换重连后 provider-sync 用新 token 重推 provider=$PROVIDER_ID" jq -e --arg pid "$PROVIDER_ID" \
  '.ok == true and (.data.pushed | index($pid) != null)' "$WORK/resp-provider-sync-after-rotate.json"
sleep 1

# ---------- 11.4 M4.4 浏览器权限确认转发（ask 策略 + 工具执行门） ----------
# 浏览器等价 WS 客户端：收到 permission.request → 校验字段 → 回 permission.response(allow/deny)/不回(超时)。
PERM_JSON="$EVIDENCE_DIR/checks/m4.4-permission-ws.json"
PERM_DEBUG="$EVIDENCE_DIR/checks/m4.4-permission-ws-debug.txt"
PERM_STDERR="$EVIDENCE_DIR/checks/m4.4-permission-ws-stderr.txt"
: > "$PERM_DEBUG"
: > "$PERM_STDERR"
PERM_WS="$WORK/runtime/workspace"
rm -f "$PERM_WS/perm-allow.txt" "$PERM_WS/perm-deny.txt" "$PERM_WS/perm-timeout.txt" "$PERM_WS/perm-nobrowser.txt"
if python3 - "$GW_PORT" "$WORK/cookie-$GW_PORT.jar" "$PERM_JSON" "$PERM_DEBUG" <<'PY' >/dev/null 2>"$PERM_STDERR"
import base64, json, os, socket, struct, sys, time

port = int(sys.argv[1])
jar = sys.argv[2]
out_path = sys.argv[3]
debug_path = sys.argv[4]
SESSION = "sess-e2e-1"
BOT = "bot-e2e"
CRLF = "\r\n"


def debug(msg):
    with open(debug_path, "a", encoding="utf-8") as f:
        f.write(msg + "\n")


cookie_lines = []
for raw in open(jar, encoding="utf-8").read().splitlines():
    line = raw.strip()
    if not line:
        continue
    if line.startswith("#HttpOnly_"):
        line = line[len("#HttpOnly_"):]
    elif line.startswith("#"):
        continue
    parts = line.split("\t")
    if len(parts) >= 7:
        cookie_lines.append(parts[5] + "=" + parts[6])
assert cookie_lines, "empty cookie jar"


class WS:
    def __init__(self):
        self.pending = bytearray()
        self.sock = socket.create_connection(("127.0.0.1", port), timeout=30)
        key = base64.b64encode(os.urandom(16)).decode()
        req = CRLF.join([
            "GET /ws?userId=local&channel=web HTTP/1.1",
            f"Host: 127.0.0.1:{port}",
            f"Origin: http://127.0.0.1:{port}",
            "Upgrade: websocket",
            "Connection: Upgrade",
            "Sec-WebSocket-Key: " + key,
            "Sec-WebSocket-Version: 13",
            "Cookie: " + "; ".join(cookie_lines),
            "", "",
        ])
        self.sock.sendall(req.encode())
        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise AssertionError("ws handshake closed")
            buf += chunk
        head, rest = buf.split(b"\r\n\r\n", 1)
        assert head.startswith(b"HTTP/1.1 101"), head[:160]
        self.pending.extend(rest)

    def _read(self, n, deadline):
        while len(self.pending) < n:
            rem = deadline - time.time()
            if rem <= 0:
                raise socket.timeout("deadline")
            self.sock.settimeout(rem)
            chunk = self.sock.recv(4096)
            if not chunk:
                raise AssertionError("ws closed")
            self.pending.extend(chunk)
        out = bytes(self.pending[:n])
        del self.pending[:n]
        return out

    def send(self, obj):
        data = json.dumps(obj, separators=(",", ":")).encode()
        header = bytearray([0x81])
        if len(data) < 126:
            header.append(0x80 | len(data))
        elif len(data) < 65536:
            header.append(0x80 | 126)
            header.extend(struct.pack("!H", len(data)))
        else:
            header.append(0x80 | 127)
            header.extend(struct.pack("!Q", len(data)))
        mask = os.urandom(4)
        header.extend(mask)
        self.sock.sendall(bytes(header) + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def recv(self, timeout):
        deadline = time.time() + timeout
        while True:
            b1, b2 = self._read(2, deadline)
            opcode = b1 & 0x0F
            n = b2 & 0x7F
            masked = bool(b2 & 0x80)
            if n == 126:
                n = struct.unpack("!H", self._read(2, deadline))[0]
            elif n == 127:
                n = struct.unpack("!Q", self._read(8, deadline))[0]
            mask = self._read(4, deadline) if masked else b""
            data = self._read(n, deadline)
            if masked:
                data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
            if opcode == 1:
                return json.loads(data.decode())
            if opcode == 8:
                raise AssertionError("server closed ws")
            if opcode == 9:
                pong = bytearray([0x8A])
                pong.append(0x80 | len(data))
                pong.extend(struct.pack("!B", 0))
                self.sock.sendall(bytes(pong))
            continue

    def close(self):
        try:
            self.sock.close()
        except OSError:
            pass


def collect(ws, stop, idle=15.0, total=30.0):
    got = []
    deadline = time.time() + total
    while time.time() < deadline:
        try:
            env = ws.recv(min(idle, max(0.1, deadline - time.time())))
        except socket.timeout:
            break
        got.append(env)
        if stop(env):
            return got, True
    return got, False


def attach(ws):
    ready, ok = collect(ws, lambda e: e.get("type") == "channel.ready", idle=15, total=20)
    assert ok, "no channel.ready"
    ws.send({"type": "listen", "sessionId": SESSION})
    att, ok = collect(
        ws, lambda e: e.get("type") == "session.ready" and e.get("sessionId") == SESSION, idle=20, total=25
    )
    assert ok, "no session.ready"


def validate_request(env, want_path):
    d = env.get("data") or {}
    assert env.get("protocolVersion") == 4, env.get("protocolVersion")
    assert env.get("sessionId") == SESSION, env.get("sessionId")
    assert env.get("kind") == "snapshot", env.get("kind")
    assert env.get("type") == "permission.request", env.get("type")
    rid = d.get("requestId")
    assert isinstance(rid, str) and rid.startswith("perm-"), d
    assert d.get("toolName") == "write_file", d
    assert d.get("title") == "write_file", d
    assert d.get("description") == "ask policy requires browser confirmation", d
    inp = d.get("input") or {}
    assert inp.get("argv") == [want_path], inp
    assert "content" not in inp, inp
    assert isinstance(d.get("expiresAt"), str) and "T" in d["expiresAt"], d
    run_id = d.get("runId") or env.get("runId") or ""
    assert run_id.startswith("gw-"), d
    raw = json.dumps(env, ensure_ascii=False)
    assert "hello perm e2e" not in raw, "tool content leaked into permission frame"
    return {
        "requestId": rid,
        "toolName": d.get("toolName"),
        "description": d.get("description"),
        "argv": inp.get("argv"),
        "expiresAt": d.get("expiresAt"),
        "runId": run_id,
        "protocolVersion": env.get("protocolVersion"),
        "kind": env.get("kind"),
        "type": env.get("type"),
        "sessionId": env.get("sessionId"),
    }


def run_case(client_id, marker, want_path, behavior):
    ws = WS()
    attach(ws)
    start = time.time()
    ws.send({"type": "prompt", "sessionId": SESSION, "text": f"{marker} permission e2e", "clientMsgId": client_id})
    reqs, errors, term = [], [], None
    frames = 0
    sent = False
    deadline = start + 90
    while time.time() < deadline:
        try:
            env = ws.recv(min(20.0, max(0.1, deadline - time.time())))
        except socket.timeout:
            break
        if env.get("sessionId") != SESSION:
            continue
        frames += 1
        typ = env.get("type")
        if typ == "permission.request":
            info = validate_request(env, want_path)
            reqs.append(info)
            if behavior and not sent:
                ws.send({
                    "type": "permission.response",
                    "sessionId": SESSION,
                    "requestId": info["requestId"],
                    "behavior": behavior,
                })
                sent = True
        elif typ == "session.error":
            errors.append((env.get("data") or {}).get("code"))
        elif typ == "turn.terminal":
            term = env
            break
    ws.close()
    assert term is not None, f"{client_id}: no turn.terminal"
    assert len(reqs) >= 1, f"{client_id}: no permission.request frame"
    assert all(r["requestId"] == reqs[0]["requestId"] for r in reqs), reqs
    assert not errors, errors
    tdata = term.get("data") or {}
    assert (tdata.get("status") or "") == "ok", tdata
    return {
        "clientMsgId": client_id,
        "request": reqs[0],
        "requestFrames": len(reqs),
        "responded": behavior or "",
        "terminalStatus": tdata.get("status"),
        "terminalReason": str(tdata.get("reason") or ""),
        "durationMs": int((time.time() - start) * 1000),
        "frames": frames,
    }


doc = {"ok": False, "session": SESSION, "bot": BOT, "cases": {}}
try:
    doc["cases"]["allow"] = run_case("ws-perm-allow", "perm-allow-marker", "perm-allow.txt", "allow")
    debug("allow done " + json.dumps(doc["cases"]["allow"], ensure_ascii=False))
    doc["cases"]["deny"] = run_case("ws-perm-deny", "perm-deny-marker", "perm-deny.txt", "deny")
    debug("deny done " + json.dumps(doc["cases"]["deny"], ensure_ascii=False))
    doc["cases"]["timeout"] = run_case("ws-perm-timeout", "perm-timeout-marker", "perm-timeout.txt", "")
    debug("timeout done " + json.dumps(doc["cases"]["timeout"], ensure_ascii=False))
    assert doc["cases"]["allow"]["request"]["requestId"] != doc["cases"]["deny"]["request"]["requestId"]
    assert doc["cases"]["timeout"]["durationMs"] >= 4000, doc["cases"]["timeout"]
    doc["ok"] = True
except Exception as exc:  # noqa: BLE001
    doc["error"] = f"{type(exc).__name__}: {exc}"
    debug("FAILED " + doc["error"])
    with open(out_path, "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False, indent=2)
    raise SystemExit(1)
with open(out_path, "w", encoding="utf-8") as f:
    json.dump(doc, f, ensure_ascii=False, indent=2)
PY
then
  ok "M4.4 ask 权限确认浏览器等价 WS（allow/deny/timeout 各 1 次 permission.request → turn.terminal）"
else
  bad "M4.4 ask 权限确认浏览器等价 WS（allow/deny/timeout）"
fi
if [ ! -f "$PERM_JSON" ]; then echo '{"ok":false,"cases":{}}' > "$PERM_JSON"; fi
check "M4.4 浏览器 permission.request 帧为 v4 live-only 信封（toolName=write_file、description、argv 只含路径）" jq -e '.ok == true and ([.cases[] | .request.protocolVersion] | all(. == 4)) and ([.cases[] | .request.type] | all(. == "permission.request")) and (.cases.allow.request.argv == ["perm-allow.txt"])' "$PERM_JSON"
PERM_ALLOW_ID="$(jq -r '.cases.allow.request.requestId // ""' "$PERM_JSON")"
PERM_DENY_ID="$(jq -r '.cases.deny.request.requestId // ""' "$PERM_JSON")"
PERM_TIMEOUT_ID="$(jq -r '.cases.timeout.request.requestId // ""' "$PERM_JSON")"
check "M4.4 allow：工具真正执行，workspace 写出 perm-allow.txt 且内容一致" bash -c '[ "$(cat "$1" 2>/dev/null)" = "hello perm e2e" ]' bash "$PERM_WS/perm-allow.txt"
PERM_DENY_MSG="$(rt_sql "SELECT count(*) AS c FROM messages WHERE content LIKE '%ERROR: permission denied%'" | jq -r '.[0].c // 0')"
check "M4.4 deny：工具被拒绝，不写文件；runtime 消息含 permission denied" test ! -e "$PERM_WS/perm-deny.txt" -a "$PERM_DENY_MSG" -ge 1
PERM_TIMEOUT_MSG="$(rt_sql "SELECT count(*) AS c FROM messages WHERE content LIKE '%ERROR: permission timeout%'" | jq -r '.[0].c // 0')"
check "M4.4 timeout（5s）：超时一律 deny，不写文件；runtime 消息含 permission timeout" test ! -e "$PERM_WS/perm-timeout.txt" -a "$PERM_TIMEOUT_MSG" -ge 1
PERM_ROW_ALLOW="$(pg_sql "SELECT status || '|' || decision || '|' || decided_by FROM agent.v2_node_permission_requests WHERE request_id='$PERM_ALLOW_ID'")"
PERM_ROW_DENY="$(pg_sql "SELECT status || '|' || decision || '|' || decided_by FROM agent.v2_node_permission_requests WHERE request_id='$PERM_DENY_ID'")"
PERM_ROW_TIMEOUT="$(pg_sql "SELECT status || '|' || decision || '|' || decided_by FROM agent.v2_node_permission_requests WHERE request_id='$PERM_TIMEOUT_ID'")"
note "M4.4 permission rows: allow=$PERM_ROW_ALLOW deny=$PERM_ROW_DENY timeout=$PERM_ROW_TIMEOUT"
check "M4.4 PG 071 待决行：allow→allowed/allow/local、deny→denied/deny/local" bash -c '[ "$1" = "allowed|allow|local" ] && [ "$2" = "denied|deny|local" ]' bash "$PERM_ROW_ALLOW" "$PERM_ROW_DENY"
perm_timeout_state() { [ "$(pg_sql "SELECT status || '|' || decision || '|' || decided_by FROM agent.v2_node_permission_requests WHERE request_id='$PERM_TIMEOUT_ID'")" = "expired|deny|timeout" ]; }
if wait_for 15 perm_timeout_state; then ok "M4.4 PG 071 待决行：timeout→expired/deny/timeout（超时扫描回 permission.response deny）"; else bad "M4.4 timeout 待决行未过期（$PERM_ROW_TIMEOUT）"; fi
PERM_AUDIT_REQ="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='permission.request'")"
PERM_AUDIT_RESP="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='permission.response' AND (detail::jsonb->>'sent')='true'")"
check "M4.4 网关审计 permission.request=3、permission.response(sent=true)=2（allow+deny）" test "$PERM_AUDIT_REQ" = "3" -a "$PERM_AUDIT_RESP" = "2"
PERM_AUDIT_ARGV="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE detail LIKE '%perm-allow.txt%' OR detail LIKE '%perm-deny.txt%' OR detail LIKE '%hello perm e2e%'")"
check "M4.4 审计 detail 不写 argv 与工具内容（0 命中）" test "$PERM_AUDIT_ARGV" = "0"
PERM_PROJ="$(pg_sql "SELECT count(*) FROM agent.session_events WHERE payload_json::text LIKE '%permission.request%'")"
check "M4.4 permission.request 为 live-only（不投影进 session_events，0 行）" test "$PERM_PROJ" = "0"

# 无浏览器连接：关掉 WS 后经调试端点触发 write_file，网关立即 deny(by=no_browser) 回 runtime。
sleep 2
printf '{"botId":"bot-e2e","sessionId":"sess-e2e-1","text":"perm-nobrowser-marker permission e2e","idempotencyKey":"e2e-perm-nobrowser"}' > "$WORK/req-perm-nobrowser.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$WORK/req-perm-nobrowser.json" > "$WORK/resp-perm-nobrowser.json"
check "M4.4 无浏览器场景 prompt 已投递（queued=false）" jq -e '.ok == true and .data.queued == false' "$WORK/resp-perm-nobrowser.json"
perm_nobrowser_state() {
  [ "$(pg_sql "SELECT count(*) FROM agent.v2_node_permission_requests WHERE status='denied' AND decision='deny' AND decided_by='no_browser' AND payload_json->'argv'->>0='perm-nobrowser.txt'")" = "1" ]
}
if wait_for 25 perm_nobrowser_state; then ok "M4.4 浏览器未连接：待决立即 denied/deny/no_browser 并回 permission.response"; else bad "M4.4 无浏览器场景未立即 deny"; fi
PERM_NB_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='permission.denied' AND detail::jsonb->>'reason'='no_browser'")"
check "M4.4 无浏览器 deny 审计 permission.denied(reason=no_browser)=1" test "$PERM_NB_AUDIT" = "1"
check "M4.4 无浏览器场景同样不写文件" test ! -e "$PERM_WS/perm-nobrowser.txt"
PERM_NB_MSG="$(rt_sql "SELECT count(*) AS c FROM messages WHERE content LIKE '%ERROR: permission denied%'" | jq -r '.[0].c // 0')"
check "M4.4 无浏览器场景 runtime 收到 deny（messages 中 permission denied 累计 2）" test "$PERM_NB_MSG" = "2"
PERM_SCAN_HIT="$(grep -c "hello perm e2e" "$EVIDENCE_DIR/checks/m4.4-permission-ws.json" 2>/dev/null || true)"
check "M4.4 浏览器权限证据不含工具写入内容字面量" test "$PERM_SCAN_HIT" = "0"

# 等上一段的无浏览器权限 prompt 收尾，确保网关事件已静默（避免重建前快照与在途 turn 竞态）。
if wait_for 30 turn_done e2e-perm-nobrowser; then ok "M4.4 无浏览器场景 terminal 完成（M4.5 重建前收尾）"; else bad "M4.4 无浏览器场景未产生 terminal"; fi
if wait_for 15 prompt_acked e2e-perm-nobrowser; then ok "M4.4 无浏览器场景 turn.event 被网关 ack"; else bad "M4.4 无浏览器场景未被网关 ack"; fi
m45_gw_quiescent() {
  local a b
  a="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
  sleep 1
  b="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
  [ -n "$a" ] && [ "$a" = "$b" ]
}
if wait_for 15 m45_gw_quiescent; then ok "M4.5 网关事件已静默（重建前 max bot_seq 稳定）"; else bad "M4.5 网关事件未静默"; fi

# ---------- 11.5 M4.5 sync.pull 历史恢复：重建节点（清空 dbPath，保留 node token 与 nodeId） ----------
M45_CHECKS="$EVIDENCE_DIR/checks"
M45_GW_EVENTS="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
M45_GW_MAX_SEQ="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
pg_sql "SELECT event_id FROM agent.v2_node_events WHERE bot_id='bot-e2e' ORDER BY bot_seq" > "$WORK/m4.5-gw-event-ids.txt"
M45_GW_DUP_BEFORE="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.event.duplicate'")"
M45_OLD_NODE_ID="$NODE_ID"
note "M4.5 before rebuild: gateway events=$M45_GW_EVENTS max_bot_seq=$M45_GW_MAX_SEQ duplicate_audit=$M45_GW_DUP_BEFORE"
kill_pid "$NODE_PID"; NODE_PID=""
rm -f "$RT_DB" "$RT_DB-wal" "$RT_DB-shm" "${RT_DB%.sqlite}.lock"
check "M4.5 清空 runtime dbPath（保留 node token 与 machine-id/nodeId）" test ! -e "$RT_DB" -a -s "$WORK/secrets/node.token" -a -f "$WORK/runtime-home/.config/autoai/machine-id"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 25 node_online; then ok "M4.5 重建节点重启后 node.hello→node.welcome 恢复 online（nodeId 不变）"; else bad "M4.5 重建节点重启后未恢复 online"; fi
# 清库后本地无 provider 缓存：按真实运维路径重推一次加密凭据（token 未变，nodeId 未变）。
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/provider-sync" > "$WORK/resp-provider-sync-after-rebuild.json"
check "M4.5 重建节点 provider-sync 重推 provider=$PROVIDER_ID" jq -e --arg pid "$PROVIDER_ID" '.ok == true and (.data.pushed | index($pid) != null)' "$WORK/resp-provider-sync-after-rebuild.json"
if wait_for 15 provider_applied; then ok "M4.5 重建节点重新应用 provider.config（nv1: 密文本地缓存）"; else bad "M4.5 重建节点 provider.config 未应用"; fi
if wait_for 15 bot_applied; then ok "M4.5 重建节点重连收到 bot.assign 并写入本地 gateway bot"; else bad "M4.5 重建节点 bot.assign 未应用"; fi

m45_pull_done() { # args: expected_events expected_max_seq
  [ -f "$RT_DB" ] || return 1
  rt_sql "SELECT (SELECT count(*) FROM synced_events WHERE bot_id='bot-e2e') AS synced, (SELECT COALESCE(cursor,0) FROM synced_cursor WHERE bot_id='bot-e2e') AS cursor, (SELECT count(*) FROM messages WHERE role IN ('user','assistant')) AS msgs" \
    | jq -e --argjson ec "$1" --argjson ms "$2" '.[0].synced == $ec and .[0].cursor == $ms and .[0].msgs >= 2' >/dev/null 2>&1
}
if wait_for 30 m45_pull_done "$M45_GW_EVENTS" "$M45_GW_MAX_SEQ"; then
  ok "M4.5 sync.pull 拉回全部历史（synced_events=$M45_GW_EVENTS 行，synced_cursor=$M45_GW_MAX_SEQ）"
else
  bad "M4.5 sync.pull 未在 30s 内拉回全部历史（期望 events=$M45_GW_EVENTS cursor=$M45_GW_MAX_SEQ）"
fi
rt_sql "SELECT (SELECT count(*) FROM synced_events WHERE bot_id='bot-e2e') AS synced, (SELECT COALESCE(cursor,0) FROM synced_cursor WHERE bot_id='bot-e2e') AS cursor, (SELECT count(*) FROM messages WHERE role='user') AS user_msgs, (SELECT count(*) FROM messages WHERE role='assistant') AS assistant_msgs, (SELECT count(*) FROM messages WHERE role='assistant' AND content LIKE 'e2e-mock-reply-%') AS assistant_reply_msgs, (SELECT count(*) FROM messages WHERE role='user' AND content LIKE '%hello e2e marker%') AS user_hello_msgs, (SELECT count(*) FROM outbox WHERE type='turn.event') AS turn_outbox" > "$M45_CHECKS/m4.5-rebuild-pull-state.json"
check "M4.5 messages 重建 user/assistant 文本（assistant e2e-mock-reply-* ≥ 1，user hello e2e marker ≥ 1）" \
  jq -e '.[0].user_msgs >= 1 and .[0].assistant_msgs >= 1 and .[0].assistant_reply_msgs >= 1 and .[0].user_hello_msgs >= 1' "$M45_CHECKS/m4.5-rebuild-pull-state.json"
rt_sql "SELECT event_id FROM synced_events WHERE bot_id='bot-e2e' ORDER BY bot_seq, event_id" | jq -r '.[].event_id' > "$WORK/m4.5-rt-synced-event-ids.txt"
check "M4.5 重建后本地 synced_events 的 eventId 集合与网关 v2_node_events 一致（diff=0）" diff -u "$WORK/m4.5-gw-event-ids.txt" "$WORK/m4.5-rt-synced-event-ids.txt"
check "M4.5 拉取历史不产生本地 outbox 上送行（turn.event outbox=0）" jq -e '.[0].turn_outbox == 0' "$M45_CHECKS/m4.5-rebuild-pull-state.json"
M45_CURSOR_BEFORE_NEW="$(jq -r '.[0].cursor' "$M45_CHECKS/m4.5-rebuild-pull-state.json")"
check "M4.5 synced_cursor 等于网关最大 bot_seq（$M45_CURSOR_BEFORE_NEW == $M45_GW_MAX_SEQ）" test "$M45_CURSOR_BEFORE_NEW" = "$M45_GW_MAX_SEQ"

# 重建后发一轮新 prompt：mock LLM 请求体必须包含恢复出的历史 assistant 文本。
printf '{"botId":"bot-e2e","sessionId":"sess-e2e-1","text":"hello e2e marker after-rebuild-marker","idempotencyKey":"e2e-turn-after-rebuild"}' > "$WORK/req-prompt-after-rebuild.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$WORK/req-prompt-after-rebuild.json" > "$WORK/resp-prompt-after-rebuild.json"
check "M4.5 重建后 POST /prompt 已投递（queued=false）" jq -e '.ok == true and .data.queued == false' "$WORK/resp-prompt-after-rebuild.json"
if wait_for 30 turn_done e2e-turn-after-rebuild; then ok "M4.5 重建后新 prompt 执行完成（terminal status=ok）"; else bad "M4.5 重建后新 prompt 未产生 terminal"; fi
if wait_for 15 prompt_acked e2e-turn-after-rebuild; then ok "M4.5 重建后新 prompt turn.event 被网关 ack"; else bad "M4.5 重建后新 prompt 未被网关 ack"; fi
jq -s 'map(select(.event=="request"))' "$MOCK_LOG" > "$WORK/mock-reqs-after-rebuild.json"
cp "$WORK/mock-reqs-after-rebuild.json" "$M45_CHECKS/m4.5-mock-llm-requests-after-rebuild.json"
check "M4.5 新 prompt 的 mock LLM 请求体包含恢复出的历史 assistant 文本与用户文本" \
  jq -e 'any(.[]; (.markers | index("rebuild")) != null and (.hist_assistant_count >= 1) and (.hist_user_hello == true))' "$WORK/mock-reqs-after-rebuild.json"
M45_GW_EVENTS2="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
M45_GW_MAX_SEQ2="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-e2e'")"
M45_GW_DUP_AFTER="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.event.duplicate'")"
rt_sql "SELECT event_id FROM outbox WHERE type='turn.event'" | jq -r '.[].event_id' > "$WORK/m4.5-new-outbox-event-ids.txt"
M45_OLD_ID_HITS="$(grep -Fxf "$WORK/m4.5-gw-event-ids.txt" "$WORK/m4.5-new-outbox-event-ids.txt" | wc -l | tr -d ' ')"
check "M4.5 新 turn 未把历史事件重复写入 outbox 上送（旧事件命中 0）" test "$M45_OLD_ID_HITS" = "0"
check "M4.5 新 turn 上送被网关去重审计未增加（duplicate $M45_GW_DUP_BEFORE→$M45_GW_DUP_AFTER）" test "$M45_GW_DUP_BEFORE" = "$M45_GW_DUP_AFTER"
M45_MSG_COUNT_BEFORE_RESTART="$(rt_sql "SELECT count(*) AS c FROM messages" | jq -r '.[0].c')"
# 再重连一次（不清库）：本地 outbox 已有新 turn 的 eventId → 拉取时跳过重建，游标单调推进。
kill_pid "$NODE_PID"; NODE_PID=""
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 25 node_online; then ok "M4.5 保留库重连恢复 online（触发增量 sync.pull）"; else bad "M4.5 保留库重连未恢复 online"; fi
if wait_for 30 m45_pull_done "$M45_GW_EVENTS2" "$M45_GW_MAX_SEQ2"; then
  ok "M4.5 重连后 synced_cursor 单调推进到网关最大 bot_seq（$M45_CURSOR_BEFORE_NEW → $M45_GW_MAX_SEQ2）"
else
  bad "M4.5 重连后增量 pull 未追平（期望 events=$M45_GW_EVENTS2 cursor=$M45_GW_MAX_SEQ2）"
fi
rt_sql "SELECT (SELECT COALESCE(cursor,0) FROM synced_cursor WHERE bot_id='bot-e2e') AS cursor, (SELECT count(*) FROM messages) AS msgs" > "$M45_CHECKS/m4.5-after-reconnect.json"
check "M4.5 自身 outbox 事件回灌不重建 messages（messages 行数不变：$M45_MSG_COUNT_BEFORE_RESTART）" \
  jq -e --argjson before "$M45_MSG_COUNT_BEFORE_RESTART" '.[0].msgs == $before' "$M45_CHECKS/m4.5-after-reconnect.json"
check "M4.5 synced_cursor 单调不回退（$M45_CURSOR_BEFORE_NEW ≤ $M45_GW_MAX_SEQ2）" bash -c '[[ "$1" -le "$2" ]]' bash "$M45_CURSOR_BEFORE_NEW" "$M45_GW_MAX_SEQ2"

# ---------- 11.6 M4.6 运维与安全补强（逐帧限流 / outbox 清理 / 过期 token 吊销） ----------
# 复用反向开关端口 ${GW_OFF_PORT}：先起一个短间隔运维 env 的网关做 M4.6 验收，测完停掉并释放端口，
# 再由 §12 在该端口起自己的 WS_V2_NODE 关闭网关（因此本节必须放在 §12 之前）。
M46_GW_LOG="$EVIDENCE_DIR/gateway-m46-ops.log"
: > "$M46_GW_LOG"
M46_CHECKS="$EVIDENCE_DIR/checks"
printf '%s\n' 'e2e-m46-ops-node-machine-id-m46' > "$WORK/secrets/m46-machine-id"
M46_NODE_ID="$(node_id_from_file "$WORK/secrets/m46-machine-id")"
note "M4.6 nodeId=$M46_NODE_ID (machine-id hash)"

if port_closed "$GW_OFF_PORT"; then ok "M4.6 网关端口 $GW_OFF_PORT 空闲（供短间隔运维验收）"; else bad "M4.6 网关端口 $GW_OFF_PORT 已被占用"; fi
start_gateway "$GW_OFF_PORT" 1 "$M46_GW_LOG" \
  WS_NODE_RATE_LIMIT_PER_SEC=5 \
  WS_NODE_OUTBOX_PRUNE_INTERVAL=2s \
  WS_NODE_OUTBOX_RETENTION_DAYS=1 \
  WS_NODE_PERMISSION_SWEEP_SEC=5 \
  WS_NODE_TOKEN_SWEEP_SEC=2
M46_GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$GW_OFF_PORT"; then ok "M4.6 网关（短间隔运维 env）已启动"; else bad "M4.6 网关未就绪"; fi
check "M4.6 网关本地登录可用" login_gateway "$GW_OFF_PORT"

M46_IDX="$(pg_sql "SELECT count(*) FROM pg_indexes WHERE schemaname='agent' AND indexname IN ('idx_node_outbox_status_acked','idx_node_audit_type_created','idx_node_audit_node_id_desc')")"
check "M4.6 迁移 072 三个索引已建立（$M46_IDX/3）" test "$M46_IDX" = "3"

printf '{"nodeId":"%s","name":"e2e-m46-ops"}' "$M46_NODE_ID" > "$WORK/req-m46-node.json"
gw_api "$GW_OFF_PORT" POST /api/runtime/nodes "$WORK/req-m46-node.json" > "$WORK/resp-m46-node.json"
check "M4.6 签发运维验收节点 token（明文只落 0600 文件）" jq -e --arg nid "$M46_NODE_ID" '.ok == true and .data.node.nodeId == $nid and (.data.token.token | length > 20)' "$WORK/resp-m46-node.json"
M46_NODE_UUID="$(jq -r '.data.node.id' "$WORK/resp-m46-node.json")"
"$UTIL" extract "$WORK/resp-m46-node.json" data.token.token "$WORK/secrets/m46-node.token" > /dev/null
check "M4.6 运维节点 token 文件权限 0600" bash -c '[ "$(stat -c %a "$0")" = "600" ]' "$WORK/secrets/m46-node.token"

# 原生 WS 客户端：只打印帧类型/关闭码（不打印 token），供限流与过期 token 用例复用。
cat > "$WORK/m46_ws.py" <<'PY'
#!/usr/bin/env python3
"""M4.6 e2e raw v2-node WS 客户端（只打印帧类型/关闭码，不打印 token）。"""
import base64
import json
import os
import socket
import struct
import sys
import time

OP_TEXT = 0x1
OP_CLOSE = 0x8


def now_ts():
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def ws_target(url):
    if not url.startswith("ws://"):
        raise SystemExit("url must be ws://")
    rest = url[len("ws://"):]
    if "/" in rest:
        hostport, path = rest.split("/", 1)
        path = "/" + path
    else:
        hostport, path = rest, "/"
    host, _, port = hostport.partition(":")
    return host, int(port or 80), path


class WS:
    def __init__(self, sock, buf):
        self.sock = sock
        self.buf = buf

    def send_text(self, text):
        payload = text.encode()
        header = bytearray([0x81])
        mask = os.urandom(4)
        n = len(payload)
        if n < 126:
            header.append(0x80 | n)
        elif n < 65536:
            header.append(0x80 | 126)
            header += struct.pack("!H", n)
        else:
            header.append(0x80 | 127)
            header += struct.pack("!Q", n)
        header += mask
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(bytes(header) + masked)

    def _fill(self, n):
        while len(self.buf) < n:
            chunk = self.sock.recv(65536)
            if not chunk:
                raise EOFError
            self.buf += chunk

    def recv_frame(self, timeout=15.0):
        self.sock.settimeout(timeout)
        self._fill(2)
        b0, b1 = self.buf[0], self.buf[1]
        opcode = b0 & 0x0F
        masked = bool(b1 & 0x80)
        n = b1 & 0x7F
        idx = 2
        if n == 126:
            self._fill(4)
            n = struct.unpack("!H", self.buf[2:4])[0]
            idx = 4
        elif n == 127:
            self._fill(10)
            n = struct.unpack("!Q", self.buf[2:10])[0]
            idx = 10
        mask = b""
        if masked:
            self._fill(idx + 4)
            mask = self.buf[idx:idx + 4]
            idx += 4
        self._fill(idx + n)
        payload = self.buf[idx:idx + n]
        self.buf = self.buf[idx + n:]
        if masked:
            payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        return opcode, payload


def connect(url, token):
    host, port, path = ws_target(url)
    key = base64.b64encode(os.urandom(16)).decode()
    req = (
        "GET %s HTTP/1.1\r\n"
        "Host: %s:%d\r\n"
        "Upgrade: websocket\r\n"
        "Connection: Upgrade\r\n"
        "Sec-WebSocket-Key: %s\r\n"
        "Sec-WebSocket-Version: 13\r\n"
        "Authorization: Bearer %s\r\n"
        "\r\n"
    ) % (path, host, port, key, token)
    sock = socket.create_connection((host, port), timeout=10)
    sock.sendall(req.encode())
    buf = b""
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(4096)
        if not chunk:
            raise SystemExit("handshake closed")
        buf += chunk
    head, rest = buf.split(b"\r\n\r\n", 1)
    status = head.split(b"\r\n")[0].decode("latin-1")
    return status, WS(sock, rest)


def hello_frame(node_id, seq=1):
    return json.dumps({
        "v": 2, "type": "node.hello", "id": "m46-hello-%d" % seq, "ts": now_ts(),
        "nodeId": node_id,
        "data": {"protocolVersion": 2,
                 "capabilities": ["bot.host", "provider.push", "session.sync"],
                 "platform": "linux", "nodeVersion": "e2e-m46"},
    }, sort_keys=True, separators=(",", ":"))


def heartbeat_frame(node_id, i):
    return json.dumps({
        "v": 2, "type": "node.heartbeat", "id": "m46-hb-%d" % i, "ts": now_ts(),
        "nodeId": node_id, "data": {"i": i},
    }, sort_keys=True, separators=(",", ":"))


def handle_frame(opcode, payload, state):
    if opcode == OP_TEXT:
        try:
            env = json.loads(payload.decode("utf-8"))
        except Exception:
            print("TEXT_UNPARSEABLE")
            return False
        kind = env.get("type")
        if kind == "node.welcome":
            print("WELCOME " + json.dumps(env.get("data") or {}, sort_keys=True, separators=(",", ":")))
            state["welcome"] = True
        elif kind == "node.reject":
            data = env.get("data") or {}
            print("REJECT " + str(data.get("code")))
        else:
            print("FRAME " + str(kind))
        return False
    if opcode == OP_CLOSE:
        code = struct.unpack("!H", payload[:2])[0] if len(payload) >= 2 else 0
        reason = payload[2:].decode("utf-8", "replace") if len(payload) > 2 else ""
        print("CLOSE %d %s" % (code, reason.strip()))
        return True
    return False


def run_ratelimit(url, token, node_id, frames):
    status, ws = connect(url, token)
    print("HANDSHAKE " + status)
    if "101" not in status:
        return 1
    ws.send_text(hello_frame(node_id))
    state = {}
    deadline = time.time() + 15
    while not state.get("welcome"):
        if time.time() > deadline:
            print("NO_WELCOME")
            return 1
        if handle_frame(*ws.recv_frame(10), state):
            return 1
    for i in range(int(frames)):
        ws.send_text(heartbeat_frame(node_id, i + 1))
    while True:
        try:
            if handle_frame(*ws.recv_frame(15), state):
                return 0
        except EOFError:
            print("EOF")
            return 1


def run_hold(url, token, node_id, wait):
    status, ws = connect(url, token)
    print("HANDSHAKE " + status)
    if "101" not in status:
        return 1
    ws.send_text(hello_frame(node_id, 2))
    state = {}
    deadline = time.time() + float(wait)
    while time.time() < deadline:
        try:
            if handle_frame(*ws.recv_frame(5.0), state):
                return 0
        except socket.timeout:
            continue
        except EOFError:
            print("EOF")
            return 1
    print("TIMEOUT")
    return 1


def recv_until(ws, timeout=10.0):
    """读一帧：打印并返回 (kind, value)。kind=welcome/reject/close/timeout。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            opcode, payload = ws.recv_frame(max(0.1, deadline - time.time()))
        except socket.timeout:
            break
        except EOFError:
            print("EOF")
            return "close", (0, "eof")
        if opcode == OP_TEXT:
            env = json.loads(payload.decode("utf-8"))
            kind = env.get("type")
            if kind == "node.reject":
                data = env.get("data") or {}
                code = str(data.get("code"))
                print("REJECT " + code)
                return "reject", code
            if kind == "node.welcome":
                print("WELCOME")
                return "welcome", None
        elif opcode == OP_CLOSE:
            code = struct.unpack("!H", payload[:2])[0] if len(payload) >= 2 else 0
            reason = payload[2:].decode("utf-8", "replace") if len(payload) > 2 else ""
            print("CLOSE %d %s" % (code, reason.strip()))
            return "close", (code, reason.strip())
    return "timeout", None


def run_limit(url, token, node_id):
    """M5.7 / S10：连接上限——第 2 条同节点连接被拒（too_many_connections + 1008），断开后名额释放重连成功。"""
    status, ws1 = connect(url, token)
    print("HANDSHAKE1 " + status)
    if "101" not in status:
        return 1
    ws1.send_text(hello_frame(node_id))
    kind, _ = recv_until(ws1, timeout=10)
    if kind != "welcome":
        print("NO_WELCOME1")
        return 1
    status, ws2 = connect(url, token)
    print("HANDSHAKE2 " + status)
    if "101" not in status:
        return 1
    ws2.send_text(hello_frame(node_id, 2))
    rejected = False
    closed = False
    deadline = time.time() + 10
    while time.time() < deadline and not closed:
        kind, val = recv_until(ws2, timeout=max(0.1, deadline - time.time()))
        if kind == "reject":
            rejected = (val == "too_many_connections")
        elif kind == "close":
            code, reason = val
            closed = (code == 1008 and reason == "too_many_connections")
        elif kind == "welcome":
            print("UNEXPECTED_WELCOME2")
            return 1
        elif kind == "timeout":
            break
    if not (rejected and closed):
        print("NO_REJECT_OR_CLOSE")
        return 1
    ws2.sock.close()
    ws1.sock.close()
    for attempt in range(1, 26):
        time.sleep(0.2)
        try:
            status, ws3 = connect(url, token)
        except OSError:
            continue
        if "101" not in status:
            ws3.sock.close()
            continue
        ws3.send_text(hello_frame(node_id, 3))
        kind, _ = recv_until(ws3, timeout=5)
        if kind == "welcome":
            print("RETRY_WELCOME attempt=%d" % attempt)
            ws3.sock.close()
            return 0
        ws3.sock.close()
    print("RETRY_FAILED")
    return 1


def main():
    if len(sys.argv) < 5:
        print("usage: m46_ws.py ratelimit|hold|limit <url> <token_file> <node_id> [frames|wait]", file=sys.stderr)
        return 2
    mode, url, token_file, node_id = sys.argv[1:5]
    token = open(token_file, encoding="utf-8").read().strip()
    if mode == "ratelimit":
        return run_ratelimit(url, token, node_id, sys.argv[5] if len(sys.argv) > 5 else 12)
    if mode == "hold":
        return run_hold(url, token, node_id, sys.argv[5] if len(sys.argv) > 5 else 25)
    if mode == "limit":
        return run_limit(url, token, node_id)
    print("unknown mode", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main())
PY
chmod 700 "$WORK/m46_ws.py"
M46_WS_URL="ws://127.0.0.1:${GW_OFF_PORT}/ws/v2/node"

# 1) 逐帧限流：welcome 声明 rateLimitPerSec=5；容量 max(5,10)=10，突发 12 帧第 11 帧起被拒。
if python3 "$WORK/m46_ws.py" ratelimit "$M46_WS_URL" "$WORK/secrets/m46-node.token" "$M46_NODE_ID" 12 > "$M46_CHECKS/m46-ratelimit.txt" 2>&1; then
  ok "M4.6 限流 WS 客户端完成（hello→welcome→突发 12 帧）"
else
  bad "M4.6 限流 WS 客户端异常退出（见 checks/m46-ratelimit.txt）"
fi
check "M4.6 限流：welcome 下发 rateLimitPerSec=5（env 生效）" grep -q '"rateLimitPerSec":5' "$M46_CHECKS/m46-ratelimit.txt"
check "M4.6 限流：超限帧被 node.reject{rate_limited} 拒绝" grep -q '^REJECT rate_limited' "$M46_CHECKS/m46-ratelimit.txt"
check "M4.6 限流：超限连接以 1008 rate_limited 关闭" grep -q '^CLOSE 1008 rate_limited' "$M46_CHECKS/m46-ratelimit.txt"
M46_RATE_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE node_id='$M46_NODE_ID' AND event_type='node.rate_limited'")"
check "M4.6 限流：审计 node.rate_limited 写入 1 条（实际 $M46_RATE_AUDIT）" test "$M46_RATE_AUDIT" = "1"
M46_RATE_DETAIL="$(pg_sql "SELECT detail FROM agent.node_audit WHERE node_id='$M46_NODE_ID' AND event_type='node.rate_limited' ORDER BY id DESC LIMIT 1")"
check "M4.6 限流：审计 detail 只含 nodeId+count（无 token 明文）" bash -c '[[ "$1" == *"$2"* && "$1" == *"count"* && "$1" != *"nt_"* ]]' bash "$M46_RATE_DETAIL" "$M46_NODE_ID"
gw_api "$GW_OFF_PORT" GET "/api/runtime/nodes/$M46_NODE_UUID/audit?limit=20&eventType=node.rate_limited" > "$WORK/resp-m46-audit.json"
check "M4.6 审计 API 可查 node.rate_limited 且 detail 已脱敏/结构完整" jq -e --arg nid "$M46_NODE_ID" '.ok == true and (.data.items | length) == 1 and .data.items[0].eventType == "node.rate_limited" and .data.items[0].detail.nodeId == $nid and .data.items[0].detail.count == 1' "$WORK/resp-m46-audit.json"
check "M4.6 限流不影响既有正向节点（仍在 online）" node_online

# 2) outbox 保留期清理：超期 acked / provider delivered 删除，未超期 acked 与未 ack pending 保留。
M46_OUTBOX_BEFORE="$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID'")"
pg_sql "INSERT INTO agent.node_outbox (node_id, bot_id, kind, idempotency_key, payload_json, status, created_at, delivered_at, acked_at) VALUES
  ('$M46_NODE_ID','','turn.prompt','m46-old-acked','{}','acked', NOW() - interval '3 days', NOW() - interval '3 days', NOW() - interval '2 days'),
  ('$M46_NODE_ID','','turn.prompt','m46-fresh-acked','{}','acked', NOW(), NOW(), NOW()),
  ('$M46_NODE_ID','','session.sync','m46-old-pending','{}','pending', NOW() - interval '3 days', NULL, NULL),
  ('$M46_NODE_ID','','provider.config','m46-old-provider','{}','delivered', NOW() - interval '3 days', NOW() - interval '2 days', NULL)" > /dev/null
M46_OUTBOX_INSERTED="$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID'")"
check "M4.6 outbox 前置：插入 4 行夹具（$M46_OUTBOX_BEFORE→$M46_OUTBOX_INSERTED）" test "$M46_OUTBOX_INSERTED" = "$((M46_OUTBOX_BEFORE + 4))"
M46_OUTBOX_TARGET=$((M46_OUTBOX_BEFORE + 2))
m46_outbox_pruned() {
  local n
  n="$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID'")"
  [ -n "$n" ] && [ "$n" -eq "$M46_OUTBOX_TARGET" ]
}
if wait_for 20 m46_outbox_pruned; then
  ok "M4.6 outbox 清理：短间隔（2s）prune 后终态行按保留期减少到 $M46_OUTBOX_TARGET 行"
else
  bad "M4.6 outbox 清理：20s 内未按保留期清理（期望 $M46_OUTBOX_TARGET 行）"
fi
M46_OUTBOX_AFTER="$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID'")"
check "M4.6 outbox 清理：超期 acked 行已删除" test "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID' AND idempotency_key='m46-old-acked'")" = "0"
check "M4.6 outbox 清理：未超期 acked 行保留" test "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID' AND idempotency_key='m46-fresh-acked'")" = "1"
check "M4.6 outbox 清理：未 ack 的 pending 行保留（不删未终态）" test "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID' AND idempotency_key='m46-old-pending'")" = "1"
check "M4.6 outbox 清理：provider delivered 超期行删除" test "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M46_NODE_ID' AND idempotency_key='m46-old-provider'")" = "0"
check "M4.6 outbox 清理：网关日志只记数量（rows=2，无 idempotencyKey 明文）" bash -c 'grep -q "msg=\"node outbox pruned\" rows=2" "$0" && ! grep -q "m46-old-acked" "$0"' "$M46_GW_LOG"

# 3) 过期 token 后台吊销：签发 expiresAt=now+4s token，连上后由 2s sweep 置 revoked_at 并 4002 踢掉。
M46_EXP_AT="$(date -u -d '+4 seconds' '+%Y-%m-%dT%H:%M:%SZ')"
printf '{"expiresAt":"%s"}' "$M46_EXP_AT" > "$WORK/req-m46-exp.json"
gw_api "$GW_OFF_PORT" POST "/api/runtime/nodes/$M46_NODE_UUID/tokens" "$WORK/req-m46-exp.json" > "$WORK/resp-m46-exp.json"
check "M4.6 签发 expiresAt=now+4s token（expiresAt=$M46_EXP_AT）" jq -e '.ok == true and .data.token.expiresAt != null and (.data.token.token | length > 20)' "$WORK/resp-m46-exp.json"
M46_EXP_TOKEN_ID="$(jq -r '.data.token.id' "$WORK/resp-m46-exp.json")"
"$UTIL" extract "$WORK/resp-m46-exp.json" data.token.token "$WORK/secrets/m46-exp.token" > /dev/null
if python3 "$WORK/m46_ws.py" hold "$M46_WS_URL" "$WORK/secrets/m46-exp.token" "$M46_NODE_ID" 25 > "$M46_CHECKS/m46-expiry.txt" 2>&1; then
  ok "M4.6 过期 token 连接在 sweep 后被服务端关闭"
else
  bad "M4.6 过期 token 连接未被关闭（见 checks/m46-expiry.txt）"
fi
check "M4.6 过期 token 连接先完成 hello→welcome（再被弹掉）" grep -q '^WELCOME' "$M46_CHECKS/m46-expiry.txt"
check "M4.6 过期 token 后台吊销后以 4002 auth_revoked 关闭" grep -q '^CLOSE 4002 auth_revoked' "$M46_CHECKS/m46-expiry.txt"
check "M4.6 过期 token 已在 PG 置 revoked_at" test "$(pg_sql "SELECT (revoked_at IS NOT NULL)::text FROM agent.runtime_node_tokens WHERE id='$M46_EXP_TOKEN_ID'")" = "true"
M46_REVOKED_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
  -H "Authorization: Bearer $(cat "$WORK/secrets/m46-exp.token")" -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
  "http://127.0.0.1:${GW_OFF_PORT}/ws/v2/node" || true)"
check "M4.6 已吊销 token 重连 Upgrade 前 401（HTTP $M46_REVOKED_CODE）" test "$M46_REVOKED_CODE" = "401"
check "M4.6 网关日志记录过期 token 吊销（只记数量）" grep -q "expired node tokens revoked" "$M46_GW_LOG"
check "M4.6 token 清扫不影响其它节点连接（正向节点仍 online）" node_online

check "M4.6 网关无 panic/FATAL 日志" bash -c '! grep -Eqi "panic|FATAL" "$0"' "$M46_GW_LOG"
kill_pid "$M46_GW_PID"; M46_GW_PID=""
if wait_for 15 port_closed "$GW_OFF_PORT"; then ok "M4.6 网关已停止并释放端口 $GW_OFF_PORT（供 §12 反向开关复用）"; else bad "M4.6 网关未释放端口 $GW_OFF_PORT"; fi

# ---------- 11.7 M4.7 IM / 渠道 ingress 经网关转 v2 节点（PG 073） ----------
# 入口为真实路由 POST /api/channel/ingress（单数 channel）：channel=web 属于用户 UI 通道（不校验插件、不包装）。
# 覆盖：在线完整链路（turn.prompt{trigger:"channel"} → mock LLM → channel.reply + 会话事件 + bot_im）、
#       同 attrs.messageId 重复入站幂等（不重复调 mock）、节点离线入队重连补发、
#       terminal 失败推 error 回复（安全短码、无内部错误串）、WS_V2_CHANNEL_TIMEOUT_SEC=2 超时 sweeper。
M47_CHECKS="$EVIDENCE_DIR/checks"
M47_WS_JSON="$M47_CHECKS/m47-browser-ws.jsonl"
M47_WS_READY="$WORK/m47-ws.ready"
M47_WS_STOP="$WORK/m47-ws.stop"
M47_WS_STDERR="$M47_CHECKS/m47-browser-ws-stderr.txt"
: > "$M47_WS_JSON"; : > "$M47_WS_STDERR"; rm -f "$M47_WS_READY" "$M47_WS_STOP"

M47_IDX="$(pg_sql "SELECT count(*) FROM pg_indexes WHERE schemaname='agent' AND tablename='v2_channel_messages' AND indexname='idx_v2_channel_messages_session'")"
check "M4.7 迁移 073 建表 v2_channel_messages 与索引 idx_v2_channel_messages_session" test "$M47_IDX" = "1"
M47_COLS="$(pg_sql "SELECT count(*) FROM information_schema.columns WHERE table_schema='agent' AND table_name='v2_channel_messages'")"
check "M4.7 v2_channel_messages 列数=11（PG 073 DDL）" test "$M47_COLS" = "11"

# 浏览器等价 WS 监听者：附着 sess-e2e-1 并把每一帧追加到 JSONL（只用于断言 channel.reply，不打印凭据）。
cat > "$WORK/m47_ws_listen.py" <<'PY'
#!/usr/bin/env python3
"""M4.7 浏览器等价 WS 监听者：listen 会话并把收到的帧追加到 JSONL，直到 stop 文件出现。"""
import base64
import json
import os
import socket
import struct
import sys
import time

port = int(sys.argv[1])
jar = sys.argv[2]
session = sys.argv[3]
out_path = sys.argv[4]
ready_path = sys.argv[5]
stop_path = sys.argv[6]
CRLF = "\r\n"


def record(env):
    with open(out_path, "a", encoding="utf-8") as f:
        f.write(json.dumps(env, ensure_ascii=False) + "\n")


cookies = []
for raw in open(jar, encoding="utf-8"):
    line = raw.rstrip("\r\n")
    if line.startswith("#HttpOnly_"):
        line = line[len("#HttpOnly_"):]
    elif line.startswith("#") or not line.strip():
        continue
    parts = line.split("\t")
    if len(parts) >= 7:
        cookies.append(parts[5] + "=" + parts[6])
assert cookies, "login cookie jar empty"


class WS:
    def __init__(self):
        self.pending = bytearray()
        self.sock = socket.create_connection(("127.0.0.1", port), timeout=10)
        key = base64.b64encode(os.urandom(16)).decode()
        req = CRLF.join([
            "GET /ws?userId=local&channel=web HTTP/1.1",
            "Host: 127.0.0.1:%d" % port,
            "Origin: http://127.0.0.1:%d" % port,
            "Upgrade: websocket",
            "Connection: Upgrade",
            "Sec-WebSocket-Key: " + key,
            "Sec-WebSocket-Version: 13",
            "Cookie: " + "; ".join(cookies),
            "",
            "",
        ])
        self.sock.sendall(req.encode())
        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise AssertionError("ws handshake closed")
            buf += chunk
        head, rest = buf.split(b"\r\n\r\n", 1)
        assert head.startswith(b"HTTP/1.1 101"), head[:160]
        self.pending.extend(rest)

    def _read(self, n, deadline):
        while len(self.pending) < n:
            remaining = deadline - time.time()
            if remaining <= 0:
                raise socket.timeout("deadline")
            self.sock.settimeout(remaining)
            chunk = self.sock.recv(4096)
            if not chunk:
                raise EOFError("ws closed")
            self.pending.extend(chunk)
        out = bytes(self.pending[:n])
        del self.pending[:n]
        return out

    def _send_frame(self, opcode, data):
        header = bytearray([0x80 | opcode])
        if len(data) < 126:
            header.append(0x80 | len(data))
        elif len(data) < 65536:
            header.append(0x80 | 126)
            header.extend(struct.pack("!H", len(data)))
        else:
            header.append(0x80 | 127)
            header.extend(struct.pack("!Q", len(data)))
        mask = os.urandom(4)
        header.extend(mask)
        self.sock.sendall(bytes(header) + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def send_json(self, obj):
        self._send_frame(0x1, json.dumps(obj, separators=(",", ":")).encode())

    def recv(self, timeout):
        deadline = time.time() + timeout
        while True:
            b1, b2 = self._read(2, deadline)
            opcode = b1 & 0x0F
            n = b2 & 0x7F
            masked = bool(b2 & 0x80)
            if n == 126:
                n = struct.unpack("!H", self._read(2, deadline))[0]
            elif n == 127:
                n = struct.unpack("!Q", self._read(8, deadline))[0]
            mask = self._read(4, deadline) if masked else b""
            data = self._read(n, deadline)
            if masked:
                data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
            if opcode == 1:
                return json.loads(data.decode())
            if opcode == 8:
                raise EOFError("server closed ws")
            if opcode == 9:
                self._send_frame(0xA, data)
                continue
            if opcode == 0xA:
                continue


ws = WS()
ws.send_json({"type": "listen", "sessionId": session})
deadline = time.time() + 20
while time.time() < deadline:
    try:
        env = ws.recv(min(0.5, max(0.05, deadline - time.time())))
    except socket.timeout:
        continue
    record(env)
    if env.get("type") == "session.ready" and env.get("sessionId") == session:
        break
else:
    sys.exit(1)
with open(ready_path, "w", encoding="utf-8") as f:
    f.write("ready\n")
deadline = time.time() + 300
while time.time() < deadline and not os.path.exists(stop_path):
    try:
        env = ws.recv(0.5)
    except socket.timeout:
        continue
    except EOFError:
        break
    record(env)
try:
    ws.sock.close()
except OSError:
    pass
PY
python3 "$WORK/m47_ws_listen.py" "$GW_PORT" "$WORK/cookie-$GW_PORT.jar" "sess-e2e-1" \
  "$M47_WS_JSON" "$M47_WS_READY" "$M47_WS_STOP" > /dev/null 2>>"$M47_WS_STDERR" &
M47_LISTEN_PID=$!
if wait_for 25 test -f "$M47_WS_READY"; then
  ok "M4.7 浏览器等价 WS 监听者附着会话 sess-e2e-1（listen → session.ready）"
else
  bad "M4.7 WS 监听者未就绪（见 checks/m47-browser-ws-stderr.txt）"
fi

m47_wait_status() { # m47_wait_status <channel_message_id> <status> [timeout_sec]
  local id="$1" want="$2" sec="${3:-40}"
  local deadline=$(( $(date +%s) + sec ))
  while [ "$(date +%s)" -le "$deadline" ]; do
    [ "$(pg_sql "SELECT status FROM agent.v2_channel_messages WHERE channel_message_id='$id'")" = "$want" ] && return 0
    sleep 0.3
  done
  return 1
}
m47_ws_has_reply() { # m47_ws_has_reply <kind> <text>
  python3 - "$M47_WS_JSON" "$1" "$2" <<'PY'
import json, sys
path, kind, text = sys.argv[1], sys.argv[2], sys.argv[3]
try:
    lines = open(path, encoding="utf-8").read().splitlines()
except OSError:
    sys.exit(1)
for line in lines:
    line = line.strip()
    if not line:
        continue
    try:
        e = json.loads(line)
    except Exception:
        continue
    if e.get("type") == "channel.reply":
        d = e.get("data") or {}
        if d.get("kind") == kind and d.get("text") == text:
            sys.exit(0)
sys.exit(1)
PY
}
m47_ws_reply_count() { # m47_ws_reply_count <kind> <text>
  python3 - "$M47_WS_JSON" "$1" "$2" <<'PY'
import json, sys
path, kind, text = sys.argv[1], sys.argv[2], sys.argv[3]
n = 0
try:
    lines = open(path, encoding="utf-8").read().splitlines()
except OSError:
    lines = []
for line in lines:
    line = line.strip()
    if not line:
        continue
    try:
        e = json.loads(line)
    except Exception:
        continue
    if e.get("type") == "channel.reply":
        d = e.get("data") or {}
        if d.get("kind") == kind and d.get("text") == text:
            n += 1
print(n)
PY
}
node_offline() {
  gw_api "$GW_PORT" GET "/api/runtime/nodes/$NODE_UUID" \
    | jq -e '.ok == true and .data.online == false' >/dev/null 2>&1
}

# --- A. 在线完整链路 ---
M47_MSG1="m47-relay-1"
M47_IN_ID1="web:$M47_MSG1"
M47_KEY1="im:web:bot-e2e:$M47_MSG1"
M47_MOCK1_BEFORE="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
printf '{"channel":"web","botId":"bot-e2e","sessionId":"sess-e2e-1","text":"hello e2e marker m47 relay","attrs":{"messageId":"%s"}}' "$M47_MSG1" > "$WORK/req-m47-ingress1.json"
gw_api "$GW_PORT" POST /api/channel/ingress "$WORK/req-m47-ingress1.json" > "$WORK/resp-m47-ingress1.json"
check "M4.7 POST /api/channel/ingress 命中 relay 返回 ok + runId=$M47_KEY1" jq -e --arg k "$M47_KEY1" '.ok == true and .data.runId == $k' "$WORK/resp-m47-ingress1.json"
if wait_for 40 m47_wait_status "$M47_IN_ID1" replied; then
  ok "M4.7 在线入站经 v2 节点完成：in 行 status=replied"
else
  bad "M4.7 在线入站未在 40s 内 replied"
fi
if wait_for 15 prompt_acked "$M47_KEY1"; then
  ok "M4.7 turn.prompt（idempotencyKey=$M47_KEY1）已 ack node_outbox"
else
  bad "M4.7 turn.prompt 未被 ack"
fi
M47_IN1_ROW="$(pg_sql "SELECT channel_type || '|' || bot_id || '|' || session_id || '|' || node_id || '|' || direction || '|' || status || '|' || idempotency_key || '|' || text FROM agent.v2_channel_messages WHERE channel_message_id='$M47_IN_ID1'")"
check "M4.7 in 行字段/状态/idempotency_key 正确（web|bot-e2e|sess-e2e-1|$NODE_ID|in|replied|$M47_KEY1）" test "$M47_IN1_ROW" = "web|bot-e2e|sess-e2e-1|$NODE_ID|in|replied|$M47_KEY1|hello e2e marker m47 relay"
M47_MOCK1_AFTER="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
M47_REPLY1="e2e-mock-reply-$((M47_MOCK1_BEFORE + 1))"
check "M4.7 在线入站 relay 恰好触发 1 次 mock LLM 调用（$M47_MOCK1_BEFORE→$M47_MOCK1_AFTER）" test "$M47_MOCK1_AFTER" -eq "$((M47_MOCK1_BEFORE + 1))"
check "M4.7 最新 mock 请求带 hello 标记（入站 text 送达 runtime）" jq -s -e 'map(select(.event=="request")) | last | (.markers | index("hello")) != null' "$MOCK_LOG"
M47_OUT1_ROW="$(pg_sql "SELECT direction || '|' || status || '|' || idempotency_key || '|' || text FROM agent.v2_channel_messages WHERE channel_message_id='out:$M47_IN_ID1'")"
check "M4.7 out 行 direction=out/status=replied/idempotency_key=...:out/text=最后 assistant 文本（$M47_REPLY1）" test "$M47_OUT1_ROW" = "out|replied|$M47_KEY1:out|$M47_REPLY1"
M47_OUTBOX1="$(pg_sql "SELECT status || '|' || (payload_json::jsonb ->> 'trigger') FROM agent.node_outbox WHERE idempotency_key='$M47_KEY1'")"
check "M4.7 node_outbox turn.prompt status=acked 且 payload.trigger=channel" test "$M47_OUTBOX1" = "acked|channel"
M47_AUDIT1="$(pg_sql "SELECT (detail::jsonb->>'trigger') || '|' || (detail::jsonb->>'mode') FROM agent.node_audit WHERE event_type='turn.prompt' AND detail::jsonb->>'idempotencyKey'='$M47_KEY1' ORDER BY id ASC LIMIT 1")"
check "M4.7 审计 turn.prompt trigger=channel mode=online" test "$M47_AUDIT1" = "channel|online"
M47_RT_USER="$(rt_sql "SELECT content FROM messages WHERE session_id='sess-e2e-1' AND role='user' ORDER BY id DESC LIMIT 1" | jq -r '.[0].content // ""')"
check "M4.7 channel=web 入站正文按原文进 turn.prompt（未被 <channel> 包装）" test "$M47_RT_USER" = "hello e2e marker m47 relay"
if wait_for 15 m47_ws_has_reply text "$M47_REPLY1"; then
  ok "M4.7 WS 监听者收到 channel.reply{kind:text,text=$M47_REPLY1}"
else
  bad "M4.7 WS 监听者未收到 channel.reply 文本回复"
fi
if python3 - "$M47_WS_JSON" "$M47_REPLY1" "$M47_CHECKS/m47-ws-reply-text.json" <<'PY'
import json, sys
path, want, out = sys.argv[1], sys.argv[2], sys.argv[3]
frames = []
for line in open(path, encoding="utf-8"):
    line = line.strip()
    if not line:
        continue
    e = json.loads(line)
    if e.get("type") == "channel.reply":
        d = e.get("data") or {}
        if d.get("text") == want:
            frames.append(e)
assert len(frames) == 1, len(frames)
e = frames[0]
d = e["data"]
assert d.get("kind") == "text", d
assert d.get("sessionId") == "sess-e2e-1", d
assert d.get("botId") == "bot-e2e", d
assert d.get("channelType") == "web", d
assert str(d.get("runId", "")).startswith("gw-"), d
assert e.get("sessionId") == "sess-e2e-1", e
json.dump(e, open(out, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
PY
then
  ok "M4.7 channel.reply 字段完整（kind=text/sessionId/botId/channelType/runId=gw-*）"
else
  bad "M4.7 channel.reply 字段不完整"
fi
gw_api "$GW_PORT" GET "/api/sessions/replay?sessionId=sess-e2e-1&compact=0" > "$M47_CHECKS/m47-session-replay-text.json"
if python3 - "$M47_CHECKS/m47-session-replay-text.json" "$M47_REPLY1" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
want = sys.argv[2]
assert doc.get("ok") is True, doc
envs = doc["data"].get("envelopes") or []
hits = [e for e in envs if e.get("type") == "channel.reply" and (e.get("data") or {}).get("kind") == "text" and (e.get("data") or {}).get("text") == want]
assert len(hits) == 1, len(hits)
assert hits[0].get("sessionId") == "sess-e2e-1", hits[0]
PY
then
  ok "M4.7 GET /api/sessions/replay 会话事件可见 channel.reply 文本回复（1 条）"
else
  bad "M4.7 会话事件未见到 channel.reply 文本回复"
fi
gw_api "$GW_PORT" GET "/api/sessions/replay?sessionId=sess-e2e-1&compact=1&botIm=1&limit=200" > "$M47_CHECKS/m47-bot-im.json"
if python3 - "$M47_CHECKS/m47-bot-im.json" "$M47_REPLY1" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
want = sys.argv[2]
assert doc.get("ok") is True, doc
data = doc["data"]
assert data.get("source") == "bot_im" and data.get("botIm") is True, data
msgs = data.get("messages") or []
hits = [m for m in msgs if m.get("role") == "assistant" and m.get("type") == "text" and m.get("text") == want]
assert len(hits) >= 1, [m.get("text") for m in msgs[-5:]]
PY
then
  ok "M4.7 GET /api/sessions/replay?botIm=1 可见 bot_im_messages 物化的助手回复"
else
  bad "M4.7 bot_im 接口未见到助手回复"
fi
check "M4.7 bot_im_messages 表物化 1 条对应回复（channel.reply 经既有 MaterializeBotImFromEnvelope）" test "$(pg_sql "SELECT count(*) FROM agent.bot_im_messages WHERE session_id='sess-e2e-1' AND role='assistant' AND msg_type='text' AND text='$M47_REPLY1' AND id LIKE 'reply-text:%'")" = "1"

# --- B. 重复入站幂等 ---
M47_MOCK_DUP_BEFORE="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
gw_api "$GW_PORT" POST /api/channel/ingress "$WORK/req-m47-ingress1.json" > "$WORK/resp-m47-ingress1-dup.json"
check "M4.7 重复 POST 同 attrs.messageId 返回既有 runId=$M47_KEY1" jq -e --arg k "$M47_KEY1" '.ok == true and .data.runId == $k' "$WORK/resp-m47-ingress1-dup.json"
sleep 2
M47_MOCK_DUP_AFTER="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
check "M4.7 重复入站未再次调用 mock LLM（$M47_MOCK_DUP_BEFORE→$M47_MOCK_DUP_AFTER）" test "$M47_MOCK_DUP_BEFORE" = "$M47_MOCK_DUP_AFTER"
check "M4.7 重复入站未新增 v2_channel_messages 行（仍 2 行 in/out）" test "$(pg_sql "SELECT count(*) FROM agent.v2_channel_messages WHERE channel_message_id IN ('$M47_IN_ID1','out:$M47_IN_ID1')")" = "2"
check "M4.7 重复入站未新增 node_outbox turn.prompt 行（仍 1 行）" test "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE idempotency_key='$M47_KEY1'")" = "1"
check "M4.7 重复入站未新增 turn.prompt 审计（仍 1 条）" test "$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.prompt' AND detail::jsonb->>'idempotencyKey'='$M47_KEY1'")" = "1"
check "M4.7 重复入站未重复推送 channel.reply（WS text 帧仍 1 条）" test "$(m47_ws_reply_count text "$M47_REPLY1")" = "1"

# --- C. 节点离线入队 + 重连补发 ---
kill_pid "$NODE_PID"; NODE_PID=""
if wait_for 15 node_offline; then
  ok "M4.7 节点进程已停止且网关在线态 false（离线入队前置）"
else
  bad "M4.7 节点停止后仍显示 online"
fi
M47_MSG2="m47-relay-offline-1"
M47_IN_ID2="web:$M47_MSG2"
M47_KEY2="im:web:bot-e2e:$M47_MSG2"
M47_MOCK2_BEFORE="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
printf '{"channel":"web","botId":"bot-e2e","sessionId":"sess-e2e-1","text":"offline queued e2e m47 relay","attrs":{"messageId":"%s"}}' "$M47_MSG2" > "$WORK/req-m47-ingress2.json"
gw_api "$GW_PORT" POST /api/channel/ingress "$WORK/req-m47-ingress2.json" > "$WORK/resp-m47-ingress2.json"
check "M4.7 节点离线时 POST ingress 仍返回 ok + runId=$M47_KEY2" jq -e --arg k "$M47_KEY2" '.ok == true and .data.runId == $k' "$WORK/resp-m47-ingress2.json"
check "M4.7 离线入站 in 行 status=accepted（待节点重连）" test "$(pg_sql "SELECT status FROM agent.v2_channel_messages WHERE channel_message_id='$M47_IN_ID2'")" = "accepted"
M47_OUTBOX2="$(pg_sql "SELECT status || '|' || (payload_json::jsonb ->> 'trigger') FROM agent.node_outbox WHERE idempotency_key='$M47_KEY2'")"
check "M4.7 离线入站写入 node_outbox pending 且 payload.trigger=channel" test "$M47_OUTBOX2" = "pending|channel"
check "M4.7 离线入站暂无 out 行" test "$(pg_sql "SELECT count(*) FROM agent.v2_channel_messages WHERE channel_message_id='out:$M47_IN_ID2'")" = "0"
M47_AUDIT2="$(pg_sql "SELECT (detail::jsonb->>'mode') || '|' || (detail::jsonb->>'trigger') FROM agent.node_audit WHERE event_type='turn.prompt' AND detail::jsonb->>'idempotencyKey'='$M47_KEY2' ORDER BY id DESC LIMIT 1")"
check "M4.7 离线入队审计 mode=queued trigger=channel" test "$M47_AUDIT2" = "queued|channel"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 30 node_online; then ok "M4.7 节点重启后重新 online（客户端重连）"; else bad "M4.7 节点重启后未 online"; fi
if wait_for 45 m47_wait_status "$M47_IN_ID2" replied; then
  ok "M4.7 重连补发 turn.prompt 后 in 行置 replied"
else
  bad "M4.7 离线入站重连后未 replied"
fi
if wait_for 15 prompt_acked "$M47_KEY2"; then
  ok "M4.7 重连后 node_outbox turn.prompt 置 acked"
else
  bad "M4.7 重连后 prompt 未 ack"
fi
M47_MOCK2_AFTER="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
M47_REPLY2="e2e-mock-reply-$((M47_MOCK2_BEFORE + 1))"
check "M4.7 重连后离线入站恰好补跑 1 次 mock（$M47_MOCK2_BEFORE→$M47_MOCK2_AFTER）" test "$M47_MOCK2_AFTER" -eq "$((M47_MOCK2_BEFORE + 1))"
check "M4.7 重连后 out 行 replied 且文本=最后 assistant 回复（$M47_REPLY2）" test "$(pg_sql "SELECT direction || '|' || status || '|' || text FROM agent.v2_channel_messages WHERE channel_message_id='out:$M47_IN_ID2'")" = "out|replied|$M47_REPLY2"
if wait_for 15 m47_ws_has_reply text "$M47_REPLY2"; then
  ok "M4.7 重连补发完成后 WS 监听者收到 channel.reply{kind:text,text=$M47_REPLY2}"
else
  bad "M4.7 重连补发后 WS 未收到 channel.reply"
fi
check "M4.7 重连补发回复物化 bot_im_messages 1 条" test "$(pg_sql "SELECT count(*) FROM agent.bot_im_messages WHERE session_id='sess-e2e-1' AND role='assistant' AND text='$M47_REPLY2'")" = "1"

# --- D. terminal 失败 → error 回复（安全短码、无内部串/密钥） ---
M47_MSG3="m47-relay-fail-1"
M47_IN_ID3="web:$M47_MSG3"
M47_KEY3="im:web:bot-e2e:$M47_MSG3"
M47_MOCK3_BEFORE="$(jq -s 'map(select(.event=="request")) | length' "$MOCK_LOG")"
printf '{"channel":"web","botId":"bot-e2e","sessionId":"sess-e2e-1","text":"relay-fail-marker m47 mock failure","attrs":{"messageId":"%s"}}' "$M47_MSG3" > "$WORK/req-m47-ingress3.json"
gw_api "$GW_PORT" POST /api/channel/ingress "$WORK/req-m47-ingress3.json" > "$WORK/resp-m47-ingress3.json"
check "M4.7 失败场景 POST ingress 返回 ok + runId=$M47_KEY3" jq -e --arg k "$M47_KEY3" '.ok == true and .data.runId == $k' "$WORK/resp-m47-ingress3.json"
if wait_for 40 m47_wait_status "$M47_IN_ID3" failed; then
  ok "M4.7 mock LLM 失败 → turn.terminal failed → in 行置 failed"
else
  bad "M4.7 失败入站未在 40s 内 failed"
fi
check "M4.7 失败 out 行 status=failed 且 text=执行失败" test "$(pg_sql "SELECT direction || '|' || status || '|' || text FROM agent.v2_channel_messages WHERE channel_message_id='out:$M47_IN_ID3'")" = "out|failed|执行失败"
if wait_for 15 m47_ws_has_reply error "执行失败"; then
  ok "M4.7 失败时 WS 监听者收到 channel.reply{kind:error,text:执行失败}"
else
  bad "M4.7 失败时 WS 未收到 error 回复"
fi
if python3 - "$M47_WS_JSON" "$M47_CHECKS/m47-ws-reply-error.json" <<'PY'
import json, re, sys
path, out = sys.argv[1], sys.argv[2]
hits = []
for line in open(path, encoding="utf-8"):
    line = line.strip()
    if not line:
        continue
    e = json.loads(line)
    if e.get("type") == "channel.reply":
        d = e.get("data") or {}
        if d.get("kind") == "error":
            hits.append(e)
assert len(hits) == 1, len(hits)
e = hits[0]
d = e["data"]
assert d.get("text") == "执行失败", d
assert d.get("code") == "failed", d
assert re.fullmatch(r"[a-z0-9_-]{1,40}", d.get("code") or ""), d.get("code")
for k in ("sessionId", "botId", "channelType", "runId"):
    assert d.get(k), (k, d)
raw = json.dumps(e, ensure_ascii=False)
for bad in ("llm:", "curl", "e2e-fake", "fallback", "sk-", "nv1:", "nt_", "goroutine", "panic", "stack", "/tmp/", "/home/"):
    assert bad not in raw, (bad, raw[:400])
json.dump(e, open(out, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
PY
then
  ok "M4.7 error 回复 code=failed（安全短码），无内部错误串/栈/密钥字段"
else
  bad "M4.7 error 回复字段或脱敏不合规"
fi
check "M4.7 失败场景触发 mock 1 次且最新请求带 relayfail 标记" jq -s -e --argjson n "$((M47_MOCK3_BEFORE + 1))" 'map(select(.event=="request")) as $r | (($r | length) == $n) and (($r[-1].markers | index("relayfail")) != null)' "$MOCK_LOG"
gw_api "$GW_PORT" GET "/api/sessions/replay?sessionId=sess-e2e-1&compact=0" > "$M47_CHECKS/m47-session-replay-error.json"
if python3 - "$M47_CHECKS/m47-session-replay-error.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc.get("ok") is True, doc
envs = doc["data"].get("envelopes") or []
hits = [e for e in envs if e.get("type") == "channel.reply" and (e.get("data") or {}).get("kind") == "error" and (e.get("data") or {}).get("text") == "执行失败" and (e.get("data") or {}).get("code") == "failed"]
assert len(hits) == 1, len(hits)
PY
then
  ok "M4.7 GET /api/sessions/replay 会话事件可见 error 回复（1 条，code=failed）"
else
  bad "M4.7 会话事件未见到 error 回复"
fi

# --- E. WS_V2_CHANNEL_TIMEOUT_SEC=2 超时 sweeper ---
kill_pid "$NODE_PID"; NODE_PID=""
if wait_for 15 node_offline; then ok "M4.7 超时 sweeper 验收前置：节点离线"; else bad "M4.7 超时验收前置失败：节点仍 online"; fi
M47_SHORT_LOG="$EVIDENCE_DIR/gateway-m47-timeout.log"
: > "$M47_SHORT_LOG"
if port_closed "$GW_OFF_PORT"; then ok "M4.7 短超时网关端口 $GW_OFF_PORT 空闲"; else bad "M4.7 短超时网关端口 $GW_OFF_PORT 被占用"; fi
start_gateway "$GW_OFF_PORT" 1 "$M47_SHORT_LOG" WS_V2_CHANNEL_TIMEOUT_SEC=2
M47_GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$GW_OFF_PORT"; then ok "M4.7 短超时网关（WS_V2_CHANNEL_TIMEOUT_SEC=2）已启动"; else bad "M4.7 短超时网关未就绪"; fi
check "M4.7 短超时网关本地登录可用" login_gateway "$GW_OFF_PORT"
M47_MSG4="m47-relay-timeout-1"
M47_IN_ID4="web:$M47_MSG4"
M47_KEY4="im:web:bot-e2e:$M47_MSG4"
printf '{"channel":"web","botId":"bot-e2e","sessionId":"sess-e2e-1","text":"hello e2e marker m47 timeout","attrs":{"messageId":"%s"}}' "$M47_MSG4" > "$WORK/req-m47-ingress4.json"
gw_api "$GW_OFF_PORT" POST /api/channel/ingress "$WORK/req-m47-ingress4.json" > "$WORK/resp-m47-ingress4.json"
check "M4.7 超时场景 POST ingress 返回 ok + runId=$M47_KEY4" jq -e --arg k "$M47_KEY4" '.ok == true and .data.runId == $k' "$WORK/resp-m47-ingress4.json"
check "M4.7 超时入站初始 in 行 accepted" test "$(pg_sql "SELECT status FROM agent.v2_channel_messages WHERE channel_message_id='$M47_IN_ID4'")" = "accepted"
if wait_for 20 m47_wait_status "$M47_IN_ID4" expired; then
  ok "M4.7 超过 WS_V2_CHANNEL_TIMEOUT_SEC=2 后 sweeper 把 in 行置 expired"
else
  bad "M4.7 入站超时未置 expired"
fi
check "M4.7 超时 out 行 status=expired 且 text=执行超时" test "$(pg_sql "SELECT direction || '|' || status || '|' || text FROM agent.v2_channel_messages WHERE channel_message_id='out:$M47_IN_ID4'")" = "out|expired|执行超时"
M47_RUN4="$(pg_sql "SELECT payload_json::jsonb->>'runId' FROM agent.node_outbox WHERE idempotency_key='$M47_KEY4'")"
check "M4.7 超时入站 node_outbox 有 runId（$M47_RUN4）" test -n "$M47_RUN4"
check "M4.7 超时错误回复落 session_events（kind=error/code=timeout/text=执行超时/runId=$M47_RUN4）" test "$(pg_sql "SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND event_type='channel.reply' AND payload_json::jsonb->'data'->>'kind'='error' AND payload_json::jsonb->'data'->>'code'='timeout' AND payload_json::jsonb->'data'->>'text'='执行超时' AND payload_json::jsonb->'data'->>'runId'='$M47_RUN4'")" = "1"
M47_TIMEOUT_REPLY_BEFORE="$(pg_sql "SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND event_type='channel.reply' AND payload_json::jsonb->'data'->>'code'='timeout' AND payload_json::jsonb->'data'->>'runId'='$M47_RUN4'")"
kill_pid "$M47_GW_PID"; M47_GW_PID=""
if wait_for 15 port_closed "$GW_OFF_PORT"; then ok "M4.7 短超时网关已停止并释放端口 $GW_OFF_PORT（供 §12 复用）"; else bad "M4.7 短超时网关未释放端口 $GW_OFF_PORT"; fi
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 30 node_online; then ok "M4.7 节点再次重启并 online（恢复主网关正向节点）"; else bad "M4.7 节点再次重启后未 online"; fi
if wait_for 30 prompt_acked "$M47_KEY4"; then ok "M4.7 超时入站 pending turn.prompt 重连后仍被补发并 ack"; else bad "M4.7 超时入站 prompt 重连后未 ack"; fi
sleep 1
check "M4.7 已超时入站后续终端到达也不重复推回复（in/out 仍 expired、timeout reply 仍 1 条）" test "$(pg_sql "SELECT (SELECT count(*) FROM agent.v2_channel_messages WHERE channel_message_id IN ('$M47_IN_ID4','out:$M47_IN_ID4') AND status='expired')::text || '|' || (SELECT count(*) FROM agent.session_events WHERE session_id='sess-e2e-1' AND event_type='channel.reply' AND payload_json::jsonb->'data'->>'code'='timeout' AND payload_json::jsonb->'data'->>'runId'='$M47_RUN4')::text")" = "2|$M47_TIMEOUT_REPLY_BEFORE"

# --- F. 073 表汇总 + 监听者收尾 ---
check "M4.7 073 表共 8 行（4 入站 + 4 出站）" test "$(pg_sql "SELECT count(*) FROM agent.v2_channel_messages WHERE channel_message_id LIKE 'web:m47-relay-%' OR channel_message_id LIKE 'out:web:m47-relay-%'")" = "8"
check "M4.7 所有 relay turn.prompt payload.trigger=channel（4 条）" test "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE kind='turn.prompt' AND idempotency_key LIKE 'im:web:bot-e2e:m47-relay-%' AND payload_json::jsonb->>'trigger'='channel'")" = "4"
check "M4.7 审计 turn.prompt 4 条均 trigger=channel" test "$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='turn.prompt' AND detail::jsonb->>'idempotencyKey' LIKE 'im:web:bot-e2e:m47-relay-%' AND detail::jsonb->>'trigger'='channel'")" = "4"
pg_sql "SELECT channel_message_id, direction, status, bot_id, session_id, node_id, idempotency_key, text FROM agent.v2_channel_messages WHERE channel_message_id LIKE 'web:m47-relay-%' OR channel_message_id LIKE 'out:web:m47-relay-%' ORDER BY created_at ASC, channel_message_id ASC" > "$M47_CHECKS/m47-channel-messages.tsv"
: > "$M47_WS_STOP"
sleep 1
kill_pid "$M47_LISTEN_PID"; M47_LISTEN_PID=""
M47_WS_SUMMARY="$(python3 - "$M47_WS_JSON" <<'PY'
import collections, json, sys
c = collections.Counter()
for line in open(sys.argv[1], encoding="utf-8"):
    line = line.strip()
    if not line:
        continue
    e = json.loads(line)
    if e.get("type") == "channel.reply":
        d = e.get("data") or {}
        c[str(d.get("kind", ""))] += 1
print(f"text={c['text']} error={c['error']} total={sum(c.values())}")
PY
)"
check "M4.7 WS 监听者共收到 3 条 channel.reply（text=2, error=1，无重复）" test "$M47_WS_SUMMARY" = "text=2 error=1 total=3"
check "M4.7 WS 监听者无异常退出（stderr 无 Traceback）" bash -c '! grep -q "Traceback" "$0"' "$M47_WS_STDERR"

# ---------- 11.8 M5.2 S5 可观测性：/metrics（默认关→显式开）与指标断言 ----------
M52_CHECKS="$EVIDENCE_DIR/checks"
M52_METRICS_FILE="$M52_CHECKS/m52-metrics.txt"
M52_METRICS_URL="http://127.0.0.1:${GW_PORT}/metrics"
M52_ADDR_URL="http://127.0.0.1:${METRICS_ADDR_PORT}/metrics"
m52_metric_sum() { # m52_metric_sum <file> <metric-name>
  python3 - "$1" "$2" <<'PYM52'
import sys
text = open(sys.argv[1], encoding="utf-8").read()
name = sys.argv[2]
total = 0.0
found = 0
for line in text.splitlines():
    if line.startswith("#") or not line.startswith(name):
        continue
    rest = line[len(name):]
    if rest and rest[0] not in " {":
        continue
    total += float(rest.rsplit(" ", 1)[1])
    found += 1
if found == 0:
    sys.exit(1)
print(f"{total:g}")
PYM52
}
m52_metric_exact() { # m52_metric_exact <file> <sample-prefix> -> value
  python3 - "$1" "$2" <<'PYM52'
import sys
text = open(sys.argv[1], encoding="utf-8").read()
sample = sys.argv[2]
for line in text.splitlines():
    if line.startswith(sample + " "):
        print(line.rsplit(" ", 1)[1])
        sys.exit(0)
sys.exit(1)
PYM52
}

M52_NOAUTH_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' "$M52_METRICS_URL" || true)"
check "M5.2 /metrics 无 Authorization 返回 401（HTTP $M52_NOAUTH_CODE）" test "$M52_NOAUTH_CODE" = "401"
M52_BAD_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer wrong-metrics-token' "$M52_METRICS_URL" || true)"
check "M5.2 /metrics 错误 Bearer 返回 401（HTTP $M52_BAD_CODE）" test "$M52_BAD_CODE" = "401"
M52_CT="$(curl -sS --max-time 5 -D - -o "$M52_METRICS_FILE" -H "Authorization: Bearer $METRICS_TOKEN" "$M52_METRICS_URL" | tr -d '\r' | awk -F': ' 'tolower($1)=="content-type"{print $2}')"
check "M5.2 /metrics 正确 Bearer 返回 Prometheus text/plain 0.0.4（$M52_CT）" bash -c '[[ "$1" == text/plain* && "$1" == *version=0.0.4* ]]' bash "$M52_CT"
for m52_name in \
  autobot_v2_node_connections \
  autobot_v2_node_turns_total \
  autobot_v2_node_events_total \
  autobot_v2_node_event_lag_seconds \
  autobot_v2_node_outbox_pending \
  autobot_v2_node_rate_limited_total \
  autobot_v2_node_permission_pending \
  autobot_v2_node_relay_pending; do
  check "M5.2 /metrics 含指标 $m52_name（HELP+TYPE）" bash -c 'grep -q "^# TYPE $2 " "$1" && grep -q "^# HELP $2 " "$1"' bash "$M52_METRICS_FILE" "$m52_name"
done
M52_SAMPLE_LINES="$(grep -c '^autobot_v2_node_' "$M52_METRICS_FILE" || true)"
check "M5.2 /metrics 样本行 >= 8（实际 $M52_SAMPLE_LINES）" test "$M52_SAMPLE_LINES" -ge 8

M52_ADDR_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $METRICS_TOKEN" "$M52_ADDR_URL" || true)"
check "M5.2 独立 WS_METRICS_ADDR 监听器（127.0.0.1:$METRICS_ADDR_PORT）/metrics 200" test "$M52_ADDR_CODE" = "200"
M52_ADDR_404="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $METRICS_TOKEN" "http://127.0.0.1:${METRICS_ADDR_PORT}/api/auth/me" || true)"
check "M5.2 独立监听器只挂 /metrics（/api/auth/me 404）" test "$M52_ADDR_404" = "404"

# 连接数：节点在线时应 >= 1（且带 platform 标签）
M52_CONN_ON="$(m52_metric_sum "$M52_METRICS_FILE" autobot_v2_node_connections)"
check "M5.2 节点在线时 connections >= 1（实际 $M52_CONN_ON）" python3 -c "import sys; sys.exit(0 if float(sys.argv[1]) >= 1 else 1)" "$M52_CONN_ON"
check "M5.2 connections 带 platform 标签样本" grep -qE '^autobot_v2_node_connections\{platform="[^"]*"\} ' "$M52_METRICS_FILE"

# events_total 随 turn 增长：先记基线，投递一个新 turn，完成后再抓一次
M52_EV_BEFORE="$(m52_metric_sum "$M52_METRICS_FILE" autobot_v2_node_events_total)"
printf '{"botId":"bot-e2e","text":"metrics marker e2e turn","idempotencyKey":"e2e-metrics-turn-1"}' > "$WORK/req-m52-prompt.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$WORK/req-m52-prompt.json" > "$WORK/resp-m52-prompt.json"
check "M5.2 metrics 测试 turn.prompt 投递成功（queued=false）" jq -e '.ok == true and .data.queued == false' "$WORK/resp-m52-prompt.json"
if wait_for 30 turn_done e2e-metrics-turn-1; then ok "M5.2 metrics 测试 turn 完成（terminal status=ok）"; else bad "M5.2 metrics 测试 turn 未完成"; fi
if wait_for 20 prompt_acked e2e-metrics-turn-1; then ok "M5.2 metrics 测试 turn 已被网关 ack（事件已入库）"; else bad "M5.2 metrics 测试 turn 未 ack"; fi
curl -sS --max-time 5 -H "Authorization: Bearer $METRICS_TOKEN" "$M52_METRICS_URL" > "$M52_METRICS_FILE"
M52_EV_AFTER="$(m52_metric_sum "$M52_METRICS_FILE" autobot_v2_node_events_total)"
check "M5.2 events_total 随 turn 增长（$M52_EV_BEFORE -> $M52_EV_AFTER）" python3 -c "import sys; sys.exit(0 if float(sys.argv[2]) > float(sys.argv[1]) else 1)" "$M52_EV_BEFORE" "$M52_EV_AFTER"
M52_TURNS_OK="$(m52_metric_exact "$M52_METRICS_FILE" 'autobot_v2_node_turns_total{status="ok"}')"
check "M5.2 turns_total{status=\"ok\"} >= 1（实际 $M52_TURNS_OK）" python3 -c "import sys; sys.exit(0 if float(sys.argv[1]) >= 1 else 1)" "$M52_TURNS_OK"
check "M5.2 rate_limited_total 样本存在" grep -q '^autobot_v2_node_rate_limited_total ' "$M52_METRICS_FILE"

# runtime --v2-metrics：stdout Prometheus 文本（只读，不含凭据）
M52_RT_METRICS="$M52_CHECKS/m52-runtime-metrics.txt"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-metrics --config "$WORK/runtime-config.json" > "$M52_RT_METRICS" 2> "$M52_CHECKS/m52-runtime-metrics.err"
M52_RT_RC=$?
check "M5.2 runtime --v2-metrics 退出 0" test "$M52_RT_RC" = "0"
for m52_rt_name in \
  autobot_v2_runtime_schema_version \
  autobot_v2_runtime_bots \
  autobot_v2_runtime_sessions \
  autobot_v2_runtime_messages \
  autobot_v2_runtime_outbox_messages \
  autobot_v2_runtime_wake_runs \
  autobot_v2_runtime_next_wake_timestamp_seconds \
  autobot_v2_runtime_lock_present; do
  check "M5.2 runtime --v2-metrics 含指标 $m52_rt_name" bash -c 'grep -q "^# TYPE $2 " "$1"' bash "$M52_RT_METRICS" "$m52_rt_name"
done
check "M5.2 runtime --v2-metrics 输出无凭据明文" bash -c '! grep -Eq "e2e-fake-provider-key|e2e-fake-local-fallback-key|Bearer|enc:v1:" "$1"' bash "$M52_RT_METRICS"

# 下线节点 → connections 归零；随后重启节点恢复在线（供 §12 后续用例）
kill_pid "$NODE_PID"; NODE_PID=""
if wait_for 15 node_offline; then ok "M5.2 connections 验收：节点已下线"; else bad "M5.2 connections 验收：节点下线等待超时"; fi
curl -sS --max-time 5 -H "Authorization: Bearer $METRICS_TOKEN" "$M52_METRICS_URL" > "$M52_METRICS_FILE"
M52_CONN_OFF="$(m52_metric_sum "$M52_METRICS_FILE" autobot_v2_node_connections)"
check "M5.2 节点下线后 connections 归零（实际 $M52_CONN_OFF）" python3 -c "import sys; sys.exit(0 if float(sys.argv[1]) == 0 else 1)" "$M52_CONN_OFF"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-config.json" >> "$NODE_LOG" 2>&1 &
NODE_PID=$!
if wait_for 30 node_online; then ok "M5.2 节点重启并恢复 online（connections 验证收尾）"; else bad "M5.2 节点重启后未 online"; fi

# ---------- 11.3 M5.3 / S1 节点 mTLS（内置自签 CA + required / optional） ----------
# 独立网关（共享隔离 PG，独立 HTTP 端口 TLS_GW_PORT + 独立 mTLS WS 监听 TLS_LISTEN_PORT），
# 不触碰主网关与既有 runtime 连接；验证内置自签 CA、required 下 wss+客户端证书上线、
# 证书 nodeId 不一致拒绝（node_mismatch）、指纹入审计、--v2-doctor 证书到期可视化、
# 以及 optional 下仅 CA（无客户端证书）可上线、required 下缺证书/非回环明文被拒。
M53_DIR="$WORK/mtls"
M53_TLS_DIR="$M53_DIR/tls"
M53_CHECKS="$EVIDENCE_DIR/checks"
mkdir -p "$M53_DIR" "$WORK/m53-home/.config/autoai" "$WORK/m53-workspace" "$WORK/m53/runtime" "$WORK/m53-mismatch"
printf '%s\n' 'e2e-m53-mtls-node-machine-id' > "$WORK/secrets/m53-machine-id"
M53_NODE_ID="$(node_id_from_file "$WORK/secrets/m53-machine-id")"
printf '%s\n' 'e2e-m53-mtls-mismatch-machine-id' > "$WORK/secrets/m53-mismatch-machine-id"
M53_MISMATCH_ID="$(node_id_from_file "$WORK/secrets/m53-mismatch-machine-id")"
cp "$WORK/secrets/m53-machine-id" "$WORK/m53-home/.config/autoai/machine-id"
chmod 600 "$WORK/m53-home/.config/autoai/machine-id"
note "m53 nodeId=$M53_NODE_ID mismatch=$M53_MISMATCH_ID"

# 1) 内置自签 CA：agent-go ca init（90 天叶子/默认 SAN 127.0.0.1,localhost）
if env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 "$SERVER_BIN" ca init \
    --dir "$M53_TLS_DIR" --node-id "$M53_NODE_ID" --server-names "127.0.0.1,localhost" \
    > "$M53_CHECKS/m53-ca-init.txt" 2>&1; then
  ok "M5.3 ca init 生成自签 CA/服务端/客户端证书（内置 CA 路径）"
else
  bad "M5.3 ca init 失败（见 checks/m53-ca-init.txt）"
fi
check "M5.3 ca init 产出 6 个 PEM（ca/server/client + 各自 key）" bash -c '[ -s "$1/ca.pem" ] && [ -s "$1/ca-key.pem" ] && [ -s "$1/server.pem" ] && [ -s "$1/server-key.pem" ] && [ -s "$1/client.pem" ] && [ -s "$1/client-key.pem" ]' bash "$M53_TLS_DIR"
check "M5.3 证书/私钥文件权限 600" bash -c '[ "$(stat -c %a "$1/server-key.pem")" = "600" ] && [ "$(stat -c %a "$1/client-key.pem")" = "600" ]' bash "$M53_TLS_DIR"
if env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 "$SERVER_BIN" ca show --cert "$M53_TLS_DIR/client.pem" > "$M53_CHECKS/m53-ca-show.txt" 2>&1; then
  ok "M5.3 ca show 可读证书摘要"
else
  bad "M5.3 ca show 失败"
fi
check "M5.3 ca show 绑定 nodeId 且 90 天有效期 status=OK" bash -c 'grep -q "nodeId=$2" "$1" && grep -q "status=OK" "$1"' bash "$M53_CHECKS/m53-ca-show.txt" "$M53_NODE_ID"
if env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 "$SERVER_BIN" ca issue \
    --dir "$M53_TLS_DIR" --node-id "$M53_MISMATCH_ID" > "$M53_CHECKS/m53-ca-issue.txt" 2>&1; then
  ok "M5.3 ca issue 追加签发第二个节点证书"
else
  bad "M5.3 ca issue 失败"
fi
M53_MISMATCH_CERT="$M53_TLS_DIR/node-$M53_MISMATCH_ID.pem"
M53_MISMATCH_KEY="$M53_TLS_DIR/node-$M53_MISMATCH_ID-key.pem"
check "M5.3 ca issue 产出按 nodeId 命名的证书与私钥" bash -c '[ -s "$1" ] && [ -s "$2" ]' bash "$M53_MISMATCH_CERT" "$M53_MISMATCH_KEY"

# 2) required 模式网关：HTTP 端口 TLS_GW_PORT + mTLS WS 监听 TLS_LISTEN_PORT
start_gateway "$TLS_GW_PORT" 1 "$M53_GW_LOG" \
  WS_V2_NODE_TLS_MODE=required \
  WS_V2_NODE_TLS_CERT_FILE="$M53_TLS_DIR/server.pem" \
  WS_V2_NODE_TLS_KEY_FILE="$M53_TLS_DIR/server-key.pem" \
  WS_V2_NODE_TLS_CLIENT_CA_FILE="$M53_TLS_DIR/ca.pem" \
  WS_V2_NODE_TLS_LISTEN="127.0.0.1:${TLS_LISTEN_PORT}"
M53_GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$TLS_GW_PORT"; then ok "M5.3 required 网关已启动（HTTP $TLS_GW_PORT / mTLS $TLS_LISTEN_PORT）"; else bad "M5.3 required 网关未就绪"; fi
check "M5.3 required 网关本地登录可用" login_gateway "$TLS_GW_PORT"
if wait_for 10 port_open "$TLS_LISTEN_PORT"; then ok "M5.3 mTLS 独立监听端口已打开（$TLS_LISTEN_PORT）"; else bad "M5.3 mTLS 监听端口未打开"; fi
check "M5.3 网关日志含 mTLS 监听启动记录" grep -q "v2 node mtls listener started" "$M53_GW_LOG"

# 3) required + 证书 nodeId 不匹配：TLS 握手成功（CA 信任）但 hello 被拒 node_mismatch
printf '{"nodeId":"%s","name":"e2e-node-mtls"}' "$M53_NODE_ID" > "$M53_DIR/req-node.json"
gw_api "$TLS_GW_PORT" POST /api/runtime/nodes "$M53_DIR/req-node.json" > "$M53_DIR/resp-node.json"
check "M5.3 在 required 网关创建节点并拿到 token" jq -e --arg nid "$M53_NODE_ID" '.ok == true and .data.node.nodeId == $nid and (.data.token.token | length > 20)' "$M53_DIR/resp-node.json"
"$UTIL" extract "$M53_DIR/resp-node.json" data.token.token "$WORK/secrets/m53.token" > /dev/null
check "M5.3 mTLS 节点 token 写入 0600 文件" bash -c '[ "$(stat -c %a "$0")" = "600" ]' "$WORK/secrets/m53.token"

"$UTIL" write-node-tls-config "$M53_DIR/mismatch-config.json" \
  "wss://127.0.0.1:${TLS_LISTEN_PORT}/ws/v2/node" "$MOCK_URL" "$WORK/secrets/m53.token" \
  "$M53_DIR/mismatch/runtime.sqlite" "$WORK/m53-mismatch" "$WORK/secrets/fallback.key" \
  required "$M53_TLS_DIR/ca.pem" "$M53_MISMATCH_CERT" "$M53_MISMATCH_KEY" "127.0.0.1" > /dev/null
runtime_env "$WORK/m53-home" "$RUNTIME_BIN" --v2-node --config "$M53_DIR/mismatch-config.json" >> "$M53_MISMATCH_LOG" 2>&1 &
M53_MISMATCH_PID=$!
if wait_for 25 grep -q "node_mismatch" "$M53_MISMATCH_LOG"; then ok "M5.3 required：证书 nodeId 不一致被拒（node_mismatch）"; else bad "M5.3 node_mismatch 未出现"; fi
check "M5.3 node_mismatch 错误含中文下一步（节点不匹配）" grep -q "节点不匹配" "$M53_MISMATCH_LOG"
wait_for 10 bash -c '! kill -0 "$0" 2>/dev/null' "$M53_MISMATCH_PID" && M53_MISMATCH_PID=""
M53_REJECT_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE node_id='$M53_NODE_ID' AND event_type='node.tls_rejected' AND detail LIKE '%node_mismatch%'")"
check "M5.3 node_mismatch 写入 node_audit（count=$M53_REJECT_AUDIT）" python3 -c "import sys; sys.exit(0 if int(sys.argv[1]) >= 1 else 1)" "${M53_REJECT_AUDIT:-0}"

# 4) required + 正确证书（wss + CA 校验 + 客户端证书）：上线 + 指纹入审计 + doctor 可视化
"$UTIL" write-node-tls-config "$M53_DIR/config.json" \
  "wss://127.0.0.1:${TLS_LISTEN_PORT}/ws/v2/node" "$MOCK_URL" "$WORK/secrets/m53.token" \
  "$M53_DIR/runtime.sqlite" "$WORK/m53-workspace" "$WORK/secrets/fallback.key" \
  required "$M53_TLS_DIR/ca.pem" "$M53_TLS_DIR/client.pem" "$M53_TLS_DIR/client-key.pem" "127.0.0.1" > /dev/null
m53_node_online() {
  gw_api "$TLS_GW_PORT" GET "/api/runtime/nodes/$M53_NODE_ID" \
    | jq -e '.ok == true and .data.online == true and .data.status == "online" and .data.protocolVersion == 2' >/dev/null 2>&1
}
runtime_env "$WORK/m53-home" "$RUNTIME_BIN" --v2-node --config "$M53_DIR/config.json" >> "$M53_NODE_LOG" 2>&1 &
M53_NODE_PID=$!
if wait_for 25 m53_node_online; then ok "M5.3 required：wss + CA + 客户端证书握手并通过 node.welcome 上线"; else bad "M5.3 mTLS 节点未上线"; fi
check "M5.3 mTLS 节点日志含 nodeId=$M53_NODE_ID" grep -q "v2-node starting nodeId=$M53_NODE_ID" "$M53_NODE_LOG"
M53_AUDIT_FP="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE node_id='$M53_NODE_ID' AND event_type='node.tls_identity' AND detail LIKE '%sha256:%'")"
check "M5.3 证书指纹 sha256 写入 node_audit（count=$M53_AUDIT_FP）" python3 -c "import sys; sys.exit(0 if int(sys.argv[1]) >= 1 else 1)" "${M53_AUDIT_FP:-0}"
if runtime_env "$WORK/m53-home" "$RUNTIME_BIN" --v2-doctor --config "$M53_DIR/config.json" > "$M53_CHECKS/m53-doctor.txt" 2>&1; then
  ok "M5.3 --v2-doctor 对有效 TLS 配置全 PASS"
else
  bad "M5.3 --v2-doctor 有效 TLS 配置失败"
fi
check "M5.3 --v2-doctor 显示 certNodeId 与剩余天数（status=OK）" bash -c 'grep -q "credentialExpiry.*certNodeId=$2" "$1" && grep -q "status=OK" "$1"' bash "$M53_CHECKS/m53-doctor.txt" "$M53_NODE_ID"
# 过期/即将到期证书：导出过期夹具（openssl ca 造证书在本脚本外完成；此处仅断言 14 天告警阈值文案与 show 口径）
kill_pid "$M53_NODE_PID"; M53_NODE_PID=""

# 5) required + 非回环明文 ws://：客户端护栏直接拒绝 insecure_transport
"$UTIL" write-node-tls-config "$M53_DIR/plain-config.json" \
  "ws://192.0.2.1:9/ws/v2/node" "$MOCK_URL" "$WORK/secrets/m53.token" \
  "$M53_DIR/plain.sqlite" "$WORK/m53-workspace" "$WORK/secrets/fallback.key" \
  required "$M53_TLS_DIR/ca.pem" "$M53_TLS_DIR/client.pem" "$M53_TLS_DIR/client-key.pem" "192.0.2.1" > /dev/null
runtime_env "$WORK/m53-home" "$RUNTIME_BIN" --v2-node --config "$M53_DIR/plain-config.json" > "$M53_CHECKS/m53-plain.log" 2>&1
M53_PLAIN_RC=$?
check "M5.3 required：非回环明文 ws:// 被拒（exit=$M53_PLAIN_RC）" test "$M53_PLAIN_RC" != "0"
check "M5.3 insecure_transport 报错含中文说明（明文）" bash -c 'grep -q "insecure_transport" "$1" && grep -q "明文" "$1"' bash "$M53_CHECKS/m53-plain.log"

# 6) required + 缺客户端证书（客户端配置护栏中文报错）
"$UTIL" write-node-tls-config "$M53_DIR/nocert-config.json" \
  "wss://127.0.0.1:${TLS_LISTEN_PORT}/ws/v2/node" "$MOCK_URL" "$WORK/secrets/m53.token" \
  "$M53_DIR/nocert.sqlite" "$WORK/m53-workspace" "$WORK/secrets/fallback.key" \
  required "$M53_TLS_DIR/ca.pem" "" "" "127.0.0.1" > /dev/null
runtime_env "$WORK/m53-home" "$RUNTIME_BIN" --v2-node --config "$M53_DIR/nocert-config.json" > "$M53_CHECKS/m53-nocert.log" 2>&1
M53_NOCERT_RC=$?
check "M5.3 required：缺 client certFile 被配置护栏拒绝（exit=$M53_NOCERT_RC）" test "$M53_NOCERT_RC" != "0"
check "M5.3 缺证书错误含中文 certFile 指引" grep -q "certFile 未配置" "$M53_CHECKS/m53-nocert.log"

# 7) optional 模式：重启 mTLS 网关为 optional；仅 caFile（无客户端证书）可连 wss 并上线
kill_pid "$M53_GW_PID"; M53_GW_PID=""
if wait_for 10 port_closed "$TLS_GW_PORT" && wait_for 10 port_closed "$TLS_LISTEN_PORT"; then ok "M5.3 停止 required 网关并释放端口"; else bad "M5.3 required 网关端口未释放"; fi
start_gateway "$TLS_GW_PORT" 1 "$M53_GW_LOG" \
  WS_V2_NODE_TLS_MODE=optional \
  WS_V2_NODE_TLS_CERT_FILE="$M53_TLS_DIR/server.pem" \
  WS_V2_NODE_TLS_KEY_FILE="$M53_TLS_DIR/server-key.pem" \
  WS_V2_NODE_TLS_CLIENT_CA_FILE="$M53_TLS_DIR/ca.pem" \
  WS_V2_NODE_TLS_LISTEN="127.0.0.1:${TLS_LISTEN_PORT}"
M53_GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$TLS_GW_PORT"; then ok "M5.3 optional 网关已启动"; else bad "M5.3 optional 网关未就绪"; fi
check "M5.3 optional 网关本地登录可用" login_gateway "$TLS_GW_PORT"
"$UTIL" write-node-tls-config "$M53_DIR/optional-config.json" \
  "wss://127.0.0.1:${TLS_LISTEN_PORT}/ws/v2/node" "$MOCK_URL" "$WORK/secrets/m53.token" \
  "$M53_DIR/optional.sqlite" "$WORK/m53-workspace" "$WORK/secrets/fallback.key" \
  optional "$M53_TLS_DIR/ca.pem" "" "" "127.0.0.1" > /dev/null
runtime_env "$WORK/m53-home" "$RUNTIME_BIN" --v2-node --config "$M53_DIR/optional-config.json" >> "$M53_NODE_LOG" 2>&1 &
M53_NODE_PID=$!
if wait_for 25 m53_node_online; then ok "M5.3 optional：仅 CA（无客户端证书）wss 握手通过并上线"; else bad "M5.3 optional 无证书节点未上线"; fi
kill_pid "$M53_NODE_PID"; M53_NODE_PID=""
kill_pid "$M53_GW_PID"; M53_GW_PID=""
# 收尾：主网关仍健康（未受 S1 影响）
check "M5.3 收尾：主网关 /healthz 仍 200" gateway_healthz "$GW_PORT"

# ---------- 12. 旧 runtime /ws/device 回归 + 反向开关 WS_V2_NODE 未开启 ----------
# 旧 runtime 已在 §11.1.5 启动并在线（供浏览器入口解析工作环境），这里只保留健康检查与收尾。
legacy_alive() { kill -0 "$LEGACY_PID" 2>/dev/null; }
if legacy_alive; then ok "旧 runtime /ws/device 仍在正向网关在线（deviceId=$LEGACY_ID）"; else bad "旧 runtime /ws/device 连接已退出"; fi
legacy_bound() {
  gw_api "$GW_PORT" GET /api/runtime/devices | jq -e --arg id "$LEGACY_ID" '.ok == true and any(.data.devices[]; .deviceId == $id)' >/dev/null 2>&1
}
if wait_for 15 legacy_bound; then ok "旧设备经 /ws/device 完成 register+claim（设备列表含 deviceId=$LEGACY_ID）"; else bad "旧设备未在网关登记"; fi
kill_pid "$LEGACY_PID"; LEGACY_PID=""

BAD_TOKEN_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
  -H 'Authorization: Bearer invalid-node-token' -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
  "http://127.0.0.1:${GW_PORT}/ws/v2/node" || true)"
check "WS_V2_NODE=1 时坏 node token 在 Upgrade 前返回 401（HTTP $BAD_TOKEN_CODE）" test "$BAD_TOKEN_CODE" = "401"

# 反向开关：未开启 WS_V2_NODE 的网关
start_gateway "$GW_OFF_PORT" 0 "$GW_OFF_LOG"
GW_OFF_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$GW_OFF_PORT"; then ok "反向开关网关（未设 WS_V2_NODE）已启动"; else bad "反向开关网关未就绪"; fi
check "反向开关网关本地登录可用" login_gateway "$GW_OFF_PORT"
OFF_METRICS_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${GW_OFF_PORT}/metrics" || true)"
check "未设 WS_METRICS_TOKEN 时 /metrics 默认不注册（HTTP $OFF_METRICS_CODE，期望 404）" test "$OFF_METRICS_CODE" = "404"
OFF_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
  -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' \
  -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
  "http://127.0.0.1:${GW_OFF_PORT}/ws/v2/node" || true)"
check "WS_V2_NODE 未开启时 /ws/v2/node 不可用（HTTP $OFF_CODE，期望 404）" test "$OFF_CODE" = "404"
printf '{"label":"e2e-legacy-off","osHint":"linux"}' > "$WORK/req-device2.json"
gw_api "$GW_OFF_PORT" POST /api/runtime/devices "$WORK/req-device2.json" > "$WORK/resp-device2.json"
"$UTIL" extract "$WORK/resp-device2.json" data.token "$WORK/secrets/legacy2.token" > /dev/null
"$UTIL" write-legacy-config "$WORK/legacy2-config.json" "ws://127.0.0.1:${GW_OFF_PORT}/ws/device?userId=local" "$WORK/secrets/legacy2.token" "$WORK/legacy2-workspace"
mkdir -p "$WORK/legacy2-workspace"
runtime_env "$WORK/legacy2-home" "$RUNTIME_BIN" --config "$WORK/legacy2-config.json" >> "$LEGACY2_LOG" 2>&1 &
LEGACY2_PID=$!
if wait_for 20 grep -q "connected deviceId=$LEGACY2_ID" "$LEGACY2_LOG"; then ok "反向开关网关旧路径 /ws/device 正常（connected deviceId=$LEGACY2_ID）"; else bad "反向开关网关 /ws/device 失败"; fi
legacy2_bound() {
  gw_api "$GW_OFF_PORT" GET /api/runtime/devices | jq -e --arg id "$LEGACY2_ID" '.ok == true and any(.data.devices[]; .deviceId == $id)' >/dev/null 2>&1
}
if wait_for 15 legacy2_bound; then ok "反向开关网关上旧设备完成 register+claim"; else bad "反向开关网关旧设备未登记"; fi
kill_pid "$LEGACY2_PID"; LEGACY2_PID=""

# ---------- 11.4 M5.4 / S6 模型凭据轮转（手动轮转 + 到期告警） ----------
M54_DIR="$WORK/m54"
M54_CHECKS="$EVIDENCE_DIR/checks"
mkdir -p "$M54_DIR"
M54_OLD_SEALED="$(rt_sql "SELECT sealed_api_key FROM providers WHERE provider_id=?" "$PROVIDER_ID" | jq -r '.[0].sealed_api_key // empty')"
M54_KV_BEFORE="$(rt_sql "SELECT key_version FROM providers WHERE provider_id=?" "$PROVIDER_ID" | jq -r '.[0].key_version // empty')"
check "M5.4 轮转前 runtime providers.key_version=1 且有本地密文" bash -c '[ "$1" = "1" ] && case "$2" in nv1:*) true;; *) false;; esac' bash "$M54_KV_BEFORE" "$M54_OLD_SEALED"

# 1) 失败态：缺 confirm=true → 400 中文，不落库；未知 provider → 404；GET → 405
printf '{"confirm":false}' > "$M54_DIR/req-noconfirm.json"
M54_CODE="$(curl -sS --max-time 15 -b "$WORK/cookie-$GW_PORT.jar" -H 'Content-Type: application/json' \
  -X POST --data-binary @"$M54_DIR/req-noconfirm.json" -o "$M54_DIR/resp-noconfirm.json" -w '%{http_code}' \
  "http://127.0.0.1:$GW_PORT/api/runtime/nodes/$NODE_UUID/providers/$PROVIDER_ID/rotate")"
check "M5.4 缺 confirm=true 轮转返回 400（HTTP $M54_CODE）" test "$M54_CODE" = "400"
check "M5.4 缺 confirm 错误为中文并提示二次确认" grep -q "二次确认" "$M54_DIR/resp-noconfirm.json"
M54_KV_AFTER_BAD="$(rt_sql "SELECT key_version FROM providers WHERE provider_id=?" "$PROVIDER_ID" | jq -r '.[0].key_version // empty')"
check "M5.4 缺 confirm 失败态不改变 runtime key_version（仍 1）" test "$M54_KV_AFTER_BAD" = "1"
printf '{"confirm":true}' > "$M54_DIR/req-unknown.json"
M54_UNK_CODE="$(curl -sS --max-time 15 -b "$WORK/cookie-$GW_PORT.jar" -H 'Content-Type: application/json' \
  -X POST --data-binary @"$M54_DIR/req-unknown.json" -o "$M54_DIR/resp-unknown.json" -w '%{http_code}' \
  "http://127.0.0.1:$GW_PORT/api/runtime/nodes/$NODE_UUID/providers/no-such-provider-m54/rotate")"
check "M5.4 未知 provider 轮转返回 404（HTTP $M54_UNK_CODE）" test "$M54_UNK_CODE" = "404"
M54_GET_CODE="$(curl -sS --max-time 15 -b "$WORK/cookie-$GW_PORT.jar" \
  -o "$M54_DIR/resp-get.json" -w '%{http_code}' \
  "http://127.0.0.1:$GW_PORT/api/runtime/nodes/$NODE_UUID/providers/$PROVIDER_ID/rotate")"
check "M5.4 非 POST 轮转返回 405（HTTP $M54_GET_CODE）" test "$M54_GET_CODE" = "405"
check "M5.4 非 POST 错误为中文" grep -q "方法不支持" "$M54_DIR/resp-get.json"

# 2) 带新凭据轮转（在线：keyVersion 1→2，立即下发 provider.config）
cp "$WORK/secrets/provider.key" "$WORK/secrets/provider-old.key"
chmod 600 "$WORK/secrets/provider-old.key"
python3 - "$WORK/secrets/provider-rotated.key" <<'PY'
import os, sys
fd = os.open(sys.argv[1], os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    f.write("e2e-fake-provider-key-rotated-0002")
PY
python3 - "$M54_DIR/req-rotate.json" "$WORK/secrets/provider-rotated.key" <<'PY'
import json, sys
key = open(sys.argv[2], encoding="utf-8").read().strip()
json.dump({"confirm": True, "apiKey": key}, open(sys.argv[1], "w", encoding="utf-8"))
PY
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/providers/$PROVIDER_ID/rotate" "$M54_DIR/req-rotate.json" > "$M54_DIR/resp-rotate.json"
cp "$M54_DIR/resp-rotate.json" "$M54_CHECKS/m54-rotate-online.json"
check "M5.4 POST rotate 返回 keyVersion=2 / mode=online / pushed=true / 90 天后到期" jq -e --arg pid "$PROVIDER_ID" \
  '.ok == true and .data.providerId == $pid and .data.keyVersion == 2 and .data.mode == "online" and .data.pushed == true and .data.queued == false and (.data.rotatedAt | length > 0) and (.data.expiresAt | length > 0)' "$M54_DIR/resp-rotate.json"
check "M5.4 rotate 响应不含新/旧凭据明文" bash -c \
  '! grep -qF -f "$1" "$3" && ! grep -qF -f "$2" "$3"' \
  "$WORK/secrets/provider-rotated.key" "$WORK/secrets/provider-old.key" "$M54_DIR/resp-rotate.json"
M54_PG_KV="$(pg_sql "SELECT key_version FROM agent.llm_providers WHERE id='$PROVIDER_ID'")"
check "M5.4 PG llm_providers.key_version=2（实际 $M54_PG_KV）" test "$M54_PG_KV" = "2"
M54_PG_EXP_OK="$(pg_sql "SELECT (key_rotated_at IS NOT NULL AND key_expires_at IS NOT NULL)::text FROM agent.llm_providers WHERE id='$PROVIDER_ID'")"
check "M5.4 PG key_rotated_at / key_expires_at 已写入" test "$M54_PG_EXP_OK" = "true"
M54_PG_DAYS="$(pg_sql "SELECT round(extract(epoch from (key_expires_at - key_rotated_at))/86400)::int FROM agent.llm_providers WHERE id='$PROVIDER_ID'")"
check "M5.4 PG 轮转周期=90 天（实际 $M54_PG_DAYS）" test "$M54_PG_DAYS" = "90"
M54_PG_ENC="$(pg_sql "SELECT (api_key LIKE 'enc:v1:%')::text FROM agent.llm_providers WHERE id='$PROVIDER_ID'")"
check "M5.4 PG 轮转后 api_key 仍为 enc:v1: 静态加密" test "$M54_PG_ENC" = "true"
M54_PG_NEWPLAIN="$(pg_sql "SELECT count(*) FROM agent.llm_providers WHERE id='$PROVIDER_ID' AND position('$(cat "$WORK/secrets/provider-rotated.key")' in api_key) > 0")"
check "M5.4 PG api_key 不含新凭据明文" test "$M54_PG_NEWPLAIN" = "0"
M54_ROT_AUDIT="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='provider.rotate' AND detail::jsonb->>'providerId'='$PROVIDER_ID' AND detail::jsonb->>'keyVersion'='2'")"
check "M5.4 网关审计 provider.rotate（providerId/keyVersion=2）" test "$M54_ROT_AUDIT" = "1"

# 3) runtime 收到新帧：key_version=2、旧密文挪到 prev、过渡期 3600s、到期时间落库
m54_runtime_rotated() {
  rt_sql "SELECT count(*) AS c FROM providers WHERE provider_id=? AND key_version=2 AND key_version_prev=1 AND sealed_api_key_prev LIKE 'nv1:%' AND prev_valid_until IS NOT NULL AND key_rotated_at IS NOT NULL AND key_expires_at IS NOT NULL" "$PROVIDER_ID" \
    | jq -e '.[0].c == 1' >/dev/null 2>&1
}
if wait_for 15 m54_runtime_rotated; then ok "M5.4 runtime 收到 provider.config(keyVersion=2) 并保留上一版密文/过渡期"; else bad "M5.4 runtime 未应用轮转后的 provider.config"; fi
M54_RT_PREV="$(rt_sql "SELECT key_version,key_version_prev,substr(sealed_api_key_prev,1,4) AS prev_prefix,prev_valid_until,key_rotated_at,key_expires_at,sealed_api_key_prev FROM providers WHERE provider_id=?" "$PROVIDER_ID")"
check "M5.4 runtime prev 密文等于轮转前本地密文（无损迁移）" bash -c \
  '[ "$(printf "%s" "$1" | jq -r ".[0].sealed_api_key_prev")" = "$2" ]' bash "$M54_RT_PREV" "$M54_OLD_SEALED"
M54_RT_GRACE="$(printf '%s' "$M54_RT_PREV" | jq -r '.[0].prev_valid_until - .[0].key_rotated_at')"
check "M5.4 runtime 过渡期=3600s（prev_valid_until-key_rotated_at，实际 $M54_RT_GRACE）" test "$M54_RT_GRACE" = "3600"

# 4) 更新 mock 期望 key 为新 key，发 turn.prompt 验证轮转后调用 mock 成功（auth=provider）
cp "$WORK/secrets/provider-rotated.key" "$WORK/secrets/provider.key"
chmod 600 "$WORK/secrets/provider.key"
M54_MOCK_BEFORE="$(jq -s '[.[] | select(.event == "request")] | length' "$MOCK_LOG")"
printf '{"botId":"bot-e2e","text":"hello e2e marker","idempotencyKey":"e2e-m54-rotate-1"}' > "$M54_DIR/req-prompt.json"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$NODE_UUID/prompt" "$M54_DIR/req-prompt.json" > "$M54_DIR/resp-prompt.json"
check "M5.4 轮转后 turn.prompt 在线投递（queued=false）" jq -e '.ok == true and .data.queued == false' "$M54_DIR/resp-prompt.json"
if wait_for 30 turn_done e2e-m54-rotate-1; then ok "M5.4 轮转后 turn 执行完成（terminal status=ok）"; else bad "M5.4 轮转后 turn 未完成"; fi
if wait_for 15 prompt_acked e2e-m54-rotate-1; then ok "M5.4 轮转后 turn 已被网关 ack"; else bad "M5.4 轮转后 turn 未被 ack"; fi
jq -s '[.[] | select(.event == "request")]' "$MOCK_LOG" > "$M54_DIR/mock-reqs.json"
check "M5.4 轮转后 mock 收到新请求且以新 key 鉴权（auth=provider, model=providerId）" jq -e --argjson before "$M54_MOCK_BEFORE" --arg pid "$PROVIDER_ID" \
  '.[$before:] | length >= 1 and all(.[]; .auth == "provider" and .model == $pid)' "$M54_DIR/mock-reqs.json"

# 5) --v2-doctor providerKeys：90 天→OK/PASS；<14 天→WARN/FAIL；过期→EXPIRED/FAIL；恢复→PASS
m54_set_exp() { # m54_set_exp <int epoch | NULL>
  python3 - "$RT_DB" "$PROVIDER_ID" "$1" <<'PY'
import sqlite3, sys
db, pid, val = sys.argv[1], sys.argv[2], sys.argv[3]
conn = sqlite3.connect(db, timeout=10)
if val == "NULL":
    conn.execute("UPDATE providers SET key_expires_at = NULL WHERE provider_id = ?", (pid,))
else:
    conn.execute("UPDATE providers SET key_expires_at = ? WHERE provider_id = ?", (int(val), pid))
conn.commit()
conn.close()
PY
}
M54_ORIG_EXP="$(rt_sql "SELECT key_expires_at FROM providers WHERE provider_id=?" "$PROVIDER_ID" | jq -r '.[0].key_expires_at')"
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-doctor --config "$WORK/runtime-config.json" > "$M54_CHECKS/m54-doctor-ok.txt" 2>&1; then
  ok "M5.4 --v2-doctor 轮转后 90 天到期 providerKeys 判 PASS"
else
  bad "M5.4 --v2-doctor 轮转后 90 天到期应 PASS"
fi
check "M5.4 doctor 输出 providerKeys 且含 providerId/OK" bash -c 'grep -q "credentialExpiry.*providerKeys" "$1" && grep -q "$2" "$1" && grep -q "\"status\":\"OK\"" "$1"' bash "$M54_CHECKS/m54-doctor-ok.txt" "$PROVIDER_ID"
M54_NOW="$(date +%s)"
m54_set_exp "$((M54_NOW + 10 * 86400))"
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-doctor --config "$WORK/runtime-config.json" > "$M54_CHECKS/m54-doctor-warn.txt" 2>&1; then
  bad "M5.4 --v2-doctor <14 天到期应 FAIL 但返回 0"
else
  ok "M5.4 --v2-doctor <14 天到期 providerKeys WARN 判 FAIL（退出码非 0）"
fi
check "M5.4 doctor WARN 态含 [FAIL] credentialExpiry/providerKeys/WARN" bash -c 'grep -q "\[FAIL\] credentialExpiry" "$1" && grep -q "providerKeys" "$1" && grep -q "WARN" "$1" && grep -q "$2" "$1"' bash "$M54_CHECKS/m54-doctor-warn.txt" "$PROVIDER_ID"
m54_set_exp "$((M54_NOW - 3600))"
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-doctor --config "$WORK/runtime-config.json" > "$M54_CHECKS/m54-doctor-expired.txt" 2>&1; then
  bad "M5.4 --v2-doctor 过期应 FAIL 但返回 0"
else
  ok "M5.4 --v2-doctor 过期 providerKeys EXPIRED 判 FAIL（退出码非 0）"
fi
check "M5.4 doctor EXPIRED 态含 EXPIRED" grep -q "EXPIRED" "$M54_CHECKS/m54-doctor-expired.txt"
m54_set_exp "$M54_ORIG_EXP"
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-doctor --config "$WORK/runtime-config.json" > "$M54_CHECKS/m54-doctor-restored.txt" 2>&1; then
  ok "M5.4 恢复到期时间后 --v2-doctor 重新 PASS"
else
  bad "M5.4 恢复到期时间后 --v2-doctor 应 PASS"
fi
check "M5.4 doctor 恢复态含 [PASS] credentialExpiry 与 providerKeys" bash -c 'grep -q "\[PASS\] credentialExpiry" "$1" && grep -q "providerKeys" "$1"' bash "$M54_CHECKS/m54-doctor-restored.txt"

# 6) 离线节点轮转：入 node_outbox（keyVersion=3, keyExpiresAt），审计累计；runtime 主节点不受影响
M54_M53_UUID="$(pg_sql "SELECT id FROM agent.runtime_nodes WHERE node_id='$M53_NODE_ID'")"
check "M5.4 找到离线 mTLS 节点 UUID（供离线轮转入队）" test -n "$M54_M53_UUID"
gw_api "$GW_PORT" POST "/api/runtime/nodes/$M54_M53_UUID/providers/$PROVIDER_ID/rotate" "$M54_DIR/req-rotate.json" > "$M54_DIR/resp-rotate-offline.json"
check "M5.4 离线节点 rotate 返回 keyVersion=3 / mode=queued / queued=true / pushed=false" jq -e \
  '.ok == true and .data.keyVersion == 3 and .data.mode == "queued" and .data.queued == true and .data.pushed == false' "$M54_DIR/resp-rotate-offline.json"
M54_OFF_OUTBOX="$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE node_id='$M53_NODE_ID' AND kind='provider.config' AND payload_json::jsonb->>'providerId'='$PROVIDER_ID' AND payload_json::jsonb->>'keyVersion'='3' AND payload_json::jsonb->>'keyExpiresAt' IS NOT NULL")"
check "M5.4 离线节点 node_outbox 入队 provider.config（keyVersion=3 + keyExpiresAt）" test "$M54_OFF_OUTBOX" = "1"
M54_ROT_AUDIT2="$(pg_sql "SELECT count(*) FROM agent.node_audit WHERE event_type='provider.rotate' AND detail::jsonb->>'providerId'='$PROVIDER_ID'")"
check "M5.4 provider.rotate 审计累计 2 条（在线 + 离线）" test "$M54_ROT_AUDIT2" = "2"
M54_KV_MAIN="$(rt_sql "SELECT key_version FROM providers WHERE provider_id=?" "$PROVIDER_ID" | jq -r '.[0].key_version')"
check "M5.4 离线轮转不影响主 runtime 本地版本（仍 2）" test "$M54_KV_MAIN" = "2"

check "正向网关无 panic/FATAL 日志" bash -c '! grep -Eqi "panic|FATAL" "$0"' "$GW_LOG"
check "反向开关网关无 panic/FATAL 日志" bash -c '! grep -Eqi "panic|FATAL" "$0"' "$GW_OFF_LOG"

# ---------- 11.5b M5.5 / S7 老数据迁移（PG 导出 JSONL → runtime 本地 SQLite） ----------
M55_DIR="$WORK/m55"
mkdir -p "$M55_DIR"
python3 - "$M55_DIR/config.json" "$M55_DIR/import.sqlite" "$M55_DIR/rollback.sqlite" "$M55_DIR/workspace" "$MOCK_URL" <<'PY'
import json, os, sys
cfg_path, db_path, rb_db, ws, mock = sys.argv[1:6]
os.makedirs(ws, exist_ok=True)
cfg = {"v2bot": {
    "enabled": True, "dbPath": db_path, "workspaceRoot": ws, "tzOffsetMinutes": 480,
    "llm": {"baseUrl": mock, "apiKey": "e2e-m55-local-key", "model": "mock-model", "timeoutSec": 20},
}}
open(cfg_path, "w", encoding="utf-8").write(json.dumps(cfg, indent=2) + "\n")
cfg_rb = {"v2bot": {
    "enabled": True, "dbPath": rb_db, "workspaceRoot": ws, "tzOffsetMinutes": 480,
    "llm": {"baseUrl": mock, "apiKey": "e2e-m55-local-key", "model": "mock-model", "timeoutSec": 20},
}}
open(cfg_path + ".rollback", "w", encoding="utf-8").write(json.dumps(cfg_rb, indent=2) + "\n")
PY
python3 - "$M55_DIR/records.jsonl" "$M55_DIR/broken.jsonl" <<'PY'
import json, sys
good, broken = sys.argv[1:3]
def bot(bid):
    return {"kind": "bot", "botId": bid, "name": f"name-{bid}", "enabled": True, "source": "local",
            "configVersion": 2, "wakeText": "wake", "wakeCron": "*/5 * * * *", "nextWakeAt": 1700000000,
            "model": "mock-model", "updatedAt": 1700000100}
def sess(sid, bid):
    return {"kind": "session", "sessionId": sid, "botId": bid, "title": f"title-{sid}",
            "titleSource": "model", "sessionKind": "bot", "createdAt": 1700000000,
            "updatedAt": 1700000200, "lastTurnAt": 1700000200}
def ev(eid, sid, bid, etype, seq, msg=None):
    data = {"message": {"role": msg[0], "content": msg[1]}} if msg else {}
    return {"kind": "event", "eventId": eid, "sessionId": sid, "botId": bid, "eventType": etype,
            "botSeq": seq, "createdAt": 1700000000 + seq,
            "payload": {"type": etype, "data": data, "sessionId": sid}}
recs = [
    bot("b1"), bot("b2"),
    sess("s1", "b1"), sess("s2", "b2"),
    ev("e1", "s1", "b1", "item.completed", 1, ("user", "hello")),
    ev("e2", "s1", "b1", "item.completed", 2, ("assistant", "hi there")),
    ev("e3", "s2", "b2", "item.started", 3),
    ev("e4", "s2", "b2", "item.completed", 4, ("assistant", "done")),
]
with open(good, "w", encoding="utf-8") as f:
    for r in recs:
        f.write(json.dumps(r, ensure_ascii=False) + "\n")
with open(broken, "w", encoding="utf-8") as f:
    f.write(json.dumps(recs[0], ensure_ascii=False) + "\n")
    f.write(json.dumps(recs[4], ensure_ascii=False) + "\n")
    f.write("{not valid json\n")
PY

# 1) --dry-run：只解析不落库（不创建 DB 文件），计数正确。
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-import --from "$M55_DIR/records.jsonl" --dry-run --config "$M55_DIR/config.json" > "$M55_DIR/dry-run.txt" 2> "$M55_DIR/dry-run.err"; then
  ok "M5.5 --v2-import --dry-run 退出码 0"
else
  bad "M5.5 --v2-import --dry-run 应返回 0"
fi
check "M5.5 dry-run 计数（8 行 / 2 bots / 2 sessions / 4 events / 3 messages / integrity=-）" \
  grep -q "import: dryRun=true lines=8 filtered=0 bots=2 sessions=2 events=4 skippedEvents=0 messages=3 truncatedMessages=0 integrity=-" "$M55_DIR/dry-run.txt"
check "M5.5 dry-run 不创建本地库文件（无副作用）" test ! -e "$M55_DIR/import.sqlite"

# 2) 正式导入：单事务写入，计数正确且 integrity=ok。
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-import --from "$M55_DIR/records.jsonl" --config "$M55_DIR/config.json" > "$M55_DIR/import.txt" 2> "$M55_DIR/import.err"; then
  ok "M5.5 --v2-import 首次导入退出码 0"
else
  bad "M5.5 --v2-import 首次导入应返回 0"
fi
check "M5.5 首次导入报告（skippedEvents=0 / messages=3 / integrity=ok）" \
  grep -q "import: dryRun=false lines=8 filtered=0 bots=2 sessions=2 events=4 skippedEvents=0 messages=3 truncatedMessages=0 integrity=ok" "$M55_DIR/import.txt"
M55_MSG_AFTER_FIRST="$(python3 - "$M55_DIR/import.sqlite" <<'PY'
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
print(con.execute("SELECT count(*) FROM messages").fetchone()[0])
con.close()
PY
)"
check "M5.5 本地库 messages 实际 3 条" test "$M55_MSG_AFTER_FIRST" = "3"

# 3) 重复导入幂等：全部事件跳过、不新增消息。
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-import --from "$M55_DIR/records.jsonl" --config "$M55_DIR/config.json" > "$M55_DIR/import-rerun.txt" 2>> "$M55_DIR/import.err"; then
  ok "M5.5 --v2-import 重复导入退出码 0"
else
  bad "M5.5 --v2-import 重复导入应返回 0"
fi
check "M5.5 重复导入幂等（events=0 / skippedEvents=4 / messages=0）" \
  grep -q "import: dryRun=false lines=8 filtered=0 bots=2 sessions=2 events=0 skippedEvents=4 messages=0 truncatedMessages=0 integrity=ok" "$M55_DIR/import-rerun.txt"

# 4) --v2-status --json：schemaVersion=12 且计数与导入一致。
# R25：M5.5 断言写于 schema v9，后续切片依次升到 v10/v11/v12（记忆/webhook/凭据等）未同步此处；
# 这里跟到当前 SCHEMA_VERSION（db.rs），保持计数断言不变。
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-status --json --config "$M55_DIR/config.json" > "$M55_DIR/status.json" 2> "$M55_DIR/status.err"
check "M5.5 --v2-status --json 显示 schemaVersion=12 且 bots=2/sessions=2/messages=3" jq -e \
  '.schemaVersion == 12 and .counts.bots == 2 and .counts.sessions == 2 and .counts.messages == 3' "$M55_DIR/status.json"

# 5) --bot 过滤：只导 b1（b2 的 session/event 计入 filtered）。
if runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-import --from "$M55_DIR/records.jsonl" --dry-run --bot b1 --config "$M55_DIR/config.json" > "$M55_DIR/dry-run-bot.txt" 2>> "$M55_DIR/dry-run.err"; then
  ok "M5.5 --v2-import --dry-run --bot b1 退出码 0"
else
  bad "M5.5 --v2-import --dry-run --bot b1 应返回 0"
fi
check "M5.5 --bot b1 过滤计数（filtered=4 / bots=1 / sessions=1 / events=2 / messages=2）" \
  grep -q "import: dryRun=true lines=8 filtered=4 bots=1 sessions=1 events=2 skippedEvents=0 messages=2" "$M55_DIR/dry-run-bot.txt"

# 6) 参数与失败回滚：缺 --from 中文报错 exit 2；坏 JSONL 导入失败回滚（库保持空）。
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-import --config "$M55_DIR/config.json" > "$M55_DIR/nofrom.out" 2> "$M55_DIR/nofrom.err"
M55_NOFROM_RC=$?
check "M5.5 缺 --from 返回退出码 2 且中文报错" bash -c '[ "$1" = "2" ] && grep -q "需要 --from" "$2"' bash "$M55_NOFROM_RC" "$M55_DIR/nofrom.err"
runtime_env "$WORK/runtime-home" "$RUNTIME_BIN" --v2-import --from "$M55_DIR/broken.jsonl" --config "$M55_DIR/config.json.rollback" > "$M55_DIR/rollback.out" 2> "$M55_DIR/rollback.err"
M55_RB_RC=$?
check "M5.5 坏 JSONL 导入失败（退出码非 0）且中文报错含已回滚" bash -c '[ "$1" != "0" ] && grep -q "已回滚" "$2"' bash "$M55_RB_RC" "$M55_DIR/rollback.err"
M55_RB_COUNTS="$(python3 - "$M55_DIR/rollback.sqlite" <<'PY'
import os, sqlite3, sys
p = sys.argv[1]
if not os.path.exists(p):
    print("0,0,0")
else:
    con = sqlite3.connect(p)
    bots = con.execute("SELECT count(*) FROM bots").fetchone()[0]
    sess = con.execute("SELECT count(*) FROM sessions").fetchone()[0]
    msgs = con.execute("SELECT count(*) FROM messages").fetchone()[0]
    con.close()
    print(f"{bots},{sess},{msgs}")
PY
)"
check "M5.5 导入失败已整体回滚（bots=0/sessions=0/messages=0）" test "$M55_RB_COUNTS" = "0,0,0"

# ---------- 11.6b M5.6 / S8 默认值翻转与灰度（WS_BOT_HOST + 分桶/白名单 + 回滚脚本） ----------
M56_DIR="$WORK/m56"
M56_CHECKS="$EVIDENCE_DIR/checks"
mkdir -p "$M56_DIR"
M56_BOT="bot-e2e"
M56_SID="sess-e2e-1"
M56_PORT="${E2E_M56_PORT_BASE:-18088}"
# 与 apps/server/internal/nodes/gray.go 的 BotBucket 同口径：sha256(botID) 前 8 字节大端 % 100。
M56_BUCKET="$(python3 - "$M56_BOT" <<'PY'
import hashlib, sys
print(int.from_bytes(hashlib.sha256(sys.argv[1].encode()).digest()[:8], "big") % 100)
PY
)"
check "M5.6 bot-e2e 稳定分桶=64（SHA256 前 8 字节大端 % 100）" test "$M56_BUCKET" = "64"

m56_key() { printf 'im:web:%s:%s' "$M56_BOT" "$1"; }
m56_row_status() { pg_sql "SELECT status FROM agent.v2_channel_messages WHERE channel_message_id='web:$1'"; }
m56_outbox_count() { pg_sql "SELECT count(*) FROM agent.node_outbox WHERE idempotency_key='$(m56_key "$1")'"; }
m56_outbox_trigger() { pg_sql "SELECT payload_json::jsonb->>'trigger' FROM agent.node_outbox WHERE idempotency_key='$(m56_key "$1")'"; }
m56_start() { # m56_start <port> <log> [env=value ...]：默认不注入灰度环境，由调用方显式指定
  local port="$1" logfile="$2"; shift 2
  if port_closed "$port"; then ok "M5.6 端口 $port 空闲"; else bad "M5.6 端口 $port 被占用"; fi
  # 回落本地路径需要一个可用模型（mock LLM）；否则本地 EnqueuePrompt 会以「未配置模型」报错，无法验证回落。
  local llm_key; llm_key="$(cat "$WORK/secrets/provider.key")"
  E2E_GRAY_ENV=off start_gateway "$port" 1 "$logfile" \
    LLM_PROVIDER=openai LLM_MODEL=e2e-mock-model LLM_BASE_URL="$MOCK_URL" LLM_API_KEY="$llm_key" "$@"
  M56_PID="$STARTED_PID"
  if wait_for 30 gateway_healthz "$port"; then ok "M5.6 灰度网关 $port 已启动"; else bad "M5.6 灰度网关 $port 未就绪"; fi
  check "M5.6 灰度网关 $port 本地登录可用" login_gateway "$port"
}
m56_stop() { # m56_stop <port> <pid>
  kill_pid "$2"
  if wait_for 15 port_closed "$1"; then ok "M5.6 灰度网关 $1 已停止并释放端口"; else bad "M5.6 灰度网关 $1 未释放端口"; fi
}
m56_ingress() { # m56_ingress <port> <tag>
  local port="$1" tag="$2"
  printf '{"channel":"web","botId":"%s","sessionId":"%s","text":"hello e2e marker m56 %s","attrs":{"messageId":"%s"}}' \
    "$M56_BOT" "$M56_SID" "$tag" "$tag" > "$M56_DIR/req-$tag.json"
  gw_api "$port" POST /api/channel/ingress "$M56_DIR/req-$tag.json" > "$M56_DIR/resp-$tag.json"
  cp "$M56_DIR/resp-$tag.json" "$M56_CHECKS/resp-$tag.json"
}
# 回落本地：响应绝不是 relay 幂等键。本地路径在本隔离网关里可能成功（runId=uuid 或空）也可能报本地错误
#（如「设备未在线」「未配置模型」），但都不会写 v2_channel_messages / node_outbox（由 m56_no_row 断言兜底）。
m56_local_fallback() { jq -e --arg k "$(m56_key "$2")" '((.data.runId // "") != $k) and ((.ok == true) or ((.message // "") | test("设备未在线|未配置模型")))' "$1" >/dev/null; }
m56_relayed() { jq -e --arg k "$(m56_key "$2")" '.ok == true and .data.runId == $k' "$1" >/dev/null; }
m56_no_row() { test -z "$(m56_row_status "$1")" && test "$(m56_outbox_count "$1")" = "0"; }

# A. 默认值：不设 WS_BOT_HOST → gateway；IM 入站回落既有本地路径，不向节点发 turn.prompt。
M56_LOG_A="$EVIDENCE_DIR/gateway-m56-default.log"
: > "$M56_LOG_A"
m56_start "$M56_PORT" "$M56_LOG_A"
m56_ingress "$M56_PORT" m56-default-1
check "M5.6 默认 host=gateway：ingress 返回 ok 且 runId 非 relay 幂等键（回落本地）" m56_local_fallback "$M56_DIR/resp-m56-default-1.json" m56-default-1
check "M5.6 默认 host=gateway：未写 v2_channel_messages / 无 turn.prompt（不打扰节点）" m56_no_row m56-default-1
check "M5.6 默认 host=gateway：日志无 WS_BOT_HOST 非法告警" bash -c '! grep -q "WS_BOT_HOST 取值非法" "$0"' "$M56_LOG_A"
m56_stop "$M56_PORT" "$M56_PID"

# B. 分桶边界下侧：runtime + percent=64（bucket=64 不命中）→ 仍回落本地。
((M56_PORT += 1))
M56_LOG_B="$EVIDENCE_DIR/gateway-m56-bucket-miss.log"
: > "$M56_LOG_B"
m56_start "$M56_PORT" "$M56_LOG_B" WS_BOT_HOST=runtime "WS_V2_GRAY_PERCENT=$M56_BUCKET"
m56_ingress "$M56_PORT" m56-bucket-miss-1
check "M5.6 runtime+percent=64（bucket=64 不命中）：ingress 回落本地" m56_local_fallback "$M56_DIR/resp-m56-bucket-miss-1.json" m56-bucket-miss-1
check "M5.6 分桶下侧：未写 v2_channel_messages / 无 turn.prompt" m56_no_row m56-bucket-miss-1
m56_stop "$M56_PORT" "$M56_PID"

# C. 分桶边界上侧：runtime + percent=65（bucket=64 命中）→ 转节点（节点未连此实例时入 outbox 待补发）。
((M56_PORT += 1))
M56_LOG_C="$EVIDENCE_DIR/gateway-m56-bucket-hit.log"
: > "$M56_LOG_C"
m56_start "$M56_PORT" "$M56_LOG_C" WS_BOT_HOST=runtime "WS_V2_GRAY_PERCENT=$((M56_BUCKET + 1))"
m56_ingress "$M56_PORT" m56-bucket-hit-1
check "M5.6 runtime+percent=65（bucket=64 命中）：ingress 返回 relay 幂等键" m56_relayed "$M56_DIR/resp-m56-bucket-hit-1.json" m56-bucket-hit-1
check "M5.6 分桶命中：v2_channel_messages(in) status=accepted" test "$(m56_row_status m56-bucket-hit-1)" = "accepted"
check "M5.6 分桶命中：node_outbox 有 1 条 trigger=channel 的 turn.prompt" test "$(m56_outbox_count m56-bucket-hit-1)|$(m56_outbox_trigger m56-bucket-hit-1)" = "1|channel"
m56_stop "$M56_PORT" "$M56_PID"

# D. bot 白名单：percent=0 但 WS_V2_GRAY_BOTS 命中 → 转节点；用户白名单只在命中时生效（单测覆盖）。
((M56_PORT += 1))
M56_LOG_D="$EVIDENCE_DIR/gateway-m56-bot-whitelist.log"
: > "$M56_LOG_D"
m56_start "$M56_PORT" "$M56_LOG_D" WS_BOT_HOST=runtime WS_V2_GRAY_PERCENT=0 "WS_V2_GRAY_BOTS=bot-other, $M56_BOT"
m56_ingress "$M56_PORT" m56-bot-whitelist-1
check "M5.6 percent=0 + bot 白名单命中：ingress 返回 relay 幂等键" m56_relayed "$M56_DIR/resp-m56-bot-whitelist-1.json" m56-bot-whitelist-1
check "M5.6 bot 白名单命中：outbox 1 条 trigger=channel" test "$(m56_outbox_count m56-bot-whitelist-1)|$(m56_outbox_trigger m56-bot-whitelist-1)" = "1|channel"
m56_stop "$M56_PORT" "$M56_PID"

# E. 非法 WS_BOT_HOST → 回退 gateway（warn 一次）并回落本地路径。
((M56_PORT += 1))
M56_LOG_E="$EVIDENCE_DIR/gateway-m56-invalid-host.log"
: > "$M56_LOG_E"
m56_start "$M56_PORT" "$M56_LOG_E" WS_BOT_HOST=runtime-typo WS_V2_GRAY_PERCENT=100
m56_ingress "$M56_PORT" m56-invalid-host-1
check "M5.6 非法 WS_BOT_HOST=runtime-typo：回退 gateway 并回落本地" m56_local_fallback "$M56_DIR/resp-m56-invalid-host-1.json" m56-invalid-host-1
check "M5.6 非法 WS_BOT_HOST：未写 v2_channel_messages / 无 turn.prompt" m56_no_row m56-invalid-host-1
check "M5.6 非法 WS_BOT_HOST：启动日志含中文告警（取值非法，回退 gateway）" grep -q "WS_BOT_HOST 取值非法" "$M56_LOG_E"
m56_stop "$M56_PORT" "$M56_PID"

# F. 回滚脚本：拨回 gateway + --assert（文件值 / 旧路径 healthz / session_events 计数不回退 / RTO<60s）。
M56_ENV="$M56_DIR/gateway-gray.env"
printf 'WS_BOT_HOST=runtime\nWS_V2_GRAY_PERCENT=100\nWS_V2_GRAY_BOTS=bot-other\nWS_V2_GRAY_USERS=user-other\nWS_LISTEN=127.0.0.1\n' > "$M56_ENV"
chmod 600 "$M56_ENV"
M56_RB_LOG="$M56_DIR/rollback-1.txt"
if PSQL="$PG_BIN/psql" bash "$REPO_ROOT/scripts/v2-gray-rollback.sh" --env-file "$M56_ENV" --assert \
  --base-url "http://127.0.0.1:$GW_PORT" --db-url "$DB_URL" > "$M56_RB_LOG" 2>&1; then
  ok "M5.6 回滚脚本 --assert 退出码 0（旧路径 healthz + session_events 计数断言）"
else
  bad "M5.6 回滚脚本 --assert 失败（见 checks/m56-rollback-1.txt）"
fi
cp "$M56_RB_LOG" "$M56_CHECKS/m56-rollback-1.txt"
check "M5.6 回滚后环境文件：WS_BOT_HOST=gateway 且灰度百分比/白名单清零" bash -c \
  'grep -qE "^WS_BOT_HOST=gateway$" "$0" && grep -qE "^WS_V2_GRAY_PERCENT=0$" "$0" && grep -qE "^WS_V2_GRAY_BOTS=$" "$0" && grep -qE "^WS_V2_GRAY_USERS=$" "$0"' "$M56_ENV"
check "M5.6 回滚断言逐项 PASS（RTO 与计数未回退，无 FAIL 行）" bash -c \
  'grep -q "^PASS RTO " "$0" && grep -q "^PASS session_events 计数未回退" "$0" && ! grep -q "^FAIL " "$0"' "$M56_RB_LOG"
M56_RTO_S="$(sed -n 's/^RTO=\([0-9]\+\)s$/\1/p' "$M56_RB_LOG" | tail -1)"
check "M5.6 回滚 RTO=${M56_RTO_S}s < 60s" bash -c '[ -n "$0" ] && [ "$0" -lt 60 ]' "$M56_RTO_S"
check "M5.6 回滚前配置已备份（<env>.bak.<ts>）" bash -c 'ls "$0".bak.* >/dev/null 2>&1' "$M56_ENV"
if PSQL="$PG_BIN/psql" bash "$REPO_ROOT/scripts/v2-gray-rollback.sh" --env-file "$M56_ENV" --assert \
  --base-url "http://127.0.0.1:$GW_PORT" --db-url "$DB_URL" > "$M56_DIR/rollback-2.txt" 2>&1; then
  ok "M5.6 回滚脚本可重复执行（幂等，退出码 0）"
else
  bad "M5.6 回滚脚本二次执行失败（见 m56/rollback-2.txt）"
fi
check "M5.6 回滚后环境文件无重复键（WS_BOT_HOST 仅 1 行）" test "$(grep -cE '^WS_BOT_HOST=' "$M56_ENV")" = "1"
bash "$REPO_ROOT/scripts/v2-gray-rollback.sh" > "$M56_DIR/rollback-nofile.txt" 2>&1
M56_NOFILE_RC=$?
check "M5.6 回滚脚本缺 --env-file：退出码 2 + 中文报错" bash -c \
  '[ "$1" = "2" ] && grep -q "需要 --env-file" "$2"' bash "$M56_NOFILE_RC" "$M56_DIR/rollback-nofile.txt"
cp "$M56_DIR/rollback-nofile.txt" "$M56_CHECKS/m56-rollback-nofile.txt"

# ---------- 11.6c M5.7 / S10 连接上限 + netem 代理基本路径 ----------
M57_DIR="$WORK/m57"
M57_CHECKS="$EVIDENCE_DIR/checks"
mkdir -p "$M57_DIR"
M57_PORT="${E2E_M57_PORT_BASE:-18093}"
M57_NETEM_PORT="${E2E_M57_NETEM_PORT:-$((M57_PORT + 1))}"

# A. netem-proxy.py 自测（内置 echo + 50% 丢包重传，断言字节流完整）
if python3 "$REPO_ROOT/scripts/netem-proxy.py" --self-test > "$M57_CHECKS/m57-netem-selftest.txt" 2>&1; then
  ok "M5.7 netem-proxy.py --self-test 退出码 0（丢包重传后字节流完整）"
else
  bad "M5.7 netem-proxy.py --self-test 失败"
fi
check "M5.7 netem-proxy 自测输出 SELF-TEST PASS 且 dropped_chunks>=1" bash -c \
  'grep -q "^SELF-TEST PASS" "$0" && grep -qE "dropped_chunks=[1-9]" "$0"' "$M57_CHECKS/m57-netem-selftest.txt"
if python3 "$REPO_ROOT/scripts/netem-proxy.py" --help > "$M57_DIR/netem-help.txt" 2>&1; then
  ok "M5.7 netem-proxy.py --help 退出码 0"
else
  bad "M5.7 netem-proxy.py --help 失败"
fi
check "M5.7 netem-proxy --help 含 --delay/--loss/--jitter/--retransmit" bash -c \
  'for f in --delay --loss --jitter --retransmit; do grep -q -- "$f" "$0" || exit 1; done' "$M57_DIR/netem-help.txt"

# B. netem-proxy 基本路径：监听独立端口 → 转发到隔离网关 → /healthz 200；优雅退出写统计
if port_closed "$M57_NETEM_PORT"; then ok "M5.7 netem 代理端口 $M57_NETEM_PORT 空闲"; else bad "M5.7 netem 代理端口 $M57_NETEM_PORT 被占用"; fi
M57_NETEM_STATS="$M57_DIR/netem-stats.json"
env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 \
  python3 "$REPO_ROOT/scripts/netem-proxy.py" \
    --listen "127.0.0.1:${M57_NETEM_PORT}" --target "127.0.0.1:${GW_PORT}" \
    --loss 10% --delay 5ms --jitter 2ms --retransmit 20ms --seed 57 \
    --stats-file "$M57_NETEM_STATS" > "$M57_DIR/netem-proxy.log" 2>&1 &
M57_NETEM_PID=$!
if wait_for 10 port_open "$M57_NETEM_PORT"; then ok "M5.7 netem 代理已监听 127.0.0.1:$M57_NETEM_PORT（loss=10% delay=5ms jitter=2ms）"; else bad "M5.7 netem 代理未监听"; fi
curl -sS --max-time 10 "http://127.0.0.1:${M57_NETEM_PORT}/healthz" > "$M57_DIR/healthz-via-proxy.json" || true
check "M5.7 经 netem 代理访问网关 /healthz 返回 ok=true（丢包重传不破坏请求）" jq -e '.ok == true' "$M57_DIR/healthz-via-proxy.json"
kill -TERM "$M57_NETEM_PID" 2>/dev/null || true
if wait_for 10 test -s "$M57_NETEM_STATS"; then
  ok "M5.7 netem 代理优雅退出写出 netem-stats.json"
else
  bad "M5.7 netem 代理未写出统计文件"
fi
M57_NETEM_PID=""
check "M5.7 netem 统计 forwarded_chunks>0 且 dropped_chunks==retransmitted_chunks>=1" python3 -c \
  'import json,sys; d=json.load(open(sys.argv[1],encoding="utf-8")); assert d["connections_accepted"]>=1 and d["forwarded_chunks"]>0 and d["dropped_chunks"]>=1 and d["dropped_chunks"]==d["retransmitted_chunks"], d' \
  "$M57_NETEM_STATS"
cp "$M57_NETEM_STATS" "$M57_CHECKS/m57-netem-stats.json"
if wait_for 10 port_closed "$M57_NETEM_PORT"; then ok "M5.7 netem 代理已停止并释放端口"; else bad "M5.7 netem 代理未释放端口"; fi

# C. chaos --netem 参数校验与帮助（不实际启动 chaos；实际弱网跑见证据 chaos-smoke-netem）
bash "$REPO_ROOT/scripts/v2-node-chaos.sh" --netem 200 > "$M57_DIR/chaos-bad-netem.txt" 2>&1
M57_CHAOS_BAD_RC=$?
check "M5.7 chaos --netem 200 拒绝（退出码 2 + 中文非法提示）" bash -c \
  '[ "$1" = "2" ] && grep -q "取值非法" "$2"' bash "$M57_CHAOS_BAD_RC" "$M57_DIR/chaos-bad-netem.txt"
bash "$REPO_ROOT/scripts/v2-node-chaos.sh" --help > "$M57_DIR/chaos-help.txt" 2>&1
check "M5.7 chaos --help 列出 --netem / --netem-delay / --netem-jitter" bash -c \
  'grep -q -- "--netem <percent>" "$0" && grep -q -- "--netem-delay" "$0" && grep -q -- "--netem-jitter" "$0"' "$M57_DIR/chaos-help.txt"

# D. 连接上限拒绝码/释放（隔离网关：每节点 1 / 实例 4；同节点第 2 条被拒，断开后重连成功）
M57_LOG="$EVIDENCE_DIR/gateway-m57-connlimit.log"
: > "$M57_LOG"
if port_closed "$M57_PORT"; then ok "M5.7 连接上限网关端口 $M57_PORT 空闲"; else bad "M5.7 连接上限网关端口 $M57_PORT 被占用"; fi
E2E_GRAY_ENV=off start_gateway "$M57_PORT" 1 "$M57_LOG" \
  WS_V2_NODE_MAX_CONNS_PER_NODE=1 WS_V2_NODE_MAX_CONNS_TOTAL=4
M57_GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz "$M57_PORT"; then ok "M5.7 连接上限网关 $M57_PORT 已启动（每节点 1 / 实例 4）"; else bad "M5.7 连接上限网关未就绪"; fi
check "M5.7 连接上限网关本地登录可用" login_gateway "$M57_PORT"
M57_WS_URL="ws://127.0.0.1:${M57_PORT}/ws/v2/node"
if python3 "$WORK/m46_ws.py" limit "$M57_WS_URL" "$WORK/secrets/node.token" "$NODE_ID" > "$M57_CHECKS/m57-connlimit-ws.txt" 2>&1; then
  ok "M5.7 同节点第 2 条连接被拒：runtime+node.reject{too_many_connections}+CLOSE 1008，断开后重连成功"
else
  bad "M5.7 连接上限 WS 流程失败（见 checks/m57-connlimit-ws.txt）"
fi
check "M5.7 连接上限输出含 REJECT too_many_connections 与 CLOSE 1008 too_many_connections" bash -c \
  'grep -q "REJECT too_many_connections" "$0" && grep -qE "^CLOSE 1008 too_many_connections" "$0"' "$M57_CHECKS/m57-connlimit-ws.txt"
check "M5.7 断开第 1 条后名额释放（RETRY_WELCOME）" grep -q "RETRY_WELCOME" "$M57_CHECKS/m57-connlimit-ws.txt"
kill_pid "$M57_GW_PID"
M57_GW_PID=""
if wait_for 15 port_closed "$M57_PORT"; then ok "M5.7 连接上限网关已停止并释放端口"; else bad "M5.7 连接上限网关未释放端口"; fi

# ---------- 13. 证据目录凭据扫描（0 命中真凭据与 vendor-prefix 字面量） ----------
python3 - "$EVIDENCE_DIR" "$WORK/secrets" > "$EVIDENCE_DIR/checks/evidence-secret-scan.txt" <<'PY'
import os, sys
evidence, secrets_dir = sys.argv[1], sys.argv[2]
secret_names = [
    "node.token", "provider.key", "provider-old.key", "provider-rotated.key",
    "fallback.key", "secretbox.key",
    "legacy1.token", "legacy2.token", "metrics.token",
]
needles = {}
for name in secret_names:
    p = os.path.join(secrets_dir, name)
    if os.path.exists(p):
        val = open(p, encoding="utf-8").read().strip()
        if val:
            needles[name] = val.encode()
vendor_prefix = ("s" + "k-").encode()
hits = []
scanned = 0
for root, _, files in os.walk(evidence):
    for fn in files:
        if fn == "evidence-secret-scan.txt":
            continue
        p = os.path.join(root, fn)
        scanned += 1
        data = open(p, "rb").read()
        rel = os.path.relpath(p, evidence)
        for name, val in needles.items():
            if val in data:
                hits.append(f"{rel}:{name}")
        if vendor_prefix in data:
            hits.append(f"{rel}:vendor-prefix-literal")
for h in hits:
    print("HIT " + h)
print(f"scanned_files={scanned} secret_hits={len(hits)}")
sys.exit(1 if hits else 0)
PY
check "证据目录扫描 0 命中凭据明文与 vendor-prefix 字面量" grep -q "secret_hits=0" "$EVIDENCE_DIR/checks/evidence-secret-scan.txt"

# ---------- 14. 收尾汇总 ----------
{
  echo "run_id=$RUN_ID"
  echo "pg_port=$PG_PORT db=$PG_DB gateway_port=$GW_PORT gateway_off_port=$GW_OFF_PORT mock_llm_port=$MOCK_PORT"
  echo "node_id=$NODE_ID node_uuid=$NODE_UUID provider_id=$PROVIDER_ID"
  echo "disconnect_seconds=$DISCONNECTED_SECS cursor_before=$CURSOR_BEFORE cursor_after=$CURSOR_AFTER"
  echo "pass=$PASS fail=$FAIL total=$((PASS + FAIL))"
  echo "evidence_dir=$EVIDENCE_DIR"
} > "$EVIDENCE_DIR/summary.txt"
log "RESULT pass=$PASS fail=$FAIL total=$((PASS + FAIL))"
if [ "$FAIL" -gt 0 ]; then exit 1; fi
exit 0
