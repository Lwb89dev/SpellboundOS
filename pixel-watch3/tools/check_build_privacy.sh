#!/usr/bin/env bash
# Fails when a build output holds anything that names whoever built it: the
# local user name, the host name, the home directory, "/home/", or the git
# identity. The values are read on the build machine at run time and only
# compared, never printed, so this script names nobody either.
#
#   pixel-watch3/tools/check_build_privacy.sh <file>...
#
# Looks inside what a plain search would miss: the kernel configuration that
# CONFIG_IKCONFIG stores compressed in a kernel or boot image, gzip files
# (an initramfs) and zip files (an APK). Rule: AGENTS.md, "Builds name nobody".
set -euo pipefail

(( $# > 0 )) || { echo "usage: check_build_privacy.sh <file>..." >&2; exit 2; }
root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
ikconfig=$root/build/pixel-watch3/first-boot/common-6.6/scripts/extract-ikconfig

pats=("$(id -un)" "$(uname -n)" "$HOME" "/home/")
pats+=("$(git -C "$root" config user.name || true)" "$(git -C "$root" config user.email || true)")
# The git name may be the public account the project lives under: inside the
# project's own addresses (github.com/<name>/, <name>.github.io/) it is meant
# to be there.
gitname=4

# hit <stream-name> < data: reports every pattern found in stdin.
hit() {
    local data name=$1 i bad=0
    data=$(LC_ALL=C tr -c '[:print:]\n' '\n' | LC_ALL=C grep -a -E '.{3,}' || true)
    for i in "${!pats[@]}"; do
        [[ ${#pats[$i]} -ge 3 ]] || continue
        if grep -aiF -- "${pats[$i]}" <<<"$data" |
            { if (( i == gitname )); then grep -aviF -e "github.com/${pats[$i]}/" -e "${pats[$i]}.github.io/"; else cat; fi; } | grep -aq .; then
            echo "  $name: personal string #$i" >&2
            bad=1
        fi
    done
    return $bad
}

status=0
for f in "$@"; do
    [[ -f $f ]] || { echo "no such file: $f" >&2; status=1; continue; }
    name=$(basename -- "$f")
    hit "$name" < "$f" || status=1
    case $name in
        *.img|Image|vmlinux*)
            if [[ -x $ikconfig ]] && cfg=$("$ikconfig" "$f" 2>/dev/null); then
                hit "$name (embedded kernel config)" <<<"$cfg" || status=1
            fi ;;
        *.gz)
            gzip -dc -- "$f" | hit "$name (unpacked)" || status=1 ;;
        *.apk|*.aab|*.zip|*.jar)
            unzip -p -- "$f" | hit "$name (unpacked)" || status=1 ;;
    esac
done
if (( status )); then
    echo "build privacy check FAILED: see AGENTS.md, \"Builds name nobody\"" >&2
else
    echo "build privacy check: clean ($# files)"
fi
exit $status
