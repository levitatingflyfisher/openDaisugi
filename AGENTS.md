# AGENTS.md

This codebase is yours: what it's for and how it's built are your call, and you'll keep building on it.

The map for AI coding agents (and people) who work in this repo. Nested guides win for their own
directory: `harness/coppice/README.md`, `clients/go/README.md`, `clients/rust/README.md`.
Read [VISION.md](VISION.md) first: what must stay true, and the honest scorecard.

Every line here was written by an AI assistant. A comment that claims an invariant is a
hypothesis to check. Reality beats tests, tests beat code, code beats comments.

## The parts

| Part | Path |
|---|---|
| **daisugi**, the oracle (Python 3.12+): warden, verifier, journal, garden, router, orchestrator, MCP server, CLI | `src/opendaisugi/`, tests in `tests/` |
| **daisugi** in Go (cgo): `daisugi`, `daisugi-warden`, `conform`, the probes | `clients/go/` (`cmd/`, `internal/`) |
| **daisugi** in Rust: frozen (`RX-1` fail-closed hook guard), same binaries | `clients/rust/` |
| **pando** (Pando R2, plain-text JSONL memory) | Go single writer `clients/go/pando/`; Python read-only `src/opendaisugi/pando/` |
| **allotment**, the GPU lease ledger (ADR-0031), Go only | `clients/go/allotment/`, `internal/cli/allotmentcmd.go`, coppice's `internal/server/allotment.go` |
| **the steward**, one fresh call per event, Go only | `clients/go/internal/steward/` (seed: `seed/`), guide `docs/how-to/pure-steward.md` |
| Cross-check clients | `clients/ts/`, `clients/lean/` |
| Golden cases, writers, compares, rulings | `clients/fixtures/<component>/`, `clients/*_cases.py`, `clients/*_compare.py`, `clients/ADJUDICATIONS.md` |
| **Coppice Console** (`coppice`), the supervision floor (Go, cgo) | `harness/coppice/` (`README.md`, `PROTOCOL.md`, `PINS.md`) |
| **Sprig Harness** (`sprig`), active stateless CLI/API loop + `--rpc` NDJSON | `harness/sprig/` |
| Install and release | `scripts/install.sh`, `scripts/release.sh`, `packaging/aur/` |
| Docs | `docs/` (hub `docs/README.md`), decisions `docs/adr/` |

`Sprig Harness` is active and built alongside `daisugi` and `coppice`. `grove` is retired; advanced `weave` extensions remain Proposed.
coppice's sprig adapter reads `harness/sprig/cli.go` for flag names.

Inside `src/opendaisugi/`, by concern:

| You are touching | Go to |
|---|---|
| The allow/deny decision | `warden.py`, `verify.py`, `subsumption.py`, `z3_checks.py`, `predicate_z3.py`, `regex_to_z3.py`, `effects.py`, `floor_config.py`, `pane_rule.py`, `rank_rule.py` |
| The data model | `models.py`, `permissions.py`, `predicate.py`, `aliases.py` |
| Running and supervision | `supervisor.py`, `executor.py`, `delegating_executor.py`, `approval.py`, `fallback.py` |
| Envelope generation | `envelope.py`, `tier1.py`, `llm.py`, `claude_code_llm.py` |
| Memory and reuse | `journal.py`, `distiller.py`, `gardener/`, `pathway*.py`, `signing.py`, `hook.py` (captures), `pando/` |
| Ranking and the delegation tree | `rank*.py`, `tree.py`, `tree_branch.py` |
| A repeated job as a graph of steps | `job/`; Go `internal/job/`; guide `docs/how-to/jobs.md` |
| Prompt to answer | `orchestrator.py`, `decomposer.py`, `model_sizer.py`, `budget.py`, `routing.py` |
| The router | `router*.py`, `routing_switchyard.py` |
| Surfaces | `cli.py`, `mcp_server.py`, `install.py`, `recipes/` |

## Where the rest lives

- Install, the binaries to get, the Python package: [docs/how-to/install.md](docs/how-to/install.md).
- Which commands each binary carries: [docs/reference/binaries.md](docs/reference/binaries.md).
- What is proven, the numbers and the conformance method: [docs/reference/proven.md](docs/reference/proven.md);
  the protocol: [docs/spec/conformance.md](docs/spec/conformance.md).
- Build, test, memory rules and lockfiles: [docs/how-to/build.md](docs/how-to/build.md);
  every suite: [docs/how-to/testing.md](docs/how-to/testing.md).
- Speed budgets: [docs/reference/speed-budgets.md](docs/reference/speed-budgets.md).
- Honest limits: [docs/limitations.md](docs/limitations.md). Python patterns:
  [docs/architecture/CONVENTIONS.md](docs/architecture/CONVENTIONS.md). Other tools in each
  slot: [docs/explanation/landscape.md](docs/explanation/landscape.md).

## Non-negotiables

- **Fail closed.** Unprovable means reject; undeclared means deny. A new `match` on a step or
  permission type needs a default case that rejects. A Z3 timeout or `unknown` denies at the warden.
- **Verify before execute.** No effect before its plan is proven inside its envelope.
- **The caller's envelope is the ceiling** for reused pathways, delegated skills and outside plans.
- **daisugi imports nothing above it** (`tests/test_layer_boundary.py`).
- **A port is never looser than the oracle.** A case a port cannot decide, it denies with a
  reason. Where a port and the oracle must agree, use step counts and size caps, not wall-clock.
- **Python is the oracle.** Change it first, regenerate the affected golden cases, then match Go.
  Every disagreement gets a dated entry in `clients/ADJUDICATIONS.md`. Rust is frozen: note gaps.
- **Intentional multi-language client diversity (Ethereum model).** Independent Python, Go, and
  Rust clients against one shared contract are deliberate so no single runtime or library bug can
  break the harness. Match spec-level safety and behavior, not CPython/Pydantic quirks.
- **TDD & fix-on-discovery.** Reproduce, write a failing test, fix, verify green, commit. Every fix
  ships with a regression test. Confirmed bugs get fixed immediately while respecting non-negotiables
  and live-state rules.

## Working here

- `uv sync --locked`, then `uv run pytest -q` and `uv run ruff check . && uv run ruff format --check .`
  green before you commit. Go: `(cd clients/go && go test -p 1 ./...)`.
- **One heavy job at a time, under a memory cap** (a cgo or cargo build, a fuzz run, a full
  compare, the full suite). Never rebuild Z3 or delete the native prefix. Scratch on real disk.
- **Never touch the owner's live state.** No `daisugi install` in a trial; use
  `claude --settings "$(daisugi warden settings --root <scratch>)"`. Tests run no real `claude`,
  `sprig`, `codex`, `pi` or `opencode`, and no network but loopback.
- Ask the owner before you add a dependency (`docs/reference/dependencies.md`).

## Style

- **Plain English (ASD-STE100 register).** Short sentences, plain words, active voice. No em
  dashes. No three-part flourishes.
- **Names.** daisugi, coppice, sprig. Never "the layer"; write "daisugi". "The warden" is only
  the allow/deny part; the others are the router, the steward, Pando R2 (ADR-0026) and
  allotment (ADR-0031). Never write "seam". "Simplex" means Sha's runtime-assurance architecture.
- **Write the current state,** not changelog voice. Mark what is built and tested, designed, or
  open. Every number names its source. Roadmaps are problems, not dated feature lists.
- **Site invariants (`site/`):**
  1. Never render an `h2` larger than the pillar `kicker` directly above it.
  2. Align multi-column `.halves` visuals to identical top Y (`0px` spread) at `1440px` and `1280px`.
  3. Avoid narrow hero `max-width` caps that orphan-wrap two words on desktop.

## Commits

- Atomic commits, one concern each; the message states the why.
- **No attribution lines.** No `Co-Authored-By`, no "Generated with". Deliberate policy.
- **Midnight-UTC monthly timestamps.** Set `GIT_AUTHOR_DATE` and `GIT_COMMITTER_DATE` to
  `YYYY-MM-01T00:00:00Z` on every commit so no timezone or hour metadata enters git history; never
  let CI commit real timestamps to `gh-pages`.
- Commit by explicit path. Never commit `CLAUDE.md` or `docs/superpowers/`.
- Push only through the monthly fold script, on the owner's word. Never `git push --all` or
  `--mirror`: the local `backup*` branches hold machine paths.

## When you are unsure

Prefer rejecting to admitting, a failing test to a plausible fix, the code around you to a new
pattern. On a safety path, ask, or leave a TODO. Before you reopen a decision, read `docs/adr/`
and `archived design notes: DECISIONS-PENDING.md`.
