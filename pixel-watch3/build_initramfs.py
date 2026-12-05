#!/usr/bin/env python3
"""Package the static Linux init and early console devices as newc."""

import argparse
import gzip
import os
import stat
from pathlib import Path
from tempfile import NamedTemporaryFile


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


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("init", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    init = args.init.read_bytes()
    entries = [
        ("dev", stat.S_IFDIR | 0o755),
        ("proc", stat.S_IFDIR | 0o755),
        ("sys", stat.S_IFDIR | 0o755),
        ("dev/console", stat.S_IFCHR | 0o600, b"", 5, 1),
        ("dev/null", stat.S_IFCHR | 0o666, b"", 1, 3),
        ("init", stat.S_IFREG | 0o755, init),
        ("TRAILER!!!", 0),
    ]
    with NamedTemporaryFile(dir=args.output.parent, delete=False) as temporary:
        try:
            with gzip.GzipFile(filename="", fileobj=temporary, mode="wb", mtime=0) as archive:
                for inode, entry in enumerate(entries, start=1):
                    write_entry(archive, inode, *entry)
            temporary.close()
            os.replace(temporary.name, args.output)
        finally:
            Path(temporary.name).unlink(missing_ok=True)


if __name__ == "__main__":
    main()
