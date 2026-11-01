# Seed: sprig

Written from `VISION.md`, `ADR-0020`, `ADR-0038` (sprig carries Pando), `harness/sprig/cli.go`, `harness/sprig/pando.go`, and the modular matrix contract (`#65`). Agents may add to "Distilled" but never change "Raw".

## Raw

1. From `VISION.md` (Three parts):
   > **the loop** (sprig): every tool call passes the warden; an unreachable warden blocks.

2. From `harness/sprig/cli.go` (clig.dev contract):
   > CLI is sprig's automatable entry point, built to clig.dev: the answer goes to stdout, everything else to stderr; `--json` for machines; real exit codes; the task comes from an argument or stdin. Non-interactive by design: one task in, one answer out, so it drops straight into cron, CI, and pipes.

3. From `ADR-0038` (sprig carries Pando):
   > Wire Pando into sprig in process (no cgo, no outside module). `--pando-store NAME`, else `SPRIG_PANDO_STORE`, names the store. The view goes before the system prompt: the same bytes on each turn of the run, so the prompt cache keeps it. Three read tools: `mcp__pando__recall`, `zoom`, and `date`. No write tool.
   > A tree child keeps its chat in its parent's memory (`tree run` gives a sprig child a branch of the parent's store; it sees its branch's view and its parent's).
   > No store, no memory. A run with no store, or a worker, logs nowhere and says so once on stderr.

4. From modular matrix contract (`#65`):
   > `--pando-store none` must explicitly disable Pando even when `SPRIG_PANDO_STORE` is set in the environment, never creating a literal `pando/none` directory, mutating zero stores, and emitting `NoStoreNotice` on stderr.
   > Support clean scoping across `none`, `readonly-parent` (read-only parent view + tools without mutating parent), and `branch:<name>` (isolated branch writes), plus self-summary `<pando-line>` output hook and provider-agnostic HTTP wires (OpenAI-compatible, Anthropic Messages, Gemini/local endpoints, Claude Code CLI, and Antigravity CLI).

## Distilled

What: A minimal, non-interactive, composable coding-agent loop that wires every tool call through the fail-closed Warden, carries optional in-process Pando R2 memory with explicit scoping, emits `<pando-line>` self-summaries, and speaks provider-agnostic HTTP and CLI wires.
For whom: Automation pipelines, `daisugi tree run` child agents, coppice panes, and operators who want a small, auditable, zero-bloat agent loop instead of a heavy closed harness.
Why: Rented harnesses hide tool dispatch, leak environment keys, ignore prompt-cache boundaries, or fail open when the Warden is down. `sprig` gives the Daisugi family an owned, deterministic loop with strict exit codes and clean process-group teardown.

The owner asked for:
- One-task-in, one-answer-out CLI (`stdout` for final answer or `--json`, `stderr` for diagnostics, real exit codes `0`/`1`/`2`).
- Mandatory fail-closed Warden check (`--warden=true` default, `--warden-cmd "daisugi warden check"`) on every tool call; unreachable or crashing warden blocks execution.
- Explicit tool wall (`--tools read,write,edit,bash,spawn,help` or `--tools none`), process-group cleanup (`KillToolGroups`) on exit/signal, per-step timeout (`--step-timeout`), and environment scrubbing (`--scrub-env`, `*_API_KEY`, `*_TOKEN`, keys passed via `--key-fd` pipe).
- Explicit Pando scoping: `--pando-store none` (hard opt-out overriding env/profile, creating zero store files), `--pando-store <store>` with `--readonly` / `readonly-parent` (read-only view + read tools, zero writes), and `branch:<name>` / `DAISUGI_PANDO_BRANCH` (isolated branch logging + parent visibility for tree children).
- Self-summary output hook extracting `<pando-line>...</pando-line>` on turn completion so daytime replies avoid extra summarization model calls.
- Provider-agnostic wires: `anthropic` (Messages API), `openai` (OpenAI-compatible chat completions, including Gemini OpenAI-compat and local Ollama/llama.cpp/Switchyard), `claude-code`, and `agy`.

The owner does not want:
- `--pando-store none` silently creating a directory named `pando/none` or falling back to `SPRIG_PANDO_STORE`.
- Inherited file descriptors above fd 2 or provider API keys leaking into tool/warden subprocesses.
- Orphaned child tool processes surviving after `sprig` exits or receives SIGTERM/SIGINT.
- Pando write tools exposed to the model inside `sprig` (memory tools are strictly read-only: `recall`, `zoom`, `date`).

Open questions:
- `harness/sprig-rs` is frozen prior to `ADR-0038` (`--pando-store`, `--readonly`, `--profile`, `--wire agy`), and Python has no standalone `sprig` binary (Python tests `sprig` via `clients/sprig_compare.py` and `AgenticExecutor`).
