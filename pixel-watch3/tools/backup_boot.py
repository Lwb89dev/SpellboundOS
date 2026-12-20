#!/usr/bin/env python3
"""Copy a partition of the watch to the PC over the SpellboundOS USB console.

Run it while SpellboundOS is running from RAM (`fastboot boot <image>`), so
that the copy is of the partition as the watch shipped it. The watch opens
the partition read-only; nothing on the watch is written.

Usage: backup_boot.py <out.img> [--partition boot_b] [--port /dev/ttyACM0]

The watch reports the partition's size and SHA-256 first (`diag part-hash`),
then sends it in 8 MiB ranges (`diag part-dump`), each with its own hash.
rebuild_part_dump.py puts the image together and writes it only when every
range and the whole partition match. Standard library only; Linux.
"""
import argparse
import os
import re
import select
import subprocess
import sys
import termios
import time
import tty

PROMPT = b"spellbound>"
RANGE = 8 * 1024 * 1024
PARTHASH = re.compile(rb"PARTHASH (\S+) size=(\d+) read=(\d+) sha256=([0-9a-f]{64})")


class Console:
    def __init__(self, port):
        self.fd = os.open(port, os.O_RDWR | os.O_NOCTTY)
        tty.setraw(self.fd)
        termios.tcflush(self.fd, termios.TCIOFLUSH)

    def run(self, cmd, sink=None, timeout=120.0, quiet=1.0):
        """Send one command; return its output (or stream it to sink)."""
        os.write(self.fd, cmd.encode() + b"\r\n")
        buf, tail = bytearray(), b""
        start = last = time.time()
        while True:
            r, _, _ = select.select([self.fd], [], [], 0.2)
            now = time.time()
            if r:
                data = os.read(self.fd, 65536)
                if not data:
                    raise SystemExit("the console closed")
                last = now
                if sink:
                    sink.write(data)
                    tail = (tail + data)[-64:]
                else:
                    buf += data
                    tail = bytes(buf[-64:])
                continue
            if tail.rstrip().endswith(PROMPT) and now - last > quiet:
                return bytes(buf)
            if now - start > timeout:
                raise SystemExit(f"no answer to {cmd!r} within {timeout:.0f} s")

    def close(self):
        os.close(self.fd)


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("out", help="image file to write, e.g. boot_b-stock.img")
    ap.add_argument("--partition", default="boot_b")
    ap.add_argument("--port", default="/dev/ttyACM0")
    a = ap.parse_args()
    if not re.fullmatch(r"[a-z0-9_]+", a.partition):
        sys.exit("bad partition name")
    if os.path.exists(a.out):
        sys.exit(f"{a.out} already exists: choose another name")

    con = Console(a.port)
    con.run("help", timeout=15)  # the first command after boot can be swallowed
    out = con.run(f"diag part-hash {a.partition}", timeout=120)
    m = PARTHASH.search(out)
    if not m or m.group(2) != m.group(3):
        sys.exit("the watch did not report the partition:\n" + out.decode(errors="replace"))
    size, want = int(m.group(2)), m.group(4).decode()
    print(f"{a.partition}: {size} bytes, sha256 {want}")

    log = a.out + ".dump.log"
    with open(log, "wb") as sink:
        for off in range(0, size, RANGE):
            n = min(RANGE, size - off)
            print(f"  {off // (1024 * 1024):3d}-{(off + n) // (1024 * 1024):3d} MiB", flush=True)
            con.run(f"diag part-dump {a.partition} {off} {n}", sink=sink, timeout=600)
    con.close()

    rebuild = os.path.join(os.path.dirname(os.path.abspath(__file__)), "rebuild_part_dump.py")
    res = subprocess.run([sys.executable, rebuild, a.out, str(size), want, log])
    if res.returncode != 0:
        sys.exit("the copy did not match the watch: nothing kept; try again")
    os.remove(log)
    print(f"{a.out}: verified, sha256 {want}")


if __name__ == "__main__":
    main()
