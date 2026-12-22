#!/usr/bin/env bash
# M5.6 / S8：一键把 bot 执行后端从 runtime 拨回 gateway（灰度回滚），并在 --assert 下断言回滚生效。
#
# 设计口径（S8-D3 不双写）：
#   - 只改环境文件里的 WS_BOT_HOST/WS_V2_GRAY_*，不改数据库、不搬数据；
#   - 回滚后 runtime 侧本地 SQLite 数据保留，但回滚期间的 v2 新会话在网关侧不可见（文档已写清）；
#   - 脚本不会自动找线上 gateway.env：必须显式 --env-file，避免误改生产。
#
# 退出码：0 成功 / 1 断言失败 / 2 用法错误。
set -euo pipefail

usage() {
  cat <<'EOF'
用法: v2-gray-rollback.sh --env-file <path> [options]

必填:
  --env-file <path>   要拨回的环境文件（如 gateway.env 的副本）；脚本不设默认值，避免误改线上

可选:
  --assert            拨回后逐项断言（文件值、旧路径健康、session_events 计数不回退、RTO < --timeout）
  --restart-cmd <cmd> 拨回后执行的重启命令（如 "systemctl restart autobot-gateway"）；不传则只改配置
  --base-url <url>    旧路径网关地址（如 http://127.0.0.1:18080），用于 /healthz 断言
  --db-url <dsn>      网关 PG DSN，用于 session_events 计数不回退断言（psql 需可用或设 PSQL=<path>）
  --timeout <sec>     RTO 上限，默认 60
  -h, --help          显示本帮助

示例:
  cp gateway.env /tmp/gw.env && chmod 600 /tmp/gw.env
  bash scripts/v2-gray-rollback.sh --env-file /tmp/gw.env --assert \
    --base-url http://127.0.0.1:18080 --db-url "$DATABASE_URL" --restart-cmd "bash deploy/restart.sh"
EOF
}

ENV_FILE=""
DO_ASSERT=0
BASE_URL=""
DB_URL=""
RESTART_CMD=""
TIMEOUT=60

while [ "$#" -gt 0 ]; do
  case "$1" in
    --env-file) ENV_FILE="${2:-}"; shift 2 ;;
    --assert) DO_ASSERT=1; shift ;;
    --base-url) BASE_URL="${2:-}"; shift 2 ;;
    --db-url) DB_URL="${2:-}"; shift 2 ;;
    --restart-cmd) RESTART_CMD="${2:-}"; shift 2 ;;
    --timeout) TIMEOUT="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[ -n "$ENV_FILE" ] || { echo "需要 --env-file <path>（为避免误改线上 gateway.env，本脚本不设默认值）" >&2; exit 2; }
[ -f "$ENV_FILE" ] || { echo "环境文件不存在: $ENV_FILE" >&2; exit 2; }
case "$TIMEOUT" in ''|*[!0-9]*) echo "--timeout 必须是正整数秒" >&2; exit 2 ;; esac

START_MS="$(date +%s%3N)"
TS="$(date +%Y%m%d-%H%M%S)"
BACKUP="$ENV_FILE.bak.$TS"
cp -p "$ENV_FILE" "$BACKUP"
chmod 600 "$BACKUP" 2>/dev/null || true

# set_kv：覆盖/追加 KEY=VALUE，并去掉重复键；保存后权限统一 600。
set_kv() {
  local key="$1" value="$2" tmp
  tmp="$(mktemp "${ENV_FILE}.tmp.XXXXXX")"
  awk -v k="$key" -v v="$value" '
    BEGIN { done = 0 }
    $0 ~ "^[[:space:]]*" k "=" { if (!done) { print k "=" v; done = 1 } ; next }
    { print }
    END { if (!done) print k "=" v }
  ' "$ENV_FILE" > "$tmp"
  mv "$tmp" "$ENV_FILE"
  chmod 600 "$ENV_FILE" 2>/dev/null || true
}

count_session_events() {
  local psql_bin="${PSQL:-psql}"
  if [ -z "$DB_URL" ]; then
    echo ""
    return 0
  fi
  "$psql_bin" "$DB_URL" -X -q -At -c 'SELECT count(*) FROM agent.session_events' 2>/dev/null || echo ""
}

DB_BEFORE="$(count_session_events)"

echo "拨回 gateway：WS_BOT_HOST=gateway，WS_V2_GRAY_PERCENT=0，清空灰度白名单（备份 $BACKUP）"
set_kv WS_BOT_HOST gateway
set_kv WS_V2_GRAY_PERCENT 0
set_kv WS_V2_GRAY_BOTS ""
set_kv WS_V2_GRAY_USERS ""

if [ -n "$RESTART_CMD" ]; then
  echo "执行重启命令: $RESTART_CMD"
  if ! bash -c "$RESTART_CMD"; then
    echo "重启命令失败：配置已拨回，但网关未重启（可修复后手动重启，配置无需再改）" >&2
    exit 1
  fi
else
  echo "未给 --restart-cmd：配置已拨回，重启网关后生效"
fi

DB_AFTER="$(count_session_events)"
END_MS="$(date +%s%3N)"
ELAPSED_MS=$(( END_MS - START_MS ))
ELAPSED_S=$(( (ELAPSED_MS + 999) / 1000 ))
echo "RTO=${ELAPSED_S}s"

if [ "$DO_ASSERT" -eq 0 ]; then
  echo "已拨回 gateway；v2 侧本地数据保留，回滚期间 v2 新会话在网关侧不可见（S8-D3 不双写）"
  exit 0
fi

FAIL=0
ok() { echo "PASS $1"; }
no() { echo "FAIL $1"; FAIL=1; }
file_has() { grep -qE "^[[:space:]]*$1=$2[[:space:]]*$" "$ENV_FILE"; }

if file_has WS_BOT_HOST gateway; then ok "WS_BOT_HOST=gateway"; else no "WS_BOT_HOST 不是 gateway"; fi
if file_has WS_V2_GRAY_PERCENT 0; then ok "WS_V2_GRAY_PERCENT=0"; else no "WS_V2_GRAY_PERCENT 不是 0"; fi
if file_has WS_V2_GRAY_BOTS ''; then ok "WS_V2_GRAY_BOTS 已清空"; else no "WS_V2_GRAY_BOTS 未清空"; fi
if file_has WS_V2_GRAY_USERS ''; then ok "WS_V2_GRAY_USERS 已清空"; else no "WS_V2_GRAY_USERS 未清空"; fi
if [ -f "$BACKUP" ]; then ok "回滚前配置已备份（$BACKUP）"; else no "备份文件缺失"; fi

if [ -n "$BASE_URL" ]; then
  if curl -sS --max-time 5 "$BASE_URL/healthz" | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin).get("ok") is True else 1)' 2>/dev/null; then
    ok "旧路径网关健康（$BASE_URL/healthz ok=true）"
  else
    no "旧路径网关 /healthz 非 ok（$BASE_URL）"
  fi
else
  echo "SKIP 旧路径健康断言（未给 --base-url）"
fi

if [ -n "$DB_URL" ]; then
  case "$DB_BEFORE$DB_AFTER" in
    ''|*[!0-9]*) no "session_events 计数读取失败（before=${DB_BEFORE:-?} after=${DB_AFTER:-?}）" ;;
    *)
      if [ "$DB_AFTER" -ge "$DB_BEFORE" ]; then
        ok "session_events 计数未回退（$DB_BEFORE -> $DB_AFTER）"
      else
        no "session_events 计数回退（$DB_BEFORE -> $DB_AFTER）"
      fi
      ;;
  esac
else
  echo "SKIP session_events 计数断言（未给 --db-url）"
fi

if [ "$ELAPSED_S" -lt "$TIMEOUT" ]; then
  ok "RTO ${ELAPSED_S}s < ${TIMEOUT}s"
else
  no "RTO ${ELAPSED_S}s 未达标（上限 ${TIMEOUT}s）"
fi

if [ "$FAIL" -ne 0 ]; then
  echo "回滚断言未通过：请检查 $ENV_FILE（备份 $BACKUP 可回退）" >&2
  exit 1
fi
echo "回滚断言全部通过；v2 侧本地数据保留，回滚期间 v2 新会话在网关侧不可见（S8-D3 不双写）"
