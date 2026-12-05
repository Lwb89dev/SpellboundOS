#!/usr/bin/env python3
"""Host and on-watch control client for SpellboundOS (Unix IPC socket and USB serial capture)."""

import argparse
import json
import os
import select
import socket
import sys
import termios
import time
import tty
from pathlib import Path

DEFAULT_SOCKET = "/run/spellbound/bus.sock"


def ipc_call(sock_path: str, request: dict, timeout: float = 5.0) -> dict:
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
        s.settimeout(timeout)
        s.connect(sock_path)
        s.sendall((json.dumps(request) + "\n").encode("utf-8"))
        buf = bytearray()
        while b"\n" not in buf:
            chunk = s.recv(4096)
            if not chunk:
                break
            buf.extend(chunk)
    line = bytes(buf).split(b"\n", 1)[0].decode("utf-8", "replace").strip()
    if not line:
        raise RuntimeError("empty IPC response")
    return json.loads(line)


def ipc_subscribe(sock_path: str, topic: str, max_events: int = 0, timeout: float = 0.0):
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
        if timeout > 0:
            s.settimeout(timeout)
        s.connect(sock_path)
        s.sendall((json.dumps({"cmd": "subscribe", "topic": topic}) + "\n").encode("utf-8"))
        reader = s.makefile("r", encoding="utf-8")
        ack_line = reader.readline()
        if not ack_line:
            raise RuntimeError("IPC closed before subscribe ack")
        ack = json.loads(ack_line)
        if not ack.get("ok"):
            raise RuntimeError(f"subscribe failed: {ack.get('error')}")
        count = 0
        for line in reader:
            line = line.strip()
            if not line:
                continue
            yield json.loads(line)
            count += 1
            if max_events > 0 and count >= max_events:
                break


def capture_serial_command(serial_path: str, command: str, timeout: float = 10.0) -> str:
    fd = os.open(serial_path, os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
    try:
        try:
            tty.setraw(fd, termios.TCSANOW)
        except termios.error:
            pass
        # Nudge prompt first
        os.write(fd, b"\n")
        deadline = time.monotonic() + timeout
        buf = bytearray()
        while b"spellbound> " not in buf and time.monotonic() < deadline:
            r, _, _ = select.select([fd], [], [], 0.2)
            if r:
                buf.extend(os.read(fd, 4096))
        start = len(buf)
        os.write(fd, (command + "\n").encode("ascii"))
        while b"spellbound> " not in buf[start:] and time.monotonic() < deadline:
            r, _, _ = select.select([fd], [], [], 0.2)
            if r:
                buf.extend(os.read(fd, 4096))
        segment = bytes(buf[start:]).decode("utf-8", "replace")
        # Strip echoed command line and trailing prompt.
        lines = segment.splitlines()
        if lines and lines[0].strip() == command.strip():
            lines = lines[1:]
        if lines and lines[-1].strip().startswith("spellbound>"):
            lines = lines[:-1]
        return "\n".join(lines).strip()
    finally:
        os.close(fd)


def parse_kv_pairs(pairs: list[str]) -> dict:
    payload: dict = {}
    for kv in pairs:
        if "=" not in kv:
            raise ValueError(f"expected key=value, got {kv!r}")
        k, v = kv.split("=", 1)
        if k == "sats" and v.isdigit():
            payload[k] = int(v)
        else:
            payload[k] = v
    return payload


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--socket", default=DEFAULT_SOCKET, help="SpellboundOS IPC Unix socket path")
    sub = parser.add_subparsers(dest="cmd", required=True)

    sub.add_parser("ping")
    sub.add_parser("status")
    sub.add_parser("wake")
    sub.add_parser("alerts")

    pub = sub.add_parser("publish")
    pub.add_argument("topic")
    pub.add_argument("type")
    pub.add_argument("kv", nargs="*")

    sub_p = sub.add_parser("subscribe")
    sub_p.add_argument("topic", nargs="?", default="")
    sub_p.add_argument("--count", type=int, default=0)

    cap = sub.add_parser("capture", help="Capture Day-1 hardware report over USB serial")
    cap.add_argument("--serial", required=True, help="Serial port path (e.g. /dev/ttyACM0)")
    cap.add_argument("--command", default="diag hardware --json")
    cap.add_argument("--out", type=Path, default=None)
    cap.add_argument("--timeout", type=float, default=10.0)

    args = parser.parse_args(argv)

    if args.cmd in ("ping", "status", "wake", "alerts"):
        resp = ipc_call(args.socket, {"cmd": args.cmd})
        print(json.dumps(resp, indent=2))
        return 0 if resp.get("ok") else 1

    if args.cmd == "publish":
        payload = parse_kv_pairs(args.kv)
        resp = ipc_call(
            args.socket,
            {"cmd": "publish", "event": {"topic": args.topic, "type": args.type, "source": "watchctl", "payload": payload}},
        )
        print(json.dumps(resp, indent=2))
        return 0 if resp.get("ok") else 1

    if args.cmd == "subscribe":
        for ev in ipc_subscribe(args.socket, args.topic, max_events=args.count):
            print(json.dumps(ev))
        return 0

    if args.cmd == "capture":
        output = capture_serial_command(args.serial, args.command, timeout=args.timeout)
        if args.out is not None:
            args.out.write_text(output + "\n", encoding="utf-8")
            print(f"Captured {len(output)} bytes to {args.out}")
        else:
            print(output)
        return 0

    return 2


if __name__ == "__main__":
    raise SystemExit(main())
