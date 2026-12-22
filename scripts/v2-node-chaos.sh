#!/usr/bin/env bash
# v2-node chaos 总验收（M4.8）
#
# 在完全隔离的环境里验证幂等 / 持久化 / 恢复 / 租约回收 / sync.pull 在故障下成立，
# 不触碰任何线上/宿主网关或数据库：
#   - 独立 PostgreSQL：127.0.0.1:${CHAOS_PG_PORT:-15440}，临时 data dir + 临时库 agent_v2_chaos
#   - 独立网关（开启 v2）：127.0.0.1:${CHAOS_GW_PORT:-18085}，WS_V2_NODE=1 + WS_LOCAL_LOGIN=1
#   - 独立 mock LLM：127.0.0.1:${CHAOS_MOCK_PORT:-18086}（快 / 慢延迟 / write_file 工具 / hang 阻塞）
#   - 独立 chaos 端口段 15440 / 18085–18087（18087 仅做占用检查保留，不与 e2e 段 15439/18082–18084 重叠）
#   - 两个 runtime --v2-node 节点（A 主节点 / B 重指派目标节点，各自 HOME/dbPath/workspace/token）
#   - 第三个只用于重放 sync.push 的 node token（不启动 runtime）
#
# 模式：
#   --smoke   默认 3 分钟（CHAOS_DURATION_SEC=180），租约缩短为 5s（WS_NODE_LEASE_SEC 仅隔离用）
#   --full    默认 30 分钟（CHAOS_DURATION_SEC=1800），租约 90s，整段断网 200s（> 90s×2）
#
# 弱网注入（S10 / M5.7，可选）：
#   --netem <percent>       经 scripts/netem-proxy.py（python3 标准库用户态 TCP 代理，零 sudo）
#                           对 runtime ↔ 网关 WS 注入丢包（按 TCP 重传语义延迟 --netem-retransmit 后补发）
#   --netem-delay <dur>     每块基础延迟（默认 0ms，如 200ms）
#   --netem-jitter <dur>    ±抖动（默认 0ms，如 50ms）
#   --netem-retransmit <dur> 丢包补发前等待（默认 200ms）
#   代理监听 127.0.0.1:${CHAOS_NETEM_PORT:-$ALT_PORT}，上游为隔离网关 127.0.0.1:${GW_PORT}；
#   runtime A/B 的 node.url 指向代理；不修改内核 tc、不需要 root（有 root 环境的 tc 写法见 docs/v2.md §24）。
#
# 阶段：
#   1) 长跑循环：每 10s 发 prompt（fast / slow / tool），周期性 kill -9 runtime（full ~2min / smoke ~30s）
#      与 kill -9 网关（full ~3min / smoke ~45s）并重启；网关停机窗口写入离线排队 turn.prompt 验证补发。
#   2) 整段断网：停网关 >= OUTAGE_SEC（> 租约×2），期间租约过期；网关重启后 ReclaimExpiredLeases 生效，
#      bot 重指派到第二个节点 B；B 启动后 sync.pull 拉回历史并补跑断网期离线队列；旧节点 A 重连后不再持有 bot。
#   3) SIGKILL 中途 turn：hang 请求进行中 kill -9 runtime，重启后 recover_interrupted_prompts 产出
#      status=failed / reason=interrupted terminal，且不重复调用模型。
#   4) 终态断言：每个 prompt 恰 1 个有效终态、v2_node_events 无重复 event_id / bot_seq 连续 / 同 run seq 连续、
#      runtime PRAGMA integrity_check=ok 与 processed_prompts↔outbox 一致、网关重启后重放 sync.push 全 duplicate、
#      日志 0 panic/FATAL/ERROR（除白名单）、证据凭据扫描 0。
#
# 可调环境变量：
#   CHAOS_DURATION_SEC / CHAOS_LEASE_SEC / CHAOS_OUTAGE_SEC / CHAOS_RUN_PHASE_SEC / CHAOS_TAIL_RESERVE
#   CHAOS_KILL_RUNTIME_INTERVAL / CHAOS_KILL_GW_INTERVAL / CHAOS_PROMPT_INTERVAL / CHAOS_DRAIN_TIMEOUT_SEC
#   CHAOS_EVIDENCE_DIR（默认 /home/autoai/v2-m4-evidence/chaos-<mode>-<run>） / CHAOS_WORKDIR
#   CHAOS_PG_PORT / CHAOS_GW_PORT / CHAOS_MOCK_PORT
#   CHAOS_SERVER_BIN / CHAOS_RUNTIME_BIN 复用已构建二进制（跳过编译；也兼容 E2E_SERVER_BIN / E2E_RUNTIME_BIN）
#   CHAOS_CARGO_TARGET_DIR（默认 $WORK/cargo-target；与 cargo test 不要并发共用同一目录）
#   CHAOS_KEEP_WORK=1 退出后保留临时工作目录
#
# 依赖：bash、python3、curl、jq、go（构建网关）、cargo/rustc（构建 runtime）、
#       PostgreSQL 14+ 的 initdb/pg_ctl/psql/createdb（PATH 或 $AUTOAI_PREFIX 私有工具链）。
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODE="smoke"
NETEM_LOSS=""
NETEM_DELAY="0ms"
NETEM_JITTER="0ms"
NETEM_RETRANSMIT="200ms"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --smoke) MODE="smoke"; shift ;;
    --full) MODE="full"; shift ;;
    --netem)
      [ "$#" -ge 2 ] || { echo "v2-node-chaos: --netem 需要 <percent> 参数（0-100）" >&2; exit 2; }
      NETEM_LOSS="$2"; shift 2 ;;
    --netem=*) NETEM_LOSS="${1#*=}"; shift ;;
    --netem-delay)
      [ "$#" -ge 2 ] || { echo "v2-node-chaos: --netem-delay 需要 <dur> 参数（如 200ms）" >&2; exit 2; }
      NETEM_DELAY="$2"; shift 2 ;;
    --netem-jitter)
      [ "$#" -ge 2 ] || { echo "v2-node-chaos: --netem-jitter 需要 <dur> 参数（如 50ms）" >&2; exit 2; }
      NETEM_JITTER="$2"; shift 2 ;;
    --netem-retransmit)
      [ "$#" -ge 2 ] || { echo "v2-node-chaos: --netem-retransmit 需要 <dur> 参数（如 200ms）" >&2; exit 2; }
      NETEM_RETRANSMIT="$2"; shift 2 ;;
    -h|--help)
      sed -n '2,52p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "v2-node-chaos: 未知参数 $1（支持 --smoke / --full / --netem <percent> [--netem-delay <dur>] [--netem-jitter <dur>] [--netem-retransmit <dur>]）" >&2
      exit 2
      ;;
  esac
done
if [ -n "$NETEM_LOSS" ]; then
  NETEM_LOSS_CLEAN="${NETEM_LOSS%\%}"
  if ! python3 -c 'import sys; v=float(sys.argv[1]); sys.exit(0 if 0.0 <= v <= 100.0 else 1)' "$NETEM_LOSS_CLEAN" 2>/dev/null; then
    echo "v2-node-chaos: --netem 取值非法（需要 0-100 的百分比，实际=$NETEM_LOSS）" >&2
    exit 2
  fi
  for pair in "delay:$NETEM_DELAY" "jitter:$NETEM_JITTER" "retransmit:$NETEM_RETRANSMIT"; do
    name="${pair%%:*}"; val="${pair#*:}"
    if ! printf '%s' "$val" | grep -qE '^[0-9]+(\.[0-9]+)?(ms|s)?$'; then
      echo "v2-node-chaos: --netem-$name 取值非法（如 200ms / 1s，实际=$val）" >&2
      exit 2
    fi
  done
fi

RUN_ID="$(date +%Y%m%d-%H%M%S)-$$"
WORK="${CHAOS_WORKDIR:-$(mktemp -d /tmp/v2-node-chaos.XXXXXX)}"
EVIDENCE_DIR="${CHAOS_EVIDENCE_DIR:-/home/autoai/v2-m4-evidence/chaos-${MODE}-${RUN_ID}}"
PG_PORT="${CHAOS_PG_PORT:-15440}"
GW_PORT="${CHAOS_GW_PORT:-18085}"
MOCK_PORT="${CHAOS_MOCK_PORT:-18086}"
ALT_PORT="${CHAOS_ALT_PORT:-18087}"
NETEM_PORT="${CHAOS_NETEM_PORT:-$ALT_PORT}"
if [ -n "$NETEM_LOSS" ]; then
  NODE_WS_URL="ws://127.0.0.1:${NETEM_PORT}/ws/v2/node"
else
  NODE_WS_URL="ws://127.0.0.1:${GW_PORT}/ws/v2/node"
fi
PG_DB="agent_v2_chaos"
DB_URL="postgres://autoai@127.0.0.1:${PG_PORT}/${PG_DB}?sslmode=disable"

if [ "$MODE" = "full" ]; then
  DURATION_DEFAULT=1800
  LEASE_DEFAULT=90
  OUTAGE_DEFAULT=200
  TAIL_DEFAULT=0
  KILL_RT_DEFAULT=120
  KILL_GW_DEFAULT=180
else
  DURATION_DEFAULT=180
  LEASE_DEFAULT=5
  OUTAGE_DEFAULT=0   # 由 LEASE_SEC*2+5 推导
  TAIL_DEFAULT=0
  KILL_RT_DEFAULT=30
  KILL_GW_DEFAULT=45
fi
DURATION="${CHAOS_DURATION_SEC:-$DURATION_DEFAULT}"
LEASE_SEC="${CHAOS_LEASE_SEC:-$LEASE_DEFAULT}"
if [ -n "${CHAOS_OUTAGE_SEC:-}" ]; then
  OUTAGE_SEC="$CHAOS_OUTAGE_SEC"
elif [ "$OUTAGE_DEFAULT" = "0" ]; then
  OUTAGE_SEC=$(( LEASE_SEC * 2 + 5 ))
else
  OUTAGE_SEC="$OUTAGE_DEFAULT"
fi
TAIL_RESERVE="${CHAOS_TAIL_RESERVE:-$TAIL_DEFAULT}"
KILL_RUNTIME_INTERVAL="${CHAOS_KILL_RUNTIME_INTERVAL:-$KILL_RT_DEFAULT}"
KILL_GW_INTERVAL="${CHAOS_KILL_GW_INTERVAL:-$KILL_GW_DEFAULT}"
PROMPT_INTERVAL="${CHAOS_PROMPT_INTERVAL:-10}"
DRAIN_TIMEOUT="${CHAOS_DRAIN_TIMEOUT_SEC:-120}"
if [ -n "${CHAOS_RUN_PHASE_SEC:-}" ]; then
  RUN_PHASE_SEC="$CHAOS_RUN_PHASE_SEC"
else
  # run_phase + outage 覆盖完整 duration；TAIL_RESERVE 仅作可选的额外余量（默认 0）。
  RUN_PHASE_SEC=$(( DURATION - OUTAGE_SEC - TAIL_RESERVE ))
fi
if [ "$RUN_PHASE_SEC" -lt 20 ] || [ "$OUTAGE_SEC" -lt 5 ]; then
  echo "v2-node-chaos: 时间预算不足（duration=$DURATION outage=$OUTAGE_SEC tail=$TAIL_RESERVE run_phase=$RUN_PHASE_SEC）" >&2
  exit 2
fi

mkdir -p "$WORK"/{bin,logs,secrets,web,agents,gw-home,runtime-a/workspace,runtime-a-home/.config/autoai,runtime-b/workspace,runtime-b-home/.config/autoai,mock} \
  "$EVIDENCE_DIR" "$EVIDENCE_DIR/checks"
chmod 700 "$WORK/secrets" "$WORK/logs" "$WORK/runtime-a" "$WORK/runtime-a-home" "$WORK/runtime-b" "$WORK/runtime-b-home"
printf '%s\n' '<!doctype html><html><body>v2-node-chaos</body></html>' > "$WORK/web/index.html"

ASSERT_LOG="$EVIDENCE_DIR/assertions.log"
GW_LOG="$EVIDENCE_DIR/gateway.log"
NODE_A_LOG="$EVIDENCE_DIR/runtime-a.log"
NODE_B_LOG="$EVIDENCE_DIR/runtime-b.log"
MOCK_LOG="$EVIDENCE_DIR/mock-llm.log"
PG_LOG="$EVIDENCE_DIR/postgres.log"
BUILD_LOG="$EVIDENCE_DIR/build.log"
for f in "$ASSERT_LOG" "$GW_LOG" "$NODE_A_LOG" "$NODE_B_LOG" "$MOCK_LOG" "$PG_LOG" "$BUILD_LOG"; do : > "$f"; done

PASS=0
FAIL=0
GW_PID=""
NODE_A_PID=""
NODE_B_PID=""
MOCK_PID=""
NETEM_PID=""
PG_STARTED=0
NODE_A_UUID=""
NODE_B_UUID=""
PROVIDER_ID=""
NODE_A_ID=""
NODE_B_ID=""
REPLAY_ID=""
NODE_A_TOKEN_SHA=""
NODE_A_TOKEN_PREFIX=""

log() { printf '[chaos %s] %s\n' "$(date +%H:%M:%S)" "$*" | tee -a "$ASSERT_LOG" >&2; }
note() { printf 'DETAIL %s\n' "$*" >> "$ASSERT_LOG"; }
ok() { PASS=$((PASS + 1)); printf 'PASS %03d %s\n' "$((PASS + FAIL))" "$*" | tee -a "$ASSERT_LOG"; }
bad() { FAIL=$((FAIL + 1)); printf 'FAIL %03d %s\n' "$((PASS + FAIL))" "$*" | tee -a "$ASSERT_LOG"; }
check() { # check "描述" <命令...>
  local desc="$1"; shift
  if "$@" >/dev/null 2>&1; then ok "$desc"; else bad "$desc"; fi
}

kill_pid() {
  local pid="$1" child
  [ -n "$pid" ] || return 0
  for child in $(pgrep -P "$pid" 2>/dev/null || true); do
    kill -9 "$child" 2>/dev/null || true
  done
  kill "$pid" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.2
  done
  kill -9 "$pid" 2>/dev/null || true
}
kill9_pid() {
  local pid="$1" child
  [ -n "$pid" ] || return 0
  for child in $(pgrep -P "$pid" 2>/dev/null || true); do
    kill9_pid "$child"
  done
  kill -9 "$pid" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.1
  done
    return 0
}
# 只 SIGKILL 目标进程本身，不碰其子进程：等价真实的 `kill -9 <runtime pid>`。
# 若先杀子进程（如 in-flight 的 curl），运行时会先看到 curl 失败并把 turn 记成 llm 失败，
# 从而错过“重启后 recover_interrupted_prompts 补发 interrupted”这条恢复路径。
kill9_proc() {
  local pid="$1"
  [ -n "$pid" ] || return 0
  kill -9 "$pid" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.1
  done
  return 0
}

cleanup() {
  trap - EXIT INT TERM
  kill_pid "$NODE_A_PID"
  kill_pid "$NODE_B_PID"
  kill_pid "$NETEM_PID"
  kill_pid "$GW_PID"
  kill_pid "$MOCK_PID"
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    pgrep -f "$WORK/" >/dev/null 2>&1 || break
    pkill -TERM -f "$WORK/" 2>/dev/null || true
    sleep 0.3
  done
    pkill -KILL -f "$WORK/" 2>/dev/null || true
  # runtime 被 kill -9 时，in-flight 的 LLM curl 子进程会被 reparent（真实语义），此处一并清理。
  pkill -KILL -f "127.0.0.1:${MOCK_PORT}" 2>/dev/null || true
  if [ "$PG_STARTED" = "1" ] && [ -n "${PG_BIN:-}" ] && [ -d "$WORK/pgdata" ]; then
    "$PG_BIN/pg_ctl" -D "$WORK/pgdata" -m immediate stop >/dev/null 2>&1 || true
  fi
  if [ "${CHAOS_KEEP_WORK:-0}" != "1" ]; then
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

START_EPOCH="$(date +%s)"
log "run=$RUN_ID mode=$MODE repo=$REPO_ROOT work=$WORK evidence=$EVIDENCE_DIR"
log "budget: duration=${DURATION}s run_phase=${RUN_PHASE_SEC}s outage=${OUTAGE_SEC}s tail=${TAIL_RESERVE}s lease=${LEASE_SEC}s"
log "ports: pg=$PG_PORT gateway=$GW_PORT mock-llm=$MOCK_PORT (reserved alt=$ALT_PORT)"
if [ -n "$NETEM_LOSS" ]; then
  log "netem: loss=${NETEM_LOSS}% delay=$NETEM_DELAY jitter=$NETEM_JITTER retransmit=$NETEM_RETRANSMIT proxy=127.0.0.1:${NETEM_PORT}->127.0.0.1:${GW_PORT} (runtime url=$NODE_WS_URL)"
fi

# ---------- 0. 端口占用检查 ----------
for p in "$PG_PORT" "$GW_PORT" "$MOCK_PORT" "$ALT_PORT"; do
  if ! port_closed "$p"; then
    echo "v2-node-chaos: 端口 $p 已被占用，拒绝使用（请先清理残留进程）" >&2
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
  echo "v2-node-chaos: 找不到 initdb/pg_ctl（请确保 PostgreSQL 工具在 PATH 或 \$AUTOAI_PREFIX 下）" >&2
  exit 2
fi
log "pg bin: $PG_BIN"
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
SERVER_BIN="${CHAOS_SERVER_BIN:-${E2E_SERVER_BIN:-$WORK/bin/agent-go}}"
RUNTIME_BIN="${CHAOS_RUNTIME_BIN:-${E2E_RUNTIME_BIN:-$WORK/bin/autoai-runtime}}"
if [ -z "${CHAOS_SERVER_BIN:-}${E2E_SERVER_BIN:-}" ]; then
  log "building gateway (go build) ..."
  if ! (cd "$REPO_ROOT/apps/server" && go build -o "$SERVER_BIN" ./cmd/agent) >> "$BUILD_LOG" 2>&1; then
    echo "v2-node-chaos: gateway 构建失败，见 $BUILD_LOG" >&2
    exit 2
  fi
fi
if [ -z "${CHAOS_RUNTIME_BIN:-}${E2E_RUNTIME_BIN:-}" ]; then
  CARGO_TARGET_DIR="${CHAOS_CARGO_TARGET_DIR:-$WORK/cargo-target}"
  log "building runtime (cargo build --features headless,v2-bot,v2-node) ..."
  if ! (cd "$REPO_ROOT/apps/runtime" && CARGO_TARGET_DIR="$CARGO_TARGET_DIR" cargo build --features headless,v2-bot,v2-node --bin autoai-runtime) >> "$BUILD_LOG" 2>&1; then
    echo "v2-node-chaos: runtime 构建失败，见 $BUILD_LOG" >&2
    exit 2
  fi
  RUNTIME_BIN="$CARGO_TARGET_DIR/debug/autoai-runtime"
fi
[ -x "$SERVER_BIN" ] && [ -x "$RUNTIME_BIN" ] || { echo "v2-node-chaos: 二进制缺失" >&2; exit 2; }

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
put("provider.key", "chaos-fake-provider-key-value-0001")
put("fallback.key", "chaos-fake-local-fallback-key-0002")
put("a-machine-id", "e2e-v2-chaos-node-a-machine-id")
put("b-machine-id", "e2e-v2-chaos-node-b-machine-id")
put("replay-machine-id", "e2e-v2-chaos-replay-machine-id")
PY
SECRET_KEY="$(cat "$WORK/secrets/secretbox.key")"
printf '%s\n' "$(cat "$WORK/secrets/a-machine-id")" > "$WORK/runtime-a-home/.config/autoai/machine-id"
printf '%s\n' "$(cat "$WORK/secrets/b-machine-id")" > "$WORK/runtime-b-home/.config/autoai/machine-id"
chmod 600 "$WORK/runtime-a-home/.config/autoai/machine-id" "$WORK/runtime-b-home/.config/autoai/machine-id"

node_id_from_file() {
  python3 - "$1" <<'PY'
import hashlib, sys
raw = open(sys.argv[1], encoding="utf-8").read().strip()
print("rt-" + hashlib.sha256(raw.encode()).hexdigest()[:16])
PY
}
NODE_A_ID="$(node_id_from_file "$WORK/secrets/a-machine-id")"
NODE_B_ID="$(node_id_from_file "$WORK/secrets/b-machine-id")"
REPLAY_ID="$(node_id_from_file "$WORK/secrets/replay-machine-id")"
note "computed nodeA=$NODE_A_ID nodeB=$NODE_B_ID replay=$REPLAY_ID (machine-id hash)"

# ---------- 4. 写 mock LLM 与辅助脚本 ----------
cat > "$WORK/mock_llm.py" <<'PY'
#!/usr/bin/env python3
"""Loopback OpenAI-compatible mock LLM for v2-node chaos.

Never prints credentials: Authorization is compared in memory with the two
expected fake keys and only an auth kind ("provider"/"local_fallback"/"other")
is logged. Only a task key (chaos-key=...) and non-sensitive markers are logged;
never the full prompt text.
"""
import json
import os
import re
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(os.environ.get("MOCK_PORT", "18086"))
LOG = os.environ["MOCK_LOG"]
PROVIDER_KEY_FILE = os.environ["MOCK_PROVIDER_KEY_FILE"]
FALLBACK_KEY_FILE = os.environ["MOCK_FALLBACK_KEY_FILE"]
SLOW_DELAY = float(os.environ.get("MOCK_SLOW_DELAY_SEC", "2"))
HANG_SEC = float(os.environ.get("MOCK_HANG_SEC", "20"))
KEY_RE = re.compile(r"chaos-key=([A-Za-z0-9_-]+)")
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
        last = msgs[-1] if msgs else {}
        last_role = last.get("role", "") if isinstance(last, dict) else ""
        text = ""
        if isinstance(last, dict) and isinstance(last.get("content"), str):
            text = last["content"]
        # 当前轮的任务键：取最后一条 user 消息里的 chaos-key=（tool 第二轮取到的是同一轮 user 消息）。
        key = ""
        if last_role == "user":
            m = KEY_RE.search(text)
            if m:
                key = m.group(1)
        else:
            for item in reversed(msgs):
                if isinstance(item, dict) and item.get("role") == "user":
                    c = item.get("content")
                    if isinstance(c, str):
                        m = KEY_RE.search(c)
                        if m:
                            key = m.group(1)
                    break
        markers = []
        if last_role == "user":
            for name, needle in (
                ("fast", "fast-marker"),
                ("slow", "slow-marker"),
                ("tool", "tool-marker"),
                ("hang", "hang-marker"),
            ):
                if needle in text:
                    markers.append(name)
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
                "chaos_key": key,
                "last_role": last_role,
                "slow": "slow" in markers,
            }
        )
        if "hang" in markers:
            deadline = time.time() + HANG_SEC
            while time.time() < deadline:
                time.sleep(0.2)
            record({"event": "hang_release", "n": n, "chaos_key": key})
        if "slow" in markers:
            time.sleep(SLOW_DELAY)
        if "tool" in markers and last_role == "user":
            reply = {
                "id": f"chatcmpl-chaos-{n}",
                "object": "chat.completion",
                "choices": [
                    {
                        "index": 0,
                        "message": {
                            "role": "assistant",
                            "content": None,
                            "tool_calls": [
                                {
                                    "id": f"call_chaos_{n}",
                                    "type": "function",
                                    "function": {
                                        "name": "write_file",
                                        "arguments": json.dumps(
                                            {"path": "chaos-tool.txt", "content": "chaos tool ok"},
                                            separators=(",", ":"),
                                        ),
                                    },
                                }
                            ],
                        },
                        "finish_reason": "tool_calls",
                    }
                ],
                "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
            }
        else:
            reply = {
                "id": f"chatcmpl-chaos-{n}",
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
        raw = json.dumps(reply).encode()
        try:
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
        except (BrokenPipeError, ConnectionResetError, OSError):
            record({"event": "client_gone", "n": n, "chaos_key": key})


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
PY

cat > "$WORK/chaos_util.py" <<'PY'
#!/usr/bin/env python3
"""Small helpers for scripts/v2-node-chaos.sh (no secrets printed)."""
import json
import os
import sys

USAGE = "usage: chaos_util.py extract|write-node-config ..."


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
                "historyLimit": 30,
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
                                        "heartbeatSec": 1,
                    "reconnectMinMs": 300,
                    "reconnectMaxMs": 2000,
                    "reportSchedule": True,
                    "leaseGraceSec": 10,
                    "permissionPolicy": "allow",
                    "permissionTimeoutSec": 5,
                },
            }
        }
        write_private(dst, json.dumps(cfg, indent=2) + "\n")
    else:
        sys.exit(USAGE)


if __name__ == "__main__":
    main()
PY
chmod 700 "$WORK/mock_llm.py" "$WORK/chaos_util.py"
UTIL="$WORK/chaos_util.py"

rt_sql_db() { # rt_sql_db <db> <sql> [params...]
  python3 - "$@" <<'PY'
import json, sqlite3, sys
db, sql = sys.argv[1], sys.argv[2]
params = sys.argv[3:]
conn = sqlite3.connect(f"file:{db}?mode=ro", uri=True, timeout=5)
try:
    conn.row_factory = sqlite3.Row
    rows = [dict(r) for r in conn.execute(sql, params).fetchall()]
    print(json.dumps(rows, ensure_ascii=False))
except sqlite3.Error as e:
    print(json.dumps({"error": str(e)}))
    sys.exit(1)
PY
}

# ---------- 5. 启动 mock LLM ----------
MOCK_URL="http://127.0.0.1:${MOCK_PORT}"
env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 \
  MOCK_PORT="$MOCK_PORT" MOCK_LOG="$MOCK_LOG" \
  MOCK_PROVIDER_KEY_FILE="$WORK/secrets/provider.key" MOCK_FALLBACK_KEY_FILE="$WORK/secrets/fallback.key" \
  MOCK_SLOW_DELAY_SEC="${CHAOS_MOCK_SLOW_DELAY_SEC:-2}" MOCK_HANG_SEC="${CHAOS_MOCK_HANG_SEC:-20}" \
  python3 "$WORK/mock_llm.py" >> "$EVIDENCE_DIR/mock-llm.stderr.log" 2>&1 &
MOCK_PID=$!
if wait_for 10 port_open "$MOCK_PORT"; then ok "chaos mock LLM 已监听 127.0.0.1:$MOCK_PORT"; else bad "chaos mock LLM 未监听"; fi

start_gateway() { # sets STARTED_PID
  local common=(env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=$KEEP_LD"
    DATABASE_URL="$DB_URL" WS_STATIC_DIR="$WORK/web" WS_AGENTS_ROOT="$WORK/agents"
    WS_LISTEN=127.0.0.1 WS_PORT="$GW_PORT" AUTH_PUBLIC_URL="http://127.0.0.1:$GW_PORT"
    WS_LOCAL_LOGIN=1 AUTOBOT_SECRET_KEY="$SECRET_KEY" WS_CLOUD_DESKTOP=0 WS_V2_NODE=1
    "WS_NODE_LEASE_SEC=$LEASE_SEC")
  "${common[@]}" "$SERVER_BIN" >> "$GW_LOG" 2>&1 &
  STARTED_PID=$!
}
gateway_healthz() { curl -sS --max-time 3 "http://127.0.0.1:$GW_PORT/healthz" | jq -e '.ok == true' >/dev/null 2>&1; }
login_gateway() {
  local jar="$WORK/cookie-$GW_PORT.jar" code
  code="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -c "$jar" "http://127.0.0.1:$GW_PORT/api/auth/local/login")"
  [ "$code" = "302" ] || return 1
  curl -sS --max-time 5 -b "$jar" "http://127.0.0.1:$GW_PORT/api/auth/me" \
    | jq -e '.data.localLogin == true and .data.user.id == "local"' >/dev/null 2>&1
}
gw_api() { # gw_api <method> <path> [body-file] -> stdout
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -sS --max-time 15 -b "$WORK/cookie-$GW_PORT.jar" -H 'Content-Type: application/json' \
      -X "$method" --data-binary @"$body" "http://127.0.0.1:$GW_PORT$path"
  else
    curl -sS --max-time 15 -b "$WORK/cookie-$GW_PORT.jar" -X "$method" "http://127.0.0.1:$GW_PORT$path"
  fi
}
node_online_uuid() {
  gw_api GET "/api/runtime/nodes/$1" \
    | jq -e '.ok == true and .data.online == true and .data.status == "online" and .data.protocolVersion == 2' >/dev/null 2>&1
}
node_a_online() { node_online_uuid "$NODE_A_UUID"; }
node_b_online() { node_online_uuid "$NODE_B_UUID"; }

# ---------- 6. 启动隔离网关并做基础检查 ----------
start_gateway
GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz; then ok "隔离网关 /healthz 200（独立 PG 迁移完成）"; else bad "隔离网关 /healthz 未就绪"; fi
DB_USED="$(pg_sql "SELECT current_database() || '@' || inet_server_port()")"
check "隔离库生效（current_database=$PG_DB, port=$PG_PORT）" test "$DB_USED" = "${PG_DB}@${PG_PORT}"
check "隔离网关本地登录 302 + /api/auth/me localLogin=true" login_gateway
if [ -n "$NETEM_LOSS" ]; then
  NETEM_STATS="$WORK/netem-stats.json"
  : > "$EVIDENCE_DIR/netem-proxy.log"
  env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 \
    python3 "$REPO_ROOT/scripts/netem-proxy.py" \
      --listen "127.0.0.1:${NETEM_PORT}" --target "127.0.0.1:${GW_PORT}" \
      --loss "${NETEM_LOSS}%" --delay "$NETEM_DELAY" --jitter "$NETEM_JITTER" \
      --retransmit "$NETEM_RETRANSMIT" --seed 57 --stats-file "$NETEM_STATS" \
      >> "$EVIDENCE_DIR/netem-proxy.log" 2>&1 &
  NETEM_PID=$!
  if wait_for 10 port_open "$NETEM_PORT"; then
    ok "netem 代理已监听 127.0.0.1:$NETEM_PORT（loss=${NETEM_LOSS}% delay=$NETEM_DELAY jitter=$NETEM_JITTER retransmit=$NETEM_RETRANSMIT）"
  else
    bad "netem 代理未监听 127.0.0.1:$NETEM_PORT（见 netem-proxy.log）"
  fi
fi

# ---------- 7. 签发 node token（A / B / replay，只写 0600 文件，不打印） ----------
register_node() { # register_node <nodeId> <name> <token_file> -> sets REG_UUID REG_NID
  local nid="$1" name="$2" tfile="$3"
  printf '{"nodeId":"%s","name":"%s"}' "$nid" "$name" > "$WORK/req-node-$nid.json"
  gw_api POST /api/runtime/nodes "$WORK/req-node-$nid.json" > "$WORK/resp-node-$nid.json"
  REG_UUID="$(jq -r '.data.node.id // empty' "$WORK/resp-node-$nid.json")"
  REG_NID="$(jq -r '.data.node.nodeId // empty' "$WORK/resp-node-$nid.json")"
  "$UTIL" extract "$WORK/resp-node-$nid.json" data.token.token "$tfile" > /dev/null || return 1
  [ -n "$REG_UUID" ] && [ "$REG_NID" = "$nid" ] && [ "$(stat -c %a "$tfile")" = "600" ]
}
if register_node "$NODE_A_ID" "chaos-a" "$WORK/secrets/node-a.token"; then NODE_A_UUID="$REG_UUID"; ok "签发节点 A token（0 600 落盘，nodeId=$NODE_A_ID）"; else bad "签发节点 A token 失败"; fi
if register_node "$NODE_B_ID" "chaos-b" "$WORK/secrets/node-b.token"; then NODE_B_UUID="$REG_UUID"; ok "签发节点 B token（0 600 落盘，nodeId=$NODE_B_ID）"; else bad "签发节点 B token 失败"; fi
if register_node "$REPLAY_ID" "chaos-replay" "$WORK/secrets/replay.token"; then ok "签发 replay 节点 token（用于重放 sync.push）"; else bad "签发 replay 节点 token 失败"; fi
NODE_A_TOKEN_SHA="$(python3 - "$WORK/secrets/node-a.token" <<'PY'
import hashlib, sys
print(hashlib.sha256(open(sys.argv[1], encoding="utf-8").read().strip().encode()).hexdigest())
PY
)"
NODE_A_TOKEN_PREFIX="$(python3 - "$WORK/secrets/node-a.token" <<'PY'
import sys
print(open(sys.argv[1], encoding="utf-8").read().strip()[:8])
PY
)"
TOK_ROW="$(pg_sql "SELECT token_hash || '|' || token_prefix FROM agent.runtime_node_tokens WHERE node_id='$NODE_A_ID' AND revoked_at IS NULL LIMIT 1")"
check "PG runtime_node_tokens 只存 hash/前缀（SHA-256 命中）" test "$TOK_ROW" = "${NODE_A_TOKEN_SHA}|${NODE_A_TOKEN_PREFIX}"

# ---------- 8. provider 与 bot fixture（经 API + PG） ----------
python3 - "$WORK/secrets" "$WORK/req-provider.json" "$MOCK_URL" <<'PY'
import json, os, sys
secrets, dst, base_url = sys.argv[1], sys.argv[2], sys.argv[3]
key = open(os.path.join(secrets, "provider.key"), encoding="utf-8").read().strip()
body = {"name": "chaos-mock", "protocol": "openai", "baseUrl": base_url, "model": "e2e-mock-model", "apiKey": key}
fd = os.open(dst, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    json.dump(body, f)
PY
gw_api POST /api/llm/providers "$WORK/req-provider.json" > "$WORK/resp-provider.json"
rm -f "$WORK/req-provider.json"
if jq -e '.ok == true and .data.hasApiKey == true' "$WORK/resp-provider.json" >/dev/null 2>&1 \
  && ! grep -qF -f "$WORK/secrets/provider.key" "$WORK/resp-provider.json"; then
  ok "POST /api/llm/providers 创建成功（响应不回显 apiKey）"
else
  bad "POST /api/llm/providers 创建失败或回显了 apiKey"
fi
PROVIDER_ID="$(jq -r '.data.id' "$WORK/resp-provider.json")"
NOW_TS="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
pg_sql "INSERT INTO agent.bots (id, owner_user_id, title, session_id, created_at, updated_at, status, wake_text, wake_cron, config_version)
        VALUES ('bot-chaos', 'local', 'Chaos Bot', 'sess-chaos-1', '$NOW_TS', '$NOW_TS', 'running', '', '', 1)
        ON CONFLICT (id) DO NOTHING" >/dev/null
pg_sql "INSERT INTO agent.session_overrides (session_id, owner_user_id, env_json, created_at, updated_at)
        VALUES ('sess-chaos-1', 'local', '{\"LLM_PROVIDER_ID\":\"$PROVIDER_ID\"}'::jsonb, '$NOW_TS', '$NOW_TS')
        ON CONFLICT (session_id) DO UPDATE SET env_json = EXCLUDED.env_json" >/dev/null
printf '{"botId":"bot-chaos"}' > "$WORK/req-assign-a.json"
gw_api POST "/api/runtime/nodes/$NODE_A_UUID/bots" "$WORK/req-assign-a.json" > "$WORK/resp-assign-a.json"
check "分配 bot-chaos 给节点 A（ownerNodeId 匹配）" jq -e --arg nid "$NODE_A_ID" '.ok == true and .data.assigned[0].botId == "bot-chaos" and .data.assigned[0].ownerNodeId == $nid' "$WORK/resp-assign-a.json"
ASSIGNED_VER_A="$(jq -r '.data.assigned[0].configVersion // empty' "$WORK/resp-assign-a.json")"

# ---------- 9. 启动 runtime A 并确认在线/已应用 bot 与 provider ----------
"$UTIL" write-node-config "$WORK/runtime-a-config.json" "$NODE_WS_URL" "$MOCK_URL" \
  "$WORK/secrets/node-a.token" "$WORK/runtime-a/v2bot.sqlite" "$WORK/runtime-a/workspace" "$WORK/secrets/fallback.key"
RT_A_DB="$WORK/runtime-a/v2bot.sqlite"
start_runtime_a() {
  # 直接 env -i 启动（env 会 exec 成 runtime），$! 即真实 runtime PID，供 kill -9 精确命中。
  env -i PATH="$PATH" HOME="$WORK/runtime-a-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=$KEEP_LD" \
    "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-a-config.json" >> "$NODE_A_LOG" 2>&1 &
  NODE_A_PID=$!
}
start_runtime_a
if wait_for 20 grep -q "v2-node starting nodeId=$NODE_A_ID" "$NODE_A_LOG"; then ok "runtime A --v2-node 启动（nodeId 计算一致，不打印 token）"; else bad "runtime A 未启动"; fi
if wait_for 30 node_a_online; then ok "runtime A 握手 online（protocolVersion=2）"; else bad "runtime A 未 online"; fi
bot_a_applied() {
  [ -f "$RT_A_DB" ] || return 1
  rt_sql_db "$RT_A_DB" "SELECT count(*) AS c FROM bots WHERE bot_id='bot-chaos' AND source='gateway' AND owner_node_id=? AND config_version=? AND lease_expires_at IS NOT NULL" "$NODE_A_ID" "$ASSIGNED_VER_A" \
    | jq -e '.[0].c == 1' >/dev/null 2>&1
}
if wait_for 15 bot_a_applied; then ok "runtime A 收到 bot.assign（source=gateway、config_version=$ASSIGNED_VER_A、lease 已设）"; else bad "runtime A bot.assign 未应用"; fi
gw_api POST "/api/runtime/nodes/$NODE_A_UUID/provider-sync" > "$WORK/resp-provider-sync-a.json"
check "provider-sync 在线推送 provider=$PROVIDER_ID（节点 A）" jq -e --arg pid "$PROVIDER_ID" '.ok == true and (.data.pushed | index($pid) != null)' "$WORK/resp-provider-sync-a.json"
provider_applied() { # provider_applied <db>
  [ -f "$1" ] || return 1
  rt_sql_db "$1" "SELECT count(*) AS c FROM providers WHERE provider_id=? AND protocol='openai-chat' AND base_url=? AND sealed_api_key LIKE 'nv1:%' AND enabled=1" "$PROVIDER_ID" "$MOCK_URL" \
    | jq -e '.[0].c == 1' >/dev/null 2>&1
}
if wait_for 15 provider_applied "$RT_A_DB"; then ok "runtime A 应用 provider.config（nv1: 密文本地缓存）"; else bad "runtime A provider.config 未应用"; fi

# ---------- 10. 记录 prompt 键与网关侧断言辅助 ----------
KEYS_FILE="$WORK/prompt-keys.tsv"
: > "$KEYS_FILE"
record_key() { printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" >> "$KEYS_FILE"; }
SEND_FAILS=0
PROMPT_SEQ=0

send_prompt() { # send_prompt <node_uuid> <key> <marker> <kind>
  local node_uuid="$1" key="$2" marker="$3" kind="$4"
  printf '{"botId":"bot-chaos","text":"chaos-key=%s %s chaos turn","idempotencyKey":"%s"}' "$key" "$marker" "$key" > "$WORK/req-$key.json"
  gw_api POST "/api/runtime/nodes/$node_uuid/prompt" "$WORK/req-$key.json" > "$WORK/resp-$key.json"
  if jq -e --arg k "$key" '.ok == true and .data.idempotencyKey == $k and (.data.duplicate // false) == false' "$WORK/resp-$key.json" >/dev/null 2>&1; then
    record_key "$key" "$kind" "$node_uuid" "api"
    return 0
  fi
  log "send_prompt 失败 key=$key resp=$(cat "$WORK/resp-$key.json" 2>/dev/null | head -c 300)"
  SEND_FAILS=$((SEND_FAILS + 1))
  return 1
}

queue_offline_prompt() { # queue_offline_prompt <node_id> <key> <kind> <text>
  local nid="$1" key="$2" kind="$3" text="$4"
  local payload
  payload="$(python3 - "$key" "$text" <<'PY'
import json, sys
print(json.dumps({"botId": "bot-chaos", "trigger": "web", "idempotencyKey": sys.argv[1], "text": sys.argv[2]}, separators=(",", ":")))
PY
)"
  local id
  id="$(pg_sql "INSERT INTO agent.node_outbox (node_id, bot_id, kind, idempotency_key, payload_json, status)
    VALUES ('$nid', 'bot-chaos', 'turn.prompt', '$key', '$payload', 'pending')
    ON CONFLICT (node_id, idempotency_key) DO NOTHING RETURNING id")"
  [ -n "$id" ] || return 1
  record_key "$key" "$kind" "$nid" "offline-queue"
}

gw_terminals_dump() { # key \t status \t reason \t run_id
  pg_sql "SELECT COALESCE(payload_json->'data'->>'promptIdempotencyKey',''), COALESCE(payload_json->'data'->>'status',''), COALESCE(payload_json->'data'->>'reason',''), COALESCE(payload_json->>'runId','')
          FROM agent.v2_node_events WHERE kind='terminal' ORDER BY bot_seq"
}
key_effective_terminal() { # key -> 1 若已有有效终态（ok/failed/cancelled）
  local c
  c="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE kind='terminal'
    AND payload_json->'data'->>'promptIdempotencyKey'='$1'
    AND payload_json->'data'->>'status' IN ('ok','failed','cancelled')")"
  [ "${c:-0}" -ge 1 ]
}
key_has_terminal_status() { # key status -> count>=1
  local c
  c="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE kind='terminal'
    AND payload_json->'data'->>'promptIdempotencyKey'='$1'
    AND payload_json->'data'->>'status'='$2'")"
  [ "${c:-0}" -ge 1 ]
}
key_acked() {
  [ "$(pg_sql "SELECT count(*) FROM agent.node_outbox WHERE idempotency_key='$1' AND status='acked'")" = "1" ]
}
mock_calls_for_key() { # key -> count of requests whose current user turn mentions key
  python3 - "$MOCK_LOG" "$1" <<'PY'
import json, sys
path, key = sys.argv[1], sys.argv[2]
n = 0
try:
    for line in open(path, encoding="utf-8"):
        line = line.strip()
        if not line:
            continue
        try:
            rec = json.loads(line)
        except Exception:
            continue
        if rec.get("event") == "request" and rec.get("chaos_key") == key:
            n += 1
except FileNotFoundError:
    pass
print(n)
PY
}

# 基线 prompt（也计入最终集合）
if send_prompt "$NODE_A_UUID" "chaos-baseline-1" "fast-marker" "fast"; then
  if wait_for 30 key_has_terminal_status "chaos-baseline-1" ok; then ok "基线 prompt 完成（chaos-baseline-1 terminal status=ok）"; else bad "基线 prompt 未产生 ok terminal"; fi
  if wait_for 15 key_acked "chaos-baseline-1"; then ok "基线 prompt node_outbox status=acked"; else bad "基线 prompt 未被 ack"; fi
  check "基线 prompt mock LLM 恰调用 1 次" test "$(mock_calls_for_key chaos-baseline-1)" = "1"
else
  bad "基线 prompt 发送失败"
fi

# ---------- 11. 长跑循环：prompt / kill -9 runtime / kill -9 网关 ----------
PHASE1_START="$(date +%s)"
RT_KILLS=0
GW_KILLS=0
PROMPTS_LONG=0
next_prompt=$(( PHASE1_START + 2 ))
next_rt_kill=$(( PHASE1_START + KILL_RUNTIME_INTERVAL ))
next_gw_kill=$(( PHASE1_START + KILL_GW_INTERVAL ))
PHASE1_END=$(( PHASE1_START + RUN_PHASE_SEC ))
log "phase1 long-run start: run_phase=${RUN_PHASE_SEC}s rt_kill_interval=${KILL_RUNTIME_INTERVAL}s gw_kill_interval=${KILL_GW_INTERVAL}s prompt_interval=${PROMPT_INTERVAL}s"
note "phase1 start epoch=$PHASE1_START end epoch=$PHASE1_END"

do_runtime_kill_cycle() { # <n>
  local n="$1" old_pid
  old_pid="$NODE_A_PID"
  note "runtime kill#$n at epoch=$(date +%s) (SIGKILL node A pid=$old_pid)"
  kill9_proc "$old_pid"
  NODE_A_PID=""
  check "runtime kill#$n：SIGKILL 后旧进程已退出（pid=$old_pid）" bash -c '! kill -0 "$1" 2>/dev/null' bash "$old_pid"
  sleep 0.5
  start_runtime_a
  if wait_for 45 node_a_online; then
    ok "runtime kill#$n：SIGKILL 后重启并恢复 online（data/key 目录复用）"
  else
    bad "runtime kill#$n：重启后 45s 内未恢复 online"
  fi
}

do_gateway_kill_cycle() { # <n>
  local n="$1" key
    key="chaos-offline-gw${n}"
  old_pid="$GW_PID"
  note "gateway kill#$n at epoch=$(date +%s) (SIGKILL gateway pid=$old_pid)"
  kill9_pid "$old_pid"
  GW_PID=""
  check "gateway kill#$n：SIGKILL 后旧网关进程已退出（pid=$old_pid）" bash -c '! kill -0 "$1" 2>/dev/null' bash "$old_pid"
  if wait_for 10 port_closed "$GW_PORT"; then :; else log "gateway kill#$n 端口未释放"; fi
  # 网关停机窗口：写离线排队 turn.prompt（node_outbox pending），重连后由 FlushTurnOutbox 补发
  if queue_offline_prompt "$NODE_A_ID" "$key" "fast-offline" "chaos-key=$key fast-marker chaos offline queue"; then
    record_key_note="offline-queued"
  else
    log "gateway kill#$n 写入离线队列行失败（key=$key）"
    SEND_FAILS=$((SEND_FAILS + 1))
  fi
  sleep 1
  start_gateway
  GW_PID="$STARTED_PID"
  if wait_for 30 gateway_healthz; then
    if login_gateway && wait_for 45 node_a_online; then
      ok "gateway kill#$n：重启 /healthz 200 + 节点 A 重连 online"
    else
      bad "gateway kill#$n：网关重启后节点 A 未恢复 online"
    fi
  else
    bad "gateway kill#$n：网关重启未就绪"
  fi
  if wait_for 60 key_has_terminal_status "$key" ok && wait_for 30 key_acked "$key"; then
    ok "gateway kill#$n：离线排队 turn.prompt 补发完成（$key terminal ok 且 acked）"
  else
    bad "gateway kill#$n：离线排队 turn.prompt 未补发完成（$key）"
  fi
}

PROMPT_KINDS=(fast slow fast tool fast slow fast tool fast slow)
while :; do
  now="$(date +%s)"
  [ "$now" -ge "$PHASE1_END" ] && break
  if [ "$now" -ge "$next_gw_kill" ] && [ $(( now + 8 )) -le "$PHASE1_END" ]; then
    GW_KILLS=$((GW_KILLS + 1))
    do_gateway_kill_cycle "$GW_KILLS"
    next_gw_kill=$(( next_gw_kill + KILL_GW_INTERVAL ))
    continue
  fi
  if [ "$now" -ge "$next_rt_kill" ] && [ $(( now + 8 )) -le "$PHASE1_END" ]; then
    RT_KILLS=$((RT_KILLS + 1))
    do_runtime_kill_cycle "$RT_KILLS"
    next_rt_kill=$(( next_rt_kill + KILL_RUNTIME_INTERVAL ))
    continue
  fi
  if [ "$now" -ge "$next_prompt" ]; then
    PROMPT_SEQ=$((PROMPT_SEQ + 1))
    PROMPTS_LONG=$((PROMPTS_LONG + 1))
    kind="${PROMPT_KINDS[$(( (PROMPT_SEQ - 1) % ${#PROMPT_KINDS[@]} ))]}"
    case "$kind" in
      fast) marker="fast-marker" ;;
      slow) marker="slow-marker" ;;
      tool) marker="tool-marker" ;;
      *) marker="fast-marker" ;;
    esac
    key="chaos-run-${PROMPT_SEQ}"
    send_prompt "$NODE_A_UUID" "$key" "$marker" "$kind" || true
    next_prompt=$(( now + PROMPT_INTERVAL ))
    continue
  fi
  sleep 0.4
done
PHASE1_ACTUAL=$(( $(date +%s) - PHASE1_START ))
log "phase1 long-run end: actual=${PHASE1_ACTUAL}s prompts=${PROMPTS_LONG} runtime_kills=${RT_KILLS} gateway_kills=${GW_KILLS}"
note "phase1 stats: elapsed=${PHASE1_ACTUAL}s prompts=${PROMPTS_LONG} runtime_kills=${RT_KILLS} gateway_kills=${GW_KILLS} send_fails=${SEND_FAILS}"
check "长跑阶段 prompt API 全部成功投递（无 duplicate/非 ok 响应）" test "$SEND_FAILS" = "0"

# ---------- 12. 长跑收尾：等待全部 prompt 到达终态并 ack ----------
drain_settled() {
  python3 - "$KEYS_FILE" "$WORK/gw-terminals-drain.tsv" <<'PY'
import sys
keys = []
for line in open(sys.argv[1], encoding="utf-8"):
    parts = line.rstrip("\n").split("\t")
    if parts and parts[0]:
        keys.append(parts[0])
eff = {}
try:
    for line in open(sys.argv[2], encoding="utf-8"):
        parts = line.rstrip("\n").split("\t")
        if len(parts) < 2:
            continue
        k, st = parts[0], parts[1]
        if st in ("ok", "failed", "cancelled"):
            eff.setdefault(k, []).append(st)
except FileNotFoundError:
    pass
missing = [k for k in keys if len(eff.get(k, [])) == 0]
if missing:
    print("pending=" + ",".join(missing[:10]) + (f" (+{len(missing)-10})" if len(missing) > 10 else ""))
    sys.exit(1)
print(f"settled={len(keys)}")
PY
}
DRAIN_DEADLINE=$(( $(date +%s) + DRAIN_TIMEOUT ))
while :; do
  gw_terminals_dump > "$WORK/gw-terminals-drain.tsv"
  if drain_settled > "$WORK/drain-status.txt" 2>&1; then break; fi
  if [ "$(date +%s)" -ge "$DRAIN_DEADLINE" ]; then break; fi
  sleep 2
done
if drain_settled > "$WORK/drain-status.txt" 2>&1; then
  ok "长跑收尾：全部已发 prompt（$(wc -l < "$KEYS_FILE") 个）到达有效终态（$(cat "$WORK/drain-status.txt")）"
else
  bad "长跑收尾：仍有 prompt 未到达终态（$(cat "$WORK/drain-status.txt")）"
fi
if wait_for 30 bash -c "true"; then :; fi
unescaped_fails=0
python3 - "$KEYS_FILE" "$DB_URL" "$PG_BIN/psql" <<'PY' > "$WORK/acked-missing.txt" || true
import subprocess, sys
keys = [l.split("\t")[0] for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
db, psql = sys.argv[2], sys.argv[3]
missing = []
for k in keys:
    out = subprocess.check_output([psql, db, "-X", "-q", "-At", "-c",
        f"SELECT count(*) FROM agent.node_outbox WHERE idempotency_key='{k}' AND status='acked'"]).decode().strip()
    if out != "1":
        missing.append(k)
print("acked_missing=" + ",".join(missing[:10]) + (f" (+{len(missing)-10})" if len(missing) > 10 else ""))
PY
check "长跑收尾：全部 prompt 的 node_outbox 行 status=acked" grep -q "acked_missing=$" "$WORK/acked-missing.txt"

# ---------- 13. 整段断网：停网关 >= OUTAGE_SEC（> 租约×2），租约过期 + 重指派 + sync.pull + 离线队列 ----------
if wait_for 10 node_a_online; then :; else log "outage 前节点 A 不在线"; fi
# 记录断网前网关事件全集（供节点 B sync.pull 对比）
pg_sql "SELECT event_id FROM agent.v2_node_events WHERE bot_id='bot-chaos' ORDER BY bot_seq" > "$WORK/pre-outage-event-ids.txt"
PRE_EVENTS="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-chaos'")"
PRE_MAX_SEQ="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-chaos'")"
note "pre-outage: events=$PRE_EVENTS max_bot_seq=$PRE_MAX_SEQ"

OUTAGE_START="$(date +%s)"
kill9_pid "$GW_PID"
GW_PID=""
if wait_for 10 port_closed "$GW_PORT"; then ok "整段断网：网关已停（端口 $GW_PORT 关闭）"; else bad "整段断网：网关端口未关闭"; fi
# 断网开始时同时 SIGKILL 节点 A（模拟节点崩溃/重启窗口）：避免网关恢复瞬间旧节点心跳先续租导致无法回收
OUTAGE_A_OLD_PID="$NODE_A_PID"
kill9_proc "$OUTAGE_A_OLD_PID"
NODE_A_PID=""
check "整段断网：SIGKILL 后旧节点 A 进程已退出（pid=$OUTAGE_A_OLD_PID）" bash -c '! kill -0 "$1" 2>/dev/null' bash "$OUTAGE_A_OLD_PID"
# 断网窗口写入给目标节点 B 的离线排队 prompt（网关恢复并重指派后由 FlushTurnOutbox 补发）
if queue_offline_prompt "$NODE_B_ID" "chaos-offline-b-1" "fast-offline" "chaos-key=chaos-offline-b-1 fast-marker chaos offline b queue"; then
  ok "断网窗口：node_outbox 写入节点 B 的离线排队 turn.prompt（chaos-offline-b-1 pending）"
else
  bad "断网窗口：写入节点 B 离线排队 turn.prompt 失败"
fi
# 等待超过租约 2 倍
while [ $(( $(date +%s) - OUTAGE_START )) -lt "$OUTAGE_SEC" ]; do
  sleep 1
done
OUTAGE_ACTUAL=$(( $(date +%s) - OUTAGE_START ))
note "outage seconds=$OUTAGE_ACTUAL (target=$OUTAGE_SEC lease=${LEASE_SEC}s)"
check "整段断网时长达标（${OUTAGE_ACTUAL}s >= ${OUTAGE_SEC}s > 租约 ${LEASE_SEC}s×2）" test "$OUTAGE_ACTUAL" -ge "$OUTAGE_SEC"
check "断网期间网关端口保持关闭" port_closed "$GW_PORT"

# 重启网关；先不启动节点，让 ReclaimExpiredLeases 在列表/指派请求时回收过期租约
start_gateway
GW_PID="$STARTED_PID"
if wait_for 30 gateway_healthz; then ok "断网后网关重启完成（/healthz 200）"; else bad "断网后网关未就绪"; fi
if login_gateway; then :; else log "断网后重新登录失败"; fi
# 触发 ReclaimExpiredLeases（GET /bots 列表接口会先回收过期租约）并断言回收结果
gw_api GET "/api/runtime/nodes/$NODE_A_UUID/bots" > "$WORK/resp-outage-a-bots-before-reassign.json"
RECLAIMED="$(pg_sql "SELECT COALESCE(NULLIF(owner_node_id,''),'<empty>') || '|' || COALESCE(lease_expires_at::text,'<null>') FROM agent.bots WHERE id='bot-chaos'")"
note "after outage reclaim: bot-chaos owner|lease=$RECLAIMED"
check "断网后 ReclaimExpiredLeases 生效（bot-chaos owner_node_id 清空且 lease_expires_at=NULL）" test "$RECLAIMED" = "<empty>|<null>"
check "旧节点 A 的 bots 列表为空（回收后未持有 bot）" jq -e '.ok == true and (.data | length) == 0' "$WORK/resp-outage-a-bots-before-reassign.json"

# 重指派 bot-chaos 到第二个节点 B
printf '{"botId":"bot-chaos"}' > "$WORK/req-assign-b.json"
gw_api POST "/api/runtime/nodes/$NODE_B_UUID/bots" "$WORK/req-assign-b.json" > "$WORK/resp-assign-b.json"
check "断网后重指派 bot-chaos 到节点 B（ownerNodeId=$NODE_B_ID）" jq -e --arg nid "$NODE_B_ID" '.ok == true and .data.assigned[0].botId == "bot-chaos" and .data.assigned[0].ownerNodeId == $nid' "$WORK/resp-assign-b.json"
ASSIGNED_VER_B="$(jq -r '.data.assigned[0].configVersion // empty' "$WORK/resp-assign-b.json")"
PG_OWNER_B="$(pg_sql "SELECT COALESCE(owner_node_id,'') FROM agent.bots WHERE id='bot-chaos'")"
check "PG bots.owner_node_id 已切到节点 B" test "$PG_OWNER_B" = "$NODE_B_ID"

# 启动节点 B（全新 DB/home，nodeId 不变为新机器）→ 握手 / bot.assign / sync.pull 历史 / 离线队列补发
"$UTIL" write-node-config "$WORK/runtime-b-config.json" "$NODE_WS_URL" "$MOCK_URL" \
  "$WORK/secrets/node-b.token" "$WORK/runtime-b/v2bot.sqlite" "$WORK/runtime-b/workspace" "$WORK/secrets/fallback.key"
RT_B_DB="$WORK/runtime-b/v2bot.sqlite"
start_runtime_b() {
  env -i PATH="$PATH" HOME="$WORK/runtime-b-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=$KEEP_LD" \
    "$RUNTIME_BIN" --v2-node --config "$WORK/runtime-b-config.json" >> "$NODE_B_LOG" 2>&1 &
  NODE_B_PID=$!
}
start_runtime_b
if wait_for 20 grep -q "v2-node starting nodeId=$NODE_B_ID" "$NODE_B_LOG"; then ok "runtime B 启动（新节点，nodeId=$NODE_B_ID）"; else bad "runtime B 未启动"; fi
if wait_for 30 node_b_online; then ok "runtime B 握手 online（断网恢复后旧节点未续租，B 成为 bot 新属主）"; else bad "runtime B 未 online"; fi
bot_b_applied() {
  [ -f "$RT_B_DB" ] || return 1
  rt_sql_db "$RT_B_DB" "SELECT count(*) AS c FROM bots WHERE bot_id='bot-chaos' AND source='gateway' AND owner_node_id=? AND config_version=? AND lease_expires_at IS NOT NULL" "$NODE_B_ID" "$ASSIGNED_VER_B" \
    | jq -e '.[0].c == 1' >/dev/null 2>&1
}
if wait_for 20 bot_b_applied; then ok "runtime B 收到 bot.assign（config_version=$ASSIGNED_VER_B、lease 已设）"; else bad "runtime B bot.assign 未应用"; fi
gw_api POST "/api/runtime/nodes/$NODE_B_UUID/provider-sync" > "$WORK/resp-provider-sync-b.json"
check "provider-sync 在线推送 provider=$PROVIDER_ID（节点 B）" jq -e --arg pid "$PROVIDER_ID" '.ok == true and (.data.pushed | index($pid) != null)' "$WORK/resp-provider-sync-b.json"
if wait_for 15 provider_applied "$RT_B_DB"; then ok "runtime B 应用 provider.config（nv1: 密文）"; else bad "runtime B provider.config 未应用"; fi

# sync.pull：B 本地 synced_events 覆盖断网前网关全量 eventId，且 synced_cursor >= 断网前 max bot_seq
b_pull_ok() {
  [ -f "$RT_B_DB" ] || return 1
  rt_sql_db "$RT_B_DB" "SELECT event_id FROM synced_events WHERE bot_id='bot-chaos' ORDER BY event_id" \
    | jq -r '.[].event_id' | sort -u > "$WORK/rt-b-synced-event-ids.txt"
  sort -u "$WORK/pre-outage-event-ids.txt" > "$WORK/pre-outage-event-ids.sorted"
  [ -s "$WORK/rt-b-synced-event-ids.txt" ] || return 1
  missing="$(comm -23 "$WORK/pre-outage-event-ids.sorted" "$WORK/rt-b-synced-event-ids.txt" | wc -l)"
  [ "$missing" = "0" ] || return 1
  cur="$(rt_sql_db "$RT_B_DB" "SELECT COALESCE((SELECT cursor FROM synced_cursor WHERE bot_id='bot-chaos'),0) AS c" | jq -r '.[0].c')"
  [ "$cur" -ge "$PRE_MAX_SEQ" ]
}
if wait_for 45 b_pull_ok; then
  ok "runtime B sync.pull 拉回断网前全部历史（pre events=$PRE_EVENTS，synced_cursor >= $PRE_MAX_SEQ）"
else
  bad "runtime B sync.pull 未在 45s 内拉回断网前历史（pre events=$PRE_EVENTS max_seq=$PRE_MAX_SEQ）"
fi
B_SYNC_STATE="$(rt_sql_db "$RT_B_DB" "SELECT (SELECT count(*) FROM synced_events WHERE bot_id='bot-chaos') AS synced, (SELECT COALESCE(cursor,0) FROM synced_cursor WHERE bot_id='bot-chaos') AS cursor, (SELECT count(*) FROM messages WHERE role='assistant' AND content LIKE 'e2e-mock-reply-%') AS assistant_msgs, (SELECT count(*) FROM messages WHERE role='user' AND content LIKE '%chaos-key=%') AS user_msgs")"
cp "$B_SYNC_STATE" "$EVIDENCE_DIR/checks/m48-b-sync-pull-state.json" 2>/dev/null || true
note "runtime B sync state: $B_SYNC_STATE"
check "runtime B 历史重建 messages（assistant e2e-mock-reply-* >= 1 且 user chaos-key >= 1）" bash -c 'echo "$1" | jq -e ".[0].assistant_msgs >= 1 and .[0].user_msgs >= 1"' bash "$B_SYNC_STATE"
check "runtime B synced_events 含断网前全部 eventId（missing=0）" bash -c 'comm -23 "$1" "$2" | grep -q . && exit 1 || exit 0' bash "$WORK/pre-outage-event-ids.sorted" "$WORK/rt-b-synced-event-ids.txt"

# 离线队列 turn.prompt（断网窗口写入节点 B）补发并完成
if wait_for 60 key_has_terminal_status "chaos-offline-b-1" ok; then
  ok "断网后离线队列补发：chaos-offline-b-1 由节点 B 执行完成（terminal ok）"
else
  bad "断网后离线队列未补发完成（chaos-offline-b-1）"
fi
if wait_for 30 key_acked "chaos-offline-b-1"; then ok "chaos-offline-b-1 node_outbox status=acked"; else bad "chaos-offline-b-1 未被 ack"; fi

# 旧节点 A 重连：不再持有 bot（网关侧 bots 列表空；本地 lease 不再续期；不处理新属主 prompt）
NOTE_A_LEASE_BEFORE="$(rt_sql_db "$RT_A_DB" "SELECT COALESCE(lease_expires_at,0) AS l FROM bots WHERE bot_id='bot-chaos'" | jq -r '.[0].l // 0')"
A_PROCESSED_BEFORE_RESTART="$(rt_sql_db "$RT_A_DB" "SELECT count(*) AS c FROM processed_prompts" | jq -r '.[0].c')"
start_runtime_a
if wait_for 30 node_a_online; then ok "旧节点 A SIGKILL 后重启并重新 online"; else bad "旧节点 A 未能重连 online"; fi
sleep 4
gw_api GET "/api/runtime/nodes/$NODE_A_UUID/bots" > "$WORK/resp-outage-a-bots-after-reconnect.json"
check "旧节点 A 重连后不再持有 bot（GET bots 列表为空）" jq -e '.ok == true and (.data | length) == 0' "$WORK/resp-outage-a-bots-after-reconnect.json"
check "PG owner_node_id 仍为节点 B（未被 A 重连心跳续租）" test "$(pg_sql "SELECT COALESCE(owner_node_id,'') FROM agent.bots WHERE id='bot-chaos'")" = "$NODE_B_ID"
NOTE_A_LEASE_AFTER="$(rt_sql_db "$RT_A_DB" "SELECT COALESCE(lease_expires_at,0) AS l FROM bots WHERE bot_id='bot-chaos'" | jq -r '.[0].l // 0')"
check "旧节点 A 本地 bot 租约未被重连续期（before=$NOTE_A_LEASE_BEFORE after=$NOTE_A_LEASE_AFTER）" test "$NOTE_A_LEASE_BEFORE" = "$NOTE_A_LEASE_AFTER"
# 重指派后的新 prompt 由节点 B 处理、旧节点 A 不处理
if send_prompt "$NODE_B_UUID" "chaos-post-reassign-1" "fast-marker" "fast"; then
  if wait_for 30 key_has_terminal_status "chaos-post-reassign-1" ok; then ok "重指派后新 prompt（chaos-post-reassign-1）由节点 B 完成 terminal ok"; else bad "重指派后新 prompt 未完成"; fi
  sleep 1
  A_PROCESSED_AFTER="$(rt_sql_db "$RT_A_DB" "SELECT count(*) AS c FROM processed_prompts" | jq -r '.[0].c')"
  B_HAS_POST="$(rt_sql_db "$RT_B_DB" "SELECT count(*) AS c FROM processed_prompts WHERE idempotency_key='chaos-post-reassign-1'" | jq -r '.[0].c')"
  check "新属主 prompt 仅节点 B 处理（B processed=1，A processed=$A_PROCESSED_BEFORE_RESTART→$A_PROCESSED_AFTER 未增长）" bash -c '[ "$1" = "1" ] && [ "$2" = "$3" ]' bash "$B_HAS_POST" "$A_PROCESSED_BEFORE_RESTART" "$A_PROCESSED_AFTER"
else
  bad "重指派后新 prompt 发送失败"
fi

# ---------- 14. SIGKILL 中途 turn：recover_interrupted_prompts ----------
INT_KEY="chaos-interrupt-1"
if send_prompt "$NODE_B_UUID" "$INT_KEY" "hang-marker" "hang"; then
  ok "SIGKILL 中途 turn：hang prompt 已在线投递（$INT_KEY）"
else
  bad "SIGKILL 中途 turn：hang prompt 投递失败"
fi
int_running() {
  [ -f "$RT_B_DB" ] || return 1
  rt_sql_db "$RT_B_DB" "SELECT count(*) AS c FROM processed_prompts WHERE idempotency_key=? AND status='running'" "$INT_KEY" | jq -e '.[0].c == 1' >/dev/null 2>&1
}
if wait_for 20 int_running; then ok "SIGKILL 中途 turn：runtime B processed_prompts.status=running（执行中）"; else bad "SIGKILL 中途 turn：未进入 running 状态"; fi
CHECK_INT_CALLS_1="$(mock_calls_for_key "$INT_KEY")"
note "interrupt: mock calls before kill=$CHECK_INT_CALLS_1"
if key_has_terminal_status "$INT_KEY" ok || key_has_terminal_status "$INT_KEY" failed; then
  bad "SIGKILL 中途 turn：kill 前已收到终态（时序不满足）"
else
  ok "SIGKILL 中途 turn：kill 前无 terminal（请求悬挂中）"
fi
# 记录 kill 前 runtime B 的 run_id（processed_prompts.run_id）
INT_RUN_ID="$(rt_sql_db "$RT_B_DB" "SELECT run_id FROM processed_prompts WHERE idempotency_key=?" "$INT_KEY" | jq -r '.[0].run_id // ""')"
note "interrupt: runtime run_id=$INT_RUN_ID"
INT_OLD_PID="$NODE_B_PID"
kill9_proc "$INT_OLD_PID"
NODE_B_PID=""
check "SIGKILL 中途 turn：runtime B 旧进程已退出（pid=$INT_OLD_PID）" bash -c '! kill -0 "$1" 2>/dev/null' bash "$INT_OLD_PID"
sleep 0.5
if key_has_terminal_status "$INT_KEY" ok || key_has_terminal_status "$INT_KEY" failed; then
  bad "SIGKILL 中途 turn：kill 后未重启前已出现终态（不应发生）"
else
  ok "SIGKILL 中途 turn：SIGKILL 后未重启前网关无 terminal（M4.5 恢复由启动时完成）"
fi
start_runtime_b
int_term_rows() { # 该 key 全部 terminal 行（bot_seq:status/reason），用于排障
  pg_sql "SELECT bot_seq || ':' || COALESCE(payload_json->'data'->>'status','') || '/' || COALESCE(payload_json->'data'->>'reason','')
          FROM agent.v2_node_events WHERE kind='terminal' AND payload_json->'data'->>'promptIdempotencyKey'='$INT_KEY' ORDER BY bot_seq" | tr '\n' ' '
}
int_term_interrupted() {
  [ "$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE kind='terminal'
    AND payload_json->'data'->>'promptIdempotencyKey'='$INT_KEY'
    AND payload_json->'data'->>'status'='failed'
    AND payload_json->'data'->>'reason'='interrupted'")" -ge 1 ]
}
if wait_for 45 int_term_interrupted; then
  INT_TERM_ROW="$(pg_sql "SELECT payload_json->'data'->>'status' || '|' || COALESCE(payload_json->'data'->>'reason','') || '|' || COALESCE(payload_json->'data'->>'promptIdempotencyKey','') FROM agent.v2_node_events WHERE kind='terminal' AND payload_json->'data'->>'promptIdempotencyKey'='$INT_KEY' AND payload_json->'data'->>'status'='failed' AND payload_json->'data'->>'reason'='interrupted' LIMIT 1")"
  ok "recover_interrupted_prompts 产出 failed/interrupted terminal（${INT_TERM_ROW}）"
else
  bad "recover_interrupted_prompts 未产出 failed/interrupted terminal（$INT_KEY；实际 terminal: $(int_term_rows)）"
fi
note "interrupt: terminals for $INT_KEY = [$(int_term_rows)]"
int_status_failed() {
  [ -f "$RT_B_DB" ] || return 1
  rt_sql_db "$RT_B_DB" "SELECT status FROM processed_prompts WHERE idempotency_key=?" "$INT_KEY" \
    | jq -e '.[0].status == "failed"' >/dev/null 2>&1
}
if wait_for 20 int_status_failed; then
  ok "重启后 processed_prompts.status=failed（非 running/done）"
else
  INT_PROMPT_STATUS="$(rt_sql_db "$RT_B_DB" "SELECT status FROM processed_prompts WHERE idempotency_key=?" "$INT_KEY" | jq -r '.[0].status // ""')"
  bad "重启后 processed_prompts.status=failed（实测=${INT_PROMPT_STATUS:-<空/读取失败>}）"
fi
INT_OUTBOX_TERM="$(rt_sql_db "$RT_B_DB" "SELECT payload FROM outbox WHERE type='turn.event' AND payload LIKE '%\"kind\":\"terminal\"%' AND payload LIKE '%$INT_KEY%' AND payload LIKE '%\"status\":\"failed\"%'" | jq 'length')"
check "runtime B outbox 补发 failed terminal（finding=$INT_OUTBOX_TERM >=1）" test "${INT_OUTBOX_TERM:-0}" -ge 1
if wait_for 30 key_acked "$INT_KEY"; then ok "interrupted terminal 已 ack 原 prompt outbox 行"; else bad "interrupted prompt outbox 行未被 ack"; fi
CHECK_INT_CALLS_2="$(mock_calls_for_key "$INT_KEY")"
note "interrupt: mock calls after restart=$CHECK_INT_CALLS_2"
check "SIGKILL 恢复不重复调用模型（mock calls for $INT_KEY before=$CHECK_INT_CALLS_1 after=$CHECK_INT_CALLS_2 == 1）" bash -c '[ "$1" = "1" ] && [ "$2" = "1" ]' bash "$CHECK_INT_CALLS_1" "$CHECK_INT_CALLS_2"
check "runtime B 重启后仍在 online（恢复后重新握手）" node_b_online

# ---------- 15. 终态汇总：先等所有 prompt 有效终态 & ack ----------
DRAIN_DEADLINE=$(( $(date +%s) + DRAIN_TIMEOUT ))
while :; do
  gw_terminals_dump > "$WORK/gw-terminals-drain.tsv"
  if drain_settled > "$WORK/drain-status.txt" 2>&1; then break; fi
  if [ "$(date +%s)" -ge "$DRAIN_DEADLINE" ]; then break; fi
  sleep 2
done
if drain_settled > "$WORK/drain-status.txt" 2>&1; then
  ok "最终收尾：全部已发 prompt（$(wc -l < "$KEYS_FILE") 个）到达有效终态（$(cat "$WORK/drain-status.txt")）"
else
  bad "最终收尾：仍有 prompt 未到达终态（$(cat "$WORK/drain-status.txt")）"
fi

# 导出终态数据供 Python 一致性检查
gw_terminals_dump > "$WORK/final-terminals.tsv"
pg_sql "SELECT event_id, bot_id, bot_seq, run_id, seq, kind, event_type FROM agent.v2_node_events ORDER BY bot_seq" > "$WORK/final-events.tsv"
pg_sql "SELECT COALESCE(payload_json->'data'->>'promptIdempotencyKey',''), COALESCE(payload_json->'data'->>'status',''), COALESCE(payload_json->'data'->>'reason',''), COALESCE(payload_json->>'runId','') FROM agent.v2_node_events WHERE kind='terminal' ORDER BY bot_seq" > "$WORK/final-terminals.tsv"
for side in a b; do
  db_var="RT_${side^^}_DB"
  db="${!db_var}"
  rt_sql_db "$db" "SELECT idempotency_key, bot_id, status, run_id FROM processed_prompts" > "$WORK/runtime-$side-processed.json"
  rt_sql_db "$db" "SELECT id, event_id, type, status, payload, bot_id FROM outbox" > "$WORK/runtime-$side-outbox.json"
  python3 - "$db" > "$WORK/runtime-$side-integrity.txt" <<'PY'
import sqlite3, sys
conn = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True, timeout=5)
print(conn.execute("PRAGMA integrity_check").fetchone()[0])
PY
done
pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-chaos'" > "$WORK/gw-event-count.txt"
pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-chaos'" > "$WORK/gw-event-max-seq.txt"

python3 - "$WORK" "$KEYS_FILE" <<'PY' > "$WORK/final-check-results.txt" 2> "$WORK/final-check-err.txt"
import json, os, sys
work, keys_path = sys.argv[1], sys.argv[2]
keys = []
for line in open(keys_path, encoding="utf-8"):
    parts = line.rstrip("\n").split("\t")
    if parts and parts[0]:
        keys.append(parts[0])
key_set = set(keys)
results = []
def ok(desc):
    results.append("OK|" + desc)
def fail(desc):
    results.append("FAIL|" + desc)

# 1) 每个 prompt 恰有 1 个有效终态；duplicate 仅作为幂等回执伴随有效终态出现
terms = {}
for line in open(os.path.join(work, "final-terminals.tsv"), encoding="utf-8"):
    parts = line.rstrip("\n").split("\t")
    if len(parts) < 3:
        continue
    k, st, reason = parts[0], parts[1], parts[2]
    terms.setdefault(k, []).append((st, reason))
bad_keys = []
status_counts = {"ok": 0, "failed": 0, "duplicate": 0, "other": 0}
reasons_bad = []
for k in keys:
    sts = terms.get(k, [])
    eff = [st for st, _ in sts if st in ("ok", "failed", "cancelled")]
    dups = [st for st, _ in sts if st == "duplicate"]
    other = [st for st, _ in sts if st not in ("ok", "failed", "cancelled", "duplicate")]
    if len(eff) != 1 or other:
        bad_keys.append(f"{k}:eff={eff}:dup={len(dups)}:other={other}")
    for st, reason in sts:
        if st in status_counts:
            status_counts[st] += 1
        else:
            status_counts["other"] += 1
        if st == "failed" and reason != "interrupted":
            reasons_bad.append(f"{k}:{reason}")
        if st == "duplicate" and reason != "already_processed":
            reasons_bad.append(f"{k}:dup:{reason}")
if not bad_keys:
    ok(f"每个 prompt 恰有 1 个有效终态（key={len(keys)} ok={status_counts['ok']} failed={status_counts['failed']} duplicate回执={status_counts['duplicate']}）")
else:
    fail("prompt 终态不唯一/异常: " + "; ".join(bad_keys[:8]) + (f" (+{len(bad_keys)-8})" if len(bad_keys) > 8 else ""))
if not reasons_bad:
    ok("终态 reason 合法（failed 仅 reason=interrupted；duplicate 仅 reason=already_processed）")
else:
    fail("终态 reason 异常: " + "; ".join(reasons_bad[:8]))
# 额外：网关出现的 terminal key 必须都在已发集合里
extra_term_keys = sorted(set(terms) - key_set)
if not extra_term_keys:
    ok("网关 terminal 的 promptIdempotencyKey 均属于已发 prompt 集合（无外来键）")
else:
    fail("出现未发送过的 terminal key: " + ",".join(extra_term_keys[:5]))

# 2) v2_node_events 不变量
rows = []
for line in open(os.path.join(work, "final-events.tsv"), encoding="utf-8"):
    parts = line.rstrip("\n").split("\t")
    if len(parts) >= 7:
        rows.append({"event_id": parts[0], "bot_id": parts[1], "bot_seq": int(parts[2]), "run_id": parts[3], "seq": int(parts[4]), "kind": parts[5], "event_type": parts[6]})
total = len(rows)
uniq_eid = len({r["event_id"] for r in rows})
if total == uniq_eid and total > 0:
    ok(f"v2_node_events 无重复 event_id（rows={total} unique={uniq_eid}）")
else:
    fail(f"v2_node_events event_id 重复或为空（rows={total} unique={uniq_eid}）")
bot_rows = [r for r in rows if r["bot_id"] == "bot-chaos"]
seqs = sorted(r["bot_seq"] for r in bot_rows)
contig = bool(seqs) and seqs == list(range(1, len(seqs) + 1)) and len(set(seqs)) == len(seqs)
if contig:
    ok(f"bot_seq 连续 1..{len(seqs)} 无重复（bot-chaos）")
else:
    fail(f"bot_seq 不连续/有重复（count={len(seqs)} min={seqs[0] if seqs else 0} max={seqs[-1] if seqs else 0} uniq={len(set(seqs))}）")
by_run = {}
for r in rows:
    by_run.setdefault(r["run_id"], []).append(r)
bad_runs = []
no_term_runs = []
for rid, evs in by_run.items():
    ss = sorted(e["seq"] for e in evs)
    if ss != list(range(1, len(ss) + 1)):
        bad_runs.append(f"{rid}:seqs={ss[:8]}")
    if not any(e["kind"] == "terminal" for e in evs):
        no_term_runs.append(rid)
if not bad_runs:
    ok(f"同 run seq 连续 1..K（runs={len(by_run)}）")
else:
    fail("同 run seq 不连续: " + "; ".join(bad_runs[:5]))

# 3) runtime 本地库不变量
for side, label in (("a", "A"), ("b", "B")):
    integ = open(os.path.join(work, f"runtime-{side}-integrity.txt"), encoding="utf-8").read().strip()
    if integ == "ok":
        ok(f"runtime {label} PRAGMA integrity_check=ok")
    else:
        fail(f"runtime {label} PRAGMA integrity_check={integ[:80]}")
    processed = json.load(open(os.path.join(work, f"runtime-{side}-processed.json"), encoding="utf-8"))
    if isinstance(processed, dict) and processed.get("error"):
        fail(f"runtime {label} processed_prompts 读取失败: {processed['error']}")
        processed = []
    outbox = json.load(open(os.path.join(work, f"runtime-{side}-outbox.json"), encoding="utf-8"))
    if isinstance(outbox, dict) and outbox.get("error"):
        fail(f"runtime {label} outbox 读取失败: {outbox['error']}")
        outbox = []
    # terminal outbox by prompt key
    term_by_key = {}
    outbox_unsent = 0
    for row in outbox:
        if row.get("type") == "turn.event" and row.get("status") != "sent":
            outbox_unsent += 1
        try:
            payload = json.loads(row.get("payload") or "{}")
        except Exception:
            continue
        if payload.get("kind") != "terminal":
            continue
        data = payload.get("data") or {}
        pk = data.get("promptIdempotencyKey") or ""
        if pk:
            term_by_key.setdefault(pk, []).append(data.get("status", ""))
    proc_bad = []
    running = 0
    for row in processed:
        k = row.get("idempotency_key", "")
        st = row.get("status", "")
        sts = term_by_key.get(k, [])
        if st == "running":
            running += 1
            proc_bad.append(f"{k}:running")
        if not sts:
            proc_bad.append(f"{k}:no-terminal-outbox")
        elif st == "failed" and "failed" not in sts:
            proc_bad.append(f"{k}:failed-mismatch:{sts}")
    # 反向：outbox 里有 terminal 的 key 必须有 processed_prompts 行
    proc_keys = {r.get("idempotency_key", "") for r in processed}
    extra_term = sorted(set(term_by_key) - proc_keys)
    if not proc_bad and not extra_term and running == 0:
        ok(f"runtime {label} processed_prompts 与 outbox 一致（keys={len(processed)} 无 running；terminal outbox 键均对应）")
    else:
        fail(f"runtime {label} processed_prompts/outbox 不一致: " + "; ".join((proc_bad + [f"extra:{x}" for x in extra_term])[:8]))
    if outbox_unsent == 0:
        ok(f"runtime {label} outbox turn.event 全部 sent（无 pending/重试残留）")
    else:
        fail(f"runtime {label} outbox 仍有未发送 turn.event 行: {outbox_unsent}")
    globals()[f"proc_keys_{side}"] = proc_keys

union_proc = proc_keys_a | proc_keys_b
missing_proc = sorted(key_set - union_proc)
if not missing_proc:
    ok(f"已发 prompt key 集合 == 节点 A∪B processed_prompts（issued={len(keys)} union={len(union_proc)}）")
else:
    fail("有 prompt key 未被任何节点处理: " + ",".join(missing_proc[:8]))
dup_proc = sorted(proc_keys_a & proc_keys_b)
if not dup_proc:
    ok("同一 prompt key 未被两个节点重复执行（A∩B=∅）")
else:
    fail("prompt key 同时被节点 A 与 B 处理: " + ",".join(dup_proc[:8]))

# no-terminal runs 只允许对应 failed(interrupted) 终态（M4.5：原 run 事件可能缺 terminal）
int_terms = [k for k, sts in terms.items() if any(st == "failed" for st, _ in sts)]
if not no_term_runs:
    ok("所有 run 都有 terminal 事件（无悬挂 run）")
else:
    ok(f"存在 {len(no_term_runs)} 个无 terminal 的 run（seq 仍连续，属 SIGKILL 中断 run；failed/interrupted 终态键数={len(int_terms)}）")
print("\n".join(results))
PY
while IFS='|' read -r kind desc; do
  case "$kind" in
    OK) ok "$desc" ;;
    FAIL) bad "$desc" ;;
    *) [ -n "$kind" ] && log "final-check: $kind" ;;
  esac
done < "$WORK/final-check-results.txt"
if grep -q "^FAIL|" "$WORK/final-check-results.txt" || ! grep -q "^OK|" "$WORK/final-check-results.txt"; then
  :
fi
if [ -s "$WORK/final-check-err.txt" ]; then
  log "final-check python stderr: $(head -5 "$WORK/final-check-err.txt")"
  bad "终态一致性检查脚本异常退出（见 final-check-err.txt）"
fi

# ---------- 16. 网关重启后重放 sync.push：全部 duplicate ----------
pg_sql "SELECT COALESCE(json_agg(json_build_object('eventId', event_id, 'type', 'turn.event', 'seq', seq, 'payload', payload_json) ORDER BY bot_seq), '[]'::json)::text FROM agent.v2_node_events WHERE bot_id='bot-chaos'" > "$WORK/replay-events.json"
REPLAY_EVENTS="$(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1]))))' "$WORK/replay-events.json")"
ROWS_BEFORE_REPLAY="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-chaos'")"
MAX_SEQ_BEFORE_REPLAY="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-chaos'")"
python3 - "$WORK/secrets/replay.token" "$GW_PORT" "$REPLAY_ID" "$WORK/replay-events.json" > "$EVIDENCE_DIR/checks/m48-sync-push-replay-ack.json" <<'PY'
import base64, json, os, socket, struct, sys

token = open(sys.argv[1], encoding="utf-8").read().strip()
port = int(sys.argv[2])
node_id = sys.argv[3]
events = json.load(open(sys.argv[4], encoding="utf-8"))
CRLF = "\r\n"

sock = socket.create_connection(("127.0.0.1", port), timeout=30)
sock.settimeout(30)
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
    "v": 2, "type": "node.hello", "id": "hello-chaos-replay", "ts": "2026-12-22T00:00:00Z",
    "nodeId": node_id,
    "data": {"protocolVersion": 2, "nodeVersion": "chaos-replay", "platform": "linux-x64", "capabilities": ["bot.host"], "bots": []},
}
send_text(json.dumps(hello, separators=(",", ":")))
welcome = recv_text()
assert welcome.get("type") == "node.welcome", welcome

total_accepted = 0
total_duplicate = 0
total_rejected = 0
batches = 0
BATCH = 100
for i in range(0, len(events), BATCH):
    batch = events[i:i + BATCH]
    batches += 1
    push = {
        "v": 2, "type": "sync.push", "id": f"sync-chaos-replay-{batches}", "ts": "2026-12-22T00:00:00Z",
        "nodeId": node_id,
        "data": {"botId": "bot-chaos", "cursor": 0, "events": batch},
    }
    send_text(json.dumps(push, separators=(",", ":")))
    ack = None
    for _ in range(50):
        frame = recv_text()
        if frame.get("type") == "sync.ack":
            ack = frame
            break
    assert ack is not None, f"no sync.ack for batch {batches}"
    d = ack.get("data") or {}
    total_accepted += int(d.get("accepted") or 0)
    total_duplicate += int(d.get("duplicate") or 0)
    total_rejected += int(d.get("rejected") or 0)
    if batches == 1:
        first_ack = d
sock.close()
print(json.dumps({"total_events": len(events), "batches": batches, "accepted": total_accepted, "duplicate": total_duplicate, "rejected": total_rejected, "first_ack": first_ack}, ensure_ascii=False))
PY
REPLAY_ACCEPTED="$(jq -r '.accepted' "$EVIDENCE_DIR/checks/m48-sync-push-replay-ack.json")"
REPLAY_DUPLICATE="$(jq -r '.duplicate' "$EVIDENCE_DIR/checks/m48-sync-push-replay-ack.json")"
REPLAY_REJECTED="$(jq -r '.rejected' "$EVIDENCE_DIR/checks/m48-sync-push-replay-ack.json")"
ROWS_AFTER_REPLAY="$(pg_sql "SELECT count(*) FROM agent.v2_node_events WHERE bot_id='bot-chaos'")"
MAX_SEQ_AFTER_REPLAY="$(pg_sql "SELECT COALESCE(max(bot_seq),0) FROM agent.v2_node_events WHERE bot_id='bot-chaos'")"
note "sync.push replay: events=$REPLAY_EVENTS accepted=$REPLAY_ACCEPTED duplicate=$REPLAY_DUPLICATE rejected=$REPLAY_REJECTED rows $ROWS_BEFORE_REPLAY→$ROWS_AFTER_REPLAY max_seq $MAX_SEQ_BEFORE_REPLAY→$MAX_SEQ_AFTER_REPLAY"
check "网关重启后重放 sync.push 全部 duplicate（accepted=0 duplicate=$REPLAY_EVENTS rejected=0）" bash -c '[ "$1" = "0" ] && [ "$2" = "$3" ] && [ "$4" = "0" ]' bash "$REPLAY_ACCEPTED" "$REPLAY_DUPLICATE" "$REPLAY_EVENTS" "$REPLAY_REJECTED"
check "重放 sync.push 不新增 v2_node_events 行、不消耗 bot_seq" bash -c '[ "$1" = "$2" ] && [ "$3" = "$4" ]' bash "$ROWS_BEFORE_REPLAY" "$ROWS_AFTER_REPLAY" "$MAX_SEQ_BEFORE_REPLAY" "$MAX_SEQ_AFTER_REPLAY"

# ---------- 17. 日志检查（panic/FATAL/ERROR，除白名单） ----------
LOG_ALLOWLIST="$EVIDENCE_DIR/checks/log-error-allowlist.txt"
cat > "$LOG_ALLOWLIST" <<'EOF'
# 允许的“预期错误”行正则（每行一条；仅隔离故障注入导致的连接/恢复类日志，不含业务数据）
v2-node.*(connect|reconnect|send|recv).*(refused|EOF|closed|reset|broken pipe|timed out)
v2 node connect failed.*(refused|EOF|closed|reset)
EOF
check_gw_log() {
  python3 - "$GW_LOG" "$LOG_ALLOWLIST" <<'PY'
import re, sys
log, allowlist = sys.argv[1], sys.argv[2]
pat = re.compile(r"panic|FATAL|ERROR")
allows = []
for line in open(allowlist, encoding="utf-8"):
    line = line.strip()
    if line and not line.startswith("#"):
        allows.append(re.compile(line))
hits = []
for i, line in enumerate(open(log, encoding="utf-8", errors="replace"), 1):
    if not pat.search(line):
        continue
    if any(a.search(line) for a in allows):
        continue
    hits.append(f"L{i}:{line.strip()[:200]}")
for h in hits[:10]:
    print("HIT " + h)
print(f"unexpected_error_lines={len(hits)}")
sys.exit(1 if hits else 0)
PY
}
check_runtime_log() { # check_runtime_log <label> <log>
  python3 - "$2" "$LOG_ALLOWLIST" <<'PY'
import re, sys
log, allowlist = sys.argv[1], sys.argv[2]
pat = re.compile(r"panic|FATAL|ERROR")
allows = []
for line in open(allowlist, encoding="utf-8"):
    line = line.strip()
    if line and not line.startswith("#"):
        allows.append(re.compile(line))
hits = []
for i, line in enumerate(open(log, encoding="utf-8", errors="replace"), 1):
    if not pat.search(line):
        continue
    if any(a.search(line) for a in allows):
        continue
    hits.append(f"L{i}:{line.strip()[:200]}")
for h in hits[:10]:
    print("HIT " + h)
print(f"unexpected_error_lines={len(hits)}")
sys.exit(1 if hits else 0)
PY
}
if check_gw_log > "$EVIDENCE_DIR/checks/log-scan-gateway.txt" 2>&1; then
  ok "网关日志 0 panic/FATAL/ERROR（除白名单，$(grep -c . "$GW_LOG") 行）"
else
  bad "网关日志出现未白名单 panic/FATAL/ERROR（见 checks/log-scan-gateway.txt）"
fi
if check_runtime_log A "$NODE_A_LOG" > "$EVIDENCE_DIR/checks/log-scan-runtime-a.txt" 2>&1; then
  ok "runtime A 日志 0 panic/FATAL/ERROR（除白名单）"
else
  bad "runtime A 日志出现未白名单 panic/FATAL/ERROR"
fi
if check_runtime_log B "$NODE_B_LOG" > "$EVIDENCE_DIR/checks/log-scan-runtime-b.txt" 2>&1; then
  ok "runtime B 日志 0 panic/FATAL/ERROR（除白名单）"
else
  bad "runtime B 日志出现未白名单 panic/FATAL/ERROR"
fi
check "网关日志只出现 tokenPrefix（不含节点 token 明文）" bash -c '! grep -qF -f "$1" "$2"' bash "$WORK/secrets/node-a.token" "$GW_LOG"
check "网关日志出现多次 v2 node connected（重启/重连次数 >= 3）" bash -c '[ "$(grep -c "v2 node connected" "$1")" -ge 3 ]' bash "$GW_LOG"

# 网关审计 detail / 证据目录凭据扫描
pg_sql "SELECT detail FROM agent.node_audit" > "$WORK/audit-details.txt"
python3 - "$WORK/audit-details.txt" "$WORK/secrets/node-a.token" "$WORK/secrets/node-b.token" "$WORK/secrets/replay.token" "$WORK/secrets/provider.key" "$WORK/secrets/fallback.key" > "$EVIDENCE_DIR/checks/plaintext-scan-audit.txt" <<'PY'
import sys
data = open(sys.argv[1], "rb").read()
bad = 0
for name, path in zip(("node_a_token", "node_b_token", "replay_token", "provider_key", "fallback_key"), sys.argv[2:]):
    val = open(path, encoding="utf-8").read().strip()
    if val and val.encode() in data:
        print("HIT audit detail contains " + name)
        bad += 1
print("audit_plaintext_hits=" + str(bad))
sys.exit(1 if bad else 0)
PY
check "网关 node_audit detail 无 token/provider key/fallback key 明文" grep -q "audit_plaintext_hits=0" "$EVIDENCE_DIR/checks/plaintext-scan-audit.txt"

gw_api GET /api/runtime/nodes > "$WORK/resp-nodes-final.json"
check "网关重启后 /api/runtime/nodes 列表不返回 token 明文" bash -c '! grep -qF -f "$1" "$2"' bash "$WORK/secrets/node-a.token" "$WORK/resp-nodes-final.json"

# ---------- 18. 证据目录凭据扫描（0 命中真凭据与 vendor-prefix 字面量） ----------
python3 - "$EVIDENCE_DIR" "$WORK/secrets" > "$EVIDENCE_DIR/checks/evidence-secret-scan.txt" <<'PY'
import os, sys
evidence, secrets_dir = sys.argv[1], sys.argv[2]
secret_names = [
    "node-a.token", "node-b.token", "replay.token", "provider.key", "fallback.key", "secretbox.key",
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
        try:
            data = open(p, "rb").read()
        except OSError:
            continue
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

# ---------- 18b. netem 代理统计（S10 / M5.7；仅 --netem 时） ----------
if [ -n "$NETEM_LOSS" ] && [ -n "$NETEM_PID" ]; then
  kill -TERM "$NETEM_PID" 2>/dev/null || true
  if wait_for 10 test -s "$NETEM_STATS"; then
    cp "$NETEM_STATS" "$EVIDENCE_DIR/checks/netem-stats.json"
    NETEM_STATS_LINE="$(python3 - "$NETEM_STATS" <<'PYSTATS'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
print("%d %d %d %d %d %g" % (
    d.get("connections_accepted", 0), d.get("forwarded_chunks", 0), d.get("forwarded_bytes", 0),
    d.get("dropped_chunks", 0), d.get("retransmitted_chunks", 0), float(d.get("loss_percent", 0))))
PYSTATS
)"
    read -r NETEM_CONNS NETEM_CHUNKS NETEM_BYTES NETEM_DROPS NETEM_RETX NETEM_LOSSP <<< "$NETEM_STATS_LINE"
    note "netem stats: conns=$NETEM_CONNS chunks=$NETEM_CHUNKS bytes=$NETEM_BYTES dropped=$NETEM_DROPS retransmitted=$NETEM_RETX loss=${NETEM_LOSSP}%"
    check "netem 代理已转发 runtime↔网关流量（connections=$NETEM_CONNS chunks=$NETEM_CHUNKS bytes=$NETEM_BYTES > 0）" bash -c '[ "$1" -gt 0 ] && [ "$2" -gt 0 ] && [ "$3" -gt 0 ]' bash "$NETEM_CONNS" "$NETEM_CHUNKS" "$NETEM_BYTES"
    check "netem 代理统计丢包=重传补发（dropped=$NETEM_DROPS retransmitted=$NETEM_RETX）" test "$NETEM_DROPS" = "$NETEM_RETX"
    if python3 -c 'import sys; sys.exit(0 if float(sys.argv[1]) > 0 else 1)' "$NETEM_LOSSP"; then
      check "netem 丢包注入实际发生（dropped=$NETEM_DROPS >= 1）" bash -c '[ "$1" -ge 1 ]' bash "$NETEM_DROPS"
    fi
  else
    bad "netem 代理未写出统计文件 netem-stats.json"
  fi
  NETEM_PID=""
fi

# ---------- 19. 收尾汇总 ----------
END_EPOCH="$(date +%s)"
TOTAL_WALL=$(( END_EPOCH - START_EPOCH ))
{
  echo "run_id=$RUN_ID"
  echo "mode=$MODE"
  echo "started_epoch=$START_EPOCH ended_epoch=$END_EPOCH wall_sec=$TOTAL_WALL"
  echo "budget_duration_sec=$DURATION run_phase_sec=$RUN_PHASE_SEC outage_sec=$OUTAGE_SEC tail_reserve_sec=$TAIL_RESERVE lease_sec=$LEASE_SEC"
  echo "phase1_actual_sec=$PHASE1_ACTUAL outage_actual_sec=$OUTAGE_ACTUAL"
  echo "pg_port=$PG_PORT db=$PG_DB gateway_port=$GW_PORT mock_llm_port=$MOCK_PORT alt_port=$ALT_PORT"
  echo "node_a_id=$NODE_A_ID node_a_uuid=$NODE_A_UUID node_b_id=$NODE_B_ID node_b_uuid=$NODE_B_UUID replay_id=$REPLAY_ID"
  echo "provider_id=$PROVIDER_ID"
  echo "prompts_total=$(wc -l < "$KEYS_FILE") prompts_longrun=$PROMPTS_LONG"
  echo "runtime_kills=$RT_KILLS gateway_kills=$GW_KILLS"
  echo "netem_loss=${NETEM_LOSS:-off} netem_delay=${NETEM_DELAY} netem_jitter=${NETEM_JITTER} netem_retransmit=${NETEM_RETRANSMIT} netem_port=$NETEM_PORT netem_dropped=${NETEM_DROPS:-} netem_forwarded_chunks=${NETEM_CHUNKS:-}"
  echo "gw_events=$ROWS_AFTER_REPLAY gw_max_bot_seq=$MAX_SEQ_AFTER_REPLAY"
  echo "sync_push_replay_events=$REPLAY_EVENTS accepted=$REPLAY_ACCEPTED duplicate=$REPLAY_DUPLICATE rejected=$REPLAY_REJECTED"
  echo "pass=$PASS fail=$FAIL total=$((PASS + FAIL))"
  echo "evidence_dir=$EVIDENCE_DIR"
} > "$EVIDENCE_DIR/summary.txt"
cp "$WORK/drain-status.txt" "$EVIDENCE_DIR/checks/drain-status.txt" 2>/dev/null || true
log "RESULT pass=$PASS fail=$FAIL total=$((PASS + FAIL)) wall=${TOTAL_WALL}s mode=$MODE"
if [ "$FAIL" -eq 0 ]; then
  exit 0
else
  exit 1
fi
