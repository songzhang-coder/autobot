#!/usr/bin/env python3
"""第一方 IM（Telegram）通道插件骨架（R12 / O2a），只用 Python 3 标准库。

形态对齐 `docs/plugin-kernel.md` 的长驻 listen 插件（生产版由 runtime 经
`autoai.runtime.listen` 唤醒，`AUTOAI_CHANNEL_BINDINGS` 注入通道参数；插件把入站
POST 到网关、把 `channel.reply` 出站写回 Telegram）。本文件是**不依赖 runtime 的
mock 骨架**：入站来自 `scripts/mock-im/mock_telegram.py`，出站由测试驱动经回执文件
注入，用于离线验收信任链（配对/白名单/限流/幂等/审计）与 sendMessage 方向。

安全口径：
- bot token 只从 `--token-file` 或 `MOCK_TG_TOKEN` 读，不写进 argv、不打印、不落盘；
- 网关凭据（Cookie 或 runner 会话头）从 0600 文件/环境读，不打印；
- 日志只记状态码、runId、messageId，不记正文与 token。

示例：
    python3 telegram_channel_plugin.py \
      --mock-url http://127.0.0.1:18090 --gateway-url http://127.0.0.1:18091 \
      --token-file /tmp/r12-e2e-.../secrets/mock-token \
      --bot-id <botId> --cookie-file /tmp/r12-e2e-.../secrets/ws_auth \
      --reply-file /tmp/r12-e2e-.../replies.jsonl --max-seconds 120
"""

from __future__ import annotations

import argparse
import json
import os
import signal
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

MAX_TEXT = 8000
POLL_TIMEOUT = 20


def log(event: str, **fields) -> None:
    item = {"ts": time.strftime("%Y-%m-%dT%H:%M:%S"), "event": event}
    item.update({k: v for k, v in fields.items() if v is not None})
    sys.stderr.write(json.dumps(item, ensure_ascii=False) + "\n")
    sys.stderr.flush()


def http_json(url: str, payload: dict | None, headers: dict, timeout: float) -> tuple[int, dict]:
    data = None
    if payload is not None:
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        headers = dict(headers)
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method="POST" if data is not None else "GET")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read()
            try:
                body = json.loads(raw.decode("utf-8") or "{}")
            except json.JSONDecodeError:
                body = {"raw": raw.decode("utf-8", "replace")}
            return resp.status, body
    except urllib.error.HTTPError as exc:
        raw = exc.read()
        try:
            body = json.loads(raw.decode("utf-8") or "{}")
        except json.JSONDecodeError:
            body = {"raw": raw.decode("utf-8", "replace")}
        return exc.code, body
    except urllib.error.URLError as exc:
        return 0, {"error": str(exc.reason)}


class Plugin:
    def __init__(self, args: argparse.Namespace) -> None:
        self.args = args
        self.token = self._read_secret(args.token_file, "MOCK_TG_TOKEN", "bot token")
        self.auth_headers = self._auth_headers(args)
        self.offset = 0
        self.stop = threading.Event()
        self.reply_path = args.reply_file
        self.reply_pos = 0

    @staticmethod
    def _read_secret(path: str, env_name: str, what: str) -> str:
        value = ""
        if path:
            with open(path, "r", encoding="utf-8") as fh:
                value = fh.read().strip()
        if not value:
            value = (os.environ.get(env_name) or "").strip()
        if not value:
            raise SystemExit("缺少 %s：用文件或环境变量提供，不要放在命令行参数里" % what)
        return value

    @staticmethod
    def _auth_headers(args: argparse.Namespace) -> dict:
        if args.cookie_file:
            with open(args.cookie_file, "r", encoding="utf-8") as fh:
                cookie = fh.read().strip()
            if cookie:
                return {"Cookie": cookie}
        if args.session_id:
            return {"X-AutoAI-Session-Id": args.session_id}
        raise SystemExit("缺少网关凭据：--cookie-file 或 --session-id")

    def mock_url(self, method: str) -> str:
        return "%s/bot%s/%s" % (self.args.mock_url.rstrip("/"), urllib.parse.quote(self.token, safe=":"), method)

    def send_message(self, chat_id, text: str) -> None:
        code, body = http_json(
            self.mock_url("sendMessage"),
            {"chat_id": chat_id, "text": text},
            {},
            timeout=10,
        )
        if code != 200 or not body.get("ok"):
            log("send_failed", chatId=chat_id, status=code)
            return
        log("sent", chatId=chat_id, messageId=body.get("result", {}).get("message_id"))

    def poll_once(self) -> None:
        params = urllib.parse.urlencode({"offset": self.offset, "timeout": POLL_TIMEOUT, "limit": 20})
        code, body = http_json(self.mock_url("getUpdates") + "?" + params, None, {}, timeout=POLL_TIMEOUT + 10)
        if code != 200 or not body.get("ok"):
            log("get_updates_failed", status=code)
            time.sleep(1)
            return
        for update in body.get("result") or []:
            update_id = int(update.get("update_id") or 0)
            if update_id >= self.offset:
                self.offset = update_id + 1
            self.handle(update)

    def handle(self, update: dict) -> None:
        message = update.get("message") or {}
        sender = (message.get("from") or {}).get("id")
        chat = (message.get("chat") or {}).get("id")
        message_id = message.get("message_id")
        text = message.get("text")
        if sender is None or message_id is None or text is None:
            log("skip_non_text", updateId=update.get("update_id"))
            return
        if len(text) > MAX_TEXT:
            text = text[:MAX_TEXT]
        payload = {
            "channel": "telegram",
            "botId": self.args.bot_id,
            "senderId": str(sender),
            "messageId": str(message_id),
            "chatId": str(chat if chat is not None else ""),
            "text": text,
        }
        code, body = http_json(
            self.args.gateway_url.rstrip("/") + "/api/channel/im/inbound",
            payload,
            self.auth_headers,
            timeout=30,
        )
        self.observe(code, body, chat)

    def observe(self, code: int, body: dict, chat) -> None:
        data = body.get("data") or {}
        status = data.get("status") or body.get("code") or ""
        if code == 202 and status == "pairing_required":
            pairing = data.get("pairingCode") or ""
            expires = data.get("expiresInSec") or 0
            log("pairing_required", expiresInSec=expires)
            if pairing:
                self.send_message(chat, "配对码 %s，%s 秒内有效；请让助手主人批准后再发消息。" % (pairing, expires))
            return
        if code == 200 and status == "accepted":
            log("accepted", runId=data.get("runId"), sessionId=data.get("sessionId"))
            return
        if code == 200 and status == "duplicate":
            log("duplicate", runId=data.get("runId"))
            return
        if code == 429:
            log("rate_limited", retryAfterSec=body.get("retryAfterSec") or data.get("retryAfterSec"))
            return
        log("ingress_failed", status=code, code=body.get("code"), message=body.get("message"))

    def watch_replies(self) -> None:
        """出站回执注入口：每行 `{"chatId":..., "text":"..."}`，调 mock sendMessage。

        生产形态里这一步由 runtime 的 `channel.reply` WS 帧驱动；离线验收用文件回环，
        避免把「没有 runtime 的 mock」当成端到端。
        """
        if not self.reply_path:
            return
        while not self.stop.is_set():
            try:
                if not os.path.exists(self.reply_path):
                    self.stop.wait(0.2)
                    continue
                size = os.path.getsize(self.reply_path)
                if size < self.reply_pos:
                    self.reply_pos = 0
                if size == self.reply_pos:
                    self.stop.wait(0.2)
                    continue
                with open(self.reply_path, "r", encoding="utf-8") as fh:
                    fh.seek(self.reply_pos)
                    while True:
                        line = fh.readline()
                        if not line:
                            break
                        self.reply_pos = fh.tell()
                        line = line.strip()
                        if not line:
                            continue
                        try:
                            item = json.loads(line)
                        except json.JSONDecodeError:
                            log("reply_bad_json")
                            continue
                        chat = item.get("chatId")
                        text = item.get("text") or ""
                        if chat is None or not text:
                            log("reply_skip_empty")
                            continue
                        self.send_message(chat, text)
            except OSError as exc:
                log("reply_read_failed", error=str(exc))
                self.stop.wait(0.5)

    def run(self) -> int:
        log("plugin_start", mockUrl=self.args.mock_url, gatewayUrl=self.args.gateway_url, botId=self.args.bot_id)
        code, body = http_json(self.mock_url("getMe"), None, {}, timeout=10)
        if code != 200 or not body.get("ok"):
            log("get_me_failed", status=code)
            return 2
        log("get_me", username=(body.get("result") or {}).get("username"))
        threading.Thread(target=self.watch_replies, daemon=True).start()
        started = time.monotonic()
        while not self.stop.is_set():
            if self.args.max_seconds > 0 and time.monotonic() - started > self.args.max_seconds:
                log("max_seconds_reached")
                break
            self.poll_once()
        return 0

    def shutdown(self, *_) -> None:
        self.stop.set()


def main() -> int:
    ap = argparse.ArgumentParser(description="第一方 IM（Telegram）通道插件骨架（mock 版）")
    ap.add_argument("--mock-url", required=True, help="mock Telegram API 基址")
    ap.add_argument("--gateway-url", required=True, help="AutoAI 网关基址")
    ap.add_argument("--bot-id", required=True)
    ap.add_argument("--token-file", default="", help="bot token 文件（0600；缺省读 MOCK_TG_TOKEN）")
    ap.add_argument("--cookie-file", default="", help="`ws_auth=<值>` 文件（0600；离线验收用）")
    ap.add_argument("--session-id", default="", help="runner 身份：X-AutoAI-Session-Id（生产 plugin 用）")
    ap.add_argument("--reply-file", default="", help="出站回执 JSONL（mock 回环用）")
    ap.add_argument("--max-seconds", type=int, default=0)
    args = ap.parse_args()

    plugin = Plugin(args)
    signal.signal(signal.SIGTERM, plugin.shutdown)
    signal.signal(signal.SIGINT, plugin.shutdown)
    return plugin.run()


if __name__ == "__main__":
    sys.exit(main())
