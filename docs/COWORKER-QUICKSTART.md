# openDaisugi + PandoR2 Memory + Willow Multiplayer Coworker Quickstart (3 Minutes)

Run stateless API turns with **Sprig Harness** from your terminal or the unified **Coppice** browser app (`Workbench`, `Approvals`, `Rooms`, `Fleet`, and embedded Kyoto Garden **Canopy**). Every turn shares **PandoR2 Memory** and **Willow Multiplayer** rooms behind **Warden Verifier**, with **Gardener Script Compiler** and **Daisugi Router** ready when you opt in.

> **Just want Pando Memory + Willow Shared Rooms (no Warden, Coppice, or Z3)?**
> Install the standalone zero-dependency Go binary directly:
> `go install github.com/levitatingflyfisher/pando/cmd/pando@latest`
> See [levitatingflyfisher/pando](https://github.com/levitatingflyfisher/pando).

## 1. Install `daisugi`, `sprig`, and `coppice` (90 seconds)

Clone the repository and run the clean-room Go installer:

```bash
git clone https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi

# Check required host tools first (makes no changes)
./scripts/preflight.sh --fetchable

# Core install: fast Go daisugi (Warden Verifier + PandoR2 Memory + Gardener Script Compiler + Daisugi Router) + Sprig Harness
./scripts/install.sh --core-only

# Full install: also builds Coppice Console
./scripts/install.sh
```

Verify both binaries are on `PATH`:

```bash
export PATH="$HOME/.local/bin:$PATH"
daisugi --version
sprig --version
```

Place `~/.local/bin` ahead of any Python virtualenv on your `PATH` so `daisugi` runs the compiled Go binary (8.8 ms cold Warden Verifier checks plus in-process PandoR2 Memory writes).

## 2. Run Stateless API Calls with `Sprig Harness` + `PandoR2 Memory` (60 seconds)

**Sprig Harness** (`sprig`) runs stateless one-task turns against direct provider APIs (Anthropic Messages, OpenAI Chat Completions, local Ollama/llama.cpp) plus existing CLIs. Every turn lands inside **PandoR2 Memory** behind **Warden Verifier**.

```bash
# Direct Anthropic Messages API (stateless + ephemeral prompt caching)
export ANTHROPIC_API_KEY="<your-anthropic-key>"
sprig --wire anthropic --model claude-sonnet-4-6 --pando-store work --json \
  "Summarize the open PRs and failing tests in this repo"

# Direct OpenAI-compatible API (OpenAI, OpenRouter, vLLM, or local Ollama)
export OPENAI_API_KEY="<your-openai-key>"
sprig --wire openai --base-url "https://api.openai.com/v1" --model gpt-4.1 \
  --pando-store work "Trace the retry logic in internal/warden/"

# Local Ollama or llama-server (no API key needed)
export SPRIG_LOCAL_BASE_URL="http://127.0.0.1:11434/v1"
export SPRIG_LOCAL_MODEL="gemma4:12b"
sprig --route local --pando-store work "Explain internal/warden/check.go"

# Automatic routing across installed CLIs and local servers (default: --route auto)
sprig "Review git diff"
sprig chat                          # interactive 1-conversation session (saved in XDG state)
sprig resume                        # resume latest conversation in this workspace
sprig doctor                        # verify backends, warden, Pando, and Willow setup
sprig --warden=audit --pando=write "Trace the retry logic in internal/warden/"
```

For secret hygiene, pass API keys on a private file descriptor instead of process env vars:

```bash
sprig --wire openai --key-fd 3 3<<<"$OPENAI_API_KEY" --pando-store work "Audit Makefile"
```

## 3. Team Rooms with `Willow Multiplayer` (`Sprig Harness` + `Canopy` + `Coppice Console`)

**Willow Multiplayer** lets teams of humans and teams of bots share one stateless **PandoR2 Memory** tree with zero central lock server. Every message, tool call, and summary joins a content-addressed CRDT hash graph (`50/50` partition convergence across 15 replicas: 5 humans + 10 bots) with a **32 KiB** bounded shared view and 2-phase causal bot leases (**90%** fewer redundant bot calls when multiple agents listen to the same room).

```bash
# Point coworkers and stateless Sprig Harness bots at the same shared room store
export SPRIG_PANDO_STORE="room-q4-launch"

# Log a shared team decision into the room tree (0 model calls)
daisugi pando --store "$SPRIG_PANDO_STORE" append --kind note \
  "Freeze schema before Friday release; reviewer bot owns migration checks"

# Run a stateless Sprig Harness worker against the shared room view
sprig --route auto --pando-store "$SPRIG_PANDO_STORE" \
  "Check open migration diffs against the pinned room notes"

# Open the unified Coppice web app (Workbench, Approvals, Rooms, Fleet, and embedded Kyoto Canopy)
coppice web

# Or check/post directly to a Willow room from Sprig CLI
sprig room ls
sprig room sprint-1 "Migration checks passed"
```

Inside the unified **Coppice** web app (`coppice web`, keys `1`-`5`):
1. **Workbench (`1`, default):** 1 conversation = 1 viewport with inline approval cards right above the composer (plain `Enter` never approves a command).
2. **Approvals (`2`):** Exception-only queue with exact command diffs and permanent-tier confirmation.
3. **Rooms (`3`):** Live Willow shared rooms with causal branch feed, optimistic posting, `[Expand full blob]`, and 1-click Sync.
4. **Fleet (`4`):** Dense operational table across all active conversations and workspaces.
5. **Canopy (`5`):** Embedded Kyoto Zen Garden 2.5D spatial map (zero extra daemon needed) with stepping-stone rock paths, arched footbridges, Day/Golden/Night lighting, and click-to-open in Workbench. *(Optional standalone scanner: `python3 isometric-canopy/canopy_daemon.py --host 127.0.0.1 --port 8096`.)*

## 4. Tend `PandoR2 Memory` and Verify Token Savings

**PandoR2 Memory** keeps every message verbatim under `~/.opendaisugi/pando/<store>/main/*.jsonl` while folding older stretches into a binary summary tree (`tree/*.jsonl`) and a bounded `view.json`:

```bash
# Log notes or turns into your store
daisugi pando --store work append --kind note "Agreed on SQLite WAL for local cache"

# Preview pending summary nodes (0 model calls)
daisugi pando --store work status
daisugi pando --store work pending

# Build summary nodes using your chosen profile (use --dry-run first to inspect cost)
daisugi pando --store work tend --dry-run
daisugi pando --store work tend --profile local --max 25 --yes

# Search and zoom back to exact verbatim lines
daisugi pando --store work recall "SQLite WAL"
daisugi pando --store work view
```

Measured dogfood baseline on a real multi-week `work` store: **37,952 verbatim messages** (`52.69 MiB` raw JSONL) folded down to a **110.98 KiB** bounded `view.json` (**497.8x compression**, 99.80% reduction in session-start context across 3,746 `SessionStart` hooks with a 97.7 KiB mean view), and **18,120** tree nodes built in a single tend pass with zero clipped fallbacks.

## 5. Wire Your Existing Coding Harness (Optional)

```bash
# Preview every config file edit before touching disk
daisugi install --dry-run

# Wire PandoR2 Memory alone (zero policy hooks, reversible)
daisugi install --only pando --yes

# Wire full stack (Warden Verifier + PandoR2 Memory + Gardener Script Compiler MCP)
daisugi warden init --workspace "$PWD"
daisugi install --yes
```

| Harness | Stateless / Coppice Console | `Sprig Harness` route | Shared `PandoR2 Memory` + `Willow Multiplayer` | Skill / MCP / `Warden Verifier` |
|---|---|---|---|---|
| **Sprig Harness (API / Local)** | Native stateless CLI + Canopy | `--wire anthropic\|openai` / `--route auto` | In-process view + `recall`/`zoom`/`date` + causal leases | Built-in fail-closed Z3 Warden Verifier |
| **Claude Code** | Full stream-json + PTY | `--route claude` | Full live hooks + MCP + `follow` | Full (`daisugi install`) |
| **Antigravity (`agy`)** | Stateless `--print` + PTY | `--route agy` (switched off for now) | MCP + `pando follow --source agy` | Skill + MCP |
| **Codex** | Stateless `codex exec` + PTY | n/a | MCP + `pando import --from codex` | Skill + MCP + hooks |
| **pi** | Full RPC + PTY | n/a | Extension (`--harness pi`) | Warden Verifier + PandoR2 extensions |
| **OpenCode** | PTY (v2.x); v1 headless | `--route opencode` | Stdio MCP (`daisugi pando serve`) | Dual v1/v2 Warden Verifier plugin |
| **Hermes** | Read-only SQLite observer + PTY | n/a | Plugin + MCP + `follow` | Skill + MCP + capture |

Keep `~/.opendaisugi/config.yaml` and `~/.opendaisugi/local_tier1.json` mode `0600` (`chmod 600 ~/.opendaisugi/config.yaml ~/.opendaisugi/local_tier1.json`) because openDaisugi checks user-only permissions before trusting local endpoints.

## 6. Run Local Verification Checks

```bash
# Go race tests (capped memory for laptops/workstations)
cd clients/go && GOMEMLIMIT=1500MiB go test -race -p 1 ./pando/... ./internal/install/...
cd ../../harness/sprig && GOMEMLIMIT=1500MiB go test -race -p 1 ./...

# Python site & core tests
cd ../.. && .venv/bin/pytest -q site/test_build.py tests/test_warden.py tests/test_pando_store.py tests/test_version_and_docs.py
```
