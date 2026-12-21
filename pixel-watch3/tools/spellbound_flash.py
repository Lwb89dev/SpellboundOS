#!/usr/bin/env python3
"""Try, install, update or remove SpellboundOS on a Pixel Watch 3 in Fastboot.

One script for Windows, macOS and Linux, so that the install guide has the
same steps everywhere. It runs Google's fastboot and mke2fs from the Android
platform-tools: in a `platform-tools` folder next to this script, in the
folder given with --platform-tools, or on the PATH.

  spellbound_flash.py check
  spellbound_flash.py try     <image>                   nothing is written
  spellbound_flash.py install <image> --backup <copy>   erases the watch
  spellbound_flash.py update  <image>                   keeps settings and pairing
  spellbound_flash.py restore --backup <copy>           back to Wear OS

Every command first checks that the watch is the model and Wear OS build the
image was made for, and that a SHA256SUMS file next to the image (if there is
one) matches it. Nothing is written before you type the word it asks for.
--dry-run shows the commands that would write, and runs none of them.
Standard library only.
"""
import argparse
import hashlib
import os
import re
import shutil
import subprocess
import sys
import tempfile

PRODUCT = "sol"  # Pixel Watch 3, 45 mm, Wi-Fi
BOOTLOADERS = {"seluna-5.28-15165501"}  # Wear OS CP2A.260603.001.S1
LABEL = "spellbound-data"  # SpellboundOS keeps its data only on this label
EXE = ".exe" if os.name == "nt" else ""


def fail(msg):
    sys.exit("\nStopped: " + msg)


def find_tool(name, folder):
    places = [folder] if folder else []
    places.append(os.path.join(os.path.dirname(os.path.abspath(__file__)), "platform-tools"))
    for place in places:
        path = os.path.join(place, name + EXE)
        if os.path.isfile(path):
            return path
    path = shutil.which(name)
    if not path:
        fail(f"{name} not found. Unzip Google's platform-tools next to this script "
             "(a folder called platform-tools), or give --platform-tools <folder>.")
    return path


class Fastboot:
    def __init__(self, path, dry):
        self.path, self.dry = path, dry

    def call(self, *args, writes=False):
        cmd = [self.path, *args]
        if writes and self.dry:
            print("  would run:", " ".join(cmd))
            return ""
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=600)
        out = res.stdout + res.stderr
        if res.returncode != 0:
            fail(f"fastboot {' '.join(args)} failed:\n{out.strip()}")
        return out

    def run(self, *args):
        """A command that writes or boots: shown, with fastboot's own progress."""
        cmd = [self.path, *args]
        print("  " + " ".join(cmd), flush=True)
        if self.dry:
            return
        if subprocess.run(cmd).returncode != 0:
            fail(f"fastboot {' '.join(args)} failed (see above). Nothing after it was done.")

    def var(self, name):
        out = self.call("getvar", name)
        m = re.search(rf"^{re.escape(name)}:\s*(.*)$", out, re.M)
        return m.group(1).strip() if m else ""


def watch(fb):
    """Checks the watch in Fastboot; returns its current slot."""
    devices = [l for l in fb.call("devices").splitlines() if l.strip()]
    if not devices:
        fail("no watch in Fastboot. Put it on the cradle, start Fastboot (see the guide), "
             "and on Windows check the Google USB driver.")
    if len(devices) > 1:
        fail("more than one device in Fastboot: leave only the watch connected.")
    product, boot = fb.var("product"), fb.var("version-bootloader")
    unlocked, slot = fb.var("unlocked"), fb.var("current-slot")
    print(f"Watch: product {product}, bootloader {boot}, unlocked {unlocked}, slot {slot}")
    if product != PRODUCT:
        fail(f"this is not a Pixel Watch 3 45 mm Wi-Fi ({PRODUCT}); the image would not work.")
    if boot not in BOOTLOADERS:
        fail("this watch has another Wear OS build than the one the image was made for. "
             "Its kernel modules would not load. Nothing was written.")
    if unlocked != "yes":
        fail("the bootloader is locked. Unlock it first (this erases the watch): see the guide.")
    if slot not in ("a", "b"):
        fail("the watch did not say its slot.")
    return slot


def check_image(image):
    if not os.path.isfile(image):
        fail(f"{image}: no such file.")
    with open(image, "rb") as f:
        if f.read(8) != b"ANDROID!":
            fail(f"{image} is not a boot image.")
    sums = os.path.join(os.path.dirname(os.path.abspath(image)), "SHA256SUMS")
    if not os.path.isfile(sums):
        print("No SHA256SUMS next to the image: its download is not checked.")
        return
    want = None
    with open(sums, encoding="utf-8") as f:
        for line in f:
            parts = line.split()
            if len(parts) == 2 and parts[1].lstrip("*") == os.path.basename(image):
                want = parts[0].lower()
    if not want:
        fail(f"SHA256SUMS does not list {os.path.basename(image)}.")
    h = hashlib.sha256()
    with open(image, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    if h.hexdigest() != want:
        fail(f"{image} does not match SHA256SUMS: download it again.")
    print(f"{os.path.basename(image)}: matches SHA256SUMS")


def size_of(fb, partition):
    raw = fb.var("partition-size:" + partition)
    try:
        return int(raw, 0)
    except ValueError:
        fail(f"the watch did not give the size of {partition} ({raw!r}).")


def check_backup(fb, backup, partition):
    if not backup or not os.path.isfile(backup):
        fail("give --backup with your own copy of the boot partition (step 3 of the guide).")
    with open(backup, "rb") as f:
        if f.read(8) != b"ANDROID!":
            fail(f"{backup} is not a boot partition.")
    size = size_of(fb, partition)
    if os.path.getsize(backup) != size:
        fail(f"{backup} has {os.path.getsize(backup)} bytes, but {partition} has {size}: "
             "it is not a whole copy of this watch's partition.")
    print(f"{os.path.basename(backup)}: a whole copy of {partition} ({size} bytes)")


def confirm(args, word, what):
    print("\n" + what)
    if args.dry_run:
        print("(dry run: nothing will be written)")
        return
    if args.yes:
        return
    if input(f"Type {word} to go on: ").strip() != word:
        fail("nothing was written.")


def done(args, msg):
    print("\nDry run: nothing was written." if args.dry_run else msg)


def userdata_image(args, fb, folder):
    """A sparse ext4 image with the SpellboundOS label, as large as userdata."""
    mke2fs = find_tool("mke2fs", args.platform_tools)
    size = size_of(fb, "userdata")
    blocks = size // 4096
    if blocks < 65536:
        fail(f"userdata looks too small ({size} bytes).")
    out = os.path.join(folder, "userdata-spellbound.img")
    env = dict(os.environ)
    conf = os.path.join(os.path.dirname(mke2fs), "mke2fs.conf")
    if os.path.isfile(conf):
        env["MKE2FS_CONFIG"] = conf
    cmd = [mke2fs, "-t", "ext4", "-b", "4096", "-L", LABEL, "-E", "android_sparse", "-F", out, str(blocks)]
    print(f"userdata: {size} bytes; making an empty ext4 image labelled {LABEL}")
    res = subprocess.run(cmd, capture_output=True, text=True, env=env, timeout=600)
    if res.returncode != 0 or not os.path.isfile(out):
        fail("mke2fs failed:\n" + (res.stdout + res.stderr).strip())
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("command", choices=["check", "try", "install", "update", "restore"])
    ap.add_argument("image", nargs="?", help="spellboundos-pw3-<version>-boot.img")
    ap.add_argument("--backup", help="your own copy of the boot partition (backup_boot.py)")
    ap.add_argument("--platform-tools", help="folder with fastboot and mke2fs")
    ap.add_argument("--dry-run", action="store_true", help="show what would be written, write nothing")
    ap.add_argument("--yes", action="store_true", help="do not ask before writing")
    args = ap.parse_args()
    needs_image = args.command in ("try", "install", "update")
    if needs_image != bool(args.image):
        ap.error(f"{args.command}: " + ("give the image" if needs_image else "takes no image"))

    fb = Fastboot(find_tool("fastboot", args.platform_tools), args.dry_run)
    if needs_image:
        check_image(args.image)
    slot = watch(fb)
    boot = "boot_" + slot

    if args.command == "check":
        print(f"\nThis watch suits the image. Your boot partition is {boot}.")
    elif args.command == "try":
        print("\nStarting SpellboundOS from memory. Nothing is written; to leave, hold the crown "
              "and the side button for 15-20 seconds.")
        fb.run("boot", args.image)
        print(f"\nNext, once the watch shows SpellboundOS: save your boot partition with\n"
              f"  backup_boot.py {boot}-stock.img --partition {boot}")
    elif args.command == "install":
        check_backup(fb, args.backup, boot)
        confirm(args, "ERASE", f"This writes SpellboundOS to {boot} and erases everything in userdata.")
        with tempfile.TemporaryDirectory() as tmp:
            data = userdata_image(args, fb, tmp)
            fb.run("flash", boot, args.image)
            fb.run("flash", "userdata", data)
        fb.run("reboot")
        done(args, "\nDone. The watch starts SpellboundOS and shows a short guide.")
    elif args.command == "update":
        confirm(args, "UPDATE", f"This writes the new image to {boot}. Settings and pairing stay.")
        fb.run("flash", boot, args.image)
        fb.run("reboot")
        done(args, "\nDone.")
    elif args.command == "restore":
        check_backup(fb, args.backup, boot)
        confirm(args, "WEAROS", f"This writes your copy back to {boot} and erases userdata for Wear OS.")
        fb.run("flash", boot, args.backup)
        fb.run("-w")
        fb.run("reboot")
        done(args, "\nDone. Wear OS starts; the first start takes a few minutes.")


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        fail("interrupted.")
