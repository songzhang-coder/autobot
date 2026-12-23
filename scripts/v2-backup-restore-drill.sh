#!/usr/bin/env bash
# v2 R2 / O8a：备份 → 恢复演练（隔离 PG + WS_AGENTS_ROOT 打包 + runtime 本地 SQLite 快照 → 恢复到新实例 → 计数/完整性断言 → RTO）。
#
# 用法：
#   bash scripts/v2-backup-restore-drill.sh                      # 正常演练：备份 → 恢复到新实例 → 校验（期望退出 0）
#   bash scripts/v2-backup-restore-drill.sh --scenario broken-sqlite   # 破坏场景：快照损坏（期望退出 1 + 中文报错）
#   bash scripts/v2-backup-restore-drill.sh --scenario broken-agents   # 破坏场景：工作区包缺文件（期望退出 1 + 中文报错）
#   bash scripts/v2-backup-restore-drill.sh --keep                # 保留工作目录与隔离 PG 数据（排查用）
#   bash scripts/v2-backup-restore-drill.sh --dsn <DSN> --sqlite <a.db> --agents-root <dir>   # 演练真实备份源（只读）
#
# 隔离保证（硬要求）：
#   - 源库：脚本自己 initdb 的临时 PG，127.0.0.1:${R2_SRC_PG_PORT:-15461}，数据目录 ${R2_SRC_PGDATA:-/tmp/r2-src-pgdata}；
#   - 恢复目标：另一个临时 PG，127.0.0.1:${R2_DST_PG_PORT:-15462}，数据目录 ${R2_DST_PGDATA:-/tmp/r2-dst-pgdata}；
#   - **绝不**连接宿主 PG（14509 / 15432）、宿主 runtime、线上网关（18080）；不跑 Docker；端口只允许 15xxx；
#   - 源库只读（`pg_dump` 走只读快照事务；SQLite 用 `Connection.backup()` 从只读连接拷出）；
#   - 退出时停掉临时 PG 并删除 /tmp/r2-* 临时目录（`--keep` 时保留）。
#
# 产物（R2_EVIDENCE_DIR，默认 /tmp/r2-drill-evidence-<run>）：
#   manifest.json（备份清单与源端计数）、restore-checks.txt（逐项断言）、rto.json（各阶段耗时 + RTO）、backup.log
#
# 需要：initdb / pg_ctl / psql / createdb / pg_dump / pg_restore、python3、tar；
#       runtime 二进制用 R2_RUNTIME_BIN 指定，否则用 cargo 现场构建（需要 Rust 工具链）。
# 提示：本机先用 `source /home/autoai/.local/env.sh` 把 PG 与 cargo 加进 PATH。
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RUN_ID="$(date +%Y%m%d-%H%M%S)-$$"

SCENARIO="normal"
KEEP="${R2_KEEP:-0}"
SRC_PG_PORT="${R2_SRC_PG_PORT:-15461}"
DST_PG_PORT="${R2_DST_PG_PORT:-15462}"
SRC_PGDATA="${R2_SRC_PGDATA:-/tmp/r2-src-pgdata}"
DST_PGDATA="${R2_DST_PGDATA:-/tmp/r2-dst-pgdata}"
WORK="${R2_WORKDIR:-/tmp/r2-work-$RUN_ID}"
EVIDENCE_DIR="${R2_EVIDENCE_DIR:-/tmp/r2-drill-evidence-$RUN_ID}"

BOTS=20
SESSIONS=40
EVENTS=200
SRC_DSN_IN=""
SRC_SQLITE_IN=""
SRC_AGENTS_IN=""

usage() {
  sed -n '2,26p' "$0" | sed 's/^# \{0,1\}//'
  exit "${1:-0}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --scenario) SCENARIO="$2"; shift 2 ;;
    --scenario=*) SCENARIO="${1#*=}"; shift ;;
    --keep) KEEP=1; shift ;;
    --bots) BOTS="$2"; shift 2 ;;
    --bots=*) BOTS="${1#*=}"; shift ;;
    --sessions) SESSIONS="$2"; shift 2 ;;
    --sessions=*) SESSIONS="${1#*=}"; shift ;;
    --events) EVENTS="$2"; shift 2 ;;
    --events=*) EVENTS="${1#*=}"; shift ;;
    --dsn) SRC_DSN_IN="$2"; shift 2 ;;
    --dsn=*) SRC_DSN_IN="${1#*=}"; shift ;;
    --sqlite) SRC_SQLITE_IN="$2"; shift 2 ;;
    --sqlite=*) SRC_SQLITE_IN="${1#*=}"; shift ;;
    --agents-root) SRC_AGENTS_IN="$2"; shift 2 ;;
    --agents-root=*) SRC_AGENTS_IN="${1#*=}"; shift ;;
    -h|--help) usage 0 ;;
    *) echo "v2-backup-restore-drill: 未知参数 $1（支持 --scenario/--keep/--dsn/--sqlite/--agents-root）" >&2; exit 2 ;;
  esac
done

case "$SCENARIO" in
  normal|broken-sqlite|broken-agents) : ;;
  *) echo "v2-backup-restore-drill: 未知场景 '$SCENARIO'（normal|broken-sqlite|broken-agents）" >&2; exit 2 ;;
esac

BACKUP="$WORK/backup"
RESTORE="$WORK/restore"
SRC_RT="$WORK/source-runtime"
DST_RT="$WORK/restore-runtime"
SRC_AGENTS="$WORK/source-agents"
DST_AGENTS="$WORK/restore-agents"
LOG="$EVIDENCE_DIR/drill.log"
CHECK_FILE="$EVIDENCE_DIR/restore-checks.txt"

mkdir -p "$WORK"/{logs,bin} "$BACKUP" "$RESTORE" "$EVIDENCE_DIR"
: > "$LOG"
: > "$CHECK_FILE"

PASS=0
FAIL=0
SRC_PG_STARTED=0
DST_PG_STARTED=0

ok() { PASS=$((PASS + 1)); echo "PASS $PASS $*" | tee -a "$LOG" "$CHECK_FILE"; }
bad() { FAIL=$((FAIL + 1)); echo "FAIL $FAIL $*" | tee -a "$LOG" "$CHECK_FILE"; }
check() { # check <描述> <命令...>；失败时把命令输出的最后几行作为「原因」打出来
  local desc="$1"; shift
  local out
  if out="$("$@" 2>&1)"; then
    ok "$desc"
  else
    bad "$desc"
    if [ -n "$out" ]; then
      printf '    原因: %s\n' "$(printf '%s' "$out" | tail -3 | tr '\n' ' ')" | tee -a "$LOG"
    fi
  fi
}
die() {
  echo "v2-backup-restore-drill: $*" >&2
  echo "FAIL setup $*" >> "$LOG"
  cleanup
  exit 1
}
now_ms() { date +%s%3N 2>/dev/null || echo 0; }
redact_dsn() { printf '%s' "$1" | sed -E 's#(://[^:/@]+):[^@]*@#\1:***@#'; }

cleanup() {
  set +e
  if [ "$DST_PG_STARTED" = "1" ]; then pg_ctl -D "$DST_PGDATA" -m immediate stop >/dev/null 2>&1; fi
  if [ "$SRC_PG_STARTED" = "1" ]; then pg_ctl -D "$SRC_PGDATA" -m immediate stop >/dev/null 2>&1; fi
  if [ "$KEEP" != "1" ]; then
    rm -rf "$WORK"
    case "$SRC_PGDATA" in /tmp/r2-*) rm -rf "$SRC_PGDATA" ;; esac
    case "$DST_PGDATA" in /tmp/r2-*) rm -rf "$DST_PGDATA" ;; esac
  fi
}
trap cleanup EXIT INT TERM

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

wait_pg() { # wait_pg <port> <host-dir>
  for _ in $(seq 1 60); do
    if pg_isready -h 127.0.0.1 -p "$1" -q 2>/dev/null; then return 0; fi
    sleep 0.3
  done
  return 1
}

# ---------- 0. 隔离与依赖前置检查 ----------
for p in "$SRC_PG_PORT" "$DST_PG_PORT"; do
  case "$p" in
    14509|15432|5432|18080) die "拒绝使用宿主/线上端口 $p：本演练只允许 15xxx 隔离端口" ;;
  esac
  case "$p" in
    15[0-9][0-9][0-9]) : ;;
    *) die "隔离端口必须形如 15xxx（当前 $p）" ;;
  esac
  [ "$(port_busy "$p")" = "free" ] || die "端口 $p 已被占用（隔离 PG 端口需空闲）"
done
[ "$SRC_PG_PORT" != "$DST_PG_PORT" ] || die "源端与恢复端端口不能相同"
[ "$SRC_PGDATA" != "$DST_PGDATA" ] || die "源端与恢复端数据目录不能相同"

for tool in initdb pg_ctl psql createdb pg_dump pg_restore pg_isready; do
  command -v "$tool" >/dev/null 2>&1 || die "找不到 $tool（请 source /home/autoai/.local/env.sh）"
done
for tool in python3 tar; do
  command -v "$tool" >/dev/null 2>&1 || die "找不到 $tool"
done

ok "隔离端口与依赖检查通过（源 PG ${SRC_PG_PORT} / 恢复 PG ${DST_PG_PORT}；未触碰宿主 14509/15432 与网关 18080）"

# ---------- 1. runtime 二进制 ----------
if [ -n "${R2_RUNTIME_BIN:-}" ]; then
  RUNTIME_BIN="$R2_RUNTIME_BIN"
else
  command -v cargo >/dev/null 2>&1 || die "找不到 cargo（请 source /home/autoai/.local/env.sh，或设置 R2_RUNTIME_BIN 指向已构建的 autoai-runtime）"
  BUILD_TARGET="${R2_CARGO_TARGET_DIR:-$WORK/cargo-target}"
  (cd "$REPO_ROOT/apps/runtime" && CARGO_TARGET_DIR="$BUILD_TARGET" cargo build --features headless,v2-bot --bin autoai-runtime) \
    > "$WORK/logs/build-runtime.log" 2>&1 || die "构建 runtime 失败（见 $WORK/logs/build-runtime.log）"
  RUNTIME_BIN="$BUILD_TARGET/debug/autoai-runtime"
fi
[ -x "$RUNTIME_BIN" ] || die "runtime 二进制不可执行: $RUNTIME_BIN"

# ---------- 2. 源端：隔离 PG + 合成数据 ----------
if [ -n "$SRC_DSN_IN" ]; then
  SRC_DSN="$SRC_DSN_IN"
  ok "使用外部源库（只读）：$(redact_dsn "$SRC_DSN")"
  SEED_MS=0
else
  rm -rf "$SRC_PGDATA"
  initdb -D "$SRC_PGDATA" -A trust -U autoai --no-locale -E UTF8 > "$WORK/logs/initdb-src.log" 2>&1 || die "源端 initdb 失败"
  pg_ctl -D "$SRC_PGDATA" -l "$WORK/logs/pg-src.log" -o "-p $SRC_PG_PORT -k $WORK -c listen_addresses=127.0.0.1" start >/dev/null 2>&1 || die "源端 pg_ctl start 失败"
  SRC_PG_STARTED=1
  wait_pg "$SRC_PG_PORT" || die "源端 PG 未就绪"
  createdb -h 127.0.0.1 -p "$SRC_PG_PORT" -U autoai agent_r2_src || die "源端 createdb 失败"
  SRC_DSN="postgres://autoai@127.0.0.1:${SRC_PG_PORT}/agent_r2_src?sslmode=disable"
  ok "源端隔离 PG 就绪（127.0.0.1:${SRC_PG_PORT}，库 agent_r2_src）"

  # 先让网关 schema 就位：用 runtime 构建无法建 PG 表，因此这里用最小 DDL 建表（与 gateway 迁移同结构的关键列）。
  T_SEED0="$(now_ms)"
  psql "$SRC_DSN" -X -q -v ON_ERROR_STOP=1 <<'SQL' > "$WORK/logs/schema-src.log" 2>&1 || die "源端 schema 建立失败"
CREATE SCHEMA IF NOT EXISTS agent;
CREATE TABLE IF NOT EXISTS agent.bots (
  id text PRIMARY KEY, owner_user_id text NOT NULL DEFAULT '', title text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'running', wake_text text NOT NULL DEFAULT '', wake_cron text NOT NULL DEFAULT '',
  next_wake_at text NOT NULL DEFAULT '', config_version integer NOT NULL DEFAULT 1,
  created_at text NOT NULL DEFAULT '', updated_at text NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS agent.sessions (
  id text PRIMARY KEY, owner_user_id text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'done',
  title text NOT NULL DEFAULT '', first_prompt text NOT NULL DEFAULT '', event_count integer NOT NULL DEFAULT 0,
  last_error text NOT NULL DEFAULT '', created_at text NOT NULL DEFAULT '', updated_at text NOT NULL DEFAULT '',
  title_source text NOT NULL DEFAULT 'model', bot_id text NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS agent.session_events (
  id text PRIMARY KEY, session_id text NOT NULL, event_type text NOT NULL,
  payload_json jsonb NOT NULL, created_at text NOT NULL
);
-- 导出脚本会 LEFT JOIN 该表取 bot_seq（旧事件无对应行时为 0）。
CREATE TABLE IF NOT EXISTS agent.v2_node_events (
  event_id text PRIMARY KEY, bot_seq bigint NOT NULL DEFAULT 0
);
SQL
  psql "$SRC_DSN" -X -q -v ON_ERROR_STOP=1 -v bots="$BOTS" -v sessions="$SESSIONS" -v events="$EVENTS" <<'SQL' > "$WORK/logs/seed.log" 2>&1 || die "源端合成数据生成失败"
INSERT INTO agent.bots (id, owner_user_id, title, status, wake_text, wake_cron, next_wake_at, config_version, created_at, updated_at)
SELECT 'bot-' || i, 'user-' || i, 'bot-' || i,
       CASE WHEN i % 10 = 0 THEN 'paused' ELSE 'running' END,
       'wake-' || i, '*/5 * * * *', '', 1,
       to_char(timestamptz '2026-01-01 00:00:00+00' + (i || ' seconds')::interval, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
       to_char(timestamptz '2026-01-01 00:00:00+00' + (i || ' seconds')::interval, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
FROM generate_series(1, (:bots)::int) AS g(i);
INSERT INTO agent.sessions (id, owner_user_id, status, title, first_prompt, event_count, last_error, created_at, updated_at, title_source, bot_id)
SELECT 'sess-' || i, 'local', 'done', 'title-' || i, '', 0, '',
       to_char(timestamptz '2026-01-01 00:00:00+00' + (i || ' seconds')::interval, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
       to_char(timestamptz '2026-01-01 00:00:00+00' + (i || ' seconds')::interval, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
       'model', 'bot-' || (((i - 1) % (:bots)::int) + 1)
FROM generate_series(1, (:sessions)::int) AS g(i);
INSERT INTO agent.session_events (id, session_id, event_type, payload_json, created_at)
SELECT 'evt-' || lpad(i::text, 8, '0'), 'sess-' || (((i - 1) / 2 % (:sessions)::int) + 1),
       CASE WHEN i % 2 = 0 THEN 'item.completed' ELSE 'item.started' END,
       CASE WHEN i % 2 = 0 THEN
         jsonb_build_object('type', 'item.completed', 'sessionId', 'sess-' || (((i - 1) / 2 % (:sessions)::int) + 1),
           'data', jsonb_build_object('message', jsonb_build_object(
             'role', CASE WHEN i % 4 = 0 THEN 'user' ELSE 'assistant' END,
             'content', 'backup drill message ' || i)))
       ELSE
         jsonb_build_object('type', 'item.started', 'sessionId', 'sess-' || (((i - 1) / 2 % (:sessions)::int) + 1),
           'data', jsonb_build_object('itemId', 'item-' || i))
       END,
       to_char(timestamptz '2026-01-02 00:00:00+00' + (i || ' seconds')::interval, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
FROM generate_series(1, (:events)::int) AS g(i);
SQL
  SEED_MS=$(( $(now_ms) - T_SEED0 ))
  ok "源端合成数据生成完成（bots=$BOTS sessions=$SESSIONS events=$EVENTS，${SEED_MS}ms）"
fi

# ---------- 3. 源端：runtime 本地 SQLite（导出 + 导入，官方代码路径建库） ----------
mkdir -p "$SRC_RT"
SRC_DB="$SRC_RT/v2bot.sqlite"
SRC_CFG="$SRC_RT/config.json"
python3 - "$SRC_CFG" "$SRC_DB" "$SRC_RT/workspace" <<'PY'
import json, sys
cfg_path, db_path, ws = sys.argv[1:4]
cfg = {"v2bot": {
  "enabled": True,
  "dbPath": db_path,
  "workspaceRoot": ws,
  "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "drill-key", "model": "mock-model", "timeoutSec": 5},
}}
open(cfg_path, "w", encoding="utf-8").write(json.dumps(cfg))
PY
EXPORT_MS=0
IMPORT_MS=0
if [ -n "$SRC_SQLITE_IN" ]; then
  cp "$SRC_SQLITE_IN" "$SRC_DB" || die "复制外部源 SQLite 失败: $SRC_SQLITE_IN"
  chmod 600 "$SRC_DB"
  ok "使用外部源 SQLite（只读拷贝）：$SRC_SQLITE_IN"
else
  T_E0="$(now_ms)"
  bash "$REPO_ROOT/scripts/v2-export-from-pg.sh" --dsn "$SRC_DSN" --out "$WORK/export.jsonl" > "$WORK/logs/export.log" 2>&1 \
    || die "v2-export-from-pg.sh 导出失败（见 $WORK/logs/export.log）"
  EXPORT_MS=$(( $(now_ms) - T_E0 ))
  ok "源端 PG 只读导出 JSONL 完成（$(cat "$WORK/export.jsonl.summary.json" 2>/dev/null || echo 'summary 缺失')，${EXPORT_MS}ms）"
  T_I0="$(now_ms)"
  if env -i PATH="$PATH" HOME="$WORK/home-runtime" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
    "$RUNTIME_BIN" --v2-import --from "$WORK/export.jsonl" --config "$SRC_CFG" > "$WORK/logs/import.txt" 2> "$WORK/logs/import.stderr"; then
    IMPORT_MS=$(( $(now_ms) - T_I0 ))
    ok "源端 runtime 本地库建成（$(head -1 "$WORK/logs/import.txt")，${IMPORT_MS}ms）"
  else
    tail -20 "$WORK/logs/import.stderr" >> "$LOG"
    die "v2-import 建源端本地库失败（见 $WORK/logs/import.stderr）"
  fi
fi
[ -s "$SRC_DB" ] || die "源端本地库不存在: $SRC_DB"

# ---------- 4. 源端：WS_AGENTS_ROOT 工作区目录 ----------
if [ -n "$SRC_AGENTS_IN" ]; then
  SRC_AGENTS="$SRC_AGENTS_IN"
  ok "使用外部工作区根目录（只读打包）：$SRC_AGENTS"
else
  mkdir -p "$SRC_AGENTS"/{runtime-artifacts,users/u1/desk-ubuntu/workspace,bots/bot-1/workspace/sub}
  printf '%s\n' '备份演练：工作区笔记' > "$SRC_AGENTS/users/u1/desk-ubuntu/workspace/notes.md"
  printf '%s\n' '{"version":"2.0.0-alpha.7","sha256":"drill"}' > "$SRC_AGENTS/runtime-artifacts/autoai-runtime-linux-x64.json"
  printf '%s\n' '#!/bin/sh' 'echo drill' > "$SRC_AGENTS/runtime-artifacts/autoai-runtime-linux-x64"
  chmod 755 "$SRC_AGENTS/runtime-artifacts/autoai-runtime-linux-x64"
  printf '%s\n' 'bot 工作区文件' > "$SRC_AGENTS/bots/bot-1/workspace/README.md"
  printf '%s\n' 'nested data' > "$SRC_AGENTS/bots/bot-1/workspace/sub/data.txt"
  head -c 65536 /dev/urandom > "$SRC_AGENTS/bots/bot-1/workspace/blob.bin"
  ok "源端工作区目录就绪（$SRC_AGENTS）"
fi
[ -d "$SRC_AGENTS" ] || die "源端工作区目录不存在: $SRC_AGENTS"

# ---------- 5. 备份（只读源库，只写 $BACKUP） ----------
T_B0="$(now_ms)"
pg_dump --format=custom --compress=6 --file="$BACKUP/pg.dump" "$SRC_DSN" > "$WORK/logs/pg-dump.log" 2>&1 \
  || die "pg_dump 失败（见 $WORK/logs/pg-dump.log）"
T_B1="$(now_ms)"
chmod 600 "$BACKUP/pg.dump"

tar -czf "$BACKUP/agents.tar.gz" -C "$SRC_AGENTS" . > "$WORK/logs/agents-tar.log" 2>&1 \
  || die "打包工作区目录失败（见 $WORK/logs/agents-tar.log）"
T_B2="$(now_ms)"
chmod 600 "$BACKUP/agents.tar.gz"

# SQLite 安全快照：只读连接 + Connection.backup()（等价 `VACUUM INTO`，处理 WAL，不锁写）
if ! python3 - "$SRC_DB" "$BACKUP/runtime.sqlite" > "$WORK/logs/sqlite-snapshot.log" 2>&1 <<'PY'
import sqlite3, sys
src, dst = sys.argv[1], sys.argv[2]
s = sqlite3.connect(f"file:{src}?mode=ro", uri=True)
d = sqlite3.connect(dst)
with d:
    s.backup(d)
d.close(); s.close()
PY
then
  tail -20 "$WORK/logs/sqlite-snapshot.log" >> "$LOG"
  die "SQLite 快照失败（见 $WORK/logs/sqlite-snapshot.log）"
fi
T_B3="$(now_ms)"
chmod 600 "$BACKUP/runtime.sqlite"

PG_DUMP_MS=$((T_B1 - T_B0))
AGENTS_TAR_MS=$((T_B2 - T_B1))
SQLITE_SNAP_MS=$((T_B3 - T_B2))
BACKUP_MS=$((T_B3 - T_B0))
ok "备份完成：pg.dump $(wc -c < "$BACKUP/pg.dump" | tr -d ' ') B / agents.tar.gz $(wc -c < "$BACKUP/agents.tar.gz" | tr -d ' ') B / runtime.sqlite $(wc -c < "$BACKUP/runtime.sqlite" | tr -d ' ') B（合计 ${BACKUP_MS}ms）"

# 备份清单（源端计数 + 文件清单摘要），同时作为恢复端的比对基线
python3 - "$BACKUP" "$EVIDENCE_DIR/manifest.json" "$RUN_ID" "$SCENARIO" \
  "$(redact_dsn "$SRC_DSN")" "$SRC_AGENTS" "$SRC_DB" "$PG_DUMP_MS" "$AGENTS_TAR_MS" "$SQLITE_SNAP_MS" <<'PY' > "$WORK/logs/manifest.log" 2>&1 || die "生成备份清单失败"
import hashlib, json, os, sqlite3, sys
backup, out, run_id, scenario, dsn, agents_root, sqlite_path, dump_ms, tar_ms, snap_ms = sys.argv[1:11]

def sqlite_counts(path):
    con = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
    out = {}
    for t in ("bots", "sessions", "messages", "outbox", "wake_runs"):
        try:
            out[t] = con.execute(f"SELECT COUNT(*) FROM {t}").fetchone()[0]
        except sqlite3.Error:
            out[t] = None
    out["schemaVersion"] = con.execute("SELECT CAST(value AS INTEGER) FROM meta WHERE key='schema_version'").fetchone()[0] \
        if con.execute("SELECT COUNT(*) FROM meta WHERE key='schema_version'").fetchone()[0] else None
    con.close()
    return out

def tree(root):
    files = []
    for dirpath, _dirnames, filenames in os.walk(root):
        for name in sorted(filenames):
            full = os.path.join(dirpath, name)
            rel = os.path.relpath(full, root)
            h = hashlib.sha256()
            with open(full, "rb") as fh:
                for chunk in iter(lambda: fh.read(1 << 20), b""):
                    h.update(chunk)
            files.append({"path": rel, "bytes": os.path.getsize(full), "sha256": h.hexdigest()})
    files.sort(key=lambda x: x["path"])
    digest = hashlib.sha256("".join(f"{f['path']}:{f['sha256']};" for f in files).encode()).hexdigest()
    return {"files": len(files), "bytes": sum(f["bytes"] for f in files), "treeDigest": digest, "entries": files}

man = {
  "runId": run_id,
  "scenario": scenario,
  "source": {"dsn": dsn, "agentsRoot": agents_root, "sqlite": sqlite_path},
  "sqlite": sqlite_counts(sqlite_path),
  "agents": tree(agents_root),
  "backup": {
    "pgDump": {"file": "pg.dump", "bytes": os.path.getsize(os.path.join(backup, "pg.dump")), "ms": int(dump_ms)},
    "agentsTar": {"file": "agents.tar.gz", "bytes": os.path.getsize(os.path.join(backup, "agents.tar.gz")), "ms": int(tar_ms)},
    "sqliteSnapshot": {"file": "runtime.sqlite", "bytes": os.path.getsize(os.path.join(backup, "runtime.sqlite")), "ms": int(snap_ms)},
  },
}
json.dump(man, open(out, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
print(json.dumps({"sqlite": man["sqlite"], "agents": {k: man["agents"][k] for k in ("files", "bytes", "treeDigest")}}, ensure_ascii=False))
PY
SRC_PG_COUNTS="$(psql "$SRC_DSN" -X -At -F, -c "SELECT (SELECT count(*) FROM agent.bots),(SELECT count(*) FROM agent.sessions),(SELECT count(*) FROM agent.session_events)" 2>/dev/null || echo "-1,-1,-1")"
ok "备份清单已生成（源端 PG 计数 bots,sessions,events=$SRC_PG_COUNTS）"

# ---------- 6. 破坏场景：故意损坏备份 ----------
if [ "$SCENARIO" = "broken-sqlite" ]; then
  python3 - "$BACKUP/runtime.sqlite" <<'PY'
import os, sys
path = sys.argv[1]
size = os.path.getsize(path)
with open(path, "r+b") as fh:
    fh.truncate(max(4096, size // 8))
    fh.seek(0)
    fh.write(b"NOT-A-SQLITE-FILE")
print(f"tampered: {path} -> {os.path.getsize(path)} bytes")
PY
  echo "[broken-sqlite] 已故意截断备份中的 runtime.sqlite" >> "$LOG"
elif [ "$SCENARIO" = "broken-agents" ]; then
  tar -czf "$BACKUP/agents.tar.gz" -C "$SRC_AGENTS" --exclude='blob.bin' . > "$WORK/logs/agents-tar-broken.log" 2>&1 \
    || die "重建（缺文件）工作区包失败"
  echo "[broken-agents] 已重打工作区包并排除 blob.bin（模拟缺文件备份）" >> "$LOG"
fi

# ---------- 7. 恢复：隔离目标 PG + 目标 SQLite 目录 + 目标工作区目录 ----------
rm -rf "$DST_PGDATA"
initdb -D "$DST_PGDATA" -A trust -U autoai --no-locale -E UTF8 > "$WORK/logs/initdb-dst.log" 2>&1 || die "恢复端 initdb 失败"
pg_ctl -D "$DST_PGDATA" -l "$WORK/logs/pg-dst.log" -o "-p $DST_PG_PORT -k $WORK -c listen_addresses=127.0.0.1" start >/dev/null 2>&1 || die "恢复端 pg_ctl start 失败"
DST_PG_STARTED=1
wait_pg "$DST_PG_PORT" || die "恢复端 PG 未就绪"
createdb -h 127.0.0.1 -p "$DST_PG_PORT" -U autoai agent_r2_restore || die "恢复端 createdb 失败"
DST_DSN="postgres://autoai@127.0.0.1:${DST_PG_PORT}/agent_r2_restore?sslmode=disable"

T_R0="$(now_ms)"
pg_restore --no-owner --no-privileges -d "$DST_DSN" "$BACKUP/pg.dump" > "$WORK/logs/pg-restore.log" 2>&1 \
  || die "pg_restore 失败（见 $WORK/logs/pg-restore.log）"
T_R1="$(now_ms)"

mkdir -p "$DST_RT"
cp "$BACKUP/runtime.sqlite" "$DST_RT/v2bot.sqlite" || die "复制 SQLite 快照失败"
chmod 600 "$DST_RT/v2bot.sqlite"
DST_CFG="$DST_RT/config.json"
python3 - "$DST_CFG" "$DST_RT/v2bot.sqlite" "$DST_RT/workspace" <<'PY'
import json, sys
cfg_path, db_path, ws = sys.argv[1:4]
cfg = {"v2bot": {
  "enabled": True,
  "dbPath": db_path,
  "workspaceRoot": ws,
  "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "drill-key", "model": "mock-model", "timeoutSec": 5},
}}
open(cfg_path, "w", encoding="utf-8").write(json.dumps(cfg))
PY
T_R2="$(now_ms)"

mkdir -p "$DST_AGENTS"
tar -xzf "$BACKUP/agents.tar.gz" -C "$DST_AGENTS" > "$WORK/logs/agents-extract.log" 2>&1 || die "解包工作区失败"
T_R3="$(now_ms)"

PG_RESTORE_MS=$((T_R1 - T_R0))
SQLITE_RESTORE_MS=$((T_R2 - T_R1))
AGENTS_EXTRACT_MS=$((T_R3 - T_R2))
RESTORE_MS=$((T_R3 - T_R0))
ok "恢复到隔离实例完成（PG ${DST_PG_PORT} / $DST_AGENTS，${RESTORE_MS}ms）"

# ---------- 8. 断言：计数一致 + 完整性 + --v2-status 一致 + 文件一致 ----------
T_V0="$(now_ms)"
DST_PG_COUNTS="$(psql "$DST_DSN" -X -At -F, -c "SELECT (SELECT count(*) FROM agent.bots),(SELECT count(*) FROM agent.sessions),(SELECT count(*) FROM agent.session_events)" 2>/dev/null || echo "-1,-1,-1")"
check "PG 恢复后计数与源端一致（源 $SRC_PG_COUNTS / 恢复 $DST_PG_COUNTS）" test "$SRC_PG_COUNTS" = "$DST_PG_COUNTS"

check "PG 恢复后 sessions 与 bots 关联完整（无悬空 bot_id）" bash -c \
  'psql "$1" -X -At -c "SELECT count(*) FROM agent.sessions s LEFT JOIN agent.bots b ON b.id = s.bot_id WHERE b.id IS NULL" | grep -qx 0' _ "$DST_DSN"

check "恢复端 SQLite PRAGMA integrity_check == ok" python3 - "$DST_RT/v2bot.sqlite" <<'PY'
import sqlite3, sys
con = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
res = con.execute("PRAGMA integrity_check").fetchone()[0]
con.close()
assert res == "ok", res
PY

env -i PATH="$PATH" HOME="$WORK/home-runtime" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
  "$RUNTIME_BIN" --v2-status --json --config "$SRC_CFG" > "$EVIDENCE_DIR/status-source.json" 2> "$WORK/logs/status-src.stderr" || true
env -i PATH="$PATH" HOME="$WORK/home-runtime" LANG=C.UTF-8 "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" \
  "$RUNTIME_BIN" --v2-status --json --config "$DST_CFG" > "$EVIDENCE_DIR/status-restored.json" 2> "$WORK/logs/status-dst.stderr" || true

check "--v2-status 恢复端可读且 counts/schemaVersion 与源端一致" python3 - \
  "$EVIDENCE_DIR/status-source.json" "$EVIDENCE_DIR/status-restored.json" <<'PY'
import json, sys
src = json.load(open(sys.argv[1]))
dst = json.load(open(sys.argv[2]))
assert src.get("schemaVersion"), src
assert src.get("schemaVersion") == dst.get("schemaVersion"), (src.get("schemaVersion"), dst.get("schemaVersion"))
assert src.get("counts") == dst.get("counts"), (src.get("counts"), dst.get("counts"))
assert src["counts"]["bots"] >= 1 and src["counts"]["messages"] >= 1, src["counts"]
PY

check "工作区目录恢复后文件清单与备份清单一致（数量 + sha256）" python3 - \
  "$EVIDENCE_DIR/manifest.json" "$DST_AGENTS" <<'PY'
import hashlib, json, os, sys
man = json.load(open(sys.argv[1]))
root = sys.argv[2]
want = {e["path"]: e["sha256"] for e in man["agents"]["entries"]}
have = {}
for dirpath, _dirs, files in os.walk(root):
    for name in files:
        full = os.path.join(dirpath, name)
        rel = os.path.relpath(full, root)
        h = hashlib.sha256()
        with open(full, "rb") as fh:
            for chunk in iter(lambda: fh.read(1 << 20), b""):
                h.update(chunk)
        have[rel] = h.hexdigest()
missing = sorted(set(want) - set(have))
extra = sorted(set(have) - set(want))
diff = sorted(p for p in set(want) & set(have) if want[p] != have[p])
assert not missing, f"缺文件: {missing}"
assert not extra, f"多文件: {extra}"
assert not diff, f"内容不一致: {diff}"
assert len(have) == man["agents"]["files"], (len(have), man["agents"]["files"])
PY

check "备份文件权限为 600（pg.dump / agents.tar.gz / runtime.sqlite）" bash -c \
  '[ "$(stat -c %a "$1")" = 600 ] && [ "$(stat -c %a "$2")" = 600 ] && [ "$(stat -c %a "$3")" = 600 ]' _ \
  "$BACKUP/pg.dump" "$BACKUP/agents.tar.gz" "$BACKUP/runtime.sqlite"
T_V1="$(now_ms)"
VERIFY_MS=$((T_V1 - T_V0))

# ---------- 9. RTO 记录 ----------
TOTAL_MS=$((BACKUP_MS + RESTORE_MS + VERIFY_MS))
RTO_MS=$((RESTORE_MS + VERIFY_MS))
python3 - "$EVIDENCE_DIR/rto.json" "$SCENARIO" "$PASS" "$FAIL" "$SEED_MS" "$EXPORT_MS" "$IMPORT_MS" \
  "$PG_DUMP_MS" "$AGENTS_TAR_MS" "$SQLITE_SNAP_MS" "$PG_RESTORE_MS" "$SQLITE_RESTORE_MS" \
  "$AGENTS_EXTRACT_MS" "$VERIFY_MS" "$RTO_MS" "$TOTAL_MS" "$BACKUP" "$SRC_PG_COUNTS" <<'PY'
import json, os, sys
(out, scenario, pas, fail, seed, exp, imp, dump, tar_ms, snap, pgrs, sqrs, ext, ver, rto, total, backup, pgc) = sys.argv[1:19]
def size(name):
    p = os.path.join(backup, name)
    return os.path.getsize(p) if os.path.exists(p) else None
doc = {
  "scenario": scenario,
  "pass": int(pas), "fail": int(fail),
  "rtoDefinition": "RTO = 从备份文件就绪到恢复实例通过全部校验（restore + verify），不含备份本身耗时",
  "stagesMs": {
    "seed": int(seed), "exportFromPg": int(exp), "importToSqlite": int(imp),
    "pgDump": int(dump), "agentsTar": int(tar_ms), "sqliteSnapshot": int(snap),
    "pgRestore": int(pgrs), "sqliteRestore": int(sqrs), "agentsExtract": int(ext), "verify": int(ver),
  },
  "backupMs": int(dump) + int(tar_ms) + int(snap),
  "restoreMs": int(pgrs) + int(sqrs) + int(ext),
  "rtoMs": int(rto), "rtoSec": round(int(rto) / 1000, 3),
  "totalMs": int(total), "totalSec": round(int(total) / 1000, 3),
  "bytes": {"pgDump": size("pg.dump"), "agentsTar": size("agents.tar.gz"), "sqliteSnapshot": size("runtime.sqlite")},
  "sourcePgCounts": pgc,
}
json.dump(doc, open(out, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
print(json.dumps({"rtoMs": doc["rtoMs"], "rtoSec": doc["rtoSec"], "totalMs": doc["totalMs"], "bytes": doc["bytes"]}, ensure_ascii=False))
PY

echo "[drill] RESULT pass=$PASS fail=$FAIL scenario=$SCENARIO rtoMs=$RTO_MS evidence=$EVIDENCE_DIR" | tee -a "$LOG"
if [ "$FAIL" != "0" ]; then
  if [ "$SCENARIO" != "normal" ]; then
    echo "v2-backup-restore-drill: 破坏场景按预期被检出（$FAIL 项校验失败，scenario=$SCENARIO），但脚本以非 0 退出以免被当成成功备份" >&2
  else
    echo "v2-backup-restore-drill: 演练失败：$FAIL 项校验未通过（scenario=$SCENARIO，明细见 $CHECK_FILE）" >&2
  fi
  exit 1
fi
exit 0
