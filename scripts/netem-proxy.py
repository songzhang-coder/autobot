#!/usr/bin/env python3
"""用户态 TCP 丢包 / 延迟 / 抖动代理（autobot v2 M5.7 / S10）。

零 sudo、零第三方依赖（仅 Python 3 标准库）。监听 --listen，把连接转发到 --target；
对每个转发方向按 recv 块处理：

  --delay <dur>       每块基础延迟（如 200ms / 2s）
  --jitter <dur>      每块在 delay 上叠加 ±jitter 的均匀抖动
  --loss <pct>        以 pct% 概率把该块视为“丢包”
  --retransmit <dur>  “丢包”后按 TCP 重传语义等待该时长再补发同一块（默认 200ms）

设计说明：用户态代理无法真的丢弃字节后让内核重传；若直接丢字节会破坏 WebSocket 帧。
因此“丢包”实现为：该块延迟 --retransmit 后再按原顺序补发（模拟 TCP 丢包重传造成的
队头阻塞/延迟尖峰），字节流保持完整，用于 chaos 验证弱网下不误判离线。
有 root 的环境可用 `tc qdisc add dev <if> root netem loss 5% delay 200ms` 做内核级注入
（见 docs/v2.md §24 / docs/v2-ops.md），本脚本不调用 tc、不修改任何全局网络配置。

统计：优雅退出（SIGTERM/SIGINT）时写 --stats-file JSON
（connections_accepted / forwarded_chunks / forwarded_bytes / dropped_chunks /
retransmitted_chunks）。

示例：
  python3 scripts/netem-proxy.py --listen 127.0.0.1:18087 --target 127.0.0.1:18085 \\
      --loss 5% --delay 20ms --jitter 10ms --retransmit 200ms --stats-file /tmp/netem.json
  python3 scripts/netem-proxy.py --self-test
"""

import argparse
import json
import random
import signal
import socket
import sys
import threading
import time


def parse_duration_ms(text):
    raw = str(text).strip().lower()
    if raw.endswith("ms"):
        val = float(raw[:-2])
    elif raw.endswith("s"):
        val = float(raw[:-1]) * 1000.0
    else:
        val = float(raw)
    if val < 0:
        raise ValueError("duration must be >= 0")
    return val


def parse_percent(text):
    raw = str(text).strip()
    if raw.endswith("%"):
        raw = raw[:-1]
    val = float(raw)
    if val < 0 or val > 100:
        raise ValueError("percent must be within 0..100")
    return val


def parse_hostport(text, name):
    if ":" not in text:
        raise ValueError(f"{name} must be host:port")
    host, port = text.rsplit(":", 1)
    if not host:
        raise ValueError(f"{name} host is empty")
    port_i = int(port)
    if port_i <= 0 or port_i > 65535:
        raise ValueError(f"{name} port out of range")
    return host, port_i


class Stats:
    def __init__(self, cfg):
        self.lock = threading.Lock()
        self.connections_accepted = 0
        self.forwarded_chunks = 0
        self.forwarded_bytes = 0
        self.dropped_chunks = 0
        self.retransmitted_chunks = 0
        self.config = cfg

    def snapshot(self):
        with self.lock:
            return {
                "connections_accepted": self.connections_accepted,
                "forwarded_chunks": self.forwarded_chunks,
                "forwarded_bytes": self.forwarded_bytes,
                "dropped_chunks": self.dropped_chunks,
                "retransmitted_chunks": self.retransmitted_chunks,
                "loss_percent": self.config["loss"],
                "delay_ms": self.config["delay_ms"],
                "jitter_ms": self.config["jitter_ms"],
                "retransmit_ms": self.config["retransmit_ms"],
            }

    def write_file(self, path):
        if not path:
            return
        data = json.dumps(self.snapshot(), ensure_ascii=False, sort_keys=True)
        tmp = path + ".tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            f.write(data + "\n")
        import os

        os.replace(tmp, path)


def _sleep_ms(ms):
    if ms > 0:
        time.sleep(ms / 1000.0)


def _relay(src, dst, stats, cfg, rng, stop):
    while not stop.is_set():
        try:
            chunk = src.recv(65536)
        except socket.timeout:
            continue
        except OSError:
            break
        if not chunk:
            break
        if cfg["loss"] > 0 and rng.random() * 100.0 < cfg["loss"]:
            with stats.lock:
                stats.dropped_chunks += 1
            _sleep_ms(cfg["retransmit_ms"])
            with stats.lock:
                stats.retransmitted_chunks += 1
        delay = cfg["delay_ms"]
        if cfg["jitter_ms"] > 0:
            delay += rng.uniform(-cfg["jitter_ms"], cfg["jitter_ms"])
        _sleep_ms(max(0.0, delay))
        try:
            dst.sendall(chunk)
        except OSError:
            break
        with stats.lock:
            stats.forwarded_chunks += 1
            stats.forwarded_bytes += len(chunk)
    try:
        dst.shutdown(socket.SHUT_WR)
    except OSError:
        pass


def _handle_client(client, cfg, stats, rng):
    try:
        target = socket.create_connection((cfg["target_host"], cfg["target_port"]), timeout=5)
    except OSError as exc:
        print(f"[netem-proxy] target connect failed: {exc}", file=sys.stderr, flush=True)
        client.close()
        return
    client.settimeout(0.5)
    target.settimeout(0.5)
    with stats.lock:
        stats.connections_accepted += 1
    stop = threading.Event()
    t1 = threading.Thread(target=_relay, args=(client, target, stats, cfg, rng, stop), daemon=True)
    t2 = threading.Thread(target=_relay, args=(target, client, stats, cfg, rng, stop), daemon=True)
    t1.start()
    t2.start()
    t1.join()
    t2.join()
    for sock in (client, target):
        try:
            sock.close()
        except OSError:
            pass


def _serve(listener, cfg, stats, stop_event, ready_event=None):
    listener.settimeout(0.5)
    rng = random.Random(cfg["seed"])
    if ready_event is not None:
        ready_event.set()
    while not stop_event.is_set():
        try:
            client, _addr = listener.accept()
        except socket.timeout:
            continue
        except OSError:
            break
        threading.Thread(
            target=_handle_client, args=(client, cfg, stats, rng), daemon=True
        ).start()


def _make_listener(host, port):
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind((host, port))
    sock.listen(64)
    return sock


def self_test():
    """内置自测：本地 echo 服务 + 代理（含丢包重传/延迟/抖动），断言字节流完整与统计。"""
    echo = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    echo.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    echo.bind(("127.0.0.1", 0))
    echo.listen(8)
    echo_port = echo.getsockname()[1]
    echo_stop = threading.Event()

    def echo_loop():
        echo.settimeout(0.2)
        while not echo_stop.is_set():
            try:
                conn, _ = echo.accept()
            except socket.timeout:
                continue
            except OSError:
                break

            def echo_conn(c):
                c.settimeout(0.5)
                try:
                    while True:
                        data = c.recv(4096)
                        if not data:
                            break
                        c.sendall(data)
                except OSError:
                    pass
                finally:
                    c.close()

            threading.Thread(target=echo_conn, args=(conn,), daemon=True).start()

    threading.Thread(target=echo_loop, daemon=True).start()

    cfg = {
        "target_host": "127.0.0.1",
        "target_port": echo_port,
        "delay_ms": 2.0,
        "jitter_ms": 1.0,
        "loss": 50.0,
        "retransmit_ms": 5.0,
        "seed": 42,
    }
    stats = Stats(cfg)
    listener = _make_listener("127.0.0.1", 0)
    proxy_port = listener.getsockname()[1]
    stop_event = threading.Event()
    ready = threading.Event()
    threading.Thread(
        target=_serve, args=(listener, cfg, stats, stop_event, ready), daemon=True
    ).start()
    ready.wait(timeout=2)

    client = socket.create_connection(("127.0.0.1", proxy_port), timeout=2)
    client.settimeout(3)
    payload = b"".join(f"chunk-{i:03d};".encode() for i in range(40))
    client.sendall(payload)
    received = bytearray()
    deadline = time.time() + 5
    while len(received) < len(payload) and time.time() < deadline:
        part = client.recv(4096)
        if not part:
            break
        received.extend(part)
    client.close()
    stop_event.set()
    time.sleep(0.1)
    listener.close()
    echo_stop.set()
    echo.close()
    snap = stats.snapshot()
    if bytes(received) != payload:
        print(
            f"SELF-TEST FAIL echo mismatch got={len(received)} want={len(payload)}",
            file=sys.stderr,
        )
        return 1
    if snap["forwarded_chunks"] < 1 or snap["dropped_chunks"] < 1:
        print(f"SELF-TEST FAIL stats={snap}", file=sys.stderr)
        return 1
    if snap["retransmitted_chunks"] != snap["dropped_chunks"]:
        print(f"SELF-TEST FAIL retransmit stats={snap}", file=sys.stderr)
        return 1
    print(
        "SELF-TEST PASS bytes=%d forwarded_chunks=%d dropped_chunks=%d retransmitted_chunks=%d"
        % (len(payload), snap["forwarded_chunks"], snap["dropped_chunks"], snap["retransmitted_chunks"])
    )
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="autobot v2 用户态 TCP 丢包/延迟/抖动代理（零 sudo、仅标准库）",
        epilog="示例：netem-proxy.py --listen 127.0.0.1:18087 --target 127.0.0.1:18085 --loss 5% --delay 20ms --jitter 10ms",
    )
    parser.add_argument("--listen", help="监听地址 host:port")
    parser.add_argument("--target", help="上游目标 host:port（网关）")
    parser.add_argument("--delay", default="0ms", help="每块基础延迟（默认 0ms；支持 ms/s）")
    parser.add_argument("--jitter", default="0ms", help="每块 ±抖动（默认 0ms）")
    parser.add_argument("--loss", default="0%", help="丢包概率百分比 0..100（默认 0%%）")
    parser.add_argument(
        "--retransmit",
        default="200ms",
        help="“丢包”后补发前的重传等待（默认 200ms）",
    )
    parser.add_argument("--seed", type=int, default=None, help="随机种子（可复现）")
    parser.add_argument("--stats-file", default="", help="优雅退出时写 JSON 统计")
    parser.add_argument("--self-test", action="store_true", help="运行内置自测（echo 回环）")
    args = parser.parse_args(argv)

    if args.self_test:
        return self_test()
    if not args.listen or not args.target:
        parser.error("需要 --listen 与 --target（或使用 --self-test）")
    try:
        listen_host, listen_port = parse_hostport(args.listen, "--listen")
        target_host, target_port = parse_hostport(args.target, "--target")
        delay_ms = parse_duration_ms(args.delay)
        jitter_ms = parse_duration_ms(args.jitter)
        loss = parse_percent(args.loss)
        retransmit_ms = parse_duration_ms(args.retransmit)
    except (ValueError, argparse.ArgumentTypeError) as exc:
        parser.error(str(exc))

    cfg = {
        "target_host": target_host,
        "target_port": target_port,
        "delay_ms": delay_ms,
        "jitter_ms": jitter_ms,
        "loss": loss,
        "retransmit_ms": retransmit_ms,
        "seed": args.seed,
    }
    stats = Stats(cfg)
    listener = _make_listener(listen_host, listen_port)
    stop_event = threading.Event()

    def on_signal(_signum, _frame):
        stop_event.set()

    signal.signal(signal.SIGTERM, on_signal)
    signal.signal(signal.SIGINT, on_signal)
    print(
        f"[netem-proxy] ready listen={args.listen} target={args.target} "
        f"loss={loss:g}% delay={delay_ms:g}ms jitter={jitter_ms:g}ms retransmit={retransmit_ms:g}ms",
        flush=True,
    )
    try:
        _serve(listener, cfg, stats, stop_event)
    finally:
        try:
            listener.close()
        except OSError:
            pass
        stats.write_file(args.stats_file)
        print(f"[netem-proxy] stopped stats={json.dumps(stats.snapshot(), ensure_ascii=False)}", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
