#!/usr/bin/env python3
"""Unit tests for pixel-watch3 Python tooling: preflight.py, build_initramfs.py, and watchctl.py."""

import gzip
import json
import os
import pty
import socket
import struct
import sys
import tempfile
import threading
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import build_initramfs  # noqa: E402
import preflight  # noqa: E402
import watchctl  # noqa: E402


class TestPixelWatch3PythonTools(unittest.TestCase):
    def test_preflight_initramfs_and_boot_v4_validation(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            # Construct a minimal valid 64-bit AArch64 ELF header for /init.
            fake_elf = bytearray(64)
            fake_elf[0:4] = b"\x7fELF"
            fake_elf[4] = 2  # 64-bit
            struct.pack_into("<H", fake_elf, 18, preflight.EM_AARCH64)

            initramfs = tmp_path / "initramfs.cpio.gz"
            with gzip.GzipFile(initramfs, mode="wb", mtime=0) as gz:
                for inode, entry in enumerate(build_initramfs.build_entries(bytes(fake_elf)), start=1):
                    build_initramfs.write_entry(gz, inode, *entry)

            res = preflight.verify_initramfs(initramfs)
            self.assertTrue(res["ok"], res)

            # Construct a minimal valid Android v4 boot image with ARM64 kernel magic.
            boot_img = bytearray(4096 + 4096)
            boot_img[0:8] = preflight.ANDROID_BOOT_MAGIC
            struct.pack_into("<IIII", boot_img, 8, 4096, 0, 0, 1584)
            struct.pack_into("<I", boot_img, 40, 4)
            boot_img[4096 + 56 : 4096 + 60] = preflight.ARM64_IMAGE_MAGIC
            boot_path = tmp_path / "trial.img"
            boot_path.write_bytes(bytes(boot_img))

            bres = preflight.verify_boot_image_v4(boot_path)
            self.assertTrue(bres["ok"], bres)

            # Corrupt header_version -> must fail.
            struct.pack_into("<I", boot_img, 40, 2)
            boot_path.write_bytes(bytes(boot_img))
            self.assertFalse(preflight.verify_boot_image_v4(boot_path)["ok"])

    def test_watchctl_ipc_ping_publish_and_subscribe(self):
        with tempfile.TemporaryDirectory() as tmp:
            sock_path = str(Path(tmp) / "bus.sock")
            srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            srv.bind(sock_path)
            srv.listen(4)

            def serve():
                for _ in range(2):
                    conn, _ = srv.accept()
                    with conn:
                        data = conn.recv(4096).decode("utf-8").strip()
                        req = json.loads(data)
                        if req["cmd"] == "ping":
                            conn.sendall(b'{"ok":true,"result":"pong"}\n')
                        elif req["cmd"] == "subscribe":
                            conn.sendall(b'{"ok":true,"result":"subscribed"}\n')
                            conn.sendall(b'{"seq":1,"topic":"notification","type":"zap","source":"test"}\n')

            t = threading.Thread(target=serve, daemon=True)
            t.start()
            try:
                pong = watchctl.ipc_call(sock_path, {"cmd": "ping"})
                self.assertTrue(pong["ok"])
                self.assertEqual(pong["result"], "pong")

                evs = list(watchctl.ipc_subscribe(sock_path, "notification", max_events=1, timeout=3.0))
                self.assertEqual(len(evs), 1)
                self.assertEqual(evs[0]["type"], "zap")
            finally:
                srv.close()
                t.join(timeout=2.0)

    def test_watchctl_serial_capture_over_pty(self):
        master_fd, slave_fd = pty.openpty()
        slave_name = os.ttyname(slave_fd)

        def fake_watch_console():
            os.read(master_fd, 64)
            os.write(master_fd, b"spellbound> ")
            cmd = os.read(master_fd, 128)
            if b"diag hardware --json" in cmd:
                os.write(master_fd, b'{"board_variant":"luna"}\nspellbound> ')

        t = threading.Thread(target=fake_watch_console, daemon=True)
        t.start()
        try:
            out = watchctl.capture_serial_command(slave_name, "diag hardware --json", timeout=3.0)
            parsed = json.loads(out)
            self.assertEqual(parsed["board_variant"], "luna")
        finally:
            t.join(timeout=2.0)
            os.close(master_fd)
            os.close(slave_fd)


if __name__ == "__main__":
    unittest.main()
