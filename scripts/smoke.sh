#!/usr/bin/env bash
# autobot 只读发布自检脚本（smoke check）
#
# 适用范围：
#   - 对已部署 / 已启动的 autobot 网关做部署后验收（本地或本机端口）。
#   - 只发出 GET 请求并读取本地文件 / 进程信息，用于确认网关、静态资源、runtime 制品与进程状态一致。
#
# 明确不做：
#   - 不写数据库、不创建/修改助手或会话、不登录、不获取 Cookie、不重启或停止任何进程；
#   - 不修改网关环境变量、配置、日志或部署目录中的任何文件（仅只读）。
#
# 用法：
#   scripts/smoke.sh [--base-url URL] [--deploy-dir DIR] [--static-dir DIR] [--server-file FILE]
#                    [--runtime-file FILE] [--log FILE] [--pidfile FILE]
#                    [--log-tail N] [--max-log-errors N] [--json]
#
# 部署发现（推荐）：--deploy-dir DIR 或 AUTOBOT_DEPLOY_DIR；会读取 $DIR/gateway.pid、
#   $DIR/logs/gateway.log，并从 $DIR/../autoai-check（或 AUTOBOT_CHECK_DIR）取 server/web/runtime。
#   未传参时依次尝试仓库 .autobot/quickstart-gateway.pid、上一级 ../autoai-deploy/gateway.pid。
#   找不到任何部署目录且未显式传 --pidfile/--log 时，打印中文错误并以 2 退出，避免误读仓库旧默认路径。
#
# 退出码：全部检查 PASS 返回 0；任一 FAIL 返回 1；参数/部署发现错误返回 2。

set -u

JSON_MODE=0
CHECKS_FILE=""

record_check() {
  # $1 = status (PASS|FAIL|SKIP), $2 = message
  if [ -n "${CHECKS_FILE}" ]; then
    printf '%s\t%s\n' "$1" "$2" >> "${CHECKS_FILE}"
  fi
}

# 日志函数先定义：部署发现阶段就会用 info。
pass() { PASS=$((PASS + 1)); record_check "PASS" "$*"; [ "${JSON_MODE}" -eq 1 ] || echo "PASS  $*"; }
fail() { FAIL=$((FAIL + 1)); record_check "FAIL" "$*"; [ "${JSON_MODE}" -eq 1 ] || echo "FAIL  $*"; }
skip() { SKIP=$((SKIP + 1)); record_check "SKIP" "$*"; [ "${JSON_MODE}" -eq 1 ] || echo "SKIP  $*"; }
info() { [ "${JSON_MODE}" -eq 1 ] || echo "INFO  $*"; }

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

BASE_URL="${AUTOBOT_BASE_URL:-http://127.0.0.1:18080}"
STATIC_DIR="${AUTOBOT_STATIC_DIR:-}"
SERVER_FILE="${AUTOBOT_SERVER_FILE:-}"
RUNTIME_FILE="${AUTOBOT_RUNTIME_FILE:-}"
LOG_FILE="${AUTOBOT_LOG_FILE:-}"
PID_FILE="${AUTOBOT_PIDFILE:-}"
DEPLOY_DIR="${AUTOBOT_DEPLOY_DIR:-}"
CHECK_DIR="${AUTOBOT_CHECK_DIR:-}"
LOG_TAIL=500
MAX_LOG_ERRORS=-1

while [ $# -gt 0 ]; do
  case "$1" in
    --base-url) BASE_URL="${2:-}"; shift 2 ;;
    --deploy-dir) DEPLOY_DIR="${2:-}"; shift 2 ;;
    --static-dir) STATIC_DIR="${2:-}"; shift 2 ;;
    --server-file) SERVER_FILE="${2:-}"; shift 2 ;;
    --runtime-file) RUNTIME_FILE="${2:-}"; shift 2 ;;
    --log) LOG_FILE="${2:-}"; shift 2 ;;
    --pidfile) PID_FILE="${2:-}"; shift 2 ;;
    --log-tail) LOG_TAIL="${2:-500}"; shift 2 ;;
    --max-log-errors) MAX_LOG_ERRORS="${2:--1}"; shift 2 ;;
    --json) JSON_MODE=1; shift ;;
        -h|--help) sed -n '2,22p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

# 部署目录发现：显式 --deploy-dir / AUTOBOT_DEPLOY_DIR 优先；否则自动找 quickstart 或同盘部署目录。
if [ -n "${DEPLOY_DIR}" ]; then
  if [ ! -d "${DEPLOY_DIR}" ]; then
    echo "错误：部署目录不存在: ${DEPLOY_DIR}" >&2
    exit 2
  fi
  if [ ! -f "${DEPLOY_DIR}/gateway.pid" ]; then
    echo "错误：部署目录缺少 gateway.pid: ${DEPLOY_DIR}" >&2
    echo "请确认 --deploy-dir 指向包含 gateway.pid 的部署目录。" >&2
    exit 2
  fi
  [ -n "${PID_FILE}" ] || PID_FILE="${DEPLOY_DIR}/gateway.pid"
  [ -n "${LOG_FILE}" ] || LOG_FILE="${DEPLOY_DIR}/logs/gateway.log"
  [ -n "${CHECK_DIR}" ] || CHECK_DIR="${DEPLOY_DIR}/../autoai-check"
else
  if [ -z "${PID_FILE}" ] && [ -f "${ROOT_DIR}/.autobot/quickstart-gateway.pid" ]; then
    PID_FILE="${ROOT_DIR}/.autobot/quickstart-gateway.pid"
    [ -n "${LOG_FILE}" ] || LOG_FILE="${ROOT_DIR}/.autobot/quickstart-gateway.log"
  fi
  if [ -z "${PID_FILE}" ] && [ -z "${LOG_FILE}" ]; then
    for cand in "${ROOT_DIR}/../autoai-deploy"; do
      if [ -f "${cand}/gateway.pid" ]; then
        PID_FILE="${cand}/gateway.pid"
        LOG_FILE="${cand}/logs/gateway.log"
        [ -n "${CHECK_DIR}" ] || CHECK_DIR="${cand}/../autoai-check"
        info "自动发现部署目录: ${cand}"
        break
      fi
    done
  fi
  if [ -z "${PID_FILE}" ] && [ -z "${LOG_FILE}" ]; then
    echo "错误：未发现部署目录（gateway.pid/日志）。" >&2
    echo "请用 --deploy-dir <部署目录> 或设置 AUTOBOT_DEPLOY_DIR；也可显式传 --pidfile/--log。" >&2
    exit 2
  fi
fi

if [ -z "${STATIC_DIR}" ]; then
  if [ -n "${CHECK_DIR}" ] && [ -d "${CHECK_DIR}/dist/web" ]; then
    STATIC_DIR="${CHECK_DIR}/dist/web"
  else
    STATIC_DIR="${ROOT_DIR}/dist/web"
  fi
fi
if [ -z "${SERVER_FILE}" ]; then
  if [ -n "${CHECK_DIR}" ] && [ -f "${CHECK_DIR}/dist/server/agent-go" ]; then
    SERVER_FILE="${CHECK_DIR}/dist/server/agent-go"
  else
    SERVER_FILE="${ROOT_DIR}/dist/server/agent-go"
  fi
fi
if [ -z "${RUNTIME_FILE}" ]; then
  if [ -n "${CHECK_DIR}" ] && [ -f "${CHECK_DIR}/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64" ]; then
    RUNTIME_FILE="${CHECK_DIR}/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64"
  else
    RUNTIME_FILE="${ROOT_DIR}/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64"
  fi
fi

BASE_URL="${BASE_URL%/}"
PASS=0
FAIL=0
SKIP=0

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  fi
}

http_get() {
  # $1 = URL; $2 = body output file
  curl -sS --max-time 10 -o "$2" -w '%{http_code}' "$1" 2>/dev/null || echo "000"
}

TMP_DIR="$(mktemp -d)"
CHECKS_FILE="${TMP_DIR}/checks.tsv"
: > "${CHECKS_FILE}"
trap 'rm -rf "${TMP_DIR}"' EXIT

json_get() {
  # $1 = file, $2 = python expression using d (parsed JSON)
  python3 - "$1" "$2" <<'PY' 2>/dev/null
import json, sys
try:
    d = json.load(open(sys.argv[1], encoding='utf-8'))
except Exception:
    print("")
    sys.exit(0)
try:
    v = eval(sys.argv[2], {"d": d})  # noqa: S307 - fixed expressions from this script
except Exception:
    v = ""
if isinstance(v, bool):
    print("true" if v else "false")
elif v is None:
    print("")
else:
    print(v)
PY
}

[ "${JSON_MODE}" -eq 1 ] || echo "== autobot smoke check =="
info "base-url=${BASE_URL}"

# 1. /healthz 200 且 ok
code="$(http_get "${BASE_URL}/healthz" "${TMP_DIR}/healthz.json")"
ok="$(json_get "${TMP_DIR}/healthz.json" "d.get('ok') is True")"
if [ "$code" = "200" ] && [ "$ok" = "true" ]; then
  pass "/healthz 200 ok=true"
else
  fail "/healthz (http=${code}, ok=${ok:-<empty>})"
fi

# 2. GET / 200 且哈希与本地 index.html 一致
code="$(http_get "${BASE_URL}/" "${TMP_DIR}/index.html")"
if [ "$code" != "200" ]; then
  fail "GET / http=${code}"
elif [ ! -f "${STATIC_DIR}/index.html" ]; then
  fail "GET / 本地 index.html 不存在: ${STATIC_DIR}/index.html"
else
  remote_sha="$(sha256_file "${TMP_DIR}/index.html")"
  local_sha="$(sha256_file "${STATIC_DIR}/index.html")"
  if [ "${remote_sha}" = "${local_sha}" ]; then
    pass "GET / 200 sha256=${remote_sha} 与本地一致"
  else
    fail "GET / sha256 不一致 remote=${remote_sha} local=${local_sha}"
  fi
fi

# 3. /settings/models 200
code="$(http_get "${BASE_URL}/settings/models" "${TMP_DIR}/models.html")"
if [ "$code" = "200" ]; then
  pass "/settings/models 200"
else
  fail "/settings/models http=${code}"
fi

# 4. /api/nope 404
code="$(http_get "${BASE_URL}/api/nope" "${TMP_DIR}/nope.json")"
if [ "$code" = "404" ]; then
  pass "/api/nope 404"
else
  fail "/api/nope http=${code}（期望 404）"
fi

# 5. runtime version/sha256 与本地制品一致
code="$(http_get "${BASE_URL}/api/runtime/version?os=linux&arch=x64" "${TMP_DIR}/rtver.json")"
if [ "$code" != "200" ]; then
  fail "/api/runtime/version http=${code}"
elif [ ! -f "${RUNTIME_FILE}" ]; then
  fail "本地 runtime 制品不存在: ${RUNTIME_FILE}"
else
  local_rt_sha="$(sha256_file "${RUNTIME_FILE}")"
  local_rt_ver=""
  manifest="${RUNTIME_FILE}.json"
  if [ -f "${manifest}" ]; then
    local_rt_ver="$(json_get "${manifest}" "d.get('version','')")"
  fi
  remote_rt_ver="$(json_get "${TMP_DIR}/rtver.json" "d.get('version','')")"
  remote_rt_sha="$(json_get "${TMP_DIR}/rtver.json" "d.get('sha256','')")"
  if [ -z "${local_rt_ver}" ]; then
    fail "本地 runtime 清单缺失或无 version: ${manifest}"
  elif [ "${remote_rt_ver}" = "${local_rt_ver}" ] && [ "${remote_rt_sha}" = "${local_rt_sha}" ]; then
    pass "/api/runtime/version version=${remote_rt_ver} sha256=${remote_rt_sha} 与本地一致"
  else
    fail "/api/runtime/version 不一致 remote=${remote_rt_ver}/${remote_rt_sha} local=${local_rt_ver}/${local_rt_sha}"
  fi
fi

# 6. /api/llm/status 未登录 401（不带任何 Cookie）
code="$(http_get "${BASE_URL}/api/llm/status" "${TMP_DIR}/status.json")"
if [ "$code" = "401" ]; then
  pass "/api/llm/status 未登录 401"
else
  fail "/api/llm/status 未登录 http=${code}（期望 401）"
fi

# 7. pidfile 进程存活且 cmdline 含 agent-go
if [ ! -f "${PID_FILE}" ]; then
  skip "pidfile 不存在: ${PID_FILE}"
else
  pid="$(tr -d '[:space:]' < "${PID_FILE}")"
  if [ -z "${pid}" ] || ! kill -0 "${pid}" 2>/dev/null; then
    fail "pidfile 进程未存活: ${PID_FILE} (pid=${pid})"
  else
    cmdline="$(tr '\0' ' ' < "/proc/${pid}/cmdline" 2>/dev/null || true)"
    case "${cmdline}" in
      *agent-go*)
        pass "pidfile 进程存活 pid=${pid} cmdline 含 agent-go"
        if [ -n "${SERVER_FILE}" ] && [ -f "${SERVER_FILE}" ]; then
          exe="$(readlink -f "/proc/${pid}/exe" 2>/dev/null || true)"
          want="$(readlink -f "${SERVER_FILE}" 2>/dev/null || true)"
          if [ -n "${exe}" ] && [ -n "${want}" ]; then
            if [ "${exe}" = "${want}" ]; then
              info "server 文件一致: ${SERVER_FILE} sha256=$(sha256_file "${SERVER_FILE}")"
            else
              info "server 文件与运行进程 exe 不同: proc=${exe} file=${want}"
            fi
          fi
        fi
        ;;
      *) fail "pid=${pid} cmdline 不含 agent-go: ${cmdline}" ;;
    esac
  fi
fi

# 8. 日志尾部错误计数（只读报告；--max-log-errors 可设上限判失败）
if [ ! -f "${LOG_FILE}" ]; then
  skip "日志文件不存在: ${LOG_FILE}"
else
  err_count="$(tail -n "${LOG_TAIL}" "${LOG_FILE}" 2>/dev/null | grep -cE 'level=ERROR|panic|FATAL' || true)"
  if [ "${MAX_LOG_ERRORS}" -ge 0 ] && [ "${err_count}" -gt "${MAX_LOG_ERRORS}" ]; then
    fail "日志尾部 ${LOG_TAIL} 行错误计数=${err_count} > 上限 ${MAX_LOG_ERRORS} (${LOG_FILE})"
  else
    info "日志尾部 ${LOG_TAIL} 行 level=ERROR|panic|FATAL 计数=${err_count} (${LOG_FILE})"
  fi
fi

if [ "${JSON_MODE}" -eq 1 ]; then
  python3 - "${CHECKS_FILE}" "${PASS}" "${FAIL}" "${SKIP}" <<'PY'
import json, sys

checks_path, p_cnt, f_cnt, s_cnt = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])
checks = []
with open(checks_path, encoding="utf-8") as fh:
    for raw in fh:
        raw = raw.rstrip("\r\n")
        if not raw or "\t" not in raw:
            continue
        status, detail = raw.split("\t", 1)
        if detail.startswith("GET /"):
            name = "GET /"
        else:
            name = detail.split(" ", 1)[0]
        checks.append({"name": name, "status": status, "detail": detail})

print(json.dumps({
    "ok": f_cnt == 0,
    "pass": p_cnt,
    "fail": f_cnt,
    "skip": s_cnt,
    "checks": checks,
}, ensure_ascii=False))
PY
else
  echo "== summary: PASS=${PASS} FAIL=${FAIL} SKIP=${SKIP} =="
fi
if [ "${FAIL}" -gt 0 ]; then
  exit 1
fi
exit 0
