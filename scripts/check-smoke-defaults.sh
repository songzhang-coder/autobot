#!/usr/bin/env bash
# 校验 scripts/smoke.sh 的部署发现契约（CI 门禁，只读）。
#
# 覆盖：
#   - 脚本语法（bash -n）；
#   - 显式 --deploy-dir 不存在时中文报错且退出码 2；
#   - 无部署目录且未传 --pidfile/--log 时中文报错且退出码 2（不再静默 SKIP）；
#   - 默认参数契约（AUTOBOT_DEPLOY_DIR / --deploy-dir / quickstart pid 名）。
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
SMOKE="${ROOT_DIR}/scripts/smoke.sh"
FAIL=0

pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*" >&2; FAIL=1; }

bash -n "${SMOKE}" && pass "bash -n scripts/smoke.sh" || fail "bash -n scripts/smoke.sh"

# 1) 显式部署目录不存在：退出码 2，且提示部署目录。
out="$(bash "${SMOKE}" --deploy-dir /nonexistent-p29-smoke 2>&1)" && rc=0 || rc=$?
if [ "${rc}" -eq 2 ] && printf '%s' "${out}" | grep -q "部署目录不存在"; then
  pass "--deploy-dir 不存在时 rc=2 且中文报错"
else
  fail "--deploy-dir 不存在时 rc=${rc}（期望 2）或文案缺失"
fi

# 2) 空目录（无 .autobot、无 ../autoai-deploy）：退出码 2，且提示未发现部署目录。
TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "${TMP_ROOT}"' EXIT
mkdir -p "${TMP_ROOT}/scripts"
cp "${SMOKE}" "${TMP_ROOT}/scripts/smoke.sh"
out="$(cd "${TMP_ROOT}" && bash scripts/smoke.sh 2>&1)" && rc=0 || rc=$?
if [ "${rc}" -eq 2 ] && printf '%s' "${out}" | grep -q "未发现部署目录"; then
  pass "无部署目录时 rc=2 且中文报错（不再静默 SKIP）"
else
  fail "无部署目录时 rc=${rc}（期望 2）或文案缺失"
fi

# 3) 默认参数契约。
for needle in "AUTOBOT_DEPLOY_DIR" "--deploy-dir" "quickstart-gateway.pid" "AUTOBOT_CHECK_DIR"; do
  if grep -qF -- "${needle}" "${SMOKE}"; then
    pass "smoke.sh 含 ${needle}"
  else
    fail "smoke.sh 缺少 ${needle}"
  fi
done

# 4) 文档写明 --deploy-dir 用法。
for doc in "${ROOT_DIR}/docs/release-checklist.md" "${ROOT_DIR}/docs/self-hosting.md" "${ROOT_DIR}/docs/self-hosting.en.md"; do
  if grep -qF -- "--deploy-dir" "${doc}"; then
    pass "$(basename "${doc}") 写明 --deploy-dir"
  else
    fail "$(basename "${doc}") 未写 --deploy-dir"
  fi
done

# 5) --json 输出结构与计数校验，且默认文本模式不受影响。
FAKE_DEPLOY="${TMP_ROOT}/fake-deploy"
mkdir -p "${FAKE_DEPLOY}/logs"
echo "999999" > "${FAKE_DEPLOY}/gateway.pid"
: > "${FAKE_DEPLOY}/logs/gateway.log"
json_out="$(bash "${SMOKE}" --deploy-dir "${FAKE_DEPLOY}" --base-url "http://127.0.0.1:1" --json 2>/dev/null)" && jrc=0 || jrc=$?
if [ "${jrc}" -eq 1 ] && python3 - "${json_out}" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert set(d.keys()) == {"ok", "pass", "fail", "skip", "checks"}
assert isinstance(d["ok"], bool) and d["ok"] is (d["fail"] == 0)
assert d["fail"] > 0 and d["ok"] is False
assert len(d["checks"]) == d["pass"] + d["fail"] + d["skip"]
assert all(
    isinstance(c.get("name"), str) and c["name"]
    and c.get("status") in ("PASS", "FAIL", "SKIP")
    and isinstance(c.get("detail"), str)
    for c in d["checks"]
)
PY
then
  pass "smoke.sh --json 输出合法 JSON 且字段/计数与 checks 一致"
else
  fail "smoke.sh --json 校验失败 (rc=${jrc})"
fi

text_out="$(bash "${SMOKE}" --deploy-dir "${FAKE_DEPLOY}" --base-url "http://127.0.0.1:1" 2>/dev/null)" && trc=0 || trc=$?
if [ "${trc}" -eq 1 ] && printf '%s' "${text_out}" | grep -q "== autobot smoke check ==" && printf '%s' "${text_out}" | grep -q "== summary:"; then
  pass "smoke.sh 默认文本模式输出未受 --json 影响"
else
  fail "smoke.sh 默认文本模式输出异常 (rc=${trc})"
fi

if [ "${FAIL}" -ne 0 ]; then
  echo "== check-smoke-defaults: FAIL ==" >&2
  exit 1
fi
echo "== check-smoke-defaults: PASS =="
