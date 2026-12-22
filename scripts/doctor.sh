#!/usr/bin/env bash
# autobot 用户侧一键自检（O8b / R17）
#
# 面向「装好之后怎么确认没问题」：一条命令汇总 runtime 自检、网关 /healthz、可选 /metrics、
# 本地配置/schema/令牌/端口。**只读**：不写库、不取锁、不重启任何服务、不起临时服务。
#
# 用法：
#   bash scripts/doctor.sh                          # 全部用默认值
#   bash scripts/doctor.sh --json                   # 机读输出（stdout 只有 JSON）
#   bash scripts/doctor.sh --config ~/.autoai/config.json \
#        --runtime-bin /path/to/autoai-runtime \
#        --gateway-url http://127.0.0.1:8765 --metrics-token "$WS_METRICS_TOKEN"
#
# 选项：
#   --config PATH           runtime 配置（默认 $AUTOAI_CONFIG，否则 ~/.autoai/config.json）
#   --runtime-bin PATH      runtime 二进制（默认 $WS_AGENTS_ROOT/runtime-artifacts/autoai-runtime-<os>-<arch>，再退 PATH）
#   --ws-agents-root DIR    工作区根（默认 $WS_AGENTS_ROOT，再退 ~/.ws-agents）
#   --gateway-url URL       网关地址（默认 http://127.0.0.1:8765）
#   --metrics-token TOKEN   /metrics 令牌（默认 $WS_METRICS_TOKEN；未设置则该项记「未启用」）
#   --expected-schema N     期望的本地库 schema 版本（默认不校验具体值，只要求 runtime 自检通过）
#   --timeout SEC           curl 超时（默认 5）
#   --json                  输出稳定 JSON：{ok, checks:[{id,status,message,fix}], exitCode}
#   -h, --help              显示本帮助
#
# 退出码：0 没有 FAIL（允许 WARN）；1 至少一项 FAIL；2 用法/内部错误。
#
# 关联：runtime 侧六项自检见 docs/v2-ops.md §3；安全检查见 §8；备份恢复演练见 §9；
# 告警规则模板见 docs/alert-rules.md 与 docs/v2-ops.md §10。

set -euo pipefail

GATEWAY_URL="http://127.0.0.1:8765"
CONFIG_PATH=""
RUNTIME_BIN=""
WS_AGENTS_ROOT="${WS_AGENTS_ROOT:-}"
METRICS_TOKEN="${WS_METRICS_TOKEN:-}"
EXPECTED_SCHEMA=""
JSON_OUT=0
TIMEOUT_SEC=5

usage() {
  cat <<'EOF'
autobot 一键自检（只读，不改任何服务）

用法：
  bash scripts/doctor.sh [选项]

选项：
  --config PATH           runtime 配置路径（默认 $AUTOAI_CONFIG，否则 ~/.autoai/config.json）
  --runtime-bin PATH      runtime 二进制路径（默认 $WS_AGENTS_ROOT/runtime-artifacts/autoai-runtime-<os>-<arch>，再退 PATH）
  --ws-agents-root DIR    工作区根目录（默认 $WS_AGENTS_ROOT，否则 ~/.ws-agents）
  --gateway-url URL       网关地址（默认 http://127.0.0.1:8765）
  --metrics-token TOKEN   /metrics 的 Bearer 令牌（默认 $WS_METRICS_TOKEN；不设则该项只提示「未启用」）
  --expected-schema N     期望的本地库 schema 版本（不传则只依赖 runtime 自检结论）
  --timeout SEC           HTTP 超时秒数（默认 5）
  --json                  输出 JSON：{ok, checks:[{id,status,message,fix}], exitCode}
  -h, --help              显示本帮助

退出码：
  0  没有 FAIL（可能有 WARN）
  1  至少一项 FAIL（按每项「修法」处理即可）
  2  用法错误或内部错误（参数缺失、python3/curl 不可用等）

常见修法速查：
  找不到 runtime     把 Release 的 runtime 制品放到 $WS_AGENTS_ROOT/runtime-artifacts/
                     （见 docs/self-hosting.md §4.5），或用 --runtime-bin 指定路径
  旧 schema          该库需要迁移：先跑一次 `autoai-runtime --v2-daemon --config <配置>`
                     或 `--v2-selftest`，迁移后重新自检
  /healthz 不可达    网关没起或端口不对：./scripts/quickstart.sh，或 --gateway-url 指定实际地址
  /metrics 401       网关未设置 WS_METRICS_TOKEN 或令牌不一致（默认关闭，属正常）
  token 文件权限      chmod 600 <tokenFile>（属主为运行用户），不要把令牌提交进仓库
  端口被占用         换端口（WS_PORT=18765 ./scripts/quickstart.sh）或停掉占用进程
EOF
}

die_usage() {
  echo "doctor.sh: $*" >&2
  echo "用 --help 查看用法。" >&2
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --config)            [ $# -ge 2 ] || die_usage "--config 需要一个路径"; CONFIG_PATH="$2"; shift 2 ;;
    --runtime-bin)       [ $# -ge 2 ] || die_usage "--runtime-bin 需要一个路径"; RUNTIME_BIN="$2"; shift 2 ;;
    --ws-agents-root)    [ $# -ge 2 ] || die_usage "--ws-agents-root 需要一个目录"; WS_AGENTS_ROOT="$2"; shift 2 ;;
    --gateway-url)       [ $# -ge 2 ] || die_usage "--gateway-url 需要一个 URL"; GATEWAY_URL="$2"; shift 2 ;;
    --metrics-token)     [ $# -ge 2 ] || die_usage "--metrics-token 需要一个令牌"; METRICS_TOKEN="$2"; shift 2 ;;
    --expected-schema)   [ $# -ge 2 ] || die_usage "--expected-schema 需要数字"; EXPECTED_SCHEMA="$2"; shift 2 ;;
    --timeout)           [ $# -ge 2 ] || die_usage "--timeout 需要秒数"; TIMEOUT_SEC="$2"; shift 2 ;;
    --json)              JSON_OUT=1; shift ;;
    -h|--help)           usage; exit 0 ;;
    *)                   die_usage "未知参数 $1" ;;
  esac
done

if [ -z "$CONFIG_PATH" ]; then
  if [ -n "${AUTOAI_CONFIG:-}" ]; then
    CONFIG_PATH="$AUTOAI_CONFIG"
  else
    CONFIG_PATH="$HOME/.autoai/config.json"
  fi
fi
if [ -z "$WS_AGENTS_ROOT" ]; then
  WS_AGENTS_ROOT="$HOME/.ws-agents"
fi
if [ ! -x "$(command -v curl 2>/dev/null)" ]; then
  die_usage "找不到 curl；先安装 curl（Debian/Ubuntu: sudo apt-get install -y curl）"
fi
if [ ! -x "$(command -v python3 2>/dev/null)" ]; then
  die_usage "找不到 python3；doctor.sh 需要 python3 解析 JSON（Debian/Ubuntu: sudo apt-get install -y python3）"
fi

IDS=()
STATUSES=()
MESSAGES=()
FIXES=()

record() { # id status message fix
  IDS+=("$1"); STATUSES+=("$2"); MESSAGES+=("$3"); FIXES+=("${4:-}")
}

sanitize() { printf '%s' "$1" | tr '\n\t\r' '   '; }

# 状态着色（仅文本模式、stdout 是终端时）
if [ "$JSON_OUT" -eq 0 ] && [ -t 1 ]; then
  C_G=$'\033[32m'; C_Y=$'\033[33m'; C_R=$'\033[31m'; C_0=$'\033[0m'
else
  C_G=""; C_Y=""; C_R=""; C_0=""
fi

print_result() { # id status message fix
  local id="$1" st="$2" msg="$3" fix="${4:-}" color=""
  case "$st" in
    PASS) color="$C_G" ;;
    WARN) color="$C_Y" ;;
    FAIL) color="$C_R" ;;
  esac
  printf '%s%-4s%s %-18s %s\n' "$color" "$st" "$C_0" "$id" "$msg"
  if [ -n "$fix" ] && [ "$st" != "PASS" ]; then
    printf '      修法: %s\n' "$fix"
  fi
}

# 1) runtime 二进制：--runtime-bin → $WS_AGENTS_ROOT/runtime-artifacts/autoai-runtime-<os>-<arch> → PATH
detect_artifact_name() {
  local os arch
  case "$(uname -s)" in
    Linux)  os="linux" ;;
    Darwin) os="darwin" ;;
    *)      os="$(uname -s | tr '[:upper:]' '[:lower:]')" ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) arch="x64" ;;
    aarch64|arm64) arch="arm64" ;;
    *) arch="$(uname -m)" ;;
  esac
  printf 'autoai-runtime-%s-%s' "$os" "$arch"
}

RUNTIME_SOURCE=""
RUNTIME_CANDIDATE=""
if [ -n "$RUNTIME_BIN" ]; then
  RUNTIME_CANDIDATE="$RUNTIME_BIN"; RUNTIME_SOURCE="--runtime-bin"
else
  RUNTIME_CANDIDATE="$WS_AGENTS_ROOT/runtime-artifacts/$(detect_artifact_name)"
  RUNTIME_SOURCE="$WS_AGENTS_ROOT/runtime-artifacts"
fi

RUNTIME_PATH=""
RUNTIME_SEARCHED=""
if [ -n "$RUNTIME_BIN" ]; then
  # 显式指定时不做静默回退：路径写错就 FAIL，避免「看起来能跑但用的是别的 runtime」。
  RUNTIME_SEARCHED="--runtime-bin $RUNTIME_BIN"
  [ -x "$RUNTIME_BIN" ] && RUNTIME_PATH="$RUNTIME_BIN"
else
  RUNTIME_SEARCHED="$RUNTIME_CANDIDATE 与 PATH"
  if [ -x "$RUNTIME_CANDIDATE" ]; then
    RUNTIME_PATH="$RUNTIME_CANDIDATE"
  elif command -v autoai-runtime >/dev/null 2>&1; then
    RUNTIME_PATH="$(command -v autoai-runtime)"
    RUNTIME_SOURCE="PATH"
  fi
fi

if [ -n "$RUNTIME_PATH" ]; then
  ver="$("$RUNTIME_PATH" --version 2>/dev/null | head -1 || true)"
  record "runtime-bin" PASS "找到 runtime：$RUNTIME_PATH（来源 $RUNTIME_SOURCE${ver:+；$ver}）"
else
  record "runtime-bin" FAIL "找不到可执行的 runtime（查过 $RUNTIME_SEARCHED）" \
    "把 Release 的 $(detect_artifact_name)（及 .json）放到 $WS_AGENTS_ROOT/runtime-artifacts/，或用 --runtime-bin 指定；下载方式见 docs/self-hosting.md §4.5"
fi

# 2) 配置解析 + 3) runtime 自检 + 4) schema
CFG_OK=0
CFG_ERR=""
CFG_TOKEN_ENABLED=""
CFG_TOKEN_FILE=""
CFG_TOKEN_ENV=""
CFG_DBPATH=""
if [ -f "$CONFIG_PATH" ]; then
  cfg_out="$(python3 - "$CONFIG_PATH" <<'PY' 2>&1 || true
import json, sys
p = sys.argv[1]
try:
    with open(p, encoding="utf-8") as f:
        v = json.load(f)
except Exception as e:
    print("PARSE:%s" % e); sys.exit(0)
b = v.get("v2bot")
if not isinstance(b, dict):
    print("NOV2BOT"); sys.exit(0)
node = b.get("node") or {}
print("OK")
print("ENABLED=%s" % ("true" if node.get("enabled") else "false"))
print("TOKENFILE=%s" % (node.get("tokenFile") or ""))
print("TOKENENV=%s" % (node.get("tokenEnv") or ""))
print("DBPATH=%s" % (b.get("dbPath") or ""))
PY
)"
  case "$cfg_out" in
    OK*) CFG_OK=1
         CFG_TOKEN_ENABLED="$(printf '%s\n' "$cfg_out" | sed -n 's/^ENABLED=//p')"
         CFG_TOKEN_FILE="$(printf '%s\n' "$cfg_out" | sed -n 's/^TOKENFILE=//p')"
         CFG_TOKEN_ENV="$(printf '%s\n' "$cfg_out" | sed -n 's/^TOKENENV=//p')"
         CFG_DBPATH="$(printf '%s\n' "$cfg_out" | sed -n 's/^DBPATH=//p')" ;;
    PARSE:*) CFG_ERR="配置不是合法 JSON：${cfg_out#PARSE:}" ;;
    NOV2BOT) CFG_ERR="配置缺少 v2bot 块" ;;
    *) CFG_ERR="$cfg_out" ;;
  esac
  if [ "$CFG_OK" -eq 1 ]; then
    record "runtime-config" PASS "配置可解析：$CONFIG_PATH"
  else
    record "runtime-config" FAIL "配置不可用：$CONFIG_PATH（$CFG_ERR）" \
      "修好 $CONFIG_PATH 的 JSON（至少要有 v2bot 块与 v2bot.llm.baseUrl/model），或删掉后按 docs/v2-ops.md 示例重新生成"
  fi
else
  record "runtime-config" WARN "配置不存在：$CONFIG_PATH（尚未初始化）" \
    "首次使用按 docs/v2-ops.md 的示例写一份配置，或用 --config 指定已有文件"
fi

# 3) runtime --v2-doctor
if [ -z "$RUNTIME_PATH" ]; then
  record "runtime-doctor" WARN "跳过：没有可用 runtime"
elif [ "$CFG_OK" -ne 1 ]; then
  record "runtime-doctor" WARN "跳过：配置不可用"
else
  doc_rc=0
  doc_out="$(env -i PATH="$PATH" HOME="$HOME" LANG=C.UTF-8 "$RUNTIME_PATH" \
    --v2-doctor --config "$CONFIG_PATH" 2>&1)" || doc_rc=$?
  summary="$(printf '%s\n' "$doc_out" | grep -E '^doctor: ' | tail -1 || true)"
  fails="$(printf '%s\n' "$doc_out" | grep -E '^\[FAIL\]' || true)"
  if [ "$doc_rc" -eq 0 ]; then
    record "runtime-doctor" PASS "runtime 自检通过（${summary:-doctor: 0 failed}）"
  else
    record "runtime-doctor" FAIL "runtime 自检有 FAIL（${summary:-exit $doc_rc}）$(printf '%s' "$fails" | tr '\n' ' ' | cut -c1-200)" \
      "看上面 [FAIL] 行：配置/DB/workspace/curl/LLM/锁/凭据到期/outbox 积压，逐项修；旧库先跑 --v2-daemon 或 --v2-selftest 迁移"
  fi
fi

# 4) --v2-status：schema 版本 / 迁移提示
if [ -z "$RUNTIME_PATH" ] || [ "$CFG_OK" -ne 1 ]; then
  record "runtime-schema" WARN "跳过：没有可用 runtime 或配置不可用"
else
  st_err="$(mktemp)"; st_out="$(mktemp)"
  st_rc=0
  env -i PATH="$PATH" HOME="$HOME" LANG=C.UTF-8 "$RUNTIME_PATH" --v2-status --json --config "$CONFIG_PATH" >"$st_out" 2>"$st_err" || st_rc=$?
  err_txt="$(tr '\n' ' ' <"$st_err")"
  if [ "$st_rc" -eq 1 ] && printf '%s' "$err_txt" | grep -q 'needs migration'; then
    ver="$(printf '%s' "$err_txt" | sed -n 's/.*schema version \([0-9][0-9]*\) needs migration.*/\1/p')"
    record "runtime-schema" FAIL "本地库 schema 版本 ${ver:-未知} 需要迁移（runtime 已拒绝读取）" \
      "先跑一次 autoai-runtime --v2-daemon --config $CONFIG_PATH（或 --v2-selftest）触发迁移，再重新自检"
  elif [ "$st_rc" -ne 0 ]; then
    record "runtime-schema" FAIL "读取本地库失败：$(printf '%s' "$err_txt" | cut -c1-200)" \
      "检查配置里的 v2bot.dbPath 与文件权限；库损坏时用最近备份恢复（见 docs/v2-ops.md §9）"
  else
    py="$(python3 - "$st_out" <<'PY' 2>/dev/null || true
import json, sys
try:
    j = json.load(open(sys.argv[1], encoding="utf-8"))
    print("%s\t%s" % (j.get("schemaVersion", 0), (j.get("counts") or {}).get("bots", 0)))
except Exception:
    print("0\t0")
PY
)"
    sv="$(printf '%s' "$py" | cut -f1)"; bots="$(printf '%s' "$py" | cut -f2)"
    if [ "${sv:-0}" = "0" ]; then
      record "runtime-schema" WARN "本地库尚未初始化（schemaVersion=0）" \
        "首次启动会建库：autoai-runtime --v2-daemon --config $CONFIG_PATH；只想先验证可先跑 --v2-selftest"
    elif [ -n "$EXPECTED_SCHEMA" ] && [ "$sv" != "$EXPECTED_SCHEMA" ]; then
      record "runtime-schema" FAIL "schemaVersion=$sv 与期望 $EXPECTED_SCHEMA 不一致" \
        "确认 runtime 与库版本匹配；旧库先迁移（--v2-daemon/--v2-selftest），新库比 runtime 新则换回匹配版本"
    else
      record "runtime-schema" PASS "schemaVersion=$sv（bots=$bots，db=${CFG_DBPATH:-unknown}）"
    fi
  fi
  rm -f "$st_out" "$st_err"
fi

# 5) 节点令牌文件：格式与 0600 权限
if [ "$CFG_OK" -ne 1 ]; then
  record "node-token" WARN "跳过：配置不可用"
elif [ -n "$CFG_TOKEN_ENV" ]; then
  record "node-token" PASS "令牌由环境变量 $CFG_TOKEN_ENV 提供，不落盘"
elif [ -z "$CFG_TOKEN_FILE" ]; then
  if [ "$CFG_TOKEN_ENABLED" = "true" ]; then
    record "node-token" FAIL "node.enabled=true 但没有 node.tokenFile/tokenEnv" \
      "在 $CONFIG_PATH 配 node.tokenFile（0600 文件）或 node.tokenEnv，或把 node.enabled 设为 false（纯离线）"
  else
    record "node-token" PASS "离线模式（node.enabled=false），未配置节点令牌"
  fi
else
  token_path="${CFG_TOKEN_FILE/#\~/$HOME}"
  if [ ! -f "$token_path" ]; then
    if [ "$CFG_TOKEN_ENABLED" = "true" ]; then
      record "node-token" FAIL "令牌文件不存在：$token_path（node.enabled=true）" \
        "生成令牌并写入该文件（chmod 600），或改 node.tokenEnv；网关侧见 docs/v2-ops.md §7"
    else
      record "node-token" WARN "令牌文件不存在：$token_path（node.enabled=false，暂不影响离线运行）" \
        "要连网关时再生成令牌并 chmod 600"
    fi
  else
    perms="$(stat -c '%a' "$token_path" 2>/dev/null || echo '?')"
    case "$perms" in
      600|400) record "node-token" PASS "令牌文件权限 $perms：$token_path" ;;
      *) record "node-token" FAIL "令牌文件权限 $perms（要求 600）：$token_path" \
           "chmod 600 $token_path（属主为运行用户），并确认没被提交进仓库/备份外泄" ;;
    esac
  fi
fi

# 6) 网关 /healthz
HEALTHZ_OK=0
hz_tmp="$(mktemp)"
hz_code="$(curl -sS -m "$TIMEOUT_SEC" -o "$hz_tmp" -w '%{http_code}' "$GATEWAY_URL/healthz" 2>/dev/null || true)"
[ -z "$hz_code" ] && hz_code=000
if [ "$hz_code" = "000" ] || [ "${hz_code:0:1}" != "2" ]; then
  record "gateway-healthz" FAIL "网关不可达：$GATEWAY_URL/healthz（HTTP ${hz_code}）" \
    "确认网关已启动（./scripts/quickstart.sh 或 docker compose）；端口不同就用 --gateway-url 指定；防火墙/反代看 docs/production.md"
else
  hz_json="$(python3 - "$hz_tmp" <<'PY' 2>/dev/null || true
import json, sys
try:
    j = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception as e:
    print("PARSE\t0\t0\t"); raise SystemExit
ok = bool(j.get("ok"))
mods = (j.get("data") or {}).get("modules") or []
bad = [m.get("name", "?") for m in mods if not m.get("ok")]
print("%s\t%d\t%d\t%s" % ("ok" if ok and not bad else "bad", len(mods), len(bad), ",".join(bad)))
PY
)"
  IFS=$'\t' read -r hz_ok hz_total hz_bad hz_names <<<"$hz_json"
  if [ "${hz_ok:-}" = "ok" ]; then
    HEALTHZ_OK=1
    record "gateway-healthz" PASS "网关健康：$GATEWAY_URL（模块 ${hz_total:-0} 个全 ok）"
  elif [ "${hz_ok:-}" = "bad" ]; then
    record "gateway-healthz" FAIL "网关返回模块失败：${hz_names:-未知}（${hz_bad:-?}/${hz_total:-?}）" \
      "按模块名排查：auth/llmconfig/bots/session/runtimepkg/runtime/channel；日志看网关 stderr 或 systemd journal"
  else
    record "gateway-healthz" FAIL "网关 /healthz 响应不是预期 JSON：$GATEWAY_URL/healthz" \
      "确认 URL 指向 autobot 网关（不是别的服务）；反代是否把 /healthz 转给了前端"
  fi
fi
rm -f "$hz_tmp"

# 7) 端口占用：可连但 healthz 不健康 → 被别的进程占用
port_num="$(python3 - "$GATEWAY_URL" <<'PY' 2>/dev/null || echo ""
import sys
from urllib.parse import urlparse
u = urlparse(sys.argv[1])
print(u.port or (443 if u.scheme == "https" else 80))
PY
)"
if [ -z "$port_num" ]; then
  record "gateway-port" WARN "无法解析 --gateway-url 的端口"
else
  conn="$(python3 - "$GATEWAY_URL" <<'PY' 2>/dev/null || echo closed
import socket, sys
from urllib.parse import urlparse
u = urlparse(sys.argv[1]); host = u.hostname or "127.0.0.1"; port = u.port or (443 if u.scheme == "https" else 80)
s = socket.socket(); s.settimeout(2)
try:
    s.connect((host, port)); print("open")
except Exception:
    print("closed")
finally:
    s.close()
PY
)"
  if [ "$conn" = "open" ] && [ "$HEALTHZ_OK" -eq 1 ]; then
    record "gateway-port" PASS "端口 $port_num 可连且是本网关"
  elif [ "$conn" = "open" ]; then
    record "gateway-port" FAIL "端口 $port_num 被其它进程占用（能连上但不是本网关）" \
      "ss -ltnp | grep :$port_num 找到占用进程后停掉，或换端口：WS_PORT=18765 ./scripts/quickstart.sh"
  else
    record "gateway-port" WARN "端口 $port_num 空闲（网关未运行）" \
      "要对外服务就启动网关（./scripts/quickstart.sh 或 docker compose）；本机只用 runtime 可忽略"
  fi
fi

# 8) /metrics（默认关闭；有令牌才拉）
if [ -z "$METRICS_TOKEN" ]; then
  record "gateway-metrics" WARN "未启用（默认关闭）/metrics" \
    "需要指标时在网关设置 WS_METRICS_TOKEN，再用 --metrics-token 或 WS_METRICS_TOKEN 重新自检；见 docs/v2-ops.md §6"
else
  mt_tmp="$(mktemp)"
  mt_code="$(curl -sS -m "$TIMEOUT_SEC" -o "$mt_tmp" -w '%{http_code}' \
    -H "Authorization: Bearer $METRICS_TOKEN" "$GATEWAY_URL/metrics" 2>/dev/null || true)"
  [ -z "$mt_code" ] && mt_code=000
  if [ "$mt_code" = "200" ]; then
    n="$(grep -c '^autobot_v2_node_' "$mt_tmp" 2>/dev/null || echo 0)"
    if [ "${n:-0}" -ge 8 ]; then
      record "gateway-metrics" PASS "/metrics 可读（autobot_v2_node_* ${n} 行）"
    else
      record "gateway-metrics" WARN "/metrics 返回 200 但只看到 ${n} 行 autobot_v2_node_*" \
        "确认网关是 v2 版本且已启用节点指标；见 docs/v2-ops.md §6.2"
    fi
  elif [ "$mt_code" = "401" ]; then
    record "gateway-metrics" FAIL "/metrics 401：网关未设置 WS_METRICS_TOKEN 或令牌不一致" \
      "在网关进程环境里设置 WS_METRICS_TOKEN（并重启网关），用同一值作为 --metrics-token；不打算用指标可忽略此项"
  elif [ "$mt_code" = "404" ]; then
    record "gateway-metrics" WARN "/metrics 404：网关未启用指标（默认行为）" \
      "需要时设置 WS_METRICS_TOKEN 后重启网关；见 docs/v2-ops.md §6.1"
  else
    record "gateway-metrics" FAIL "/metrics 请求失败：HTTP ${mt_code}" \
      "确认 --gateway-url 指向网关且路径未被反代改写"
  fi
  rm -f "$mt_tmp"
fi

# 汇总
PASS_N=0; WARN_N=0; FAIL_N=0
for st in "${STATUSES[@]}"; do
  case "$st" in
    PASS) PASS_N=$((PASS_N + 1)) ;;
    WARN) WARN_N=$((WARN_N + 1)) ;;
    FAIL) FAIL_N=$((FAIL_N + 1)) ;;
  esac
done
exit_code=0
[ "$FAIL_N" -gt 0 ] && exit_code=1

if [ "$JSON_OUT" -eq 1 ]; then
  for i in "${!IDS[@]}"; do
    printf '%s\t%s\t%s\t%s\n' \
      "$(sanitize "${IDS[$i]}")" "$(sanitize "${STATUSES[$i]}")" \
      "$(sanitize "${MESSAGES[$i]}")" "$(sanitize "${FIXES[$i]}")"
  done | python3 -c '
import json, sys
checks = []
for line in sys.stdin:
    line = line.rstrip("\n")
    if not line:
        continue
    parts = line.split("\t")
    while len(parts) < 4:
        parts.append("")
    i, s, m, f = parts[0], parts[1], parts[2], "\t".join(parts[3:])
    checks.append({"id": i, "status": s, "message": m, "fix": f})
fail = sum(1 for c in checks if c["status"] == "FAIL")
print(json.dumps({"ok": fail == 0, "checks": checks, "exitCode": 1 if fail else 0},
                 ensure_ascii=False, indent=2))
'
else
  echo "autobot 自检（只读）：config=$CONFIG_PATH gateway=$GATEWAY_URL"
  echo
  for i in "${!IDS[@]}"; do
    print_result "${IDS[$i]}" "${STATUSES[$i]}" "${MESSAGES[$i]}" "${FIXES[$i]}"
  done
  echo
  echo "doctor.sh: ${PASS_N} passed, ${WARN_N} warn, ${FAIL_N} failed"
  if [ "$FAIL_N" -gt 0 ]; then
    echo "结论：有 $FAIL_N 项 FAIL —— 按上面的「修法」逐项处理后重跑本命令。"
  elif [ "$WARN_N" -gt 0 ]; then
    echo "结论：无 FAIL，${WARN_N} 项 WARN（多数是「网关未启动 / 指标未启用 / 库未初始化」这类可选能力）。"
  else
    echo "结论：全部 PASS，可以正常使用。"
  fi
fi

exit "$exit_code"
