#!/usr/bin/env python3
"""Boot the ARM64 SpellboundOS initramfs in QEMU and verify OS subsystems as PID 1."""

import argparse
import os
import select
import subprocess
import sys
import time
from pathlib import Path


def read_until(proc, fd, needle: bytes, timeout: float, transcript: bytearray, start: int = 0) -> None:
    deadline = time.monotonic() + timeout
    while needle not in transcript[start:]:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError(
                f"Timed out waiting for {needle!r}. Tail:\n{transcript[-1200:].decode('utf-8', 'replace')}"
            )
        ready, _, _ = select.select([fd], [], [], min(remaining, 0.25))
        if ready:
            chunk = os.read(fd, 4096)
            if not chunk:
                break
            transcript.extend(chunk)
        elif proc.poll() is not None:
            break
    if needle not in transcript[start:]:
        raise RuntimeError(
            f"QEMU exited before {needle!r}. Tail:\n{transcript[-1200:].decode('utf-8', 'replace')}"
        )


def send_cmd(proc, fd, cmd: str, expect: list[bytes], timeout: float, transcript: bytearray) -> bytes:
    start = len(transcript)
    assert proc.stdin is not None
    proc.stdin.write((cmd + "\n").encode("ascii"))
    proc.stdin.flush()
    read_until(proc, fd, b"spellbound> ", timeout, transcript, start=start)
    segment = bytes(transcript[start:])
    for needle in expect:
        if needle not in segment:
            raise AssertionError(
                f"Command {cmd!r} missing expected {needle!r}.\nOutput:\n{segment.decode('utf-8', 'replace')}"
            )
    return segment


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--qemu", required=True, help="Path to qemu-system-aarch64")
    parser.add_argument("--kernel", required=True, help="Path to ARM64 virt Linux Image")
    parser.add_argument("--initramfs", required=True, help="Path to initramfs.cpio.gz")
    parser.add_argument("--ld-library-path", default="", help="Optional LD_LIBRARY_PATH for local QEMU root")
    parser.add_argument("--timeout", type=float, default=35.0)
    args = parser.parse_args()

    env = os.environ.copy()
    if args.ld_library_path:
        existing = env.get("LD_LIBRARY_PATH", "")
        env["LD_LIBRARY_PATH"] = (
            f"{args.ld_library_path}:{existing}" if existing else args.ld_library_path
        )

    cmd = [
        args.qemu,
        "-machine", "virt",
        "-cpu", "cortex-a53",
        "-m", "256M",
        "-nographic",
        "-nic", "none",
        "-no-reboot",
        "-kernel", args.kernel,
        "-initrd", args.initramfs,
        "-append", "console=ttyAMA0 rdinit=/init",
    ]
    proc = subprocess.Popen(
        cmd,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        env=env,
        bufsize=0,
    )
    transcript = bytearray()
    try:
        assert proc.stdout is not None
        fd = proc.stdout.fileno()
        read_until(proc, fd, b"spellbound> ", args.timeout, transcript)
        if b"SpellboundOS / Linux ARM64" not in transcript:
            raise AssertionError("Missing SpellboundOS boot banner")

        send_cmd(
            proc, fd, "sys status",
            [
                b"host=spellbound", b"pid=1", b"ipc-bus", b"power-mgr",
                b"input-mgr", b"ui-shell", b"nostr-sync", b"net-mgr",
                b"sensor-mgr", b"thermal-mgr", b"watchdog-mgr", b"sys-health", b"running",
            ],
            10.0, transcript,
        )
        send_cmd(proc, fd, "thermal status", [b"Thermal: level=nominal"], 10.0, transcript)
        send_cmd(proc, fd, "relay add wss://relay.example.org", [b"Added relay wss://relay.example.org"], 10.0, transcript)
        send_cmd(proc, fd, "relay list", [b"wss://relay.example.org"], 10.0, transcript)
        send_cmd(proc, fd, "relay remove wss://relay.example.org", [b"Removed relay"], 10.0, transcript)
        send_cmd(proc, fd, "boot status", [b"Boot: count=1", b"Watchdog:"], 10.0, transcript)
        send_cmd(proc, fd, "boot mark-healthy", [b"Boot marked healthy."], 10.0, transcript)
        send_cmd(proc, fd, "usb status", [b"USB: configfs="], 10.0, transcript)
        send_cmd(proc, fd, "power status", [b"Power: state=active", b"Wake locks: none"], 10.0, transcript)
        send_cmd(proc, fd, "clock status", [b"Clock:", b"ntp=pool.ntp.org:123"], 10.0, transcript)
        send_cmd(proc, fd, "sensors status", [b"Sensors:"], 10.0, transcript)
        send_cmd(proc, fd, "haptics status", [b"Haptics: backend=software", b"enabled=true"], 10.0, transcript)
        send_cmd(proc, fd, "haptics play zap 21000", [b"Played haptic pattern zap"], 10.0, transcript)
        send_cmd(proc, fd, "net status", [b"Network: online="], 10.0, transcript)
        send_cmd(proc, fd, "net wifi save SpellboundLab testpass", [b'Saved Wi-Fi profile "SpellboundLab"'], 10.0, transcript)
        send_cmd(
            proc, fd,
            "outbox vote 1111111111111111111111111111111111111111111111111111111111111111 still",
            [b"Queued road vote"],
            10.0, transcript,
        )
        send_cmd(proc, fd, "outbox list", [b"road_vote"], 10.0, transcript)
        send_cmd(proc, fd, "outbox clear", [b"Outbox cleared."], 10.0, transcript)
        send_cmd(proc, fd, "display test-card /tmp/card.ppm", [b"Rendered test card to /tmp/card.ppm"], 10.0, transcript)
        send_cmd(proc, fd, "display info", [b"backend=memory", b"408x408"], 10.0, transcript)
        send_cmd(proc, fd, "ui screen alerts", [b"UI screen=alerts"], 10.0, transcript)
        send_cmd(proc, fd, "ui screen settings", [b"UI screen=settings"], 10.0, transcript)
        send_cmd(proc, fd, "ui render /tmp/ui.ppm", [b"Rendered UI (settings) to /tmp/ui.ppm"], 10.0, transcript)
        send_cmd(proc, fd, "config set brightness 65", [b"Updated brightness"], 10.0, transcript)
        send_cmd(proc, fd, "config show", [b'"active_brightness": 65'], 10.0, transcript)
        send_cmd(
            proc, fd, "bus publish notification zap sats=21000 author=Outkast",
            [b"Published", b"topic=notification", b"type=zap"],
            10.0, transcript,
        )
        send_cmd(proc, fd, "bus alerts", [b"ZAP 21000 SAT"], 10.0, transcript)
        send_cmd(proc, fd, "ui status", [b"overlay=true(zap)"], 10.0, transcript)
        send_cmd(proc, fd, "input inject tap 204 204", [b"Injected tap (204,204)"], 10.0, transcript)
        send_cmd(proc, fd, "ui status", [b"overlay=false"], 10.0, transcript)
        send_cmd(proc, fd, "input inject crown 2", [b"Injected crown +2"], 10.0, transcript)
        send_cmd(
            proc, fd,
            "signer pair bunker://0000000000000000000000000000000000000000000000000000000000000001?relay=wss://relay.example.org",
            [b"Paired remote signer"],
            10.0, transcript,
        )
        send_cmd(proc, fd, "signer status", [b"Signer: configured"], 10.0, transcript)
        send_cmd(proc, fd, "signer clear", [b"Cleared NIP-46 signer pairing."], 10.0, transcript)
        send_cmd(proc, fd, "sync status", [b"Sync: count="], 10.0, transcript)
        send_cmd(proc, fd, "diag hardware", [b"Board: variant=qemu-virt"], 10.0, transcript)
        send_cmd(proc, fd, "diag save /run/spellbound/hw-report.json", [b"Saved hardware report"], 10.0, transcript)
        send_cmd(proc, fd, "demo", [b"Offline demo / signed synthetic events"], 10.0, transcript)

        assert proc.stdin is not None
        proc.stdin.write(b"poweroff\n")
        proc.stdin.flush()
        proc.wait(timeout=15.0)
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait(timeout=5.0)

    if proc.returncode != 0:
        sys.stderr.write(transcript[-1200:].decode("utf-8", "replace"))
        raise RuntimeError(f"QEMU exited with status {proc.returncode}")

    print("QEMU ARM64 OS smoke test passed: PID 1, supervisor, power, display, config, bus, input, demo, poweroff.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
