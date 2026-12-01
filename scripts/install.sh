#!/usr/bin/env bash
# scripts/install.sh [--core-only|--no-coppice] [--link] [--replace-daisugi] [--voice] [--no-restart]
# Builds coppice (the floor), sprig (the loop) and the Go daisugi (the warden
# and its install) from this checkout, and puts them on PATH in
# $XDG_BIN_HOME or ~/.local/bin. No sudo.
#
#   --core-only        skip building libghostty-vt and coppice; build and
#   --no-coppice       install only daisugi (warden, pando, fence) and sprig
#   --link             link the build instead of copying it, so a rebuild
#                      is live at once
#   --replace-daisugi  replace a daisugi on PATH that is a script (the
#                      Python CLI's entry point); without it that one is
#                      kept, and coppice and sprig are still installed
#   --voice            also build the voice engines, moonshine-cli and
#                      parakeet-cli (a long build; most people skip it)
#   --no-restart       do not restart the user units that run a replaced
#                      binary (daisugi-pando.service, coppice-server.service);
#                      by default scripts/restart-units.sh restarts each one
#                      that is active, and the coppice server only when no
#                      agent runs in it
#
# Steps: scripts/preflight.sh --fetchable names every missing tool that
# only your distribution can supply (git, a C compiler, pkg-config, go) and
# stops before anything is built. This script fetches the rest itself, with
# no sudo: zig 0.16.0 and cmake from harness/coppice/scripts/toolchain.sh
# (pinned, checksummed, read-only under ~/.cache/opendaisugi/toolchain), and a go 1.26
# toolchain through GOTOOLCHAIN=auto when your go is older. Then
# clients/go/scripts/native.sh builds the pinned native prefix (Z3,
# tree-sitter, libghostty-vt) once, or checks the one it built before.
# With --voice it does the same for moonshine-cli and parakeet-cli.
# Then the three go builds, and the install.
#
# Compiler output goes to a log file (INSTALL_LOG, default
# ~/.local/state/opendaisugi/install.log). A failed stage prints the last
# 30 lines of it and the path.
#
# INSTALL_DRY=1 checks the tools, prints the plan and builds nothing.
#
# coppice and sprig are built in Go. The Rust coppice (harness/coppice-rs)
# and Rust sprig (harness/sprig-rs) are kept, and still checked against the
# Go ones case by case (clients/coppice_compare.py, clients/sprig_compare.py),
# but this script no longer builds them: COPPICE_PORT=rust or SPRIG_PORT=rust
# stops with the cargo command to build one by hand.
#
# DAISUGI_PORT=rust builds the Rust daisugi (clients/rust, with cargo and
# the pinned Z3 built by zig; the first build is slow, see FIRST_BUILD_HINT)
# and installs it as daisugi in place of the Go one. The two are checked
# against the Python oracle and each other case by case (clients/*_compare.py).
# The Rust warden allows calls the other two deny (clients/rust/README.md), so
# it should not guard an agent. Go stays the default (DAISUGI_PORT=go or unset).
#
# After this, a floor of agents is two commands:
#   daisugi install             # records every call; add --enforce to deny
#   coppice                     # or: coppice web
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
bin="${XDG_BIN_HOME:-$HOME/.local/bin}"
link=0
replace_daisugi=0
voice=0
restart=1
core_only=0
# What a person is told about the first build. docs/start-here.md must say
# the same. It names no time: a time is true of one machine only.
FIRST_BUILD_HINT="the first build compiles Z3, once"
ZIG_VERSION="0.16.0"
GO_MIN_MINOR=26
for a in "$@"; do
  case "$a" in
    --core-only|--no-coppice) core_only=1 ;;
    --link) link=1 ;;
    --replace-daisugi) replace_daisugi=1 ;;
    --voice) voice=1 ;;
    --no-restart) restart=0 ;;
    -h|--help) awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0"; exit 0 ;;
    *) echo "install.sh: unknown option $a (see --help)" >&2; exit 2 ;;
  esac
done

for pair in "COPPICE_PORT:${COPPICE_PORT:-go}:harness/coppice-rs" "SPRIG_PORT:${SPRIG_PORT:-go}:harness/sprig-rs"; do
  IFS=: read -r name value folder <<<"$pair"
  case "$value" in
    go) ;;
    rust) echo "install.sh: $name=rust is no longer built here; the Rust code is kept: run cargo build --release in $folder" >&2; exit 2 ;;
    *) echo "install.sh: $name must be go, not $value" >&2; exit 2 ;;
  esac
done
port=go
sprig_port=go
daisugi_port="${DAISUGI_PORT:-go}"
case "$daisugi_port" in
  go|rust) ;;
  *) echo "install.sh: DAISUGI_PORT must be go or rust, not $daisugi_port" >&2; exit 2 ;;
esac
for pair in "COPPICE_PORT:$port" "SPRIG_PORT:$sprig_port" "DAISUGI_PORT:$daisugi_port"; do
  if [ "${pair#*:}" = rust ] && ! command -v cargo >/dev/null 2>&1; then
    echo "install.sh: ${pair%%:*}=rust needs cargo on PATH (https://rustup.rs)" >&2
    exit 1
  fi
done

"$root/scripts/preflight.sh" --fetchable

# What this script fetches itself, so a stock box needs only the
# distribution packages preflight names.
tools="${XDG_CACHE_HOME:-$HOME/.cache}/opendaisugi/toolchain"
want_tools=0
if ! command -v zig >/dev/null 2>&1 || [ "$(zig version 2>/dev/null)" != "$ZIG_VERSION" ] ||
   ! command -v cmake >/dev/null 2>&1; then
  want_tools=1
fi
want_auto=0
go_minor="$(go env GOVERSION 2>/dev/null | sed -n 's/^go1\.\([0-9]*\).*/\1/p')"
if [ -n "$go_minor" ] && [ "$go_minor" -lt "$GO_MIN_MINOR" ]; then
  want_auto=1
fi
log="${INSTALL_LOG:-${XDG_STATE_HOME:-$HOME/.local/state}/opendaisugi/install.log}"
yesno() { if [ "$1" -eq 1 ]; then echo yes; else echo no; fi; }
if [ "${INSTALL_DRY:-}" = 1 ]; then
  echo "plan: fetch zig $ZIG_VERSION and cmake into $tools: $(yesno "$want_tools")"
  echo "plan: go toolchain 1.$GO_MIN_MINOR through GOTOOLCHAIN=auto: $(yesno "$want_auto")"
  echo "plan: core only (skip coppice and libghostty-vt): $(yesno "$core_only")"
  echo "plan: voice engines (moonshine, parakeet): $(yesno "$voice")"
  if [ "$core_only" -eq 1 ]; then
    echo "plan: ports: coppice=skip sprig=$sprig_port daisugi=$daisugi_port"
  else
    echo "plan: ports: coppice=$port sprig=$sprig_port daisugi=$daisugi_port"
  fi
  echo "plan: install into $bin, build log $log"
  echo "plan: restart the user units that run a replaced binary: $(yesno "$restart")"
  exit 0
fi

mkdir -p "$(dirname "$log")"
: > "$log"
echo "Build output goes to $log"
# stage LABEL CMD...: print the label, run the command with its output in
# the log, and on failure show the log's last 30 lines.
stage() {
  local label="$1"; shift
  echo "==> $label"
  if ! "$@" >>"$log" 2>&1; then
    echo "install.sh: failed: $label" >&2
    tail -n 30 "$log" >&2
    echo "install.sh: the full log is $log" >&2
    return 1
  fi
}

if [ "$want_tools" -eq 1 ]; then
  tc="$root/harness/coppice/scripts/toolchain.sh"
  stage "Fetching zig $ZIG_VERSION and cmake (pinned, checksummed, no sudo)" "$tc" --tools-only || exit 1
  PATH="$("$tc" --print-path):$PATH"
  export PATH
fi
if [ "$want_auto" -eq 1 ]; then
  export GOTOOLCHAIN=auto
fi
"$root/scripts/preflight.sh"

# A daisugi on PATH that is not a compiled binary (the Python CLI installs
# a script) is kept: the Go daisugi carries many of the Python CLI's
# commands, not all of them (clients/go/README.md lists which).
keep_daisugi=0
if [ -e "$bin/daisugi" ] && [ ! -L "$bin/daisugi" ] && [ "$replace_daisugi" -eq 0 ] &&
   [ "$(head -c 4 "$bin/daisugi" 2>/dev/null)" != "$(printf '\177ELF')" ]; then
  keep_daisugi=1
fi

native="$root/clients/go/scripts/native.sh"
native_flags=()
if [ "$core_only" -eq 1 ]; then
  native_flags=(--no-ghostty)
  prefix="$("$native" --no-ghostty --print-prefix)"
  stage "Building Z3 and tree-sitter (skipping libghostty-vt): the slowest step ($FIRST_BUILD_HINT), skipped when built before" "$native" --no-ghostty || exit 1
else
  prefix="$("$native" --print-prefix)"
  stage "Building Z3, tree-sitter and libghostty-vt: the slowest step ($FIRST_BUILD_HINT), skipped when built before" "$native" || exit 1
fi
moonshine=""
parakeet=""
if [ "$voice" -eq 1 ]; then
  # moonshine-cli, the voice bridge's speech engine, in a prefix of its own.
  # It finds ONNX Runtime through $ORIGIN, so it is linked onto PATH, never
  # copied. A failed build (no network, an architecture with no pinned ONNX
  # Runtime) costs voice only: the rest still installs.
  if stage "Building moonshine-cli (voice)" "$native" --moonshine; then
    moonshine="$("$native" --print-moonshine)/bin/moonshine-cli"
  else
    echo "install.sh: moonshine-cli did not build; voice needs it or a voice_engine set in config.yaml." >&2
  fi
  # parakeet-cli, the desktop speech engine, and parakeet-quantize beside
  # it, in a prefix of their own. parakeet-cli is linked onto PATH, never
  # copied: the voice server finds parakeet-quantize next to the file the
  # link names.
  if stage "Building parakeet-cli (voice)" "$native" --parakeet; then
    parakeet="$("$native" --print-parakeet)/bin/parakeet-cli"
  else
    echo "install.sh: parakeet-cli did not build; voice uses Moonshine or the voice_engine set in config.yaml." >&2
  fi
fi

# Every build reads the prefix's pkg-config file for libghostty-vt, and no
# global go env setting. The prefix's content key goes into CGO_CFLAGS,
# which Go hashes, so a changed native library forces a rebuild and relink.
export PKG_CONFIG=pkg-config
export PKG_CONFIG_PATH="$prefix/share/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
export CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} -DOPENDAISUGI_NATIVE=$("$native" "${native_flags[@]}" --print-key)"
# A source build reports the checkout it came from.
version="$(git -C "$root" describe --tags --always --dirty 2>/dev/null || echo unknown)"
build() { # dir out package version-var
  stage "Building $2 (go)" bash -c \
    'cd "$1" && go build -trimpath -tags netgo -ldflags="-s -w -X $4=$5" -o "$2" "$3"' \
    _ "$root/$1" "$2" "$3" "$4" "$version" || exit 1
}
mkdir -p "$root/harness/sprig/build" "$root/clients/go/build"
targets=()
if [ "$core_only" -eq 0 ]; then
  mkdir -p "$root/harness/coppice/build"
  coppice_src="$root/harness/coppice/build/coppice"
  build harness/coppice build/coppice ./cmd/coppice github.com/opendaisugi/coppice/internal/cli.version
  targets+=("coppice:$coppice_src")
fi
sprig_src="$root/harness/sprig/build/sprig"
build harness/sprig build/sprig ./cmd/sprig main.version
targets+=("sprig:$sprig_src")
daisugi_src="$root/clients/go/build/daisugi"
if [ "$daisugi_port" = rust ]; then
  rust_daisugi() (
    cd "$root/clients/rust"
    # shellcheck disable=SC1091
    . tools/z3-build-env.sh
    DAISUGI_VERSION="$version" cargo build --release --locked --bin daisugi
  )
  stage "Building daisugi (rust, $FIRST_BUILD_HINT)" rust_daisugi || exit 1
  daisugi_src="$root/clients/rust/target/release/daisugi"
else
  build clients/go build/daisugi ./cmd/daisugi daisugi-verify/internal/cli.Version
fi
targets+=("daisugi:$daisugi_src")

mkdir -p "$bin"
installed=()
for pair in "${targets[@]}"; do
  name="${pair%%:*}" src="${pair#*:}"
  if [ "$name" = daisugi ] && [ "$keep_daisugi" -eq 1 ]; then
    echo "kept $bin/daisugi: it is a script, most likely the Python CLI, which has the same install command."
    echo "  The compiled daisugi is at $src. To put it there instead, run again with --replace-daisugi."
    continue
  fi
  rm -f "$bin/$name.new"
  if [ "$link" -eq 1 ]; then
    ln -s "$src" "$bin/$name.new"
  else
    install -m 0755 "$src" "$bin/$name.new"
  fi
  mv -f "$bin/$name.new" "$bin/$name"
  echo "installed $bin/$name"
  installed+=("$name")
done
# A service that runs a replaced binary still runs the old one until it
# restarts (2026-11-06: the follow service logged a lead's lines to the
# root on the old binary).
if [ "$restart" -eq 1 ] && [ "${#installed[@]}" -gt 0 ]; then
  "$root/scripts/restart-units.sh" "$bin" "${installed[@]}"
fi

if [ -n "$moonshine" ]; then
  ln -sfn "$moonshine" "$bin/moonshine-cli"
  echo "linked $bin/moonshine-cli"
fi
if [ -n "$parakeet" ]; then
  ln -sfn "$parakeet" "$bin/parakeet-cli"
  echo "linked $bin/parakeet-cli"
fi

case ":$PATH:" in
  *":$bin:"*) ;;
  *) echo "$bin is not on PATH. Add it to PATH first." >&2 ;;
esac
if [ "$voice" -eq 0 ] && { [ ! -e "$bin/moonshine-cli" ] || [ ! -e "$bin/parakeet-cli" ]; }; then
  echo "The voice engines were not built. To add them: scripts/install.sh --voice"
fi
if [ "$core_only" -eq 1 ]; then
  cat <<'NEXT'

Next:
  daisugi warden init --workspace DIR
  daisugi install          # watch every agent tool call (add --enforce to deny)
  sprig --help             # run the standalone agent harness
NEXT
else
  cat <<'NEXT'

Next:
  daisugi install          # watch every agent tool call (add --enforce to deny)
  coppice                   # the floor in this terminal, or: coppice web
NEXT
fi
