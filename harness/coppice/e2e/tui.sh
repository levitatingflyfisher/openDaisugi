#!/usr/bin/env bash
# tui.sh: the December Calm TUI end-to-end check. run.sh starts the server,
# makes the panes ("e2e shell", "e2e ask" with a held warden ask, and
# "e2e trust" on Claude's trust screen); this script runs the coppice TUI
# inside a coppice pane so the server's own virtual terminal is the screen
# read back by `coppice pane read`. Each screen read is saved to
# $E2E_DIR/shots/tui-*.txt.
# Three runs:
#   1. 80x36 (narrow): sidebar auto-hidden, inline approval cards cycled via ^G,
#      and sidebar toggled open via ^B showing all three conversations.
#   2. 120x36 (wide): 24-col CONVERSATIONS sidebar auto-shown, ^K palette switch
#      to "e2e shell", composer send + ^T raw terminal mode + ctrl-] return.
#   3. 120x36 (steward chat via alt server): switch to steward via ^K, verify
#      steward reply, send a message from the composer, and see the answer.
set -euo pipefail
: "${COPPICE_BIN:?run tui.sh through run.sh}" "${sock:?}" "${E2E_DIR:?}"
cop() { "$COPPICE_BIN" --socket "$sock" --data-dir "$E2E_DIR/data" "$@"; }
id_of() { sed -n 's/.*"pane": *"\([^"]*\)".*/\1/p' | head -n1; }
shots="$E2E_DIR/shots"
failed=0

# start_tui COLS: a TUI in a new coppice pane of COLS x 36, its id in $tui.
# env -u COPPICE_PANE: inside a pane, coppice would speak as that pane, which
# may not answer; the TUI is the operator here.
tui=""
# hcop runs coppice against the server that hosts the TUI pane. It is the
# floor's own server until the chat run, which needs another one.
hcop() { cop "$@"; }
start_tui() {
  tui=$(hcop pane create --json --label "e2e tui $1" --kind pty --cols "$1" --rows 36 --cwd "$E2E_DIR/proj/alpha" \
    -- env -u COPPICE_PANE "$COPPICE_BIN" --socket "$sock" --data-dir "$E2E_DIR/data" | id_of)
  [ -n "$tui" ] || { echo "tui.sh: the TUI pane was not made" >&2; exit 1; }
}
trap '[ -z "$tui" ] || hcop pane close "$tui" >/dev/null 2>&1 || true' EXIT

# expect NAME REGEX: read the TUI's screen until a line matches REGEX
# (grep -E), for up to 15 seconds. The last screen read is saved as
# tui-NAME.txt either way.
expect() {
  local name="$1" re="$2" out="$shots/tui-$1.txt" i
  for i in $(seq 1 50); do
    hcop pane read "$tui" > "$out" 2>&1 || true
    if grep -Eq "$re" "$out"; then
      echo "ok   tui: $name"
      return 0
    fi
    sleep 0.3
  done
  echo "FAIL tui: $name: nothing matched /$re/; the screen is in $out"
  failed=1
  return 1
}

# --- Run 1: 80x36 (narrow width, sidebar hidden by default) ---
start_tui 80

# Wait until both needs (the held ask and the trust screen) are counted in the top bar.
expect narrow-needs "2 need you" || true
if grep -q "CONVERSATIONS" "$shots/tui-narrow-needs.txt"; then
  echo "FAIL tui: sidebar should be hidden by default at 80 cols"; failed=1
else
  echo "ok   tui: sidebar is hidden by default at 80 cols"
fi

# Initial conversation is one of the two needing approval, showing an inline card
# and the approval footer. Cycling once with ^G visits the other one.
seen=""
expect approval-1 "APPROVAL NEEDED|TRUST WORKSPACE" || true
seen="$(cat "$shots/tui-approval-1.txt")"
hcop pane send-keys "$tui" ctrl+g >/dev/null
sleep 0.4
expect approval-2 "APPROVAL NEEDED|TRUST WORKSPACE" || true
seen="$seen
$(cat "$shots/tui-approval-2.txt")"

if grep -q "APPROVAL NEEDED" <<<"$seen" && grep -q "git push origin main" <<<"$seen"; then
  echo "ok   tui: inline APPROVAL NEEDED card surfaces the held ask (git push origin main)"
else
  echo "FAIL tui: inline APPROVAL NEEDED card did not show git push origin main"; failed=1
fi
if grep -q "TRUST WORKSPACE" <<<"$seen" && grep -q "Asks to trust this folder" <<<"$seen"; then
  echo "ok   tui: inline TRUST WORKSPACE card surfaces the trust screen"
else
  echo "FAIL tui: inline TRUST WORKSPACE card did not show trust screen"; failed=1
fi
if grep -q '\^Y allow once   \^N deny' <<<"$seen"; then
  echo "ok   tui: approval footer shows ^Y allow once and ^N deny"
else
  echo "FAIL tui: approval footer missing ^Y allow once / ^N deny"; failed=1
fi

# ^B toggles the 24-col CONVERSATIONS sidebar open even at 80 cols.
hcop pane send-keys "$tui" ctrl+b >/dev/null
expect narrow-sidebar "CONVERSATIONS" || true
for label in "e2e shell" "e2e ask" "e2e trust"; do
  if ! grep -q "$label" "$shots/tui-narrow-sidebar.txt"; then
    echo "FAIL tui: narrow sidebar missing $label; see $shots/tui-narrow-sidebar.txt"
    failed=1
  fi
done

# --- Run 2: 120x36 (wide width >= 110, sidebar auto-shown) ---
hcop pane close "$tui" >/dev/null 2>&1 || true
start_tui 120

expect wide-sidebar "CONVERSATIONS" || true
expect wide-needs "2 need you" || true
for label in "e2e shell" "e2e ask" "e2e trust"; do
  if ! grep -q "$label" "$shots/tui-wide-needs.txt"; then
    echo "FAIL tui: wide sidebar missing $label; see $shots/tui-wide-needs.txt"
    failed=1
  fi
done
echo "ok   tui: wide 120-col sidebar shows all 3 panes and 2 need you"

# Switch to "e2e shell" via the ^K command/switcher palette.
hcop pane send-keys "$tui" ctrl+k >/dev/null
expect palette-open "Switch conversation or run command" || true
hcop pane send-text "$tui" "e2e shell" --no-enter >/dev/null
sleep 0.3
hcop pane send-keys "$tui" enter >/dev/null
expect shell-active "coppice · e2e shell" || true
expect shell-composer "Message active conversation and press Enter" || true

# Send a command through the Conversation Focus composer.
hcop pane send-text "$tui" "echo tui-typed-$$" --no-enter >/dev/null
sleep 0.2
hcop pane send-keys "$tui" enter >/dev/null
expect shell-typed "tui-typed-$$" || true

# Toggle Raw Terminal mode via ^T, type directly into the PTY, then exit with ctrl-].
hcop pane send-keys "$tui" ctrl+t >/dev/null
expect raw-mode "RAW TERMINAL" || true
hcop pane send-text "$tui" "echo tui-raw-$$" --no-enter >/dev/null
hcop pane send-keys "$tui" enter >/dev/null
expect raw-typed "tui-raw-$$" || true
hcop pane send-text "$tui" $'\x1d' --no-enter >/dev/null
expect raw-exit '\^K switch/cmd' || true

# --- Run 3: 120x36 steward chat via alt server ---
# The server treats a process in one of its own panes as a pane, and a pane
# may not read floor.chat or call floor.talk, so this TUI runs in a pane of
# a second server and speaks to the first as the operator. The steward is
# closed afterwards so the web check starts its own.
hcop pane close "$tui" >/dev/null 2>&1 || true
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
rpc() { node "$here/rpc.mjs" "$sock" call "$1" "$2"; }
fm=$(rpc floor.steward '{"harness":"claude"}' | id_of)
[ -n "$fm" ] || { echo "FAIL tui: the fake steward was not started"; failed=1; }
for _ in $(seq 1 100); do
  rpc floor.chat '{}' | grep -q "I can see e2e shell" && break
  sleep 0.3
done

alt_sock="$E2E_DIR/run/alt.sock"
alt_data="$E2E_DIR/alt-data"
mkdir -p "$alt_data"
"$COPPICE_BIN" --socket "$alt_sock" --data-dir "$alt_data" server start --foreground \
  > "$E2E_DIR/alt-server.log" 2>&1 < /dev/null &
alt_pid=$!
trap 'kill "$alt_pid" 2>/dev/null || true; [ -z "$tui" ] || hcop pane close "$tui" >/dev/null 2>&1 || true' EXIT
hcop() { "$COPPICE_BIN" --socket "$alt_sock" --data-dir "$alt_data" "$@"; }
for _ in $(seq 1 100); do
  hcop server status >/dev/null 2>&1 && break
  sleep 0.1
done

start_tui 120
expect chat-sidebar "steward" || true

# Switch to the steward conversation using the ^K palette.
hcop pane send-keys "$tui" ctrl+k >/dev/null
expect chat-palette "Switch conversation or run command" || true
hcop pane send-text "$tui" "steward" --no-enter >/dev/null
sleep 0.3
hcop pane send-keys "$tui" enter >/dev/null
expect chat-reply "steward Ready. I can see e2e shell" || true
if grep -q "Message active conversation and press Enter" "$shots/tui-chat-reply.txt"; then
  echo "ok   tui: steward chat viewport shows initial reply and composer"
else
  echo "FAIL tui: steward chat missing composer; see $shots/tui-chat-reply.txt"; failed=1
fi

hcop pane send-text "$tui" "tell e2e shell hi-$$" --no-enter >/dev/null
sleep 0.2
hcop pane send-keys "$tui" enter >/dev/null
expect chat-sent "you tell e2e shell hi-$$" || true

# The initial boot exchange already drew one "Got it", so the answer to our
# composer line is the second occurrence. Wait up to 21s so the background
# snapshot poll picks up the steward's reply.
answered=0
for _ in $(seq 1 70); do
  hcop pane read "$tui" > "$shots/tui-chat-answer.txt" 2>&1 || true
  if [ "$(grep -c "steward Got it. I asked e2e shell to look." "$shots/tui-chat-answer.txt")" -ge 2 ]; then
    answered=1
    break
  fi
  sleep 0.3
done
if [ "$answered" = 1 ]; then
  echo "ok   tui: the steward's answer to the composer line shows in the chat viewport"
else
  echo "FAIL tui: no second steward answer; the screen is in $shots/tui-chat-answer.txt"; failed=1
fi

hcop pane close "$tui" >/dev/null 2>&1 || true
tui=""
hcop server stop >/dev/null 2>&1 || true
[ -z "$fm" ] || cop pane close "$fm" >/dev/null 2>&1 || true

exit "$failed"
