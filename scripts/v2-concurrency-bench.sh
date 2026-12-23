#!/usr/bin/env bash
# v2bot 多 bot 唤醒并发压测（R25）
#
# 目的：给出「多 bot 同时到点，串行（concurrency=1）与并发（concurrency=2/4）各耗时多少」的可测数据，
# 并顺带核对 SQLite 写竞争下没有 `database is locked`、integrity_check=ok、每个 bot 的唤醒次数独立。
#
# 完全隔离，不碰任何宿主/线上库或网关：
#   - 临时目录 $V2_BENCH_WORKDIR（默认 mktemp -d /tmp/v2-concurrency-bench.XXXXXX）
#   - 每个场景各自独立的 SQLite 文件（dbPath 在临时目录内）与 workspaceRoot
#   - 进程内 loopback mock LLM：127.0.0.1 随机端口（python3 绑定 0 端口），每请求固定延迟
#   - 只跑 `--v2-daemon`（仅用于按配置同步 bots 入临时库，随后立即终止）+ 两次 `--v2-wake-once`
#
# 输出：stdout 一行 JSON（BENCH_JSON 字段：bots/ticks/delayMs/serialMs/concurrent2Ms/concurrent4Ms/
#       各场景 failed/lockedErrors/integrity/mockHits/perBotRuns）。脚本自身不打印任何凭据。
#
# 可调环境变量：
#   V2_BENCH_BOTS              bot 数（默认 4）
#   V2_BENCH_DELAY_MS          mock LLM 每轮延迟毫秒（默认 300）
#   V2_BENCH_TICKS             每个场景的 tick 数（默认 2）
#   V2_BENCH_RUNTIME_BIN       复用已构建的 autoai-runtime（跳过 cargo build）
#   V2_BENCH_CARGO_TARGET_DIR  cargo 目标目录（默认 $CARGO_TARGET_DIR 或 apps/runtime/target）
#   V2_BENCH_WORKDIR           临时工作目录（默认 mktemp -d）
#   V2_BENCH_KEEP_WORK=1       结束后保留临时工作目录（默认清理）
#
# 依赖：bash、python3、cargo/rustc（或 V2_BENCH_RUNTIME_BIN）、curl（runtime 调模型用）。
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BOTS="${V2_BENCH_BOTS:-4}"
DELAY_MS="${V2_BENCH_DELAY_MS:-300}"
TICKS="${V2_BENCH_TICKS:-2}"
WORK="${V2_BENCH_WORKDIR:-$(mktemp -d /tmp/v2-concurrency-bench.XXXXXX)}"
KEEP_WORK="${V2_BENCH_KEEP_WORK:-0}"
TARGET_DIR="${V2_BENCH_CARGO_TARGET_DIR:-${CARGO_TARGET_DIR:-$REPO_ROOT/apps/runtime/target}}"
RUNTIME_BIN="${V2_BENCH_RUNTIME_BIN:-$TARGET_DIR/debug/autoai-runtime}"
MOCK_PID=""

cleanup() {
  if [ -n "$MOCK_PID" ]; then
    kill "$MOCK_PID" 2>/dev/null || true
    wait "$MOCK_PID" 2>/dev/null || true
  fi
  if [ "$KEEP_WORK" = "1" ]; then
    echo "v2-concurrency-bench: 保留工作目录 $WORK" >&2
  else
    rm -rf "$WORK"
  fi
}
trap cleanup EXIT

mkdir -p "$WORK/mock" "$WORK/home"
: > "$WORK/mock.hits"

if [ ! -x "$RUNTIME_BIN" ]; then
  echo "v2-concurrency-bench: 构建 autoai-runtime（features headless,v2-bot）..." >&2
  (cd "$REPO_ROOT/apps/runtime" && CARGO_TARGET_DIR="$TARGET_DIR" cargo build --features headless,v2-bot --bin autoai-runtime) >&2
fi
if [ ! -x "$RUNTIME_BIN" ]; then
  echo "v2-concurrency-bench: 找不到 runtime 二进制: $RUNTIME_BIN" >&2
  exit 1
fi

# ---- loopback mock LLM（随机端口，固定延迟，只回最小 OpenAI 兼容响应）----
cat > "$WORK/mock/mock_llm.py" <<'PY'
import http.server
import json
import os
import sys
import threading
import time

delay = float(os.environ.get("MOCK_DELAY_MS", "300")) / 1000.0
port_file = sys.argv[1]
hits_file = sys.argv[2]
lock = threading.Lock()


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        return

    def _send_json(self, body_obj):
        body = json.dumps(body_obj).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0") or 0)
        if length > 0:
            self.rfile.read(length)
        time.sleep(delay)
        with lock:
            with open(hits_file, "a", encoding="utf-8") as f:
                f.write("1\n")
        self._send_json(
            {
                "id": "bench",
                "object": "chat.completion",
                "choices": [
                    {
                        "index": 0,
                        "message": {"role": "assistant", "content": "done"},
                        "finish_reason": "stop",
                    }
                ],
                "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
            }
        )

    def do_GET(self):
        self._send_json({"ok": True})


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
server.daemon_threads = True
with open(port_file, "w", encoding="utf-8") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
PY
MOCK_DELAY_MS="$DELAY_MS" python3 "$WORK/mock/mock_llm.py" "$WORK/mock/port" "$WORK/mock.hits" \
  > "$WORK/mock/server.log" 2>&1 &
MOCK_PID=$!
for _ in $(seq 1 100); do
  [ -s "$WORK/mock/port" ] && break
  sleep 0.1
done
if [ ! -s "$WORK/mock/port" ]; then
  echo "v2-concurrency-bench: mock LLM 启动失败" >&2
  exit 1
fi
MOCK_PORT="$(cat "$WORK/mock/port")"
MOCK_URL="http://127.0.0.1:${MOCK_PORT}"

# ---- 生成配置（bots 用远未来 cron 仅用于同步入库；每次 tick 前把 next_wake_at 改成当前时间）----
cat > "$WORK/mock/make_config.py" <<'PY'
import json
import sys

path, db_path, ws_root, mock_url, bots, concurrency = sys.argv[1:7]
bots = int(bots)
concurrency = int(concurrency)
cfg = {
    "v2bot": {
        "enabled": True,
        "dbPath": db_path,
        "workspaceRoot": ws_root,
        "tzOffsetMinutes": 480,
        "llm": {
            "baseUrl": mock_url,
            "apiKey": "bench-not-a-secret",
            "model": "mock-model",
            "timeoutSec": 20,
        },
        "daemon": {
            "pollSec": 600,
            "catchUpMax": 1,
            "retryMax": 0,
            "retryBackoffSec": 60,
            "concurrency": concurrency,
            "turnBudgetSec": 0,
        },
        "tools": {"allowWrite": False, "allowExec": False},
        "bots": [
            {
                "botId": "b%d" % i,
                "name": "bench-bot-%d" % i,
                "wakeText": "bench",
                "wakeCron": [
                    {"id": "bench", "expr": "0 0 1 1 *", "text": "bench"}
                ],
            }
            for i in range(bots)
        ],
    }
}
with open(path, "w", encoding="utf-8") as f:
    json.dump(cfg, f, ensure_ascii=False, indent=2)
PY

# ---- 场景：同一个 bot 数/延迟/tick 数，只改 daemon.concurrency ----
run_scenario() {
  local name="$1"
  local conc="$2"
  local dir="$WORK/$name"
  mkdir -p "$dir/ws" "$dir/home"
  local db="$dir/v2bot.sqlite"
  local cfg="$dir/config.json"
  python3 "$WORK/mock/make_config.py" "$cfg" "$db" "$dir/ws" "$MOCK_URL" "$BOTS" "$conc" >&2

  # 1) 仅用 daemon 做一次配置同步（远未来 cron，不会触发唤醒），随后立即终止
  HOME="$dir/home" timeout 2 "$RUNTIME_BIN" --v2-daemon --config "$cfg" > "$dir/seed.log" 2>&1 || true
  # 2) 每一 tick：把临时库里 bots.next_wake_at 拨到当前时间，再跑一次 --v2-wake-once
  local t_start t_end
  : > "$dir/ticks.ms"
  t_start="$(date +%s%3N)"
  local tick
  for tick in $(seq 1 "$TICKS"); do
    python3 - "$db" <<'PY'
import sqlite3
import sys
import time
con = sqlite3.connect(sys.argv[1])
con.execute("UPDATE bots SET next_wake_at = ?", (int(time.time()),))
con.commit()
con.close()
PY
    local tick_start tick_end
    tick_start="$(date +%s%3N)"
    if ! HOME="$dir/home" "$RUNTIME_BIN" --v2-wake-once --config "$cfg" \
      > "$dir/tick-$tick.json" 2>> "$dir/run.stderr"; then
      echo "tick=$tick rc!=0" >> "$dir/tick_rc_nonzero.log"
    fi
    tick_end="$(date +%s%3N)"
    echo "$((tick_end - tick_start))" >> "$dir/ticks.ms"
  done
  t_end="$(date +%s%3N)"
  echo "$((t_end - t_start))" > "$dir/elapsed_ms"
}

run_scenario serial 1
run_scenario concurrent2 2
run_scenario concurrent4 4

# ---- 汇总：读三个场景的临时库，输出一行 JSON ----
python3 - "$WORK" "$BOTS" "$TICKS" "$DELAY_MS" <<'PY'
import json
import os
import sqlite3
import sys

work, bots, ticks, delay_ms = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])


def scenario_stats(name):
    d = os.path.join(work, name)
    db_path = os.path.join(d, "v2bot.sqlite")
    elapsed = int(open(os.path.join(d, "elapsed_ms"), encoding="utf-8").read().strip())
    tick_ms = [int(x) for x in open(os.path.join(d, "ticks.ms"), encoding="utf-8").read().split()]
    con = sqlite3.connect(db_path)
    total = con.execute("SELECT COUNT(*) FROM wake_runs").fetchone()[0]
    ok = con.execute("SELECT COUNT(*) FROM wake_runs WHERE status = 'ok'").fetchone()[0]
    failed = total - ok
    locked = con.execute(
        "SELECT COUNT(*) FROM wake_runs WHERE COALESCE(last_error, '') LIKE '%database is locked%'"
    ).fetchone()[0]
    per_bot = {
        row[0]: row[1]
        for row in con.execute(
            "SELECT bot_id, COUNT(*) FROM wake_runs GROUP BY bot_id ORDER BY bot_id"
        )
    }
    integrity = con.execute("PRAGMA integrity_check").fetchone()[0]
    con.close()
    isolated = len(per_bot) == bots and all(v == ticks for v in per_bot.values())
    return {
        "elapsedMs": elapsed,
        "tickMs": tick_ms,
        "runs": total,
        "failed": failed,
        "lockedErrors": locked,
        "integrity": integrity,
        "perBotRuns": per_bot,
        "isolated": isolated,
    }


serial = scenario_stats("serial")
c2 = scenario_stats("concurrent2")
c4 = scenario_stats("concurrent4")
mock_hits = sum(1 for _ in open(os.path.join(work, "mock.hits"), encoding="utf-8"))
expected_runs = bots * ticks

out = {
    "bots": bots,
    "ticks": ticks,
    "delayMs": delay_ms,
    "serialMs": serial["elapsedMs"],
    "concurrent2Ms": c2["elapsedMs"],
    "concurrent4Ms": c4["elapsedMs"],
    "serialTickMs": serial["tickMs"],
    "concurrent2TickMs": c2["tickMs"],
    "concurrent4TickMs": c4["tickMs"],
    "c2OverSerial": round(c2["elapsedMs"] / serial["elapsedMs"], 3) if serial["elapsedMs"] else None,
    "c4OverSerial": round(c4["elapsedMs"] / serial["elapsedMs"], 3) if serial["elapsedMs"] else None,
    "fail": serial["failed"] + c2["failed"] + c4["failed"],
    "lockedErrors": serial["lockedErrors"] + c2["lockedErrors"] + c4["lockedErrors"],
    "integrity": "ok"
    if all(s["integrity"] == "ok" for s in (serial, c2, c4))
    else "failed",
    "mockHits": mock_hits,
    "perBotRuns": serial["perBotRuns"],
    "isolated": serial["isolated"] and c2["isolated"] and c4["isolated"],
    "expectedRunsPerScenario": expected_runs,
}
print(json.dumps(out, ensure_ascii=False, separators=(",", ":")))

ok = (
    out["fail"] == 0
    and out["lockedErrors"] == 0
    and out["integrity"] == "ok"
    and out["isolated"]
    and out["mockHits"] >= expected_runs * 3
)
sys.exit(0 if ok else 1)
PY
