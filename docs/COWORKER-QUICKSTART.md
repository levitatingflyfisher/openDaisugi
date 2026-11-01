# openDaisugi Coworker Quickstart (5 Minutes)

Get up and running on Linux with `daisugi`, `sprig`, Pando R2 memory, and optional phone control via `coppice-cockpit` + Tailscale — using whichever model or coding harness you already have.

## 1. Install (2 minutes)

Clone the repository and run the clean-room installer:

```bash
git clone https://github.com/opendaisugi/openDaisugi.git
cd openDaisugi

# Check required host tools first (no changes made)
./scripts/preflight.sh --fetchable

# Recommended for most coworkers (daisugi + sprig + warden + fence + Pando)
./scripts/install.sh --core-only

# Or full install (adds coppice terminal multiplexer + libghostty-vt)
./scripts/install.sh
```

Verify your binaries are on `PATH`:

```bash
daisugi --version
sprig --version
```

> **Tip:** Make sure `~/.local/bin` comes before any Python virtualenv on your `PATH` so `daisugi` runs the fast Go binary (~8 ms warden checks and full Pando write/hook support).

## 2. Pick Your Model & Harness (1 minute)

`sprig` routes transparently across four backends behind the same Z3 warden and Pando memory:

```bash
# Automatic priority order: agy -> claude -> opencode -> local
sprig --route auto "summarize this repository"

# Explicit backend selection
sprig --route agy "review git diff"
sprig --route opencode "run unit tests"
sprig --route claude "draft a migration plan"

# Local Ollama or llama-server (OpenAI-compatible endpoint)
export SPRIG_LOCAL_BASE_URL="http://127.0.0.1:11434/v1"
export SPRIG_LOCAL_MODEL="gemma4:12b"
sprig --route local "explain internal/warden/check.go"
```

Or wire openDaisugi into your existing harness:

```bash
# Auto-detects Claude Code, Codex, Hermes, agy, and sprig
daisugi install --dry-run
daisugi install --yes

# For pi or OpenCode extensions (run alongside `daisugi warden serve` / `daisugi start`)
daisugi install --harness pi
daisugi install --harness opencode
```

### 7-Harness Compatibility At a Glance

| Harness | Coppice Headless / PTY | `sprig --route` | Shared Pando Memory | Skill / MCP / Warden |
|---|---|---|---|---|
| **Claude Code** | Full stream-json + PTY | `--route claude` | Full live hooks + MCP + `follow` | Full (`daisugi install`) |
| **Hermes** | Read-only SQLite observer + PTY | — | Plugin + MCP + `follow` | Skill + MCP + capture |
| **pi** | Full RPC + PTY | — | Extension (`--harness pi`) | Warden + Pando extensions |
| **Codex** | Per-turn headless + PTY | — | MCP + `pando import` | Skill + MCP + fail-open hooks |
| **Antigravity (`agy`)** | PTY manifest | `--route agy` (default #1) | MCP (`~/.gemini/config/mcp_config.json`) | Skill + MCP (`~/.gemini/config/`) |
| **OpenCode** | PTY (v2.x); v1 headless | `--route opencode` | — | Dual v1/v2 warden plugin (`--harness opencode`) |
| **Oh My Pi (`omp`)** | Unsupported | Unsupported | Unsupported | Unsupported |

## 3. Initialize Warden & Private Pando Store (1 minute)

```bash
# Create a workspace-scoped starter envelope (audit mode first)
daisugi warden init --workspace "$PWD"
daisugi warden status

# Create a private Pando memory store and verify it
daisugi pando --store my-notes append --kind note "Started onboarding on openDaisugi"
daisugi pando --store my-notes status
```

Keep `config.yaml` and `local_tier1.json` mode `0600` (`chmod 600 ~/.opendaisugi/config.yaml ~/.opendaisugi/local_tier1.json`) — openDaisugi enforces user-only write permissions before trusting recorded local model endpoints.

## 4. Control Agents From Your Phone (`coppice-cockpit` + Tailscale)

Build and launch the live phone cockpit over Tailscale HTTPS with Bearer authentication:

```bash
# 1. Build coppice-cockpit (from repo root)
cd harness/coppice
PKG_CONFIG_PATH="$PWD/../../clients/go/.native/share/pkgconfig" \
  go build -o ~/.local/bin/coppice-cockpit ./cmd/coppice-cockpit

# 2. Start on your Tailscale MagicDNS host with HTTPS + terminal QR code
#    (Bearer token is printed ONLY to your local terminal, never leaked over /api/state)
coppice-cockpit --tailscale --qr

# 3. Scan the QR code on your phone (connected to the same tailnet).
#    The URL fragment (#token=...) stores your Bearer token in sessionStorage
#    and clears it from the browser address bar automatically.
```

From the cockpit you can monitor all active lanes, switch across 6 skins (Steward, Factorio Belt Graph, StarForge, BlockForge, Expediter KDS, Vim-Deck), pin tasks, pause/resume lanes, and send notes to the steward over live SSE.

## 5. Run the Local Verification Suite

```bash
# Python tests (isolated cache)
.venv/bin/pytest -q tests/test_warden.py tests/test_pando_store.py tests/test_version_and_docs.py

# Go race tests (capped memory for laptops/workstations)
cd clients/go && GOMEMLIMIT=1500MiB go test -race -p 1 ./pando/... ./internal/install/...
cd ../../harness/sprig && GOMEMLIMIT=1500MiB go test -race -p 1 ./...
```
