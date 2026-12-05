#!/usr/bin/env python3
"""Verify Pixel Watch 3 Day-1 preflight artifacts: stock checksums, initramfs ELF, and Android v4 trial boot images."""

import argparse
import gzip
import hashlib
import json
import shutil
import struct
import sys
from pathlib import Path

ANDROID_BOOT_MAGIC = b"ANDROID!"
ARM64_IMAGE_MAGIC = b"ARM\x64"
ELF_MAGIC = b"\x7fELF"
EM_AARCH64 = 183


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def verify_stock_checksums(checksum_file: Path, stock_dir: Path) -> list[dict]:
    results = []
    if not checksum_file.is_file():
        return [{"name": str(checksum_file), "ok": False, "detail": "checksum manifest missing"}]
    for line in checksum_file.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split()
        if len(parts) < 2:
            continue
        expected, rel = parts[0].lower(), parts[1].lstrip("*")
        candidate = stock_dir / Path(rel).name
        if not candidate.is_file():
            results.append({"name": candidate.name, "ok": False, "detail": "missing"})
            continue
        actual = sha256_file(candidate)
        ok = actual == expected
        results.append({
            "name": candidate.name,
            "ok": ok,
            "detail": "sha256 ok" if ok else f"mismatch ({actual[:12]} != {expected[:12]})",
        })
    return results


def parse_newc_cpio(raw: bytes) -> dict[str, bytes]:
    entries: dict[str, bytes] = {}
    off = 0
    while off + 110 <= len(raw):
        if raw[off : off + 6] != b"070701":
            raise ValueError(f"invalid newc cpio magic at offset {off}")
        header = raw[off : off + 110].decode("ascii")
        filesize = int(header[54:62], 16)
        namesize = int(header[94:102], 16)
        name_start = off + 110
        name = raw[name_start : name_start + namesize - 1].decode("ascii", "replace")
        data_start = (name_start + namesize + 3) & ~3
        if name == "TRAILER!!!":
            break
        entries[name] = raw[data_start : data_start + filesize]
        off = (data_start + filesize + 3) & ~3
    return entries


def verify_initramfs(path: Path) -> dict:
    if not path.is_file():
        return {"name": path.name, "ok": False, "detail": "missing"}
    raw = gzip.decompress(path.read_bytes())
    entries = parse_newc_cpio(raw)
    required = ["init", "etc/os-release", "etc/hostname", "dev/console", "dev/null", "run/spellbound", "var/lib/spellbound"]
    missing = [r for r in required if r not in entries]
    if missing:
        return {"name": path.name, "ok": False, "detail": f"missing entries: {', '.join(missing)}"}
    init_elf = entries["init"]
    if len(init_elf) < 20 or init_elf[:4] != ELF_MAGIC or init_elf[4] != 2:
        return {"name": path.name, "ok": False, "detail": "/init is not a 64-bit ELF"}
    e_machine = struct.unpack_from("<H", init_elf, 18)[0]
    if e_machine != EM_AARCH64:
        return {"name": path.name, "ok": False, "detail": f"/init ELF machine={e_machine}, expected AArch64 ({EM_AARCH64})"}
    return {
        "name": path.name,
        "ok": True,
        "detail": f"aarch64 ELF ({len(init_elf) // 1024} KiB), {len(entries)} entries, {path.stat().st_size // 1024} KiB gz",
    }


def verify_boot_image_v4(path: Path) -> dict:
    if not path.is_file():
        return {"name": path.name, "ok": False, "detail": "missing"}
    data = path.read_bytes()
    if len(data) < 4096 + 64 or data[:8] != ANDROID_BOOT_MAGIC:
        return {"name": path.name, "ok": False, "detail": "not an Android boot image"}
    kernel_size, ramdisk_size, _os_ver, header_size = struct.unpack_from("<IIII", data, 8)
    header_version = struct.unpack_from("<I", data, 40)[0]
    if header_version != 4:
        return {"name": path.name, "ok": False, "detail": f"header_version={header_version}, expected 4"}
    if kernel_size == 0 or ramdisk_size != 0:
        return {"name": path.name, "ok": False, "detail": f"kernel_size={kernel_size} ramdisk_size={ramdisk_size}"}
    kernel_off = 4096
    if data[kernel_off + 56 : kernel_off + 60] != ARM64_IMAGE_MAGIC:
        return {"name": path.name, "ok": False, "detail": "embedded kernel missing ARM64 Image magic"}
    return {
        "name": path.name,
        "ok": True,
        "detail": f"Android v4, ARM64 kernel {kernel_size // (1024 * 1024)} MiB, ramdisk=0, header={header_size}B",
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parent.parent)
    parser.add_argument("--json", action="store_true", dest="as_json")
    parser.add_argument("--skip-stock", action="store_true")
    args = parser.parse_args()

    pw3 = args.repo_root / "pixel-watch3"
    build = args.repo_root / "build" / "pixel-watch3"

    report = {
        "tools": [
            {"name": tool, "ok": shutil.which(tool) is not None, "detail": shutil.which(tool) or "not in PATH"}
            for tool in ("adb", "fastboot")
        ],
        "initramfs": verify_initramfs(build / "initramfs.cpio.gz"),
        "trial_images": [
            verify_boot_image_v4(build / "trial-boot.img"),
            verify_boot_image_v4(build / "trial-boot-msm.img"),
        ],
        "stock_packages": [] if args.skip_stock else verify_stock_checksums(
            pw3 / "stock-cp3a.260905.002.sha256",
            build / "first-boot" / "stock",
        ),
    }

    all_ok = (
        all(item["ok"] for item in report["tools"])
        and report["initramfs"]["ok"]
        and all(item["ok"] for item in report["trial_images"])
        and all(item["ok"] for item in report["stock_packages"])
    )
    report["ready"] = all_ok

    if args.as_json:
        print(json.dumps(report, indent=2))
    else:
        print("SpellboundOS Pixel Watch 3 Day-1 Preflight")
        for group_label, items in [
            ("Host tools", report["tools"]),
            ("Userspace", [report["initramfs"]]),
            ("Trial boot images", report["trial_images"]),
            ("Stock CP3A.260905.002 recovery", report["stock_packages"]),
        ]:
            if not items:
                continue
            print(f"\n[{group_label}]")
            for item in items:
                mark = "OK  " if item["ok"] else "FAIL"
                print(f"  {mark} {item['name']}: {item['detail']}")
        print(f"\nOverall ready: {'YES' if all_ok else 'NO'}")

    return 0 if all_ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
