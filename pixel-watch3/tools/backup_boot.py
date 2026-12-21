#!/usr/bin/env python3
"""Copy a partition of the watch to the PC over the SpellboundOS USB console.

Run it while SpellboundOS is running from RAM (`fastboot boot <image>`), so
that the copy is of the partition as the watch shipped it. The watch opens
the partition read-only; nothing on the watch is written.

Usage: backup_boot.py <out.img> [--partition boot_b] [--port PORT] [--stay]

The watch reports the partition's size and SHA-256 first (`diag part-hash`),
then sends it in 8 MiB ranges (`diag part-dump`), each with its own hash.
rebuild_part_dump.py puts the image together and writes it only when every
range and the whole partition match. Then it puts the watch into Fastboot for
the install, unless --stay is given.

Windows, macOS and Linux. The console is found by itself. On Windows the
script needs pyserial (`py -m pip install pyserial`); on macOS and Linux it uses
pyserial when it is there and the standard library otherwise.
"""
import argparse
import glob
import os
import re
import subprocess
import sys
import time

try:
    import serial  # pyserial
    from serial.tools import list_ports
except ImportError:
    serial = None

PROMPT = b"spellbound>"
RANGE = 8 * 1024 * 1024
GADGET = (0x0525, 0xA4A7)  # the watch's USB serial console (Linux g_serial)
PARTHASH = re.compile(rb"PARTHASH (\S+) size=(\d+) read=(\d+) sha256=([0-9a-f]{64})")


def find_port():
    if serial:
        for p in list_ports.comports():
            if (p.vid, p.pid) == GADGET:
                return p.device
    if os.name == "nt":
        sys.exit("This needs pyserial on Windows: py -m pip install pyserial")
    for pattern in ("/dev/ttyACM*", "/dev/cu.usbmodem*"):
        found = sorted(glob.glob(pattern))
        if len(found) == 1:
            return found[0]
        if found:
            sys.exit("Several serial ports (" + ", ".join(found) + "): choose one with --port")
    sys.exit("The watch's console was not found. Is SpellboundOS running, with the watch on the "
             "cradle? Lift the watch and put it back, wait 30 seconds and try again.")


class Console:
    def __init__(self, port):
        if serial:
            self.port = serial.Serial(port, 115200, timeout=0.2)
            self.port.reset_input_buffer()
            self.read = lambda: self.port.read(65536)
            self.write = self.port.write
            return
        import select
        import termios
        import tty

        fd = os.open(port, os.O_RDWR | os.O_NOCTTY)
        tty.setraw(fd)
        termios.tcflush(fd, termios.TCIOFLUSH)
        self.port = fd

        def read():
            r, _, _ = select.select([fd], [], [], 0.2)
            if not r:
                return b""
            data = os.read(fd, 65536)
            if not data:
                raise SystemExit("the console closed")
            return data

        self.read = read
        self.write = lambda data: os.write(fd, data)

    def run(self, cmd, sink=None, timeout=120.0, quiet=1.0):
        """Send one command; return its output (or stream it to sink)."""
        self.write(cmd.encode() + b"\r\n")
        buf, tail = bytearray(), b""
        start = last = time.time()
        while True:
            data = self.read()
            now = time.time()
            if data:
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

    def send(self, cmd):
        """A command that gets no answer, like a reboot."""
        self.write(cmd.encode() + b"\r\n")
        time.sleep(1)

    def close(self):
        if serial:
            self.port.close()
        else:
            os.close(self.port)


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("out", help="image file to write, e.g. boot_b-stock.img")
    ap.add_argument("--partition", default="boot_b")
    ap.add_argument("--port", help="the console, if it is not found by itself (COM5, /dev/ttyACM0 ...)")
    ap.add_argument("--stay", action="store_true", help="do not put the watch into Fastboot afterwards")
    a = ap.parse_args()
    if not re.fullmatch(r"[a-z0-9_]+", a.partition):
        sys.exit("bad partition name")
    if os.path.exists(a.out):
        sys.exit(f"{a.out} already exists: choose another name")

    port = a.port or find_port()
    print(f"console: {port}")
    con = Console(port)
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

    rebuild = os.path.join(os.path.dirname(os.path.abspath(__file__)), "rebuild_part_dump.py")
    res = subprocess.run([sys.executable, rebuild, a.out, str(size), want, log])
    if res.returncode != 0:
        con.close()
        sys.exit("the copy did not match the watch: nothing kept; try again")
    os.remove(log)
    print(f"{a.out}: verified, sha256 {want}")
    print("Keep this file in two places: it is your only way back to Wear OS.")
    if not a.stay:
        con.send("reboot bootloader")
        print("The watch is going into Fastboot for the install.")
    con.close()


if __name__ == "__main__":
    main()
