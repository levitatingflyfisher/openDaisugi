# Start here

![The garden loop: agent sessions are captured into the journal; the gardener turns repeated
work into a script that runs with no model call, or a skill; the warden checks each tool call
before it runs](assets/garden-loop.png)

openDaisugi sits beside Claude Code, Codex, pi, OpenCode, or Sprig Harness to prove tool calls
with Z3, turn repeated tasks into plain code, route easy turns to cheaper models, and share
live Pando R2 Memory + Willow rooms.

## Quick start (Python)

Needs Linux, `git`, and [uv](https://docs.astral.sh/uv/). No compiler required.

```sh
git clone https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi
uv tool install '.[mcp,router,shell]'
```

In the folder your agent works in:

```sh
daisugi warden init          # write a starter envelope for this folder
daisugi install --dry-run    # preview exact files to touch
daisugi install              # install hooks in watch/audit mode (asks first)
```

Restart your agent, run a session, then inspect and enforce:

```sh
daisugi warden status        # show active mode and envelope
daisugi warden report        # show every call enforce mode would stop
daisugi install --enforce    # turn on fail-closed blocking
```

Pass `--only warden,mcp` to skip optional parts, or `--list` to see every component.

## The Go build

Single native binary (`daisugi`, `coppice`, `sprig`) with fast hooks and kernel fencing. The
first build compiles Z3 once.

| Distro | Packages |
|---|---|
| Arch Linux | `sudo pacman -S --needed git base-devel pkgconf go curl python` |
| Fedora | `sudo dnf install git gcc gcc-c++ make pkgconf-pkg-config golang curl python3 binutils` |
| Debian 13 / Ubuntu 24.04+ | `sudo apt install git build-essential pkg-config golang-go curl python3 binutils xz-utils` |

```sh
git clone https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi
scripts/install.sh
```

Make sure `~/.local/bin` is on your `PATH` in the current shell:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

Then run the same three commands above (`daisugi warden init`, `daisugi install --dry-run`, `daisugi install`).

## The Rust build

The Rust build is for comparing and for reading. Its warden checks fewer rules than the Go and
Python ones, and allows some calls they deny. To guard an agent, use the Go build above.

Needs `cargo` and a C/C++ toolchain on Linux (uses the same cached Z3 native archive as Go):

```sh
git clone https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi
DAISUGI_PORT=rust scripts/install.sh
# Or build the binary directly:
cd clients/rust && cargo build --release
```

## Harnesses & optional tools

| Agent | How to connect |
|---|---|
| Claude Code, Codex, Hermes, OpenClaw, agy | `daisugi install` (auto-detected) |
| pi / OpenCode | `daisugi install --harness pi` or `--harness opencode` (TS plugin talking to `daisugi warden serve`) |
| Sprig Harness (`sprig`) | Built-in zero-`agy` harness from `scripts/install.sh`: `GEMINI_API_KEY=... sprig --wire gemini "task"` (or offline `sprig --wire gemini --dry-run "check status"`), with Warden (`enforce` default), Pando R2, Willow, and `dagcompile` (ADR-0039) built in |
| Coppice & Canopy | `coppice` / `coppice web`, standalone Canopy (`isometric-canopy/canopy_daemon.py --dry-run`), and Flutter Android companion (`apps/canopy-app/`) |

**Kernel fence (Go / Rust, Landlock):**

```sh
daisugi fence --print        # inspect kernel rules
daisugi fence -- claude      # run agent inside the fence
```

**Local model router (optional proxy):**

```sh
daisugi router serve
ANTHROPIC_BASE_URL=http://127.0.0.1:8787 claude
```

**Willow shared rooms (Git, SSH, or HTTP relay):**

```sh
# Standalone Pando + Willow only (zero Warden/Coppice/Z3):
go install github.com/levitatingflyfisher/pando/cmd/pando@latest

daisugi willow init sprint-1
daisugi willow post sprint-1 --author alice "Check the envelope rules"
daisugi willow invite sprint-1    # prints a 1-line join command
```

## Escape hatches & guides

```sh
daisugi warden disarm        # pause blocking (`daisugi warden arm` resumes)
daisugi config               # print every active setting and its source
daisugi install --uninstall  # revert hooks (keeps .bak copies)
daisugi backup               # archive local history without keys or credentials
```

- [Warden guide](how-to/warden.md) · [Fence](how-to/fence.md) · [Router](how-to/router.md) · [Willow rooms](how-to/willow-rooms.md)
- [Coppice & Canopy](../harness/coppice/README.md) · [Honest limits](limitations.md)
