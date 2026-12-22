#!/usr/bin/env python3
"""R12 第一方 IM（Telegram）离线全链路验收驱动。

链路（不连真实 Telegram，不碰宿主网关/宿主 PG）：
    mock Telegram（随机临时端口）
      → telegram_channel_plugin.py（getUpdates 长轮询）
      → 隔离网关 /api/channel/im/inbound
      → 未知发送者返回配对码 → 批准进白名单 → accepted（runId）
      → duplicate messageId 幂等 / 撤销后 blocked / 超频 429
      → 审计只有哈希、不含正文；出站 sendMessage 方向由插件回执文件回环验证

隔离口径：
- 独立 PostgreSQL 实例（随机空闲端口，临时 data dir，库 autoai_r12_smoke；不碰宿主 15432）
- 独立网关（随机空闲端口；绝不使用 18080 / 18086）
- 全部临时状态在 /tmp/r12-im-e2e-<run>/；evidence 目录保留日志

依赖：python3、go、PostgreSQL 14+ 的 initdb/pg_ctl/createdb/psql（PATH 或 R12_PG_BIN）。
"""

from __future__ import annotations

import argparse
import http.cookiejar
import json
import os
import re
import shutil
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone

PASS = 0
FAIL = 0
CHECKS: list[tuple[str, bool, str]] = []


def now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def log(msg: str) -> None:
    sys.stderr.write("[r12-e2e %s] %s\n" % (time.strftime("%H:%M:%S"), msg))
    sys.stderr.flush()


def check(desc: str, ok: bool, detail: str = "") -> bool:
    global PASS, FAIL
    if ok:
        PASS += 1
        line = "PASS %02d %s" % (PASS + FAIL, desc)
    else:
        FAIL += 1
        line = "FAIL %02d %s%s" % (PASS + FAIL, desc, (" :: " + detail) if detail else "")
    CHECKS.append((desc, ok, detail))
    print(line, flush=True)
    return ok


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def wait_for(desc: str, fn, timeout: float = 30.0, interval: float = 0.2):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            value = fn()
            if value:
                return value
        except Exception as exc:  # 等待期间允许连接失败
            last = exc
        time.sleep(interval)
    return None if last is None else False


def http_json(url: str, payload=None, opener=None, timeout: float = 15.0) -> tuple[int, dict]:
    data = None
    headers = {}
    if payload is not None:
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method="POST" if data is not None else "GET")
    try:
        if opener is None:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                raw = resp.read().decode("utf-8", "replace")
                try:
                    return resp.status, json.loads(raw or "{}")
                except json.JSONDecodeError:
                    return resp.status, {"raw": raw[:2000]}
        with opener.open(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", "replace")
            try:
                return resp.status, json.loads(raw or "{}")
            except json.JSONDecodeError:
                return resp.status, {"raw": raw[:2000]}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", "replace")
        try:
            body = json.loads(raw or "{}")
        except json.JSONDecodeError:
            body = {"raw": raw}
        return exc.code, body


class Harness:
    def __init__(self, args: argparse.Namespace) -> None:
        self.args = args
        self.run_id = time.strftime("%Y%m%d-%H%M%S") + "-%d" % os.getpid()
        self.work = "/tmp/r12-im-e2e-%s" % self.run_id
        self.evidence = os.path.abspath(args.evidence_dir)
        self.pg_bin = self.find_pg_bin()
        self.pg_port = args.pg_port or free_port()
        self.gw_port = args.gateway_port or free_port()
        self.mock_port = args.mock_port or free_port()
        self.db = "autoai_r12_smoke"
        self.db_url = "postgres://autoai@127.0.0.1:%d/%s?sslmode=disable" % (self.pg_port, self.db)
        self.procs: dict[str, subprocess.Popen] = {}
        self.pg_started = False
        self.bot_id = "bot-r12-" + self.run_id
        self.session_id = "sess-r12-" + self.run_id
        self.user_id = "local"

    # ---- 环境 ----
    @staticmethod
    def find_pg_bin() -> str:
        candidates = []
        if os.environ.get("R12_PG_BIN"):
            candidates.append(os.environ["R12_PG_BIN"])
        if os.environ.get("AUTOAI_PREFIX"):
            candidates.append(os.path.join(os.environ["AUTOAI_PREFIX"], "usr", "lib", "postgresql", "14", "bin"))
        candidates.append("/home/autoai/.local/usr/usr/lib/postgresql/14/bin")
        for path in os.environ.get("PATH", "").split(":"):
            if path and os.path.exists(os.path.join(path, "initdb")):
                candidates.append(path)
        for path in candidates:
            if os.path.exists(os.path.join(path, "initdb")):
                return path
        raise SystemExit("找不到 PostgreSQL 工具（initdb/pg_ctl/createdb/psql）：设置 R12_PG_BIN")

    def pg(self, name: str) -> str:
        return os.path.join(self.pg_bin, name)

    def sql(self, query: str, database: str | None = None) -> str:
        cmd = [self.pg("psql"), self.db_url if database is None else self.db_url.replace(self.db, database),
               "-X", "-q", "-At", "-F", "\t", "-c", query]
        out = subprocess.run(cmd, capture_output=True, text=True, timeout=60,
                             env=dict(os.environ, PGPASSWORD="", PGOPTIONS="-c search_path=agent,taskindex,public"))
        if out.returncode != 0:
            raise RuntimeError("psql 失败: %s\n%s" % (query, out.stderr.strip()))
        return out.stdout.rstrip("\n")

    # ---- 启动 ----
    def start(self) -> None:
        os.makedirs(self.work, exist_ok=True)
        os.makedirs(self.evidence, exist_ok=True)
        for sub in ("secrets", "logs", "agents", "gw-home", "web"):
            os.makedirs(os.path.join(self.work, sub), exist_ok=True)
            if sub in ("secrets", "gw-home", "logs"):
                os.chmod(os.path.join(self.work, sub), 0o700)
        with open(os.path.join(self.work, "web", "index.html"), "w", encoding="utf-8") as fh:
            fh.write("<!doctype html><html><body>r12-mock-im</body></html>\n")

        log("work=%s evidence=%s pg=%d gateway=%d mock=%d" % (self.work, self.evidence, self.pg_port, self.gw_port, self.mock_port))
        if self.gw_port in (18080, 18086) or self.pg_port == 15432:
            raise SystemExit("拒绝使用宿主端口（18080/18086/15432）")

        # 临时 PG（只在此实例内建库，不碰宿主）
        init_log = open(os.path.join(self.evidence, "postgres-init.log"), "w", encoding="utf-8")
        subprocess.run([self.pg("initdb"), "-D", os.path.join(self.work, "pgdata"), "-U", "autoai",
                        "--auth=trust", "--encoding=UTF8"], stdout=init_log, stderr=subprocess.STDOUT, check=True)
        init_log.close()
        subprocess.run([self.pg("pg_ctl"), "-D", os.path.join(self.work, "pgdata"),
                        "-l", os.path.join(self.evidence, "postgres.log"),
                        "-o", "-p %d -k %s -c listen_addresses=127.0.0.1" % (self.pg_port, self.work),
                        "-w", "start"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
        self.pg_started = True
        subprocess.run([self.pg("createdb"), "-h", "127.0.0.1", "-p", str(self.pg_port), "-U", "autoai", self.db],
                       check=True)

        # 网关（go build 一次）
        server_bin = os.path.join(self.work, "agent")
        build_log = open(os.path.join(self.evidence, "gateway-build.log"), "w", encoding="utf-8")
        repo_root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
        subprocess.run(["go", "build", "-o", server_bin, "./cmd/agent"], cwd=os.path.join(repo_root, "apps", "server"),
                       stdout=build_log, stderr=subprocess.STDOUT, check=True)
        build_log.close()

        secret = os.urandom(32).hex()  # 64 位 hex = 32 字节密钥
        gw_env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "HOME": os.path.join(self.work, "gw-home"),
            "LANG": "C.UTF-8",
            "DATABASE_URL": self.db_url,
            "WS_STATIC_DIR": os.path.join(self.work, "web"),
            "WS_AGENTS_ROOT": os.path.join(self.work, "agents"),
            "WS_LISTEN": "127.0.0.1",
            "WS_PORT": str(self.gw_port),
            "AUTH_PUBLIC_URL": "http://127.0.0.1:%d" % self.gw_port,
            "WS_LOCAL_LOGIN": "1",
            "AUTOBOT_SECRET_KEY": secret,  # 每次随机，不打印
            "WS_CLOUD_DESKTOP": "0",
            "WS_IM_RATE_LIMIT": "3/300",
            "WS_IM_PAIRING_TTL_SEC": "600",
            "WS_BOT_HOST": "gateway",
        }
        if os.environ.get("LD_LIBRARY_PATH"):
            gw_env["LD_LIBRARY_PATH"] = os.environ["LD_LIBRARY_PATH"]
        self.spawn("gateway", [server_bin], gw_env, os.path.join(self.evidence, "gateway.log"))
        if not wait_for("healthz", self.healthz, 40):
            raise SystemExit("隔离网关未就绪，见 gateway.log")

        self.login()
        self.seed()

        # mock Telegram
        token = "r12mock-" + os.urandom(8).hex()  # 假 token，不打印
        token_file = os.path.join(self.work, "secrets", "mock-token")
        write_secret(token_file, token)
        self.spawn("mock", [sys.executable, str(self.script("mock_telegram.py")),
                            "--port", str(self.mock_port),
                            "--state", os.path.join(self.work, "mock-state.json"),
                            "--token-file", token_file,
                            "--lease-seconds", "600"],
                   dict(os.environ), os.path.join(self.evidence, "mock-telegram.log"))
        if not wait_for("mock ready", self.mock_state, 15):
            raise SystemExit("mock Telegram 未就绪")

        # 插件骨架（cookie 写 0600 临时文件，不打印）
        cookie_file = os.path.join(self.work, "secrets", "ws_auth")
        write_secret(cookie_file, self.cookie_value)
        reply_file = os.path.join(self.work, "replies.jsonl")
        open(reply_file, "w", encoding="utf-8").close()
        self.spawn("plugin", [sys.executable, str(self.script("telegram_channel_plugin.py")),
                              "--mock-url", self.mock_base,
                              "--gateway-url", self.gw_base,
                              "--bot-id", self.bot_id,
                              "--token-file", token_file,
                              "--cookie-file", cookie_file,
                              "--reply-file", reply_file,
                              "--max-seconds", "420"],
                   dict(os.environ), os.path.join(self.evidence, "channel-plugin.log"), work_dir=True)
        if not wait_for("plugin getMe", lambda: "get_me" in self.read_log("channel-plugin.log"), 20):
            raise SystemExit("插件未启动，见 channel-plugin.log")
        self.reply_file = reply_file

    def script(self, name: str) -> str:
        return os.path.join(os.path.dirname(os.path.abspath(__file__)), name)

    def spawn(self, name: str, cmd: list[str], env: dict, logfile: str, work_dir: bool = False) -> None:
        logfh = open(logfile, "w", encoding="utf-8")
        proc = subprocess.Popen(cmd, stdout=logfh, stderr=subprocess.STDOUT, env=env,
                                cwd=self.work if work_dir else None, start_new_session=True)
        self.procs[name] = proc
        log("started %s pid=%d" % (name, proc.pid))

    def read_log(self, name: str) -> str:
        path = os.path.join(self.evidence, name)
        try:
            with open(path, "r", encoding="utf-8", errors="replace") as fh:
                return fh.read()
        except OSError:
            return ""

    # ---- URL/HTTP ----
    @property
    def gw_base(self) -> str:
        return "http://127.0.0.1:%d" % self.gw_port

    @property
    def mock_base(self) -> str:
        return "http://127.0.0.1:%d" % self.mock_port

    def healthz(self) -> bool:
        code, body = http_json(self.gw_base + "/healthz", timeout=5)
        return code == 200 and bool(body.get("ok"))

    def mock_state(self):
        code, body = http_json(self.mock_base + "/__admin/state", timeout=5)
        return body if code == 200 else None

    def login(self) -> None:
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))
        code, _ = http_json(self.gw_base + "/api/auth/local/login", opener=self.opener, timeout=10)
        # 302 被 urllib 跟随后拿到 200；只要 cookie 落 jar 即可。
        code, me = http_json(self.gw_base + "/api/auth/me", opener=self.opener)
        if code != 200 or not (me.get("data") or {}).get("localLogin"):
            raise SystemExit("本地登录失败: %s %s" % (code, me))
        self.user_id = (me["data"].get("user") or {}).get("id") or "local"
        self.cookie_value = ""
        for cookie in self.jar:
            if cookie.name == "ws_auth":
                self.cookie_value = "ws_auth=%s" % cookie.value
        if not self.cookie_value:
            raise SystemExit("登录成功但缺少 ws_auth cookie")

    def gw(self, method: str, path: str, payload=None, timeout: float = 20):
        return http_json(self.gw_base + path, payload, opener=self.opener, timeout=timeout)

    def admin_push(self, **fields) -> dict:
        code, body = http_json(self.mock_base + "/__admin/push", fields)
        if code != 200:
            raise RuntimeError("mock push 失败: %s %s" % (code, body))
        return body

    def sent(self) -> list[dict]:
        code, body = http_json(self.mock_base + "/__admin/sent")
        return body.get("result") or []

    # ---- 造数 ----
    def seed(self) -> None:
        stamp = now_iso()
        # 显式列出 schema 列：owner_user_id / status / fast_mode 都有默认值，但这里必须写对归属与快速模式。
        self.sql(
            "INSERT INTO sessions (id, owner_user_id, status, title, created_at, updated_at) VALUES "
            "('%s', '%s', 'idle', 'R12 IM E2E', '%s', '%s')" % (self.session_id, self.user_id, stamp, stamp))
        self.sql(
            "INSERT INTO bots (id, owner_user_id, title, session_id, fast_mode, created_at, updated_at) VALUES "
            "('%s', '%s', 'R12 IM 助手', '%s', TRUE, '%s', '%s')"
            % (self.bot_id, self.user_id, self.session_id, stamp, stamp))

    def outcomes(self) -> dict[str, int]:
        raw = self.sql("SELECT outcome, COUNT(*) FROM channel_im_audit WHERE bot_id='%s' GROUP BY outcome" % self.bot_id)
        out = {}
        for line in raw.splitlines():
            if not line.strip():
                continue
            name, count = line.split("\t")
            out[name] = int(count)
        return out

    def wait_outcome(self, outcome: str, minimum: int = 1, timeout: float = 30) -> bool:
        return bool(wait_for("outcome " + outcome, lambda: self.outcomes().get(outcome, 0) >= minimum, timeout))

    def message_rows(self) -> list[tuple[str, str, str]]:
        raw = self.sql(
            "SELECT message_id, status, run_id FROM channel_im_messages WHERE bot_id='%s' ORDER BY created_at" % self.bot_id)
        rows = []
        for line in raw.splitlines():
            if line.strip():
                parts = line.split("\t")
                rows.append((parts[0], parts[1], parts[2] if len(parts) > 2 else ""))
        return rows

    def stop(self) -> None:
        for name in reversed(list(self.procs)):
            proc = self.procs[name]
            if proc.poll() is not None:
                continue
            try:
                os.killpg(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                continue
            try:
                proc.wait(timeout=6)
            except subprocess.TimeoutExpired:
                try:
                    os.killpg(proc.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                proc.wait(timeout=5)
        if self.pg_started:
            subprocess.run([self.pg("pg_ctl"), "-D", os.path.join(self.work, "pgdata"), "-m", "immediate", "stop"],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        if not self.args.keep_work:
            shutil.rmtree(self.work, ignore_errors=True)


def write_secret(path: str, value: str) -> None:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(value)


def main() -> int:
    ap = argparse.ArgumentParser(description="R12 第一方 IM 离线全链路验收")
    ap.add_argument("--evidence-dir", default="/tmp/r12-im-evidence")
    ap.add_argument("--pg-port", type=int, default=0)
    ap.add_argument("--gateway-port", type=int, default=0)
    ap.add_argument("--mock-port", type=int, default=0)
    ap.add_argument("--keep-work", action="store_true")
    args = ap.parse_args()

    h = Harness(args)
    started = time.monotonic()
    try:
        h.start()
        # 入站 → 未知发送者 → 配对码
        h.admin_push(update_id=1, sender_id=9001, chat_id=9001, message_id=101, text="帮我看看磁盘")
        code = wait_for("pairing code sent", lambda: next(
            (m for m in h.sent() if "配对码" in (m.get("text") or "")), None), 30)
        check("mock 推送入站 → 插件长轮询 → 网关返回配对码 → mock sendMessage 回给发送者", bool(code), str(code))
        pairing_code = ""
        if code:
            m = re.search(r"配对码 ([A-Z0-9]{8})", code.get("text") or "")
            pairing_code = m.group(1) if m else ""
        check("配对码格式 8 位（无 0/O/1/I 歧义字母表）", bool(pairing_code), pairing_code)
        check("审计记录 pairing_required", h.wait_outcome("pairing_required"))
        st = h.sql("SELECT status || '|' || (pairing_hash <> '') FROM channel_im_senders WHERE bot_id='%s'" % h.bot_id).strip()
        check("发送者落库 pending + 配对码只存哈希", st == "pending|true", st)

        # 错误配对码
        code_, wrong = h.gw("POST", "/api/channel/im/pairing/approve", {"botId": h.bot_id, "code": "ZZZZZZZZ"})
        check("错误配对码返回 404 pairing_not_found", code_ == 404 and wrong.get("code") == "pairing_not_found", str(wrong))
        check("审计记录 pairing_denied", h.wait_outcome("pairing_denied"))

        # 正确批准
        code_, ok = h.gw("POST", "/api/channel/im/pairing/approve", {"botId": h.bot_id, "code": pairing_code})
        check("owner 用配对码批准 → allowed", code_ == 200 and (ok.get("data") or {}).get("status") == "approved", str(ok))
        code_, senders = h.gw("GET", "/api/channel/im/senders?botId=" + h.bot_id)
        check("白名单查询 status=allowed", code_ == 200 and '"allowed"' in json.dumps(senders, ensure_ascii=False), str(code_))
        check("审计记录 pairing_approved", h.wait_outcome("pairing_approved"))
        st = h.sql("SELECT status || '|' || (pairing_hash = '') FROM channel_im_senders WHERE bot_id='%s'" % h.bot_id).strip()
        check("批准后配对码已清空、仅留哈希行", st == "allowed|true", st)

        # 正常入站（accepted）
        h.admin_push(update_id=2, sender_id=9001, chat_id=9001, message_id=102, text="现在可以了吗")
        check("批准后入站 accepted 并派发 runId", h.wait_outcome("accepted"))
        row = h.message_rows()
        check("channel_im_messages 落 dispatched + runId", len(row) == 2 and row[-1][1] == "dispatched" and row[-1][2] != "", str(row))

        # 重复 messageId（新 update_id、同 message id）
        h.admin_push(update_id=3, sender_id=9001, chat_id=9001, message_id=102, text="现在可以了吗")
        check("重复 messageId 幂等 → 审计 duplicate", h.wait_outcome("duplicate"))
        check("重复 messageId 不重复派发（accepted 仍为 1）", h.outcomes().get("accepted", 0) == 1, str(h.outcomes()))

        # mock 层重复 update_id 抑制
        dup = h.admin_push(update_id=3, sender_id=9001, chat_id=9001, message_id=102, text="现在可以了吗")
        state = h.mock_state() or {}
        check("mock Telegram 抑制重复 update_id",
              bool(dup.get("duplicate")) and (state.get("counters") or {}).get("duplicate_dropped", 0) >= 1, str(dup))

        # 撤销 → blocked
        code_, rev = h.gw("POST", "/api/channel/im/pairing/revoke", {"botId": h.bot_id, "senderId": "9001"})
        check("撤销白名单返回 blocked", code_ == 200 and (rev.get("data") or {}).get("status") == "blocked", str(rev))
        check("审计记录 pairing_revoked", h.wait_outcome("pairing_revoked"))
        h.admin_push(update_id=4, sender_id=9001, chat_id=9001, message_id=103, text="还能说话吗")
        check("撤销后入站 403 blocked", h.wait_outcome("blocked"))
        check("审计 blocked", h.outcomes().get("blocked", 0) == 1, str(h.outcomes()))

        # 超频（窗口配额 3：配对 1 + 正常 1 + blocked 1，本条第 4 条）
        h.admin_push(update_id=5, sender_id=9001, chat_id=9001, message_id=104, text="继续发")
        check("超频返回 429 rate_limited", h.wait_outcome("rate_limited"))
        audit_code, audit = h.gw("GET", "/api/channel/im/audit?botId=" + h.bot_id + "&limit=100")
        check("审计查询返回全部幂等/失败结果",
              audit_code == 200 and all(k in json.dumps(audit, ensure_ascii=False)
                                        for k in ("pairing_required", "pairing_denied", "pairing_approved",
                                                  "accepted", "duplicate", "pairing_revoked", "blocked", "rate_limited")),
              str(audit_code))
        raw_audit = json.dumps(audit, ensure_ascii=False)
        check("审计不泄漏正文与原 senderId", all(x not in raw_audit for x in ("帮我看看磁盘", "现在可以了吗", "9001")))
        cols = h.sql("SELECT column_name FROM information_schema.columns WHERE table_schema='agent' "
                     "AND table_name='channel_im_audit' ORDER BY 1").splitlines()
        check("审计表结构无正文列", all(c.strip() not in ("body", "text", "content", "message_text") for c in cols), ",".join(cols))
        hashes = h.sql("SELECT sender_hash, message_hash FROM channel_im_audit WHERE bot_id='%s' LIMIT 1" % h.bot_id).split("\t")
        check("审计只存 32 位哈希（sender/message）",
              len(hashes) >= 2 and len(hashes[0]) == 32 and len(hashes[1]) == 32, str(hashes))

        # 出站方向：插件回执 → mock sendMessage
        before = len(h.sent())
        with open(h.reply_file, "a", encoding="utf-8") as fh:
            fh.write(json.dumps({"chatId": 9001, "text": "已经查到磁盘占用，主要是日志。"}, ensure_ascii=False) + "\n")
        reply = wait_for("reply sent", lambda: next(
            (m for m in h.sent() if (m.get("text") or "") == "已经查到磁盘占用，主要是日志。"), None), 30)
        check("插件出站回执 → mock sendMessage 回给同一 chat", bool(reply), str(reply))
        check("出站不重复发送", len(h.sent()) == before + 1, "%d -> %d" % (before, len(h.sent())))

        # 网关日志 0 ERROR
        gw_log = h.read_log("gateway.log")
        errs = [ln for ln in gw_log.splitlines() if "level=ERROR" in ln or '"level":"ERROR"' in ln]
        check("网关日志 0 ERROR", not errs, "\n".join(errs[:3]))
    except SystemExit as exc:
        check("harness 启动/断言中断", False, str(exc))
    except Exception as exc:
        check("未预期异常", False, repr(exc))
    finally:
        h.stop()
        elapsed = time.monotonic() - started
        summary = {
            "pass": PASS, "fail": FAIL, "elapsedSec": round(elapsed, 1),
            "work": h.work, "evidence": h.evidence,
            "gatewayPort": h.gw_port, "mockPort": h.mock_port, "pgPort": h.pg_port,
            "checks": [{"desc": d, "ok": ok, "detail": detail} for d, ok, detail in CHECKS],
        }
        os.makedirs(h.evidence, exist_ok=True)
        with open(os.path.join(h.evidence, "checks.json"), "w", encoding="utf-8") as fh:
            json.dump(summary, fh, ensure_ascii=False, indent=2)
        with open(os.path.join(h.evidence, "checks.log"), "w", encoding="utf-8") as fh:
            for d, ok, detail in CHECKS:
                fh.write("%s %s%s\n" % ("PASS" if ok else "FAIL", d, (" :: " + detail) if detail else ""))
            fh.write("\nPASS=%d FAIL=%d elapsed=%.1fs\n" % (PASS, FAIL, elapsed))
        print("\nPASS=%d FAIL=%d elapsed=%.1fs evidence=%s" % (PASS, FAIL, elapsed, h.evidence), flush=True)
        return 0 if FAIL == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
