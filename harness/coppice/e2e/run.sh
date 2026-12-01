#!/usr/bin/env bash
# harness/coppice/e2e/run.sh: the coppice end-to-end suite.
#
# It starts one coppice server on a scratch socket and data directory,
# with fake harnesses only (bash, fake-trust.sh standing in for claude on its
# folder trust screen, and fake-steward.sh standing in for a claude steward),
# and then:
#   1. tui: runs the coppice TUI inside a coppice pane, so the server's own
#      virtual terminal is the screen the check reads (tui.sh);
#   2. web: opens the web floor in headless chromium (web.mjs) and checks
#      the roster, a live tile, a warden ask bar, the trust screen buttons,
#      and the phone home with the chat with the steward.
# Screenshots and TUI screen dumps go to $E2E_DIR/shots.
#
#   harness/coppice/e2e/run.sh [web|tui|all]
#
# Environment:
#   E2E_DIR      scratch directory, on real disk (default:
#                ${XDG_CACHE_HOME:-$HOME/.cache}/coppice-e2e). It is removed
#                and made again at the start of a run and kept afterwards.
#   COPPICE_BIN  a built coppice; default: build one into $E2E_DIR/bin.
#   E2E_PORT     the web floor's loopback port (default 18490).
#   E2E_SPEAK_PORT  the fake speech server's loopback port (default 18491).
#
# The suite never runs a real claude, model or upstream: it stops at once
# if the harness table it writes would reach one, and every coppice call
# names the scratch socket and data directory.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
. "$here/../../../scripts/lib/rm_guard.sh"
module="$(dirname "$here")"
which="${1:-all}"
case "$which" in web|tui|all) ;; *) echo "usage: run.sh [web|tui|all]" >&2; exit 2 ;; esac

E2E_DIR="${E2E_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/coppice-e2e}"
port="${E2E_PORT:-18490}"
speak_port="${E2E_SPEAK_PORT:-18491}"
# E2E_DIR may come from the environment: remove it only if this script made it.
guarded_rm_rf --owned "$E2E_DIR"
guard_claim "$E2E_DIR"
mkdir -p "$E2E_DIR"/{bin,cfg/coppice,share,state,data,run,proj/alpha,proj/beta,proj/lead-acme,proj/lead-zeta,proj/lead-long,shots}
chmod 700 "$E2E_DIR/run"

if [ -z "${COPPICE_BIN:-}" ]; then
  echo "building coppice"
  (cd "$module" && go build -o "$E2E_DIR/bin/coppice" ./cmd/coppice)
  COPPICE_BIN="$E2E_DIR/bin/coppice"
fi

# The socket path must stay under the 108-byte limit of a unix socket.
sock="$E2E_DIR/run/c.sock"
if [ "${#sock}" -gt 100 ]; then
  echo "run.sh: $sock is too long for a unix socket; set a shorter E2E_DIR" >&2
  exit 2
fi

# A scratch HOME and XDG tree, so nothing reads or writes the operator's
# own coppice config, layout or server.
# The browsers live under the real HOME's cache; keep that path before HOME moves.
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
export HOME="$E2E_DIR/home"
mkdir -p "$HOME"
export XDG_CONFIG_HOME="$E2E_DIR/cfg" XDG_DATA_HOME="$E2E_DIR/share"
export XDG_STATE_HOME="$E2E_DIR/state" XDG_RUNTIME_DIR="$E2E_DIR/run"
export COPPICE_NO_AUTOSTART=1
unset COPPICE_SOCKET ANTHROPIC_API_KEY ANTHROPIC_BASE_URL OPENAI_API_KEY 2>/dev/null || true
# Run from inside a coppice pane, the CLI would say hello as that pane, and
# the scratch server would mark the panes it makes as agent-made. A marked
# claude pane gets --session-id after its program, which bash refuses, so
# the trust pane ended at once.
unset COPPICE_PANE COPPICE_SOCK COPPICE_DATA_DIR 2>/dev/null || true
# The fake steward writes its invented transcript under a scratch Claude
# config directory, never the operator's own.
export CLAUDE_CONFIG_DIR="$E2E_DIR/claude"
mkdir -p "$CLAUDE_CONFIG_DIR/projects"

# The Machines panel reads tailscale and the agent profiles. The fakes shadow
# the real tailscale, which this suite never runs: this box (127.0.0.2) and
# three peers, gpu (127.0.0.1, so the web floor's own port answers for the
# profile desk), laptop (no profile) and nas (offline, profile dead).
fixbin="$module/../coppice-rs/cases/web/fixtures/bin"
mkdir -p "$E2E_DIR/fakebin"
cp "$fixbin/tailscale" "$fixbin/fake-daisugi" "$E2E_DIR/fakebin/"
cat > "$E2E_DIR/peers.json" <<EOT
{"nodekey:a":{"HostName":"gpu","DNSName":"gpu.tail1.ts.net.","OS":"linux","Online":true,"TailscaleIPs":["127.0.0.1"]},
 "nodekey:b":{"HostName":"laptop","DNSName":"laptop.tail1.ts.net.","OS":"macOS","Online":true,"TailscaleIPs":["127.0.0.4"]},
 "nodekey:c":{"HostName":"nas","DNSName":"nas.tail1.ts.net.","OS":"windows","Online":false,"LastSeen":"2026-10-01T10:00:00Z","TailscaleIPs":["127.0.0.5"]}}
EOT
cat > "$E2E_DIR/profiles.json" <<EOT
[{"base_url":"http://127.0.0.5:9/v1","key_set":false,"model":"m","name":"dead","wire":"openai"},
 {"base_url":"http://gpu.tail1.ts.net:$port/v1","key_set":true,"model":"m","name":"desk","wire":"openai"}]
EOT
# Only the server gets them, and only when the web phase runs: the TUI phase
# and every other call see the real PATH.
srv_env=()
if [ "$which" = web ] || [ "$which" = all ]; then
  srv_env=(env "PATH=$E2E_DIR/fakebin:$PATH" "COPPICE_DAISUGI_BIN=$E2E_DIR/fakebin/fake-daisugi"
    "FAKE_TS_PEERS_FILE=$E2E_DIR/peers.json" "FAKE_PROFILES_FILE=$E2E_DIR/profiles.json")
fi

screen="$module/testdata/screens/claude/blocked-10.txt"
cat > "$XDG_CONFIG_HOME/coppice/coppice.toml" <<EOT
default = "sh"
projects = ["$E2E_DIR/proj/alpha", "$E2E_DIR/proj/beta"]

[harness.sh]
command = "bash"
args = ["--norc", "--noprofile"]

[harness.claude]
command = "bash"
args = ["$here/fake-steward.sh"]

[harness.codex]
command = "bash"
args = ["--norc", "--noprofile"]

# The steward answers aloud through a fake speech server: no model, no
# network beyond this loopback port.
[voice]
enabled = false
speak_url = "http://127.0.0.1:$speak_port"

# The floor names an agent by its venture. lead-acme has an entry, and
# lead-zeta is named by its folder with lead- removed. Both are made up.
[floor]
status_page = "$E2E_DIR/status-now.md"

[floor.ventures]
"lead-acme" = "Acme"
"lead-long" = "Long Venture Name Here"
EOT
# A made-up status page for the Status view, as a steward's roll writes it.
cat > "$E2E_DIR/status-now.md" <<'EOT'
# Status now

Last roll: **12 November, 01:00**.

## Needs you

1. **Acme:** book the lawyer's hour.

## The leads

| Lead | Doing now | Finished since last roll | Waits on |
|---|---|---|---|
| e2e acme (Acme) | The asks | Acme 1.2 out | Nobody |
| Nobody here (Gone) | Away | | Owner |
EOT
if grep -qE 'command = "(claude|codex|sprig|opencode|pi)"' "$XDG_CONFIG_HOME/coppice/coppice.toml"; then
  echo "run.sh: the harness table names a real agent; refusing to run" >&2
  exit 1
fi

cop() { "$COPPICE_BIN" --socket "$sock" --data-dir "$E2E_DIR/data" "$@"; }
id_of() { sed -n 's/.*"pane": *"\([^"]*\)".*/\1/p' | head -n1; }

pids=()
python3 "$module/../coppice-rs/cases/web/fixtures/fake-speech.py" "127.0.0.1:$speak_port" \
  > "$E2E_DIR/speech.log" 2>&1 < /dev/null &
pids+=("$!")
cleanup() {
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  cop server stop >/dev/null 2>&1 || true
}
trap cleanup EXIT

"${srv_env[@]}" "$COPPICE_BIN" --socket "$sock" --data-dir "$E2E_DIR/data" server start --foreground \
  > "$E2E_DIR/server.log" 2>&1 < /dev/null &
pids+=("$!")
for _ in $(seq 1 100); do
  cop server status >/dev/null 2>&1 && break
  sleep 0.1
done
cop server status > /dev/null

# The floor both checks read: two bash panes and claude's trust screen,
# with a warden ask held on "e2e ask" the way a warden hook reports one.
shell=$(cop pane create --json --label "e2e shell" --kind pty --cwd "$E2E_DIR/proj/alpha" -- bash --norc --noprofile | id_of)
ask=$(cop pane create --json --label "e2e ask" --kind pty --cwd "$E2E_DIR/proj/beta" -- bash --norc --noprofile | id_of)
# The trust pane is a claude pane that runs fake-trust.sh; the claude table
# itself runs the fake steward.
trust=$(cop pane create --json --label "e2e trust" --kind pty --harness claude --cwd "$E2E_DIR/proj/alpha" -- bash "$here/fake-trust.sh" "$screen" | id_of)
[ -n "$shell" ] && [ -n "$ask" ] && [ -n "$trust" ] || { echo "run.sh: a pane was not made" >&2; exit 1; }
deadline=$(( $(date +%s) + 3600 ))
node "$here/rpc.mjs" "$sock" report "$ask" \
  "{\"mode\":\"enforcing\",\"verdict\":{\"decision\":\"ask\",\"tool\":\"Bash\",\"clause\":\"shell: git push\"},\"ask\":{\"id\":\"toolu_e2e1\",\"tool\":\"Bash\",\"summary\":\"git push origin main\",\"deadline\":$deadline,\"tier\":\"undoable\"}}" \
  blocked "awaiting operator: push" > "$E2E_DIR/report.log"
export COPPICE_BIN sock E2E_DIR shell ask trust

status=0
# The TUI goes first: the web check answers the trust screen.
if [ "$which" = tui ] || [ "$which" = all ]; then
  "$here/tui.sh" || status=1
fi
if [ "$which" = web ] || [ "$which" = all ]; then
  "$here/web.sh" "$port" || status=1
fi
if [ "$status" -eq 0 ]; then
  echo "e2e ok; screenshots and screens in $E2E_DIR/shots"
else
  echo "e2e FAILED; logs, screenshots and screens in $E2E_DIR" >&2
fi
exit "$status"
