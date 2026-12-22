#!/usr/bin/env bash
# v2 M5.5 / S7：从旧 PG 只读导出 bots / sessions / session_events → JSONL。
#
# 用法：
#   bash scripts/v2-export-from-pg.sh --dsn <postgres://...> --out <file.jsonl> [--bot <bot-id>]
#
# 约定：
#   - 全程只读事务（BEGIN; SET TRANSACTION READ ONLY; ... COMMIT），不建表、不写 PG；
#   - 只导出 S7-D1 范围：bots + sessions（bot_id 非空且 bot 存在）+ session_events；
#     插件凭据 / IM 配置等不导出（走网关 D2 口径）；
#   - 输出 JSONL，每行一个对象：{kind:"bot"|"session"|"event", ...}；
#   - 时间统一转为 UTC epoch 秒（runtime 本地库口径）；事件 id 去掉 v2: 投影前缀，
#     并附带 v2_node_events.bot_seq（无对应行时为 0）；
#   - 成功后写出 `<out>.summary.json`，并校验每行都是合法 JSON。
#
# 安全：本脚本不打印 DSN 密码/凭据，也不修改源库。导出文件含会话文本，权限设为 0600。
set -euo pipefail

DSN=""
OUT=""
BOT=""
PSQL_BIN="${PSQL_BIN:-psql}"

usage() {
  sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'
  exit "${1:-0}"
}
die() { echo "v2-export-from-pg: $*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --dsn) [ $# -ge 2 ] || die "--dsn 需要值"; DSN="$2"; shift 2 ;;
    --dsn=*) DSN="${1#*=}"; shift ;;
    --out) [ $# -ge 2 ] || die "--out 需要值"; OUT="$2"; shift 2 ;;
    --out=*) OUT="${1#*=}"; shift ;;
    --bot) [ $# -ge 2 ] || die "--bot 需要值"; BOT="$2"; shift 2 ;;
    --bot=*) BOT="${1#*=}"; shift ;;
    -h|--help) usage 0 ;;
    *) die "未知参数: $1（支持 --dsn/--out/--bot）" ;;
  esac
done

[ -n "$DSN" ] || die "缺少 --dsn"
[ -n "$OUT" ] || die "缺少 --out"
command -v "$PSQL_BIN" >/dev/null 2>&1 || die "找不到 psql（可用 PSQL_BIN 指定路径）"
command -v python3 >/dev/null 2>&1 || die "找不到 python3"

OUT_DIR="$(dirname "$OUT")"
mkdir -p "$OUT_DIR"
TMP="${OUT}.tmp.$$"
trap 'rm -f "$TMP"' EXIT

START_MS="$(date +%s%3N 2>/dev/null || echo 0)"

# 只读事务；所有表用 agent schema 限定，避免 search_path 依赖。
"$PSQL_BIN" "$DSN" -X -q -v ON_ERROR_STOP=1 -v bot="$BOT" > "$TMP" <<'SQL'
BEGIN;
SET TRANSACTION READ ONLY;
-- 大表导出时 PG 可能启用 JIT，而部分发行版缺少 llvmjit.so 依赖，会在 COPY 中途报错；
-- 导出是 IO 密集而非表达式密集，关掉 JIT 既稳定又不影响速度。
SET LOCAL jit = off;


-- 1) bots：旧 PG 字段 → runtime 本地 bots 记录；paused → enabled=false，其余 true。
COPY (
  SELECT json_build_object(
    'kind', 'bot',
    'botId', b.id,
    'name', COALESCE(b.title, ''),
    'enabled', (COALESCE(b.status, 'running') <> 'paused'),
    'source', 'local',
    'configVersion', COALESCE(b.config_version, 0),
    'wakeText', COALESCE(b.wake_text, ''),
    'wakeCron', COALESCE(b.wake_cron, ''),
    'nextWakeAt', CASE
      WHEN COALESCE(b.next_wake_at, '') = '' THEN NULL
      ELSE EXTRACT(EPOCH FROM b.next_wake_at::timestamptz)::bigint
    END,
    'model', '',
    'updatedAt', COALESCE(EXTRACT(EPOCH FROM b.updated_at::timestamptz)::bigint, 0)
  )
  FROM agent.bots b
  WHERE (:'bot' = '' OR b.id = :'bot')
  ORDER BY b.id
) TO STDOUT;

-- 2) sessions：只导出归属到已存在 bot 的会话（本地 schema sessions.bot_id 非空且外键）。
COPY (
  SELECT json_build_object(
    'kind', 'session',
    'sessionId', s.id,
    'botId', s.bot_id,
    'title', COALESCE(s.title, ''),
    'titleSource', COALESCE(NULLIF(s.title_source, ''), 'fallback'),
    'sessionKind', 'bot',
    'createdAt', COALESCE(EXTRACT(EPOCH FROM s.created_at::timestamptz)::bigint, 0),
    'updatedAt', COALESCE(EXTRACT(EPOCH FROM s.updated_at::timestamptz)::bigint, 0),
    'lastTurnAt', CASE
      WHEN COALESCE(s.updated_at, '') = '' THEN NULL
      ELSE EXTRACT(EPOCH FROM s.updated_at::timestamptz)::bigint
    END
  )
  FROM agent.sessions s
  JOIN agent.bots b ON b.id = s.bot_id
  WHERE COALESCE(s.bot_id, '') <> ''
    AND (:'bot' = '' OR s.bot_id = :'bot')
  ORDER BY s.created_at, s.id
) TO STDOUT;

-- 3) session_events：按 created_at 顺序；v2: 投影前缀映射回原始 eventId 以便与后续
--    sync.pull 的 event_id 幂等；关联 v2_node_events 取 bot_seq（旧事件为 0）。
COPY (
  SELECT json_build_object(
    'kind', 'event',
    'eventId', CASE WHEN se.id LIKE 'v2:%' THEN substr(se.id, 4) ELSE se.id END,
    'sessionId', se.session_id,
    'botId', s.bot_id,
    'eventType', se.event_type,
    'botSeq', COALESCE(e.bot_seq, 0),
    'createdAt', COALESCE(EXTRACT(EPOCH FROM se.created_at::timestamptz)::bigint, 0),
    'payload', se.payload_json
  )
  FROM agent.session_events se
  JOIN agent.sessions s ON s.id = se.session_id
  JOIN agent.bots b ON b.id = s.bot_id
  LEFT JOIN agent.v2_node_events e
    ON e.event_id = CASE WHEN se.id LIKE 'v2:%' THEN substr(se.id, 4) ELSE se.id END
  WHERE COALESCE(s.bot_id, '') <> ''
    AND (:'bot' = '' OR s.bot_id = :'bot')
  ORDER BY se.created_at, se.id
) TO STDOUT;

COMMIT;
SQL

# 校验 JSONL 并统计（顺便防止 psql 告警混入 stdout）。
SUMMARY="$(python3 - "$TMP" <<'PY'
import json, sys
path = sys.argv[1]
counts = {"bots": 0, "sessions": 0, "events": 0, "invalid": 0}
total = 0
with open(path, "r", encoding="utf-8") as fh:
    for lineno, line in enumerate(fh, 1):
        line = line.strip()
        if not line:
            continue
        total += 1
        try:
            obj = json.loads(line)
        except Exception as exc:
            counts["invalid"] += 1
            print(f"line {lineno}: {exc}", file=sys.stderr)
            continue
        kind = obj.get("kind")
        if kind == "bot":
            counts["bots"] += 1
        elif kind == "session":
            counts["sessions"] += 1
        elif kind == "event":
            counts["events"] += 1
        else:
            counts["invalid"] += 1
print(json.dumps({**counts, "lines": total}))
PY
)"
INVALID="$(printf '%s' "$SUMMARY" | python3 -c 'import json,sys; print(json.load(sys.stdin)["invalid"])')"
if [ "$INVALID" != "0" ]; then
  die "导出结果含非法行（invalid=$INVALID），已保留临时文件 $TMP 供排查"
fi

mv "$TMP" "$OUT"
chmod 600 "$OUT"
trap - EXIT
END_MS="$(date +%s%3N 2>/dev/null || echo 0)"
ELAPSED_MS=$(( END_MS - START_MS ))
SIZE_BYTES="$(wc -c < "$OUT" | tr -d ' ')"
python3 - "$OUT.summary.json" "$ELAPSED_MS" "$SIZE_BYTES" "$SUMMARY" <<'PY'
import json, sys
summary = json.loads(sys.argv[4])
summary.update({
    "fileBytes": int(sys.argv[3]),
    "elapsedMs": int(sys.argv[2]),
    "source": "postgres",
    "readOnly": True,
})
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    json.dump(summary, fh, ensure_ascii=False)
    fh.write("\n")
PY
chmod 600 "$OUT.summary.json"
echo "v2-export-from-pg: 导出完成 out=$OUT $(cat "$OUT.summary.json")"
