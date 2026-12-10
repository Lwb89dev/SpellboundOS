#!/usr/bin/env python3
"""Rebuild a partition image from `diag part-dump` console logs and verify it.

Usage: rebuild_part_dump.py <out.img> <expected-size> <expected-sha256> <log> [<log> ...]

Every PD line is base64-decoded at its offset; every PDEND range hash is
checked; the final image must match the size and the whole-partition
SHA-256 reported by `diag part-hash`. Nothing is written on mismatch.
"""
import base64
import hashlib
import re
import sys

PD = re.compile(r"^PD (\d+) ([A-Za-z0-9+/=]+)\s*$")
PDEND = re.compile(r"^PDEND (\S+) (\d+) (\d+) ([0-9a-f]{64})\s*$")


def main() -> int:
    out, size, want = sys.argv[1], int(sys.argv[2], 0), sys.argv[3].lower()
    img = bytearray(size)
    have = bytearray(size)  # 1 where a byte was received
    ranges = []
    for path in sys.argv[4:]:
        with open(path, "r", errors="replace") as f:
            for raw in f:
                line = raw.strip("\r\n").lstrip("\r")
                m = PD.match(line)
                if m:
                    off = int(m.group(1))
                    data = base64.b64decode(m.group(2), validate=True)
                    if off + len(data) > size:
                        sys.exit(f"PD line beyond partition end at {off}")
                    img[off:off + len(data)] = data
                    have[off:off + len(data)] = b"\x01" * len(data)
                    continue
                m = PDEND.match(line)
                if m:
                    ranges.append((int(m.group(2)), int(m.group(3)), m.group(4)))
    for off, length, digest in ranges:
        got = hashlib.sha256(img[off:off + length]).hexdigest()
        status = "ok" if got == digest else "MISMATCH"
        print(f"range {off:#x}+{length:#x}: {status}")
        if got != digest:
            return 1
    missing = have.count(0)
    if missing:
        print(f"missing {missing} bytes (first at {have.index(0):#x})")
        return 1
    got = hashlib.sha256(img).hexdigest()
    print(f"whole image sha256={got} expected={want}")
    if got != want:
        return 1
    with open(out, "xb") as f:
        f.write(img)
    print(f"wrote {out} ({size} bytes)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
