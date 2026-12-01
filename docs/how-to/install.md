# Install daisugi

Commands that work today. Run `--dry-run` first to see what a command writes.

```bash
daisugi install                      # the skill, the MCP server, the pathway instructions, and the warden hook in audit mode, which also captures each call (Claude Code and Codex)
daisugi install --enforce            # the warden denies; needs a registered envelope: run `daisugi warden init --workspace ~/Work` first
daisugi install --list               # the components install can write
daisugi install --only warden,capture   # only the components you name; --uninstall --only removes the same ones
daisugi install --harness pi         # or: opencode
daisugi install --router            # also point the harness at the router
daisugi recipe apply warden-only    # a recipe: shows what it writes; add --yes to write it; `recipe revert` undoes it
daisugi modules --pieces             # which pieces run here, and the command for each
coppice                              # the multiplexer; or: coppice web, for the browser and the phone
```

All three ports write the same five layers; the CLI cases prove it. Hermes and OpenClaw get no
warden hook yet and the plan says so as an honest gap. Hermes gets no `install --router` yet (it
expects an OpenAI wire that `install` does not write).

On Claude Code, the capture and the warden run in one `PreToolUse` process when both are
installed: the warden hook carries `--captures-root`, and each call it allows is written to the
captures in the format `daisugi hook record` writes. Two things differ from the old separate
hook: a call the warden denies is not captured (it did not run), and the warden sees every tool,
so an MCP call it allows is captured too. With `--only capture` and no warden, the capture runs as
its own `daisugi hook record` hook. On an install that already has the two separate hooks, a
plain `daisugi install` folds them: it adds `--captures-root` to the warden hook daisugi wrote,
takes out the `daisugi hook record --format claude` hook daisugi wrote, and backs up the settings
file first. A hook daisugi did not write stays as it is, and a warden hook with a config install
would not write keeps its separate capture hook.
`daisugi install --uninstall --only capture` takes `--captures-root` out of the warden hook.

Memory over MCP alone: register the server by hand. Claude Code reads it from `~/.claude.json`.

```json
{"mcpServers": {"opendaisugi": {"type": "stdio", "command": "daisugi", "args": ["mcp", "serve"]}}}
```

Codex speaks the OpenAI wire. The router answers it on `/chat/completions`; see
[the router guide](router.md).

## Get the binaries

None of these needs Python at run time.

- **From source** (Linux): `scripts/install.sh`. You supply git, a C compiler (gcc), make,
  pkgconf, curl, python3, binutils and go. It names any of those that is missing before it builds
  anything. It fetches zig 0.16.0 and cmake itself (pinned, checksummed, no sudo, under
  `~/.cache/opendaisugi/toolchain`), and uses `GOTOOLCHAIN=auto` when your go is older than 1.26. It
  builds the pinned native libraries once, sends compiler output to a log file, and puts
  `daisugi`, `coppice` and `sprig` in `~/.local/bin`. The voice engines build only with
  `--voice`. `INSTALL_DRY=1` prints the plan and builds nothing. A Python `daisugi` script
  already there is kept unless you pass `--replace-daisugi`.
- **A release tarball**: `scripts/release.sh VERSION` builds it; `--rust` builds a second
  tarball with the Rust `daisugi`, whose warden checks fewer rules and should not guard an
  agent. Unpack with
  `tar -xzf opendaisugi-VERSION-linux-x86_64.tar.gz --strip-components=1 -C ~/.local/bin`.
- **Arch and the AUR**: `mise use -g github:levitatingflyfisher/openDaisugi`,
  or the packages in `packaging/aur/`: `opendaisugi` (or `opendaisugi-bin`) puts `daisugi` (the
  Go build), `daisugi-rs`, `daisugi-warden-rs`, `coppice` and `sprig` in `/usr/bin`, and
  `daisugi-py` adds the Python one, so the three can check each other. `daisugi install` writes
  hooks that run the Go `daisugi`; with `DAISUGI_PORT=rust` or `DAISUGI_PORT=python` it hands the
  install to `daisugi-rs` or `daisugi-py`, whose hooks then run that port directly. Do not use
  `rust` for a real agent: its warden allows calls the other two deny. Both routes
  need a published release. **There is no published release yet.**

## The Python package

The package is not on PyPI yet. From a clone:

```bash
uv tool install '.[mcp,router,shell]'   # the daisugi command; or: pip install '.[mcp,router,shell]'
uv add 'opendaisugi @ git+https://github.com/levitatingflyfisher/openDaisugi' # as a library in your own project
```

Python 3.12 or later. The Python package is the oracle: every command lives here, and the Go and
Rust binaries are checked against it. Extras: `[generate]` (httpx, for model calls over
HTTP: the Anthropic API, Ollama, llamafile), `[mcp]` (the MCP server that `daisugi install`
registers), `[router]` (the router), `[shell]` (the bash grammar the warden uses to split
`a && b`), `[search]` (the sentence-transformers matcher), `[robotics]`,
`[lora]`. With no extra, pathway reuse uses the zero-download lexical matcher.

Which commands each binary carries: [the binaries](../reference/binaries.md).
