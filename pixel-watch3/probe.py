#!/usr/bin/env python3
"""Report the attached device and its boot state using only read commands."""

import argparse
import json
import subprocess
import sys


WATCH_PRODUCTS = {
    "selene": "seluna", "luna": "seluna", "seluna": "seluna",
    "helios": "solios", "sol": "solios", "solios": "solios",
}


def run(*args):
    return subprocess.run(
        args, check=False, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        text=True, timeout=10,
    )


def pick_device(mode, serial):
    result = run(mode, "devices")
    if result.returncode:
        raise ValueError(result.stdout.strip())
    devices = {}
    for line in result.stdout.splitlines():
        fields = line.split()
        if len(fields) >= 2 and fields[1] in ("device", "fastboot", "offline", "unauthorized"):
            devices[fields[0]] = fields[1]
    if serial is None:
        if len(devices) != 1:
            raise ValueError(f"{mode}: expected one device, found {len(devices)}")
        serial = next(iter(devices))
    expected = "device" if mode == "adb" else "fastboot"
    if devices.get(serial) != expected:
        raise ValueError(f"{mode}: selected device state is {devices.get(serial, 'absent')}")
    return serial


def read_adb(serial, name):
    result = run("adb", "-s", serial, "shell", "getprop", name)
    if result.returncode == 0:
        return result.stdout.strip() or None
    return None


def read_fastboot(serial, name):
    command = ("flashing", "get_unlock_ability") if name == "get_unlock_ability" else ("getvar", name)
    result = run("fastboot", "-s", serial, *command)
    if result.returncode == 0:
        for line in result.stdout.splitlines():
            line = line.strip().removeprefix("(bootloader)").removeprefix("INFO").strip()
            prefix = f"{name}:"
            if line.startswith(prefix):
                value = line.removeprefix(prefix)
                return value.strip() or None
    return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("adb", "fastboot"))
    parser.add_argument("--serial", help="select a device when several are connected")
    args = parser.parse_args()
    try:
        serial = pick_device(args.mode, args.serial)
        if args.mode == "adb":
            fields = (
                "ro.product.device", "ro.product.vendor.device", "ro.product.model",
                "ro.build.id", "ro.build.version.incremental", "ro.build.version.release",
                "ro.build.version.security_patch", "ro.boot.hardware.sku", "ro.boot.slot_suffix",
                "ro.boot.verifiedbootstate", "ro.boot.flash.locked",
            )
            result = {name: read_adb(serial, name) for name in fields}
            kernel = run("adb", "-s", serial, "shell", "uname", "-r")
            result["kernel.release"] = kernel.stdout.strip() if kernel.returncode == 0 else None
            candidates = (result["ro.product.device"], result["ro.product.vendor.device"])
        else:
            fields = (
                "product", "current-slot", "slot-count", "unlocked", "get_unlock_ability",
                "is-userspace", "version-bootloader", "max-download-size", "has-slot:boot",
                "has-slot:init_boot", "has-slot:vendor_boot", "has-slot:vendor_kernel_boot",
                "has-slot:recovery", "has-slot:dtbo", "partition-size:boot_a", "partition-size:boot_b",
            )
            result = {name: read_fastboot(serial, name) for name in fields}
            candidates = (result["product"],)
        families = {WATCH_PRODUCTS[product] for product in candidates if product in WATCH_PRODUCTS}
        result["factory_family"] = next(iter(families)) if len(families) == 1 else None
        print(json.dumps(result, indent=2))
        return 0
    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
