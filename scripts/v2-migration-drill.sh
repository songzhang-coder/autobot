#!/usr/bin/env bash
# v2 M5.5 / S7：老数据迁移演练（隔离 PG 15441 → 导出 JSONL → 导入本地 SQLite → 校验 → 回连）。
#
# 用法：
#   bash scripts/v2-migration-drill.sh [--bots N] [--sessions N] [--events N] [--rollback]
#   WS_V2_NODE=0 bash scripts/v2-migration-drill.sh --rollback
#
# 隔离保证：
#   - 独立 PostgreSQL 实例：127.0.0.1:${DRILL_PG_PORT:-15441}，数据目录 ${DRILL_PGDATA:-/tmp/vm55-pgdata}；
#   - 绝不连接宿主 PG 14509/15432、线上网关或宿主 runtime；不跑 Docker；
#   - 临时网关端口 ${DRILL_GW_PORT:-18087}；脚本退出时停止全部进程并清理数据目录（除非 DRILL_KEEP=1）。
#
# 产物（DRILL_EVIDENCE_DIR，默认 /tmp/vm55-drill-evidence-<run>）：
#   export-summary.json / import.txt / import-rerun.txt / status.json / replay.json / rto.json / drill.log
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RUN_ID="$(date +%Y%m%d-%H%M%S)-$$"
PG_PORT="${DRILL_PG_PORT:-15441}"
PGDATA="${DRILL_PGDATA:-/tmp/vm55-pgdata}"
WORK="${DRILL_WORKDIR:-/tmp/vm55-work-$RUN_ID}"
EVIDENCE_DIR="${DRILL_EVIDENCE_DIR:-/tmp/vm55-drill-evidence-$RUN_ID}"
GW_PORT="${DRILL_GW_PORT:-18087}"
KEEP="${DRILL_KEEP:-0}"

BOTS=1000
SESSIONS=10000
EVENTS=500000
ROLLBACK=0
while [ $# -gt 0 ]; do
  case "$1" in
    --bots) BOTS="$2"; shift 2 ;;
    --bots=*) BOTS="${1#*=}"; shift ;;
    --sessions) SESSIONS="$2"; shift 2 ;;
    --sessions=*) SESSIONS="${1#*=}"; shift ;;
    --events) EVENTS="$2"; shift 2 ;;
    --events=*) EVENTS="${1#*=}"; shift ;;
    --rollback) ROLLBACK=1; shift ;;
    -h|--help) sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "v2-migration-drill: 未知参数 $1" >&2; exit 2 ;;
  esac
done

mkdir -p "$WORK"/{bin,web,agents,gw-home,secrets,runtime/workspace,runtime-home,logs} "$EVIDENCE_DIR"
LOG="$EVIDENCE_DIR/drill.log"
: > "$LOG"
PASS=0
FAIL=0
GW_PID=""
RT_PID=""
PG_STARTED=0
PG_LOG="$WORK/logs/pg.log"

ok() { PASS=$((PASS + 1)); echo "PASS $PASS $*" | tee -a "$LOG"; }
bad() { FAIL=$((FAIL + 1)); echo "FAIL $FAIL $*" | tee -a "$LOG"; }
check() { # check <描述> <命令...>
  local desc="$1"; shift
  if "$@" >/dev/null 2>&1; then ok "$desc"; else bad "$desc"; fi
}
die() { echo "v2-migration-drill: $*" >&2; echo "FAIL setup $*" >> "$LOG"; cleanup; exit 1; }
now_ms() { date +%s%3N 2>/dev/null || echo 0; }

cleanup() {
  set +e
  if [ -n "$RT_PID" ] && kill -0 "$RT_PID" 2>/dev/null; then kill "$RT_PID" 2>/dev/null; wait "$RT_PID" 2>/dev/null; fi
  if [ -n "$GW_PID" ] && kill -0 "$GW_PID" 2>/dev/null; then kill "$GW_PID" 2>/dev/null; wait "$GW_PID" 2>/dev/null; fi
  if [ "$PG_STARTED" = "1" ]; then
    pg_ctl -D "$PGDATA" -m fast stop >/dev/null 2>&1 || true
  fi
  if [ "$KEEP" != "1" ]; then
    rm -rf "$WORK"
    case "$PGDATA" in
      /tmp/vm55-*) rm -rf "$PGDATA" ;;
    esac
  fi
}
trap cleanup EXIT INT TERM

# 端口占用先查，不杀非自己的进程。
port_busy() { python3 - "$1" <<'PY'
import socket, sys
s = socket.socket()
try:
    s.bind(("127.0.0.1", int(sys.argv[1])))
    print("free")
except OSError:
    print("busy")
finally:
    s.close()
PY
}
[ "$(port_busy "$PG_PORT")" = "free" ] || die "端口 $PG_PORT 被占用（隔离 PG 端口需空闲）"
[ "$(port_busy "$GW_PORT")" = "free" ] || die "端口 $GW_PORT 被占用（隔离网关端口需空闲）"

for tool in initdb pg_ctl psql createdb; do
  command -v "$tool" >/dev/null 2>&1 || die "找不到 $tool（请 source /home/autoai/.local/env.sh）"
done
command -v curl >/dev/null 2>&1 || die "找不到 curl"
command -v python3 >/dev/null 2>&1 || die "找不到 python3"

# ---------- 1. 启动隔离 PostgreSQL（端口 15441）+ 临时网关跑迁移 ----------
[ -e "$PGDATA" ] && die "数据目录已存在: $PGDATA（请先清理 /tmp/vm55-*）"
rm -rf "$PGDATA"
initdb -D "$PGDATA" -A trust -U autoai --no-locale -E UTF8 > "$WORK/logs/initdb.log" 2>&1 || die "initdb 失败"
pg_ctl -D "$PGDATA" -l "$PG_LOG" -o "-p $PG_PORT -k $WORK -c listen_addresses=127.0.0.1" start >/dev/null 2>&1 || die "pg_ctl start 失败"
PG_STARTED=1
createdb -h 127.0.0.1 -p "$PG_PORT" -U autoai agent_v2_migrate || die "createdb 失败"
DB_URL="postgres://autoai@127.0.0.1:${PG_PORT}/agent_v2_migrate?sslmode=disable"
printf '%s\n' '<!doctype html><html><body>drill</body></html>' > "$WORK/web/index.html"
# 演练专用密钥（仅本次隔离实例使用，非真实凭据）：base64(bytes(range(32))) → 32 字节。
AUTOBOT_KEY="AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="

start_gateway() { # start_gateway <port> <WS_V2_NODE 0|1> <log>
  local port="$1" v2="$2" log="$3"
  env -i PATH="$PATH" HOME="$WORK/gw-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
    DATABASE_URL="$DB_URL" WS_STATIC_DIR="$WORK/web" WS_AGENTS_ROOT="$WORK/agents" \
    WS_LISTEN=127.0.0.1 WS_PORT="$port" AUTH_PUBLIC_URL="http://127.0.0.1:$port" \
    WS_LOCAL_LOGIN=1 AUTOBOT_SECRET_KEY="$AUTOBOT_KEY" WS_CLOUD_DESKTOP=0 \
    WS_V2_NODE="$v2" "$SERVER_BIN" >> "$log" 2>&1 &
  GW_PID=$!
}
wait_healthz() {
  for _ in $(seq 1 60); do
    if curl -sS --max-time 2 "http://127.0.0.1:$1/healthz" 2>/dev/null | grep -q '"ok":true'; then return 0; fi
    sleep 0.5
  done
  return 1
}

# 构建或复用二进制。
if [ -n "${DRILL_SERVER_BIN:-}" ]; then
  SERVER_BIN="$DRILL_SERVER_BIN"
else
  command -v go >/dev/null 2>&1 || die "找不到 go（请 source /home/autoai/.local/env.sh）"
  SERVER_BIN="$WORK/bin/agent"
  (cd "$REPO_ROOT/apps/server" && go build -o "$SERVER_BIN" ./cmd/agent) > "$WORK/logs/build-server.log" 2>&1 || die "构建网关失败（见 $WORK/logs/build-server.log）"
fi
if [ -n "${DRILL_RUNTIME_BIN:-}" ]; then
  RUNTIME_BIN="$DRILL_RUNTIME_BIN"
else
  command -v cargo >/dev/null 2>&1 || die "找不到 cargo（请 source /home/autoai/.local/env.sh）"
  export CARGO_TARGET_DIR="${DRILL_CARGO_TARGET_DIR:-$WORK/cargo-target}"
  (cd "$REPO_ROOT/apps/runtime" && cargo build --features headless,v2-bot,v2-node) > "$WORK/logs/build-runtime.log" 2>&1 || die "构建 runtime 失败（见 $WORK/logs/build-runtime.log）"
  RUNTIME_BIN="$CARGO_TARGET_DIR/debug/autoai-runtime"
fi
[ -x "$SERVER_BIN" ] || die "SERVER_BIN 不存在: $SERVER_BIN"
[ -x "$RUNTIME_BIN" ] || die "RUNTIME_BIN 不存在: $RUNTIME_BIN"

# 首启网关：让它跑内置 PG 迁移（空库建 schema_migrations），随后停掉。
start_gateway "$GW_PORT" 0 "$WORK/logs/gateway-migrate.log"
if wait_healthz "$GW_PORT"; then ok "隔离网关首启完成迁移（PG ${PG_PORT}，DB agent_v2_migrate）"; else bad "隔离网关首启失败"; tail -20 "$WORK/logs/gateway-migrate.log" >> "$LOG"; die "网关迁移失败"; fi
kill "$GW_PID" 2>/dev/null; wait "$GW_PID" 2>/dev/null; GW_PID=""
GW_LOG_CHECK="$(grep -c "ERROR\|FATAL\|panic" "$WORK/logs/gateway-migrate.log" || true)"
check "网关首启日志无 ERROR/FATAL/panic（实测 $GW_LOG_CHECK）" test "$GW_LOG_CHECK" = "0"

if [ "$ROLLBACK" = "1" ]; then
  # ---------- 回滚演练：WS_V2_NODE=0，v2 端点不可用、healthz/本地登录正常 ----------
  start_gateway "$GW_PORT" 0 "$WORK/logs/gateway-rollback.log"
  if wait_healthz "$GW_PORT"; then ok "回滚演练：WS_V2_NODE=0 网关 /healthz 200"; else bad "回滚演练：网关未就绪"; fi
  V2_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${GW_PORT}/ws/v2/node" || true)"
  check "回滚演练：WS_V2_NODE=0 时 /ws/v2/node 不可用（HTTP $V2_CODE，期望 404）" test "$V2_CODE" = "404"
  LOGIN_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -c "$WORK/cookie.jar" "http://127.0.0.1:${GW_PORT}/api/auth/local/login" || true)"
  check "回滚演练：本地登录仍可用（HTTP $LOGIN_CODE，期望 302）" test "$LOGIN_CODE" = "302"
  ME_OK="$(curl -sS --max-time 5 -b "$WORK/cookie.jar" "http://127.0.0.1:${GW_PORT}/api/auth/me" | grep -c '"localLogin":true' || true)"
  if [ "$ME_OK" = "1" ]; then ok "回滚演练：/api/auth/me localLogin=true（旧网关路径不受影响）"; else bad "回滚演练：/api/auth/me 异常"; fi
  kill "$GW_PID" 2>/dev/null; wait "$GW_PID" 2>/dev/null; GW_PID=""
  echo "[drill] RESULT pass=$PASS fail=$FAIL rollback=1 evidence=$EVIDENCE_DIR" | tee -a "$LOG"
  [ "$FAIL" = "0" ] || exit 1
  exit 0
fi

# ---------- 2. 合成数据：bots / sessions / session_events ----------
T0="$(now_ms)"
psql "$DB_URL" -X -q -v ON_ERROR_STOP=1 -v bots="$BOTS" -v sessions="$SESSIONS" -v events="$EVENTS" <<'SQL' > "$WORK/logs/seed.log" 2>&1 || die "合成数据生成失败"
SET search_path TO agent;
INSERT INTO sessions (id, owner_user_id, status, title, first_prompt, event_count, last_error, created_at, updated_at, title_source, bot_id)
SELECT 'sess-' || i,
       'local',
       'done',
       'title-' || i,
       '',
       0,
       '',
       to_char(ts, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
       to_char(ts, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
       'model',
       'bot-' || (((i - 1) % (:bots)::int) + 1)
FROM generate_series(1, (:sessions)::int) AS g(i)
CROSS JOIN LATERAL (
  SELECT timestamptz '2026-01-01 00:00:00+00' + (i || ' seconds')::interval AS ts
) t;

INSERT INTO bots (id, owner_user_id, title, status, wake_text, wake_cron, next_wake_at, config_version, created_at, updated_at)
SELECT 'bot-' || i,
       'user-' || i,
       'bot-' || i,
       CASE WHEN i % 10 = 0 THEN 'paused' ELSE 'running' END,
       'wake-' || i,
       '*/5 * * * *',
       '',
       1,
       to_char(ts, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
       to_char(ts, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
FROM generate_series(1, (:bots)::int) AS g(i)
CROSS JOIN LATERAL (
  SELECT timestamptz '2026-01-01 00:00:00+00' + (i || ' seconds')::interval AS ts
) t;

INSERT INTO session_events (id, session_id, event_type, payload_json, created_at)
SELECT 'evt-' || lpad(i::text, 8, '0'),
       'sess-' || (((i - 1) / 2 % (:sessions)::int) + 1),
       CASE WHEN i % 2 = 0 THEN 'item.completed' ELSE 'item.started' END,
       CASE WHEN i % 2 = 0 THEN
         jsonb_build_object(
           'type', 'item.completed',
           'sessionId', 'sess-' || (((i - 1) / 2 % (:sessions)::int) + 1),
           'data', jsonb_build_object('message', jsonb_build_object(
             'role', CASE WHEN i % 4 = 0 THEN 'user' ELSE 'assistant' END,
             'content', 'migrated message ' || i))
         )
       ELSE
         jsonb_build_object(
           'type', 'item.started',
           'sessionId', 'sess-' || (((i - 1) / 2 % (:sessions)::int) + 1),
           'data', jsonb_build_object('itemId', 'item-' || i)
         )
       END,
       to_char(timestamptz '2026-01-02 00:00:00+00' + (i || ' seconds')::interval, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
FROM generate_series(1, (:events)::int) AS g(i);
SQL
T1="$(now_ms)"
SEED_MS=$((T1 - T0))
ok "合成数据生成完成（bots=$BOTS sessions=$SESSIONS events=$EVENTS，耗时 ${SEED_MS}ms）"

# ---------- 3. 导出 JSONL（只读事务） ----------
EXPORT_FILE="$WORK/export.jsonl"
T2="$(now_ms)"
if bash "$REPO_ROOT/scripts/v2-export-from-pg.sh" --dsn "$DB_URL" --out "$EXPORT_FILE" > "$WORK/logs/export.log" 2>&1; then
  ok "v2-export-from-pg.sh 只读导出成功（$(cat "$EXPORT_FILE.summary.json")）"
else
  bad "v2-export-from-pg.sh 导出失败"; tail -20 "$WORK/logs/export.log" >> "$LOG"; die "导出失败"
fi
T3="$(now_ms)"
EXPORT_MS=$((T3 - T2))
cp "$EXPORT_FILE.summary.json" "$EVIDENCE_DIR/export-summary.json"

check "导出 bots 数一致" python3 -c "import json,sys; s=json.load(open(sys.argv[1])); assert s['bots']==int(sys.argv[2]), s" "$EXPORT_FILE.summary.json" "$BOTS"
check "导出 sessions 数一致" python3 -c "import json,sys; s=json.load(open(sys.argv[1])); assert s['sessions']==int(sys.argv[2]), s" "$EXPORT_FILE.summary.json" "$SESSIONS"
check "导出 events 数一致" python3 -c "import json,sys; s=json.load(open(sys.argv[1])); assert s['events']==int(sys.argv[2]), s" "$EXPORT_FILE.summary.json" "$EVENTS"
check "导出 JSONL 全量合法且无多余输出" bash -c 'python3 - "$1" <<"PY"
import json,sys
n=0
for line in open(sys.argv[1], encoding="utf-8"):
    line=line.strip()
    if not line: continue
    json.loads(line); n+=1
assert n>0
PY' _ "$EXPORT_FILE"

# ---------- 4. 导入 runtime 本地 SQLite（单事务） ----------
DB_PATH="$WORK/runtime/v2bot.sqlite"
CFG_PATH="$WORK/runtime-config.json"
python3 - "$CFG_PATH" "$DB_PATH" "$WORK/runtime/workspace" "$WORK/secrets/node.token" "$GW_PORT" <<'PY'
import json, sys
cfg_path, db_path, ws, token_file, port = sys.argv[1:6]
cfg = {"v2bot": {
  "enabled": True,
  "dbPath": db_path,
  "workspaceRoot": ws,
  "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "drill-key", "model": "mock-model", "timeoutSec": 5},
  "node": {
    "enabled": True, "url": f"ws://127.0.0.1:{port}/ws/v2/node", "tokenFile": token_file,
    "protocolVersion": 2, "features": ["bot.host", "provider.push", "session.sync"],
    "heartbeatSec": 5, "reconnectMinMs": 500, "reconnectMaxMs": 8000,
    "reportSchedule": True, "leaseGraceSec": 15, "permissionPolicy": "ask", "permissionTimeoutSec": 5
  }
}}
open(cfg_path, "w", encoding="utf-8").write(json.dumps(cfg))
PY
T4="$(now_ms)"
if env -i PATH="$PATH" HOME="$WORK/runtime-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
  "$RUNTIME_BIN" --v2-import --from "$EXPORT_FILE" --config "$CFG_PATH" > "$EVIDENCE_DIR/import.txt" 2> "$WORK/logs/import.stderr"; then
  ok "v2-import 导入成功（$(head -1 "$EVIDENCE_DIR/import.txt")）"
else
  bad "v2-import 导入失败"; tail -20 "$WORK/logs/import.stderr" >> "$LOG"; die "导入失败"
fi
T5="$(now_ms)"
IMPORT_MS=$((T5 - T4))

# 期望消息数：item.completed 且 role 为 user/assistant 的事件数（偶数事件）。
EXPECTED_MESSAGES=$(( EVENTS / 2 ))
check "导入 bots 数 == 源端（$BOTS）" grep -q "bots=$BOTS " "$EVIDENCE_DIR/import.txt"
check "导入 sessions 数 == 源端（$SESSIONS）" grep -q "sessions=$SESSIONS " "$EVIDENCE_DIR/import.txt"
check "导入 events 数 == 源端（$EVENTS）" grep -q "events=$EVENTS " "$EVIDENCE_DIR/import.txt"
check "导入 messages 数 == item.completed 期望（$EXPECTED_MESSAGES）" grep -q "messages=$EXPECTED_MESSAGES " "$EVIDENCE_DIR/import.txt"
check "导入报告 integrity=ok" grep -q "integrity=ok" "$EVIDENCE_DIR/import.txt"

# 重复导入幂等（只跑一次统计，不再计时）。
if env -i PATH="$PATH" HOME="$WORK/runtime-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
  "$RUNTIME_BIN" --v2-import --from "$EXPORT_FILE" --config "$CFG_PATH" > "$EVIDENCE_DIR/import-rerun.txt" 2>> "$WORK/logs/import.stderr"; then
  ok "重复导入完成（$(head -1 "$EVIDENCE_DIR/import-rerun.txt")）"
else
  bad "重复导入失败"
fi
check "重复导入幂等：skippedEvents=$EVENTS、messages=0" bash -c 'grep -q "skippedEvents='$EVENTS'" "$1" && grep -q "messages=0 " "$1"' _ "$EVIDENCE_DIR/import-rerun.txt"

# ---------- 5. --v2-status 计数与本地库完整性 ----------
env -i PATH="$PATH" HOME="$WORK/runtime-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
  "$RUNTIME_BIN" --v2-status --json --config "$CFG_PATH" > "$EVIDENCE_DIR/status.json" 2> "$WORK/logs/status.stderr" || true
check "v2-status 计数一致（bots=$BOTS sessions=$SESSIONS messages=$EXPECTED_MESSAGES）" python3 - "$EVIDENCE_DIR/status.json" "$BOTS" "$SESSIONS" "$EXPECTED_MESSAGES" <<'PY'
import json, sys
rep = json.load(open(sys.argv[1]))
c = rep.get("counts", {})
assert c.get("bots") == int(sys.argv[2]), c
assert c.get("sessions") == int(sys.argv[3]), c
assert c.get("messages") == int(sys.argv[4]), c
PY
check "本地 SQLite PRAGMA integrity_check == ok" python3 - "$DB_PATH" "$EXPECTED_MESSAGES" <<'PY'
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
ok = con.execute("PRAGMA integrity_check").fetchone()[0]
assert ok == "ok", ok
n = con.execute("SELECT COUNT(*) FROM messages").fetchone()[0]
assert n == int(sys.argv[2]), n
con.close()
PY

# ---------- 6. 起临时网关 + runtime --v2-node 回连，/api/sessions/replay 历史连续 ----------
start_gateway "$GW_PORT" 1 "$WORK/logs/gateway-replay.log"
if wait_healthz "$GW_PORT"; then ok "临时网关（WS_V2_NODE=1）就绪"; else bad "临时网关未就绪"; die "回连网关启动失败"; fi
LOGIN_CODE="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' -c "$WORK/cookie.jar" "http://127.0.0.1:${GW_PORT}/api/auth/local/login" || true)"
check "临时网关本地登录 302（实测 $LOGIN_CODE）" test "$LOGIN_CODE" = "302"
# runtime 的 nodeId = "rt-" + sha256(machine-id)[:16]（见 apps/runtime/src/device_id.rs）；
# 这里先按同一算法算出 nodeId，再用该 id 在网关注册节点，hello 才能对上。
mkdir -p "$WORK/runtime-home/.config/autoai"
printf '%s\n' 'vm55-drill-machine-id-0001' > "$WORK/runtime-home/.config/autoai/machine-id"
chmod 600 "$WORK/runtime-home/.config/autoai/machine-id"
NODE_ID="$(python3 - "$WORK/runtime-home/.config/autoai/machine-id" <<'PY'
import hashlib, sys
raw = open(sys.argv[1], encoding="utf-8").read().strip()
print("rt-" + hashlib.sha256(raw.encode()).hexdigest()[:16])
PY
)"
printf '{"nodeId":"%s","name":"drill-node"}' "$NODE_ID" > "$WORK/req-node.json"
curl -sS --max-time 10 -b "$WORK/cookie.jar" -H 'Content-Type: application/json' -X POST \
  --data-binary @"$WORK/req-node.json" "http://127.0.0.1:${GW_PORT}/api/runtime/nodes" > "$WORK/resp-node.json" || true
python3 - "$WORK/resp-node.json" "$WORK/secrets/node.token" <<'PY'
import json, os, sys
rep = json.load(open(sys.argv[1]))
assert rep.get("ok") is True, rep
token = rep["data"]["token"]["token"]
path = sys.argv[2]
with open(path, "w", encoding="utf-8") as fh:
    fh.write(token)
os.chmod(path, 0o600)
PY
check "创建 node token（0600）" test -s "$WORK/secrets/node.token"
env -i PATH="$PATH" HOME="$WORK/runtime-home" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
  "$RUNTIME_BIN" --v2-node --config "$CFG_PATH" > "$WORK/logs/runtime-node.log" 2>&1 &
RT_PID=$!
ONLINE=0
for _ in $(seq 1 40); do
  sleep 0.5
  if curl -sS --max-time 2 -b "$WORK/cookie.jar" "http://127.0.0.1:${GW_PORT}/api/runtime/nodes" 2>/dev/null | grep -q "$NODE_ID"; then
    if curl -sS --max-time 2 -b "$WORK/cookie.jar" "http://127.0.0.1:${GW_PORT}/api/runtime/nodes" 2>/dev/null | grep -q '"online":true'; then ONLINE=1; break; fi
  fi
done
if [ "$ONLINE" = "1" ]; then ok "runtime --v2-node 回连网关在线（nodeId=$NODE_ID）"; else bad "runtime --v2-node 未上线"; fi
curl -sS --max-time 10 -b "$WORK/cookie.jar" "http://127.0.0.1:${GW_PORT}/api/sessions/replay?sessionId=sess-1&compact=0" > "$EVIDENCE_DIR/replay.json" || true
check "回连后 /api/sessions/replay 历史可读（envelope 非空且含 started/completed）" python3 - "$EVIDENCE_DIR/replay.json" <<'PY'
import json, sys
rep = json.load(open(sys.argv[1]))
assert rep.get("ok", True) is not False, rep
data = rep.get("data", rep)
envs = data.get("envelopes") or data.get("events") or data.get("items") or []
if not envs and isinstance(data, list):
    envs = data
assert len(envs) >= 2, data
types = {e.get("type") for e in envs}
assert {"item.started", "item.completed"} <= types, types
PY
# 连续性：回连读到的每条消息内容，都能在迁移后的本地库里找到（会话历史前后一致）。
check "回连历史与本地库内容一致（sess-1 消息逐条在本地 messages 中）" python3 - "$EVIDENCE_DIR/replay.json" "$DB_PATH" <<'PY'
import json, sqlite3, sys
rep = json.load(open(sys.argv[1]))
envs = rep["data"]["envelopes"]
want = set()
for e in envs:
    msg = (e.get("data") or {}).get("message") or {}
    if e.get("type") == "item.completed" and msg.get("content"):
        want.add(msg["content"])
assert want, "replay 中没有消息内容"
con = sqlite3.connect(sys.argv[2])
have = {r[0] for r in con.execute("SELECT content FROM messages WHERE session_id='sess-1'")}
con.close()
missing = want - have
assert not missing, sorted(missing)[:3]
PY
# 本地库历史同样可读（sess-1 至少有 1 条消息）。
check "本地库 sess-1 历史消息可读" python3 - "$DB_PATH" <<'PY'
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
n = con.execute("SELECT COUNT(*) FROM messages WHERE session_id='sess-1'").fetchone()[0]
assert n >= 1, n
con.close()
PY
check "回连日志无 panic/FATAL" bash -c '! grep -qE "panic|FATAL" "$1"' _ "$WORK/logs/runtime-node.log"

# ---------- 7. RTO 记录 ----------
T6="$(now_ms)"
TOTAL_MS=$((T6 - T2))
python3 - "$EVIDENCE_DIR/rto.json" "$BOTS" "$SESSIONS" "$EVENTS" "$EXPECTED_MESSAGES" "$SEED_MS" "$EXPORT_MS" "$IMPORT_MS" "$TOTAL_MS" "$(wc -c < "$EXPORT_FILE" | tr -d ' ')" <<'PY'
import json, sys
keys = ["bots","sessions","events","messages","seedMs","exportMs","importMs","exportToReplayMs","exportBytes"]
vals = map(int, sys.argv[2:11])
out = dict(zip(keys, vals))
out["note"] = "isolated PG 15441 -> export JSONL -> v2-import -> replay; measured on Ubuntu cloud desktop"
json.dump(out, open(sys.argv[1], "w", encoding="utf-8"), ensure_ascii=False, indent=2)
print(json.dumps(out, ensure_ascii=False))
PY
RTO_IMPORT_S="$(python3 -c 'import sys; print(round(int(sys.argv[1])/1000,2))' "$IMPORT_MS")"
ok "实测 RTO：导出 ${EXPORT_MS}ms，导入 ${IMPORT_MS}ms（${RTO_IMPORT_S}s），导出到回连 ${TOTAL_MS}ms"

kill "$RT_PID" 2>/dev/null; wait "$RT_PID" 2>/dev/null; RT_PID=""
kill "$GW_PID" 2>/dev/null; wait "$GW_PID" 2>/dev/null; GW_PID=""

echo "[drill] RESULT pass=$PASS fail=$FAIL evidence=$EVIDENCE_DIR" | tee -a "$LOG"
[ "$FAIL" = "0" ] || exit 1
exit 0
