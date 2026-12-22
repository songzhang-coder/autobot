#!/usr/bin/env python3
"""最小 Telegram Bot API mock（R12 / O2a），只用 Python 3 标准库。

用途：在没有真实 Telegram Bot Token 的前提下，离线验收第一方 IM 通道骨架：
    mock getUpdates（长轮询 + offset 确认 + 重复 update_id 抑制）
    mock sendMessage（把出站回复收进内存/状态文件，供断言）
    mock getMe（拿到 bot 身份，便于插件启动自检）
另提供 /__admin/* 管理口给测试驱动注入入站、读取出站与计数（真实 Telegram 没有这些口）。

安全口径：
- bot token 只出现在请求 URL；本进程只在内存里留 sha256 前 8 位指纹，不打印、不落盘。
- 状态文件只写 /tmp 下临时路径（默认 0600），不含 token。

示例：
    python3 mock_telegram.py --port 0 --state /tmp/r12-mock-telegram.json
    curl -sS -X POST http://127.0.0.1:<port>/__admin/push \
      -H 'Content-Type: application/json' \
      -d '{"update_id":1,"sender_id":9001,"chat_id":-9001,"message_id":101,"text":"你好"}'
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import signal
import sys
import threading
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

METHOD_PREFIX = re.compile(r"^(?:/(?P<method_admin>__admin/[a-z]+))|^(?:/(?:bot)?(?P<token>[^/]+)/(?P<method>[A-Za-z]+))$")


def log(msg: str) -> None:
    sys.stderr.write("[mock-tg] %s\n" % msg)
    sys.stderr.flush()


class MockState:
    """内存状态 + 可选的 /tmp 状态文件（原子写）。"""

    def __init__(self, state_path: str = "", limit_updates: int = 500) -> None:
        self.lock = threading.Condition()
        self.state_path = state_path
        self.limit_updates = max(10, limit_updates)
        self.updates: list[dict] = []
        self.seen: set[int] = set()
        self.sent: list[dict] = []
        self.next_update_id = 1
        self.next_message_id = 1
        self.counters = {
            "injected": 0,
            "duplicate_dropped": 0,
            "delivered": 0,
            "sent": 0,
            "get_updates": 0,
        }
        self._load()

    def _load(self) -> None:
        if not self.state_path or not os.path.exists(self.state_path):
            return
        try:
            with open(self.state_path, "r", encoding="utf-8") as fh:
                data = json.load(fh)
            self.updates = list(data.get("updates") or [])
            self.seen = {int(x) for x in data.get("seen") or []}
            self.sent = list(data.get("sent") or [])
            self.next_update_id = int(data.get("next_update_id", 1))
            self.next_message_id = int(data.get("next_message_id", 1))
            self.counters.update(data.get("counters") or {})
        except Exception as exc:  # 状态文件坏了就从头开始，不影响验收
            log("状态文件读取失败，忽略: %s" % exc)

    def save(self) -> None:
        if not self.state_path:
            return
        os.makedirs(os.path.dirname(self.state_path) or ".", exist_ok=True)
        data = {
            "updates": self.updates,
            "seen": sorted(self.seen),
            "sent": self.sent,
            "next_update_id": self.next_update_id,
            "next_message_id": self.next_message_id,
            "counters": self.counters,
        }
        tmp = self.state_path + ".tmp"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(data, fh, ensure_ascii=False)
        os.replace(tmp, self.state_path)

    def push(self, body: dict) -> dict:
        sender = body.get("sender_id", body.get("senderId", 0))
        chat = body.get("chat_id", body.get("chatId", 0))
        text = body.get("text", "")
        message_id = int(body.get("message_id", body.get("messageId", 0)) or 0)
        update_id = int(body.get("update_id", body.get("updateId", 0)) or 0)
        with self.lock:
            self.counters["injected"] += 1
            if update_id <= 0:
                update_id = self.next_update_id
            if update_id in self.seen:
                self.counters["duplicate_dropped"] += 1
                self.lock.notify_all()
                self.save()
                return {"ok": True, "duplicate": True, "update_id": update_id}
            if message_id <= 0:
                message_id = self.next_message_id
                self.next_message_id += 1
            update = {
                "update_id": update_id,
                "message": {
                    "message_id": message_id,
                    "date": int(body.get("date") or time.time()),
                    "chat": {"id": chat, "type": "private"},
                    "from": {"id": sender, "is_bot": False},
                    "text": text,
                },
            }
            self.seen.add(update_id)
            self.updates.append(update)
            if len(self.updates) > self.limit_updates:
                self.updates = self.updates[-self.limit_updates :]
            self.next_update_id = max(self.next_update_id, update_id + 1)
            self.next_message_id = max(self.next_message_id, message_id + 1)
            self.lock.notify_all()
            self.save()
            return {"ok": True, "duplicate": False, "update_id": update_id, "message_id": message_id}

    def get_updates(self, offset: int, timeout: float, limit: int) -> list[dict]:
        deadline = time.monotonic() + timeout
        with self.lock:
            self.counters["get_updates"] += 1
            while True:
                pending = [u for u in self.updates if u["update_id"] >= offset]
                if pending:
                    out = pending[:limit]
                    self.counters["delivered"] += len(out)
                    self.save()
                    return out
                left = deadline - time.monotonic()
                if left <= 0:
                    self.save()
                    return []
                self.lock.wait(min(left, 1.0))
                if offset > 0:
                    # 已确认的 update 可以裁剪（Telegram 语义：offset 之后才算未确认）。
                    self.updates = [u for u in self.updates if u["update_id"] >= offset]

    def send_message(self, token_fp: str, chat_id, text: str) -> dict:
        with self.lock:
            message_id = self.next_message_id
            self.next_message_id += 1
            item = {
                "message_id": message_id,
                "chat_id": chat_id,
                "text": text,
                "date": int(time.time()),
                "token_fp": token_fp,
            }
            self.sent.append(item)
            self.counters["sent"] += 1
            self.save()
            return item

    def snapshot(self) -> dict:
        with self.lock:
            return {
                "ok": True,
                "counters": dict(self.counters),
                "pending_updates": len(self.updates),
                "sent_count": len(self.sent),
                "next_update_id": self.next_update_id,
                "next_message_id": self.next_message_id,
            }

    def send_snapshot(self) -> dict:
        with self.lock:
            return {"ok": True, "result": list(self.sent)}

    def updates_snapshot(self) -> dict:
        with self.lock:
            return {"ok": True, "result": list(self.updates)}

    def reset(self) -> None:
        with self.lock:
            self.updates.clear()
            self.seen.clear()
            self.sent.clear()
            self.next_update_id = 1
            self.next_message_id = 1
            for key in self.counters:
                self.counters[key] = 0
            self.save()


STATE: MockState
TOKEN = ""


def token_fingerprint(token: str) -> str:
    return hashlib.sha256(("mock-tg\x00" + token).encode()).hexdigest()[:8]


class Handler(BaseHTTPRequestHandler):
    server_version = "r12-mock-telegram/1.0"
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt: str, *args) -> None:  # 不把 token 写进访问日志
        return

    # ---- 基础工具 ----
    def _read_params(self) -> dict:
        parsed = urllib.parse.urlsplit(self.path)
        params = {k: v[0] for k, v in urllib.parse.parse_qs(parsed.query).items()}
        length = int(self.headers.get("Content-Length") or 0)
        if length > 0:
            raw = self.rfile.read(length)
            ctype = (self.headers.get("Content-Type") or "").lower()
            if "application/json" in ctype:
                try:
                    body = json.loads(raw.decode("utf-8") or "{}")
                    if isinstance(body, dict):
                        params.update({k: v for k, v in body.items() if not isinstance(v, (dict, list))})
                except Exception:
                    pass
            elif "application/x-www-form-urlencoded" in ctype:
                params.update({k: v[0] for k, v in urllib.parse.parse_qs(raw.decode("utf-8")).items()})
        return params

    def _send(self, code: int, payload: dict) -> None:
        raw = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    # ---- 路由 ----
    def do_GET(self) -> None:
        self._route("GET")

    def do_POST(self) -> None:
        self._route("POST")

    def _route(self, verb: str) -> None:
        path = urllib.parse.urlsplit(self.path).path
        if path.startswith("/__admin/"):
            self._admin(verb, path[len("/__admin/") :])
            return
        m = METHOD_PREFIX.match(path)
        if not m or m.group("method_admin"):
            self._send(404, {"ok": False, "description": "not found"})
            return
        token = urllib.parse.unquote(m.group("token") or "")
        method = m.group("method") or ""
        if not token or token != TOKEN:
            self._send(401, {"ok": False, "description": "unauthorized"})
            return
        params = self._read_params()
        fp = token_fingerprint(token)
        if method == "getMe":
            self._send(200, {"ok": True, "result": {
                "id": 7000001, "is_bot": True, "first_name": "R12 Mock Bot",
                "username": "r12_mock_bot", "can_join_groups": False,
                "can_read_all_group_messages": False, "supports_inline_queries": False,
            }})
            return
        if method == "getUpdates":
            try:
                offset = int(params.get("offset") or 0)
                timeout = min(float(params.get("timeout") or 0), 50.0)
                limit = max(1, min(int(params.get("limit") or 100), 100))
            except ValueError:
                self._send(400, {"ok": False, "description": "bad getUpdates params"})
                return
            updates = STATE.get_updates(offset, timeout, limit)
            self._send(200, {"ok": True, "result": updates})
            return
        if method == "sendMessage":
            chat_id = params.get("chat_id")
            text = params.get("text") or ""
            if chat_id in (None, ""):
                self._send(400, {"ok": False, "description": "chat_id is required"})
                return
            try:
                chat_id = int(chat_id)
            except ValueError:
                pass
            item = STATE.send_message(fp, chat_id, text)
            self._send(200, {"ok": True, "result": {
                "message_id": item["message_id"],
                "chat": {"id": chat_id, "type": "private"},
                "date": item["date"],
                "text": text,
            }})
            return
        if method in ("deleteWebhook", "setWebhook"):
            self._send(200, {"ok": True, "result": True})
            return
        if method == "getWebhookInfo":
            self._send(200, {"ok": True, "result": {"url": "", "has_custom_certificate": False, "pending_update_count": 0}})
            return
        self._send(404, {"ok": False, "description": "unknown method"})

    def _admin(self, verb: str, name: str) -> None:
        if verb == "POST" and name == "push":
            params = self._read_params()
            try:
                result = STATE.push(params)
            except (TypeError, ValueError) as exc:
                self._send(400, {"ok": False, "description": "bad push body: %s" % exc})
                return
            self._send(200, result)
            return
        if verb == "GET" and name == "state":
            self._send(200, STATE.snapshot())
            return
        if verb == "GET" and name == "sent":
            self._send(200, STATE.send_snapshot())
            return
        if verb == "GET" and name == "updates":
            self._send(200, STATE.updates_snapshot())
            return
        if verb == "POST" and name == "reset":
            STATE.reset()
            self._send(200, {"ok": True})
            return
        self._send(404, {"ok": False, "description": "unknown admin method"})


def main() -> int:
    global STATE, TOKEN
    ap = argparse.ArgumentParser(description="Telegram Bot API mock（R12 离线验收）")
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=0, help="0 = 随机空闲端口（默认，临时端口）")
    ap.add_argument("--state", default="/tmp/r12-mock-telegram.json", help="状态文件（0600；不含 token）")
    ap.add_argument("--token-file", default="", help="bot token 文件；缺省取环境变量 MOCK_TG_TOKEN")
    ap.add_argument("--max-updates", type=int, default=500)
    ap.add_argument("--lease-seconds", type=int, default=0, help=">0 时到点自动退出（测试兜底）")
    args = ap.parse_args()

    token = ""
    if args.token_file:
        try:
            with open(args.token_file, "r", encoding="utf-8") as fh:
                token = fh.read().strip()
        except OSError as exc:
            log("读取 token 文件失败: %s" % exc)
            return 2
    token = token or (os.environ.get("MOCK_TG_TOKEN") or "").strip()
    if not token:
        log("缺少 bot token：用 --token-file 或 MOCK_TG_TOKEN 提供（不要放在命令行参数里）")
        return 2
    TOKEN = token
    STATE = MockState(args.state, args.max_updates)

    srv = ThreadingHTTPServer((args.host, args.port), Handler)
    port = srv.server_address[1]
    log("listening on http://%s:%d (state=%s, token=%s)" % (args.host, port, args.state, "set" if token else "missing"))

    if args.lease_seconds > 0:
        def _stop() -> None:
            time.sleep(args.lease_seconds)
            log("lease 到期，退出")
            srv.shutdown()
        threading.Thread(target=_stop, daemon=True).start()

    def _signal(_signum, _frame) -> None:
        log("收到信号，退出")
        srv.shutdown()

    signal.signal(signal.SIGTERM, _signal)
    signal.signal(signal.SIGINT, _signal)
    try:
        srv.serve_forever(poll_interval=0.2)
    finally:
        srv.server_close()
        STATE.save()
    return 0


if __name__ == "__main__":
    sys.exit(main())
