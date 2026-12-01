#!/usr/bin/env bash
# scripts/check-install-builds.sh DIR
# The install's own proof: clone this checkout's HEAD into DIR/clone, run
# scripts/install.sh --no-restart there with its binaries going to DIR/bin and
# its log to DIR/install.log, then check that coppice, sprig and daisugi exist
# and answer --version. Nothing is installed on PATH and no unit restarts. The
# shared toolchain and native caches under ~/.cache/opendaisugi are reused.
# Run it on real disk (not /tmp, which is RAM here), under a memory cap.
set -euo pipefail
dir="${1:?usage: check-install-builds.sh DIR}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
. "$root/scripts/lib/rm_guard.sh"
# DIR is the caller's: it must be new, empty or one this script made. Its
# clone is this script's own, so it may hold .git.
guard_owned "$dir" || exit 2
guard_claim "$dir"
guarded_rm_rf --checkout-ok --under "$dir" "$dir/clone" "$dir/bin"
mkdir -p "$dir/bin"
git clone -q --no-local "$root" "$dir/clone"
git -C "$dir/clone" checkout -q "$(git -C "$root" rev-parse HEAD)"
(cd "$dir/clone" && XDG_BIN_HOME="$dir/bin" INSTALL_LOG="$dir/install.log" scripts/install.sh --no-restart)
for b in coppice sprig daisugi; do
  [ -x "$dir/bin/$b" ] || { echo "check-install-builds: $b was not built" >&2; exit 1; }
  "$dir/bin/$b" --version >/dev/null 2>&1 || { echo "check-install-builds: $b --version failed" >&2; exit 1; }
done
echo "check-install-builds: coppice, sprig and daisugi built from a clean clone of $(git -C "$root" rev-parse --short HEAD)"
