# Start here

![The garden loop: agent sessions are captured into the journal; the gardener turns repeated
work into a script that runs with no model call, or a skill; the warden checks each tool call
before it runs](assets/garden-loop.png)

openDaisugi sits beside the coding agent you already use: Claude Code, Codex or pi. It does
three things.

1. **The warden checks each tool call** before it runs. In audit mode it records the call. In
   enforce mode it stops a call that is outside the envelope you set for the folder.
2. **Repeated work can run with no model call.** The nightly tend looks at the calls your agent
   made. When the same kind of task succeeded three times or more, it turns that work into a
   checked script (a pathway). Your agent finds it through the `find_pathway` MCP tool and runs
   it with no model call, so that work spends no tokens.
3. **The router can send easy turns to a cheaper model.** It is a local proxy between your
   agent and the model. A fixed text rule judges each turn. A turn that looks hard stays on the
   model you asked for. It counts the tokens the cheaper model took in place of yours.

### Words used here

- **Envelope:** the list of what an agent may do in a folder: which paths it may read and
  write, which commands it may run. `daisugi warden init` writes a starter one, as JSON, under
  `~/.opendaisugi/warden/envelopes/`. Read it and `daisugi warden status` before you enforce.
- **Z3:** a solver that proves a plan or a call stays inside the envelope. It checks actions,
  not whether the agent understood the task.
- **Resident warden:** the same warden, run as a small server (`daisugi warden serve`), for
  agents that ask over a socket (pi) or run inside the fence.
- **Pando R2:** the chat memory. It keeps each chat word for word and lets an agent recall it.
- **coppice:** our terminal, web, and phone-control (`coppice-cockpit`) view of all your agents.
  **sprig:** our minimal agent loop (`--route auto|agy|claude|opencode|local`) behind the warden.
  **allotment:** a queue that shares one graphics card among local models.

## What we have measured

Each number has its source in this repository. All of them come from synthetic cases or test
corpora. **Token savings on real daily work are not measured yet.**

| What | Number | Source |
|---|---|---|
| Time for one warden decision, new process, median | Go 8.8 ms, Rust 6.1 ms, Python about 430 ms | [feature status](feature-status.md), [Go README](../clients/go/README.md) |
| Time to prove one plan inside its envelope with Z3, median | 3.05 ms over 172 plans (test corpus) | [jit-metrics results](../examples/jit-metrics/RESULTS.md) |
| Go and Rust agree with the Python reference | 3,741 warden cases, 0 disagreements | [README](../README.md#what-is-proven-and-how) |
| This page's 5-minute route, followed from zero in fresh Ubuntu 24.04 and Arch Linux containers | Pass on both: install, a warden deny through the installed hook, MCP tools, the router | Release check of 18 Nov 2026; the clone came from a copy of the branch, not GitHub |
| Install setups that pass end to end | 15 setups. Every pair of choices (agent, build, fence, model) is tried at least once, and Claude Code in a herdr pane (Python, Go, Go fenced) reports to a real herdr server. The 11 Python, Go and herdr setups pass in the latest run; the 4 Rust setups last passed on 18 Nov 2026 | `clients/config_matrix.py`, run by `tests/test_config_matrix.py` |

What is not a measurement:

- A reused pathway makes no model call, so it spends no tokens. That is true by design. How
  much you save depends on how much of your work repeats.
- "The first model call pays for itself in about one reuse" is an estimate from fixed
  per-call token figures, not a count ([jit-metrics](../examples/jit-metrics/RESULTS.md)).
- To see your own numbers, run `daisugi router status` after a week of use. It shows tokens
  and money per week.

## Start in 5 minutes (the Python package)

You need Linux, git and [uv](https://docs.astral.sh/uv/). uv fetches Python 3.12 or later
if you do not have it. No compiler is needed.

```sh
git clone https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi
uv tool install '.[mcp,router,shell]'
```

The package is not on PyPI yet, so install it from the clone. The `mcp` extra runs the MCP
server that `daisugi install` registers. The `router` extra runs the router. The `shell`
extra lets the warden read compound shell commands such as `a && b`. Make sure
`~/.local/bin` is on your PATH (`uv tool update-shell` adds it).

Then, in the project folder your agent works in:

```sh
daisugi warden init          # a starter envelope for this folder; read it
daisugi install --dry-run    # what install would write, and where
daisugi install              # asks before it writes
```

After it writes, install asks whether to distil repeated work in the background (the nightly
tend). The default is yes. `--yes` takes every default.

To leave out the chat memory, run `daisugi install --only skill,mcp,capture,instructions,warden`
instead.

Restart your agent so it loads the new hooks. Then:

- `daisugi warden status` shows the mode and the envelope.
- `daisugi warden report` shows what enforce mode would have stopped.
- `daisugi install --enforce` turns on enforce mode when the report looks right.

## The Go build (no Python at run time)

The Go `daisugi` is a single binary. The build also makes `coppice`, which shows all your
agents on one screen. The first build compiles Z3, once, so it takes much longer than 5
minutes.

Install these first:

- Arch and Omarchy: `sudo pacman -S --needed git base-devel pkgconf go curl python`
- Fedora: `sudo dnf install git gcc gcc-c++ make pkgconf-pkg-config golang curl python3 binutils`
- Debian 13 and Ubuntu 24.04 or later: `sudo apt install git build-essential pkg-config golang-go curl python3 binutils xz-utils`.
  An older Debian or Ubuntu has a Go too old to fetch the new one. Install Go from
  <https://go.dev/dl> first.

```sh
git clone https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi
scripts/install.sh
```

`install.sh` names any missing tool before it builds anything. It fetches zig, cmake and a new
enough Go by itself, with no sudo. It puts `daisugi`, `coppice` and `sprig` in `~/.local/bin`
and keeps the compiler output in a log file. On a failure it prints the last 30 lines and the
path. `INSTALL_DRY=1 scripts/install.sh` prints the plan and builds nothing. For the Rust
`daisugi` instead, run `DAISUGI_PORT=rust scripts/install.sh` (you need cargo).

If `install.sh` says `~/.local/bin` is not on PATH, your shell cannot find `daisugi` yet. On
Ubuntu this happens when the folder is new: the shell adds it only at your next login. For now,
run this in the same terminal:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

Then run the same three commands as above: `daisugi warden init`, `daisugi install --dry-run`,
`daisugi install`.

## What `daisugi install` writes

For Claude Code, by default:

| What | Where |
|---|---|
| The warden hook, in audit mode | `~/.claude/settings.json` |
| A capture hook, which records tool calls for the garden | `~/.claude/settings.json` |
| The `opendaisugi` MCP server | `~/.claude.json` |
| The `opendaisugi-checklist` skill | `~/.claude/skills/` |
| A short note on pathways | `~/.claude/CLAUDE.md` |
| Pando R2, the chat memory: the `pando` MCP server, four chat hooks, and a user service file `daisugi-pando.service` | `~/.claude.json`, `~/.claude/settings.json`, `~/.config/systemd/user/` |

When you say yes to the nightly tend, the Go build writes a systemd user timer, or a crontab
line where there is no systemd. It spends no paid model tokens unless you say yes to a second
question.

To write less, name the parts: `daisugi install --only warden,mcp`. `daisugi install --list`
shows every part. `daisugi install --uninstall` removes what install wrote and leaves a
`.bak<number>` copy of each file it changed.

## Configure it

### Which agent

`daisugi install` finds Claude Code (a `~/.claude` folder) and Codex (a `~/.codex` folder, or
`codex` on PATH) by itself and writes for each.

| Agent | How | Notes |
|---|---|---|
| Claude Code | `daisugi install` | Everything above. |
| Codex | `daisugi install` | The warden hook (`hooks.json`), the warden's Codex rules (`rules/opendaisugi.rules`), the `opendaisugi` MCP server (`config.toml`), the skill and a note on pathways (`AGENTS.md`), all in `~/.codex`. Pando R2 is the `pando` MCP server only. No capture hook, no chat hooks, no service file. A Codex hook that crashes lets the call run: a deny works, a dead warden does not block. The rules file forbids the verbs that change how the warden enforces ([warden: the Codex rules file](how-to/warden.md#the-codex-rules-file)). |
| pi | `daisugi install --harness pi` | An extension in `~/.pi/agent/extensions/`. It asks the resident warden, so run `daisugi warden serve` (or `daisugi start`). Its mode is `warden_mode` in `~/.opendaisugi/config.yaml`. |
| OpenCode | `daisugi install --harness opencode` | A plugin in `~/.config/opencode/plugins/`. |
| sprig | nothing to install | The project's own small agent loop, on hold. It asks `daisugi warden check` about each call, and `warden_mode` in config.yaml sets the mode. |

### Which build

| Build | Get it | Good for |
|---|---|---|
| Python | `uv tool install '.[mcp,router,shell]'` | The quickest start. The reference the other two are checked against. No `fence` command. |
| Go | `scripts/install.sh` | The build we recommend once you keep it: one binary, fast hooks, `coppice`, the fence. |
| Rust | `DAISUGI_PORT=rust scripts/install.sh` | The same commands as Go, without allotment. |

The hooks run the `daisugi` that wrote them. To switch, run `daisugi install` again with the
other one.

### The fence (optional)

The warden reads the text of a tool call. The fence makes the kernel (Landlock) keep the agent
out of your keys and the rest of your home, whatever the call runs. It is in the Go and Rust
builds.

```sh
daisugi fence --print     # the rules; runs nothing
daisugi fence -- claude   # run Claude Code inside the fence
```

Inside the fence the warden hook asks the resident warden, which `daisugi fence` starts for
you. An agent started from `coppice` runs inside the fence whenever the warden is armed. Details: [fence](how-to/fence.md).

### The router and the model

Your agent keeps its own model and account. The router is optional.

```sh
daisugi router serve                                  # listens on 127.0.0.1:8787
ANTHROPIC_BASE_URL=http://127.0.0.1:8787 claude       # point Claude Code at it
```

- **Another port:** `daisugi router serve --port 9000`, and `daisugi install --router
  --base-url http://127.0.0.1:9000` to write that address into the agent's config.
- **A model API:** the default. The router forwards to `https://api.anthropic.com` with the
  key your agent sends. It holds no key of its own.
- **A model on your own machine or network:** the router passes each request on in the
  form the agent sent it. It does not convert between the two forms.
  - Claude Code sends Anthropic Messages (`/v1/messages`). Ollama serves that route, and so
    do other servers; check yours. Run `daisugi router serve --upstream http://HOST:PORT
    --upstream-kind anthropic-compatible`. The router then answers the token-count requests
    itself, since most such servers lack them.
  - Codex and other OpenAI-style agents send chat completions (`/v1/chat/completions`). Run
    `daisugi router serve --openai-upstream http://HOST:PORT --openai-cheap-model ""` and
    point the agent at `http://127.0.0.1:8787/v1`. The empty cheap model keeps every turn on
    the model you asked for.
- openDaisugi's own model calls (envelopes, tending) can use a local model too: see
  [add a GPU box](how-to/add-a-gpu-box.md).

More: [the router guide](how-to/router.md).

## If something goes wrong

- The warden blocks too much: `daisugi warden disarm` turns it off. `daisugi warden arm`
  turns it on again.
- See every setting and where it came from: `daisugi config`.
- Logs: the warden's audit log is under `~/.opendaisugi/warden/`. Set `OPENDAISUGI_HOME` to
  keep everything somewhere else.
- Save your history (Go and Rust builds): `daisugi backup` writes one `.tgz`. No key, token or credential files go
  in. Your chat and logs do, so keep it private. `daisugi restore FILE` puts it back. See
  [backup](how-to/backup.md).
- Report a bug as a GitHub issue. Give the command, the error and your Linux version. Remove
  chat text, paths with your name, and keys first.

## Next

- [coppice](../harness/coppice/README.md): every agent on one screen, in the terminal or on
  your phone.
- [The warden guide](how-to/warden.md): audit, report, enforce.
- [Honest limits](limitations.md): what it does not do.
