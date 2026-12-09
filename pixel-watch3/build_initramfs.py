#!/usr/bin/env python3
"""Package the static Linux init, early console devices, and base rootfs as newc."""

import argparse
import gzip
import os
import stat
from pathlib import Path
from tempfile import NamedTemporaryFile

OS_RELEASE = (
    'NAME="SpellboundOS"\n'
    'ID=spellbound\n'
    'PRETTY_NAME="SpellboundOS (Pixel Watch 3)"\n'
    'HOME_URL="https://github.com/Lwb89dev/SpellboundOS"\n'
).encode("ascii")

HOSTNAME = b"spellbound\n"


def write_entry(archive, inode, name, mode, data=b"", major=0, minor=0):
    name = name.encode("ascii") + b"\0"
    links = 2 if stat.S_ISDIR(mode) else 1
    fields = (inode, mode, 0, 0, links, 0, len(data), 0, 0, major, minor, len(name), 0)
    header = b"070701" + "".join(f"{field:08x}" for field in fields).encode("ascii")
    archive.write(header)
    archive.write(name)
    archive.write(b"\0" * (-(len(header) + len(name)) % 4))
    archive.write(data)
    archive.write(b"\0" * (-len(data) % 4))


def build_entries(init_bytes: bytes, ca_bundle: bytes | None = None, init_name: str = "init"):
    entries = [
        ("dev", stat.S_IFDIR | 0o755),
        ("dev/pts", stat.S_IFDIR | 0o755),
        ("proc", stat.S_IFDIR | 0o555),
        ("sys", stat.S_IFDIR | 0o555),
        ("run", stat.S_IFDIR | 0o755),
        ("run/spellbound", stat.S_IFDIR | 0o755),
        ("tmp", stat.S_IFDIR | 0o1777),
        ("root", stat.S_IFDIR | 0o700),
        ("etc", stat.S_IFDIR | 0o755),
        ("etc/spellbound", stat.S_IFDIR | 0o755),
        ("etc/ssl", stat.S_IFDIR | 0o755),
        ("etc/ssl/certs", stat.S_IFDIR | 0o755),
        ("var", stat.S_IFDIR | 0o755),
        ("var/lib", stat.S_IFDIR | 0o755),
        ("var/lib/spellbound", stat.S_IFDIR | 0o700),
        ("dev/console", stat.S_IFCHR | 0o600, b"", 5, 1),
        ("dev/null", stat.S_IFCHR | 0o666, b"", 1, 3),
        ("dev/zero", stat.S_IFCHR | 0o666, b"", 1, 5),
        ("etc/hostname", stat.S_IFREG | 0o644, HOSTNAME),
        ("etc/os-release", stat.S_IFREG | 0o644, OS_RELEASE),
    ]
    if ca_bundle:
        entries.append(("etc/ssl/certs/ca-certificates.crt", stat.S_IFREG | 0o644, ca_bundle))
    entries.append((init_name.lstrip("/"), stat.S_IFREG | 0o755, init_bytes))
    entries.append(("TRAILER!!!", 0))
    return entries


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("init", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--ca-bundle", type=Path, default=None, help="Optional PEM CA bundle to embed at /etc/ssl/certs/ca-certificates.crt")
    parser.add_argument("--init-name", default="init", help="Init binary path inside initramfs (default: init)")
    parser.add_argument("--stock-agm-probe", type=Path, help="Optional ARM32 Bionic AGM diagnostic binary")
    parser.add_argument("--stock-log-shim", type=Path, help="Optional ARM32 Bionic liblog-to-stderr preload library")
    args = parser.parse_args()
    init = args.init.read_bytes()
    ca_bundle = args.ca_bundle.read_bytes() if args.ca_bundle is not None else None
    entries = build_entries(init, ca_bundle=ca_bundle, init_name=args.init_name)
    with NamedTemporaryFile(dir=args.output.parent, delete=False) as temporary:
        try:
            if args.stock_agm_probe is not None:
                entries.insert(-1, ("stock-agm-probe", stat.S_IFREG | 0o755, args.stock_agm_probe.read_bytes()))
            if args.stock_log_shim is not None:
                entries.insert(-1, ("stock-log-shim.so", stat.S_IFREG | 0o644, args.stock_log_shim.read_bytes()))
            with gzip.GzipFile(filename="", fileobj=temporary, mode="wb", mtime=0) as archive:
                for inode, entry in enumerate(entries, start=1):
                    write_entry(archive, inode, *entry)
            temporary.close()
            os.replace(temporary.name, args.output)
        finally:
            Path(temporary.name).unlink(missing_ok=True)


if __name__ == "__main__":
    main()
