# Rules for anyone building or changing this repository

These rules hold for people and for coding agents alike.

## Builds name nobody

**No build output may contain the user name, host name, home directory, real
name or e-mail of whoever built it.** This covers every build: watch boot images
for a RAM test, release images, the init binary, initramfs, kernel, helpers and
the Android APK. A build that would carry one is a broken build, not a warning.

- Build watch images only with `pixel-watch3/tools/build_image.sh <name>`
  (`--release` for the public image). It sets the kernel's build user and host
  to `spellbound@spellboundos`, builds Go with `-trimpath`, needs a relative
  `CONFIG_INITRAMFS_SOURCE` (the kernel keeps its configuration inside the image
  through `CONFIG_IKCONFIG`), and deletes any image that fails the check below.
- Check any other output before it leaves the machine (APK, archive, log,
  screenshot bundle): `pixel-watch3/tools/check_build_privacy.sh <file>...`.
  It reads the values on the build machine and only compares them; it also
  looks inside compressed kernel configurations, gzip and zip files.
- Never write such a value into the repository to "test" for it: the check
  finds it at run time. Commit messages, documents and logs follow the same rule.
- The project's public addresses (`github.com/<account>/SpellboundOS` and its
  pages, `<account>.github.io/SpellboundOS`) are not personal data; they are the
  only places the account name belongs.

## Before anything leaves the machine

- Scan the diff (and new files) for names, e-mails, device serial numbers,
  Bluetooth addresses and local paths before a commit is pushed.
- Watch images are RAM-tested with `fastboot boot` before any flash, and a
  flash or a push needs the owner's explicit go-ahead.
