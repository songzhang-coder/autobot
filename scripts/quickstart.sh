#!/usr/bin/env bash
# autobot 一键快速开始（本地开发）
#
# 功能：
# - 检查依赖（bun / go / psql / createdb / 本地 PostgreSQL 工具或可用 PG 连接）
# - 初始化 .env（已存在则不覆盖）
# - 启动一个由本脚本管理的本地开发 PostgreSQL（数据目录默认 ~/.autobot-dev-pg，端口 55432）
# - 按需构建 dist/web、dist/server/agent-go 与 autoai-runtime 制品
# - 后台启动网关并写入 .autobot/quickstart-gateway.pid（只管理本脚本启动的进程）
# - 打印访问地址、本地登录方式与模型配置步骤
#
# 用法：
#   ./scripts/quickstart.sh [--dry-run] [--no-runtime] [--force-build] [--help]
#
# 环境变量（可选）：
#   AUTOBOT_PG_DATA   本地开发 PG 数据目录（默认 $HOME/.autobot-dev-pg）
#   AUTOBOT_PG_PORT   本地开发 PG 端口（默认 55432）
#   DATABASE_URL      已有可用的 PostgreSQL 连接串（设置且可连接时直接复用，不启动本地 PG）
#   WS_PORT           网关端口（优先于 .env；未设置时取 .env 的 WS_PORT，否则 8765）

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

DRY_RUN=0
NO_RUNTIME=0
FORCE_BUILD=0
RUNTIME_SKIPPED=0
PG_DATA="${AUTOBOT_PG_DATA:-$HOME/.autobot-dev-pg}"
PG_PORT="${AUTOBOT_PG_PORT:-55432}"
PG_RUN_DIR="${AUTOBOT_PG_RUN_DIR:-$HOME/.autobot-dev-pg-run}"
PG_LOG_DIR="${HOME}/.autobot-dev-pg-logs"
ENV_FILE="$ROOT/.env"
PID_DIR="$ROOT/.autobot"
PID_FILE="$PID_DIR/quickstart-gateway.pid"
LOG_FILE="$PID_DIR/quickstart-gateway.log"
DB_NAME="autoai"

usage() {
  cat <<'EOF'
用法: ./scripts/quickstart.sh [选项]

选项:
  --dry-run       只打印将执行的步骤与检测结果，不写文件、不启动进程
  --no-runtime    跳过 autoai-runtime 制品构建（没有 runtime 时无法用「添加本机」新建会话）
  --force-build   即使 dist/web、dist/server、runtime 制品已存在也强制重新构建
  --help, -h      显示本帮助

说明:
  - 本脚本只管理自己启动的本地开发 PostgreSQL 与网关；不会停止或修改系统上其它服务。
  - .env 已存在时不会覆盖；已有可连接的 DATABASE_URL 时会复用该 PostgreSQL。
  - 本地登录仅用于本机开发，不要在对外服务上开启 WS_LOCAL_LOGIN。
  - 没有 cargo 时不会直接失败：自动跳过 autoai-runtime 构建，并打印从 GitHub Release
    下载预编译 runtime（二进制 + 同名 .json）与 SHA256 校验命令。
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    --no-runtime) NO_RUNTIME=1 ;;
    --force-build) FORCE_BUILD=1 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
  shift
done

say() { printf '%s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
print_cmd() {
  printf '[dry-run]'
  for arg in "$@"; do printf ' %q' "$arg"; done
  printf '\n'
}
run_cmd() {
  if [ "$DRY_RUN" = "1" ]; then
    print_cmd "$@"
  else
    "$@"
  fi
}

die() {
  echo "错误: $*" >&2
  exit 1
}

need_cmd() {
  local cmd="$1" hint="$2"
  if ! command -v "$cmd" >/dev/null 2>&1; then
    die "缺少依赖 '$cmd'。$hint"
  fi
}

# 打印预编译 runtime 的两文件下载 + SHA256 校验命令（无 cargo / --no-runtime 时使用）。
# 资产命名与 docs/runtime-host.md、README「从 Release 直接下载」保持一致：
#   autoai-runtime-<os>-<arch>[.exe] 与同名 .json（期望 sha256 取 .json 的 sha256 字段）。
print_runtime_download_hint() {
  local os="$1" arch="$2" art_dir="$3"
  local file="autoai-runtime-${os}-${arch}"
  if [ "$os" = "windows" ]; then file="${file}.exe"; fi
  # 版本取 package.json（与网关同版本，alpha 预发布不能用 releases/latest，它只指向正式版）；
  # 读不到时退回 releases/latest。
  local ver base
  ver="$(sed -n 's/^[[:space:]]*"version": *"\([^"]*\)".*/\1/p' "$ROOT/package.json" 2>/dev/null | head -n 1)"
  if [ -n "$ver" ]; then
    base="https://github.com/songzhang-coder/autobot/releases/download/v${ver}"
  else
    base="https://github.com/songzhang-coder/autobot/releases/latest/download"
  fi
  # 实测该版本的 runtime 资产是否存在：alpha 预发布 Release 目前只带 server/web，
  # 直接打印链接会变成 404，所以这里先 HEAD 一次（离线/超时按 000 处理，仅用于提示）。
  local asset_status="000"
  if command -v curl >/dev/null 2>&1; then
    asset_status="$(curl -sIL -o /dev/null -w '%{http_code}' --max-time 5 "$base/$file.json" 2>/dev/null || true)"
    if [ -z "$asset_status" ]; then asset_status="000"; fi
  fi
  say ""
  if [ "$asset_status" = "200" ]; then
    say "可选：从 GitHub Releases 下载与当前网关同版本的预编译 runtime（两文件都要下，放到制品目录后「添加本机」即可用；已实测链接可用）"
  else
    say "可选：从 GitHub Releases 下载与当前网关同版本的预编译 runtime（两文件 + SHA256 校验；下面链接在该版本返回 HTTP $asset_status）"
  fi
  say "  mkdir -p \"$art_dir\" && cd \"$art_dir\""
  say "  curl -fsSLO \"$base/$file\""
  say "  curl -fsSLO \"$base/$file.json\""
  say "  exp=\$(sed -n 's/.*\"sha256\" *: *\"\\([0-9a-f]*\\)\".*/\\1/p' \"$file.json\")"
  say "  got=\$(sha256sum \"$file\" | awk '{print \$1}')   # macOS 用 shasum -a 256 \"$file\""
  say "  [ \"\$exp\" = \"\$got\" ] && echo 'SHA256 OK' || echo 'SHA256 MISMATCH'"
  say "  chmod +x \"$file\"   # Windows 无需 chmod"
  if [ "$asset_status" != "200" ]; then
    say "注意：实测该版本 Release 未附带 runtime 资产（HTTP $asset_status），上面两条 curl 可能 404。这时可以："
    say "  - 安装 Rust 1.96+（https://rustup.rs）后重跑本脚本，本机编译 runtime；或"
    say "  - 先加 --no-runtime 跑起网关，在「添加环境」里用另一台机器的 runtime / SSH 环境；或"
    say "  - 在 https://github.com/songzhang-coder/autobot/releases 里选带 runtime 资产的版本。"
  fi
  say "注意：没有 runtime 时「添加本机」会返回 404，无法新建会话；离线环境请从 Release 资产页手动下载上述两个文件。"
}

step "1/7 检查依赖"
need_cmd bun "请安装 Bun >= 1.4.5：https://bun.sh （curl -fsSL https://bun.sh/install | bash）"
need_cmd go "请安装 Go 1.26+：https://go.dev/dl/"
need_cmd psql "请安装 PostgreSQL 客户端（Debian/Ubuntu: sudo apt-get install postgresql-client；macOS: brew install postgresql@14）"
need_cmd createdb "请安装 PostgreSQL 客户端（Debian/Ubuntu: sudo apt-get install postgresql-client；macOS: brew install postgresql@14）"
need_cmd curl "请安装 curl 用于等待网关健康检查"

if [ "$DRY_RUN" = "1" ]; then
  say "bun: $(command -v bun)"
  say "go:  $(command -v go)"
else
  say "bun: $(bun --version 2>/dev/null || echo unknown)"
  say "go:  $(go version 2>/dev/null | awk '{print $3}' || echo unknown)"
fi

# 读取 .env 中的值（不执行 .env，避免副作用）
read_env_value() {
  local key="$1"
  if [ -f "$ENV_FILE" ]; then
    grep -E "^${key}=" "$ENV_FILE" 2>/dev/null | tail -n 1 | cut -d= -f2- || true
  fi
}

EXISTING_DB_URL="${DATABASE_URL:-$(read_env_value DATABASE_URL)}"
PG_MODE="local"
DB_URL=""
if [ -n "$EXISTING_DB_URL" ] && ! printf '%s' "$EXISTING_DB_URL" | grep -q 'change-me'; then
  if [ "$DRY_RUN" = "1" ]; then
    PG_MODE="external"
    DB_URL="$EXISTING_DB_URL"
    say "检测到 DATABASE_URL（将验证连接并复用已有 PostgreSQL，不启动本地 PG）"
  elif psql "$EXISTING_DB_URL" -qAtc 'SELECT 1' >/dev/null 2>&1; then
    PG_MODE="external"
    DB_URL="$EXISTING_DB_URL"
    say "检测到可用 PostgreSQL 连接，将复用已有数据库（不启动本地 PG）"
  else
    say "检测到 DATABASE_URL 但连接失败，改为启动脚本管理的本地开发 PostgreSQL"
  fi
fi

if [ "$PG_MODE" = "local" ]; then
  need_cmd initdb "未找到可用 PG 连接且缺少 initdb。请安装 PostgreSQL 服务端（Debian/Ubuntu: sudo apt-get install postgresql；macOS: brew install postgresql@14），或设置可用的 DATABASE_URL"
  need_cmd pg_ctl "未找到可用 PG 连接且缺少 pg_ctl。请安装 PostgreSQL 服务端（Debian/Ubuntu: sudo apt-get install postgresql；macOS: brew install postgresql@14），或设置可用的 DATABASE_URL"
  DB_URL="postgres://autoai@127.0.0.1:${PG_PORT}/${DB_NAME}?sslmode=disable"
  PG_MAINT_URL="postgres://autoai@127.0.0.1:${PG_PORT}/postgres?sslmode=disable"
  say "PostgreSQL: 将使用本地开发数据目录 $PG_DATA（端口 $PG_PORT）"
else
  say "PostgreSQL: 复用外部连接"
fi

step "2/7 初始化 .env"
if [ -f "$ENV_FILE" ]; then
  say ".env 已存在，保持不覆盖"
else
  run_cmd cp env.example .env
  if [ "$DRY_RUN" = "1" ]; then
    say "[dry-run] 将把 .env 的 DATABASE_URL 设为本地开发连接（或保留外部连接），并设置 WS_LISTEN=127.0.0.1、WS_LOCAL_LOGIN=1"
  else
    DB_URL_FOR_ENV="$DB_URL" python3 - "$ENV_FILE" <<'PY'
import os, sys
p = sys.argv[1]
url = os.environ["DB_URL_FOR_ENV"]
lines = open(p, encoding="utf-8").read().splitlines()
out = []
for line in lines:
    if line.startswith("DATABASE_URL="):
        out.append("DATABASE_URL=" + url)
    elif line.strip() == "# WS_LISTEN=127.0.0.1":
        out.append("WS_LISTEN=127.0.0.1")
    elif line.strip() == "# WS_LOCAL_LOGIN=1":
        out.append("WS_LOCAL_LOGIN=1")
    else:
        out.append(line)
open(p, "w", encoding="utf-8").write("\n".join(out) + "\n")
PY
    say "已生成 .env（WS_STATIC_DIR=./dist/web，WS_AGENTS_ROOT=./.ws-agents，本机开发默认 WS_LISTEN=127.0.0.1 与 WS_LOCAL_LOGIN=1）"
  fi
fi

if [ "$PG_MODE" = "local" ]; then
  step "3/7 准备本地开发 PostgreSQL"
  if [ ! -d "$PG_DATA" ]; then
    say "数据目录不存在，将初始化：$PG_DATA"
    run_cmd mkdir -p "$PG_DATA"
    run_cmd mkdir -p "$PG_RUN_DIR"
    run_cmd mkdir -p "$PG_LOG_DIR"
    run_cmd initdb -D "$PG_DATA" -U autoai --auth=trust --encoding=UTF8 --no-locale
  else
    say "数据目录已存在，保持不覆盖：$PG_DATA"
  fi
  if [ "$DRY_RUN" = "1" ]; then
    print_cmd pg_ctl -D "$PG_DATA" -l "$PG_LOG_DIR/postgres.log" -o "-p $PG_PORT -c listen_addresses=127.0.0.1 -c unix_socket_directories=$PG_RUN_DIR" start
    print_cmd psql "$DB_URL" -qAtc "SELECT 1 FROM pg_database WHERE datname='$DB_NAME'"
    say "[dry-run] 若数据库 $DB_NAME 不存在，将执行 createdb -h 127.0.0.1 -p $PG_PORT -U autoai $DB_NAME"
  else
    mkdir -p "$PG_RUN_DIR" "$PG_LOG_DIR"
    if ! pg_ctl -D "$PG_DATA" status >/dev/null 2>&1; then
      pg_ctl -D "$PG_DATA" -l "$PG_LOG_DIR/postgres.log" -o "-p $PG_PORT -c listen_addresses=127.0.0.1 -c unix_socket_directories=$PG_RUN_DIR" start >/dev/null
      say "已启动本地开发 PostgreSQL（端口 $PG_PORT，数据目录 $PG_DATA）"
    else
      say "本地开发 PostgreSQL 已在运行（端口 $PG_PORT）"
    fi
    for _ in $(seq 1 30); do
      if psql "$PG_MAINT_URL" -qAtc 'SELECT 1' >/dev/null 2>&1; then break; fi
      sleep 0.5
    done
    if ! psql "$PG_MAINT_URL" -qAtc 'SELECT 1' >/dev/null 2>&1; then
      die "本地 PostgreSQL 未能就绪；请查看日志 $PG_LOG_DIR/postgres.log"
    fi
    if [ "$(psql "$DB_URL" -qAtc "SELECT 1 FROM pg_database WHERE datname='$DB_NAME'" 2>/dev/null || true)" != "1" ]; then
      run_cmd createdb -h 127.0.0.1 -p "$PG_PORT" -U autoai "$DB_NAME"
      say "已创建数据库 $DB_NAME"
    else
      say "数据库 $DB_NAME 已存在，跳过创建"
    fi
  fi
else
  step "3/7 准备本地开发 PostgreSQL"
  say "复用已有 PostgreSQL 连接，跳过本地 PG 启动与建库"
fi

step "4/7 安装依赖并按需构建 web / server / runtime"
say "安装工作区依赖：bun install --frozen-lockfile"
run_cmd bun install --frozen-lockfile

if [ "$FORCE_BUILD" = "1" ]; then
  say "已指定 --force-build，将重新构建 web、server 与 runtime"
fi

if [ "$FORCE_BUILD" = "1" ] || [ ! -f "$ROOT/dist/web/index.html" ]; then
  say "构建 Web 工作台：bun run build:web"
  run_cmd bun run build:web
else
  say "已存在 dist/web/index.html，跳过 build:web（可用 --force-build 强制）"
fi

if [ "$FORCE_BUILD" = "1" ] || [ ! -x "$ROOT/dist/server/agent-go" ] && [ ! -f "$ROOT/dist/server/agent-go.exe" ]; then
  say "构建网关：bun run build:server"
  run_cmd bun run build:server
else
  say "已存在 dist/server/agent-go，跳过 build:server（可用 --force-build 强制）"
fi

# 平台与制品目录：无论是否跳过构建都算出来，收尾提示要用到制品目录。
OS_NAME="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS_NAME" in
  darwin) OS_NAME=darwin ;;
  linux) OS_NAME=linux ;;
  mingw*|msys*|cygwin*) OS_NAME=windows ;;
  *) die "不支持的平台: $OS_NAME" ;;
esac
ARCH_NAME="$(uname -m)"
case "$ARCH_NAME" in
  x86_64|amd64) ARCH_NAME=x64 ;;
  arm64|aarch64) ARCH_NAME=arm64 ;;
  *) die "不支持的架构: $ARCH_NAME" ;;
esac
ART_DIR="$(read_env_value WS_AGENTS_ROOT)"
ART_DIR="${ART_DIR:-./.ws-agents}/runtime-artifacts"
case "$ART_DIR" in
  /*) ;;
  *) ART_DIR="$ROOT/${ART_DIR#./}" ;;
esac
ARTIFACT="$ART_DIR/autoai-runtime-${OS_NAME}-${ARCH_NAME}"
if [ "$OS_NAME" = "windows" ]; then ARTIFACT="${ARTIFACT}.exe"; fi

if [ "$NO_RUNTIME" = "1" ]; then
  RUNTIME_SKIPPED=1
  say "已指定 --no-runtime，跳过 autoai-runtime 制品构建"
  print_runtime_download_hint "$OS_NAME" "$ARCH_NAME" "$ART_DIR"
else
  if [ "$FORCE_BUILD" = "1" ] || [ ! -f "$ARTIFACT" ]; then
    if ! command -v cargo >/dev/null 2>&1; then
      if [ "$FORCE_BUILD" = "1" ]; then
        die "已指定 --force-build，但构建 autoai-runtime 需要 Rust 1.96+（cargo 不在 PATH）。请安装 Rust：https://rustup.rs ，或改用 --no-runtime 跳过 runtime 构建（之后可从 Release 下载预编译 runtime）"
      fi
      RUNTIME_SKIPPED=1
      say "未检测到 cargo：跳过 autoai-runtime 构建（网关与 Web 工作台不受影响）"
      print_runtime_download_hint "$OS_NAME" "$ARCH_NAME" "$ART_DIR"
    else
      say "构建无头 runtime：bun run build:runtime（产物 $ARTIFACT）"
      run_cmd bun run build:runtime
    fi
  else
    say "已存在 runtime 制品 $ARTIFACT，跳过 build:runtime（可用 --force-build 强制）"
  fi
fi

step "5/7 启动网关"
# WS_PORT 环境变量优先（命令行 WS_PORT=8766 ./scripts/quickstart.sh），其次 .env 的 WS_PORT，最后 8765。
PORT="${WS_PORT:-$(read_env_value WS_PORT)}"
PORT="${PORT:-8765}"
if [ -f "$PID_FILE" ]; then
  OLD_PID="$(cat "$PID_FILE" 2>/dev/null || true)"
  if [ -n "$OLD_PID" ] && kill -0 "$OLD_PID" 2>/dev/null; then
    say "网关已在运行（PID $OLD_PID，来自 $PID_FILE），跳过启动"
    GATEWAY_STARTED=0
  else
    say "发现失效的 PID 文件，将重新启动（不触碰其它进程）"
    run_cmd rm -f "$PID_FILE"
    GATEWAY_STARTED=1
  fi
else
  GATEWAY_STARTED=1
fi

if [ "${GATEWAY_STARTED:-0}" = "1" ]; then
  if [ "$DRY_RUN" = "1" ]; then
    say "[dry-run] 将检查端口 $PORT 并在后台启动：set -a; . .env; set +a; ./dist/server/agent-go"
    print_cmd mkdir -p "$PID_DIR"
    say "[dry-run] 将写入 PID 文件 $PID_FILE 与日志 $LOG_FILE"
  else
    if (echo >/dev/tcp/127.0.0.1/"$PORT") >/dev/null 2>&1; then
      die "端口 $PORT 已被占用。请设置其它 WS_PORT（例如 WS_PORT=8766 ./scripts/quickstart.sh）或停止占用该端口的程序"
    fi
    mkdir -p "$PID_DIR"
    nohup env -u LLM_PROVIDER -u LLM_MODEL -u LLM_BASE_URL -u LLM_API_KEY -u LLM_AUTH_TOKEN bash -c 'set -a; . "$1"; set +a; WS_PORT="$2" exec ./dist/server/agent-go' _ "$ENV_FILE" "$PORT" >> "$LOG_FILE" 2>&1 &
    GW_PID=$!
    echo "$GW_PID" > "$PID_FILE"
    say "已启动网关（PID $GW_PID，日志 $LOG_FILE）"
  fi
fi

if [ "$DRY_RUN" = "1" ]; then
  say "[dry-run] 将轮询 http://127.0.0.1:${PORT}/healthz 直到返回 200"
else
  READY=0
  for _ in $(seq 1 60); do
    if curl -fsS -m 2 "http://127.0.0.1:${PORT}/healthz" >/dev/null 2>&1; then READY=1; break; fi
    sleep 0.5
  done
  if [ "$READY" != "1" ]; then
    echo "网关未在预期时间内就绪，日志尾部：" >&2
    tail -n 30 "$LOG_FILE" >&2 || true
    exit 1
  fi
  say "网关健康检查通过：http://127.0.0.1:${PORT}/healthz"
fi

step "6/7 本地登录（仅本机开发）"
LOCAL_LOGIN_ENABLED=0
if [ ! -f "$ENV_FILE" ]; then
  LOCAL_LOGIN_ENABLED=1
elif grep -qE '^WS_LOCAL_LOGIN=1$' "$ENV_FILE" 2>/dev/null; then
  LOCAL_LOGIN_ENABLED=1
fi

if [ "$LOCAL_LOGIN_ENABLED" = "1" ]; then
  # 新版本网关（WS_LOCAL_LOGIN=1）会在 auth.Init 自动 upsert local-dev；这里保留幂等 SQL，
  # 兼容旧构建并确保本脚本启动后立即可登录。
  LOGIN_SQL="INSERT INTO agent.web_sessions (token, user_id, provider, expires_at) VALUES ('local-dev', 'local', 'local', NOW() + INTERVAL '30 days') ON CONFLICT (token) DO UPDATE SET expires_at = EXCLUDED.expires_at;"
  if [ "$DRY_RUN" = "1" ]; then
    say "[dry-run] 将写入本地开发登录态（幂等）："
    say "  psql \"\$DATABASE_URL\" -c \"$LOGIN_SQL\""
  else
    psql "$(read_env_value DATABASE_URL)" -q -c "$LOGIN_SQL" >/dev/null
    say "已写入本地开发登录态（local-dev；新版本网关启动时也会自动创建）"
  fi
  say "登录页：  http://127.0.0.1:${PORT}/"
  say "本地登录：http://127.0.0.1:${PORT}/api/auth/local/login"
  say "注意：本地登录仅用于本机开发，不要在对外服务上开启 WS_LOCAL_LOGIN。"
else
  say "当前 .env 未启用 WS_LOCAL_LOGIN=1。"
  say "如需本地登录：在 .env 中设置 WS_LOCAL_LOGIN=1 后重启网关，然后执行："
  say "  psql \"\$DATABASE_URL\" -c \"INSERT INTO agent.web_sessions (token, user_id, provider, expires_at) VALUES ('local-dev', 'local', 'local', NOW() + INTERVAL '30 days') ON CONFLICT (token) DO UPDATE SET expires_at = EXCLUDED.expires_at;\""
  say "  再打开 http://127.0.0.1:${PORT}/api/auth/local/login"
fi

step "7/7 下一步"
say "1. 打开 http://127.0.0.1:${PORT}/ 并登录。"
say "2. 配置模型：打开 http://127.0.0.1:${PORT}/settings/models 添加模型服务商并设为默认（热生效，无需重启）；也可以编辑 .env 中 LLM_PROVIDER / LLM_MODEL / LLM_BASE_URL / LLM_API_KEY（需自备 Key），然后重启网关："
say "   $(if [ -f "$PID_FILE" ]; then echo "停止：kill -TERM \"\$(cat \"$PID_FILE\")\"；"; else echo "停止：结束对应 agent-go 进程；"; fi)再执行 ./scripts/quickstart.sh"
say "3. 新建助手后，在「新建助手」弹窗或助手设置 →「插件设置」→「远控」→「添加环境」中按「添加本机」注册并上线 runtime，再新建会话。"
if [ "$RUNTIME_SKIPPED" = "1" ]; then
  say "   注意：本次未构建 autoai-runtime。请先从 Release 下载 autoai-runtime-${OS_NAME}-${ARCH_NAME}$([ "$OS_NAME" = "windows" ] && echo .exe) 与同名 .json，"
  say "   放到 \"$ART_DIR\"，否则「添加本机」会返回 404。"
fi
if [ "$PG_MODE" = "local" ]; then
  say "4. 本地开发 PostgreSQL 数据目录：$PG_DATA（端口 $PG_PORT）；停止数据库可执行：pg_ctl -D \"$PG_DATA\" stop"
fi
say "提示：本脚本只管理 $PID_FILE 记录的网关进程，不会停止其它服务；更多说明见 README 与 docs/demo.md。"
