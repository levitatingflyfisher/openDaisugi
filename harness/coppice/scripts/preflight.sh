#!/usr/bin/env bash
# harness/coppice/scripts/preflight.sh
# Reports whether this machine can build coppice. Exit 0 when it can, 1 when it
# cannot. Every failure line names the command that fixes it.
set -uo pipefail

# The prefix rule of toolchain.sh and internal/toolchain.GhosttyPrefix:
# the override; else the native prefix when it holds the library; else the
# cache dir. COPPICE_NATIVE_SH names the native.sh to ask (a test hook).
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
native_sh="${COPPICE_NATIVE_SH:-$here/../../../clients/go/scripts/native.sh}"
# native.sh prints its prefix only with the pinned zig on PATH.
pinned="$("$here/toolchain.sh" --print-path 2>/dev/null || true)"
native_prefix="$(PATH="$pinned:$PATH" "$native_sh" --print-prefix 2>/dev/null || true)"
if [ -n "${COPPICE_GHOSTTY_PREFIX:-}" ]; then
  prefix="$COPPICE_GHOSTTY_PREFIX"
elif [ -n "$native_prefix" ] && [ -f "$native_prefix/share/pkgconfig/libghostty-vt-static.pc" ]; then
  prefix="$native_prefix"
else
  prefix="${XDG_CACHE_HOME:-$HOME/.cache}/opendaisugi/ghostty-vt"
fi
missing=0

say_missing() {
  printf 'missing: %s\n  fix: %s\n' "$1" "$2" >&2
  missing=1
}

command -v go >/dev/null 2>&1 || say_missing "go" "install Go 1.26 or newer"
if command -v go >/dev/null 2>&1; then
  if [ "$(go env GOTOOLCHAIN)" = "local" ]; then
    say_missing "a switchable Go toolchain" "export GOTOOLCHAIN=auto in this shell"
  fi
fi
command -v zig >/dev/null 2>&1 || say_missing "zig 0.16" "run harness/coppice/scripts/toolchain.sh, then export the PATH line it prints"
command -v cmake >/dev/null 2>&1 || say_missing "cmake" "run harness/coppice/scripts/toolchain.sh, then export the PATH line it prints"
command -v pkg-config >/dev/null 2>&1 || say_missing "pkg-config" "install pkgconf from your distribution"
[ -f "$prefix/share/pkgconfig/libghostty-vt-static.pc" ] ||
  say_missing "libghostty-vt at $prefix" "run harness/coppice/scripts/toolchain.sh"

if [ "$missing" -ne 0 ]; then
  echo "coppice cannot build here yet. Fix the lines above, then run this script again." >&2
  exit 1
fi
echo "coppice can build here."
