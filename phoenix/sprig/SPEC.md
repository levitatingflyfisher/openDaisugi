# Spec: sprig

Source: `SEED.md`. One fact per line. Every line has an ID (`S1`..`S55`). Never reuse an ID.

## CLI Contract, Exit Codes, and Process Hygiene
S1. `sprig` is a non-interactive single-task loop (`usage: sprig [flags] "<task>"` or `echo "<task>" | sprig -`): final answer (or `--json` payload) writes to `stdout`; all notices, warnings, and errors write to `stderr`.
S2. Exit codes are exact and fixed:
    - `0`: task completed successfully (or `--version`).
    - `1`: runtime failure (missing task, `--resume` without `--session-dir`, model error, max turns/tokens exceeded, warden block terminating loop).
    - `2`: flag/configuration error (unknown flag, invalid `--wire`, invalid `--tools`, unreadable `--key-fd` or key with control characters, missing `--tree-cmd`/`--session` when `spawn` is in `--tools`, invalid `--pando-store` name, `--base-url` with text-tool wire).
S3. Process isolation (`MX-R-8`..`MX-R-16`): close every inherited file descriptor above `2` immediately after reading `--key-fd` and `--spawn-keys-fd`; scrub `*_API_KEY`, `*_TOKEN`, profile `key_env`, and `--scrub-env` names from every tool, warden, and child process; place every tool subprocess in its own process group and kill all tool groups on exit or signal.
S4. Output and budget caps: `--max-turns` defaults to `20`; `--max-tokens` (`-1` unbounded) stops before a model call when saturated sum of `{input_tokens, output_tokens, cache_read_input_tokens, cache_creation_input_tokens}` reaches the cap; tool outputs obey fixed byte caps (`16 MiB` / `32 MiB`) and `--step-timeout` kills runaway bash calls.
S5. `--json` emits a single JSON object containing `answer`, `turns`, `usage` (omitting zero-sum token keys), and optional session metadata.

## Tool Wall and Warden Wiring
S10. Built-in tools are a closed set: `read`, `write`, `edit`, `bash`, `spawn`, `help` (default wall: `read,write,edit,bash`); `--tools none` offers zero tools to the model; `spawn` is refused at exit `2` unless both `--tree-cmd` and `--session`/`--resume` are supplied.
S11. Every tool call (built-in, MCP server via `--mcp-config`, or Pando memory tool) passes through the Warden (`--warden=true` default, `--warden-cmd "daisugi warden check"`) before execution; an unreachable, non-zero, or malformed Warden response fails closed and blocks the tool call.
S12. `--warden=false` explicitly opts out of call checking (for isolated tests or unguarded local harnesses only) and records nothing.
S13. Session trees (`--session-dir DIR`, `--session ID`, `--resume ID`) write append-only JSONL matching `daisugi` path D; `--resume` without `--session-dir` fails with exit `1`.

## Pando Memory Scoping (`none | readonly-parent | branch:<name>`)
S20. Store resolution order: explicit `--pando-store`, else `--profile` `pando_store`, else `$SPRIG_PANDO_STORE`, else empty (no store).
S21. Explicit opt-out (`--pando-store none`, case-insensitive after trimming): unconditionally overrides profile and `$SPRIG_PANDO_STORE`, opens no store, creates no `<data home>/pando/none` directory, mutates zero existing stores, and prints `sprig: pando: no store is set (--pando-store or SPRIG_PANDO_STORE); this run logs nowhere and sees no memory` once to `stderr`.
S22. Worker isolation (`DAISUGI_PANDO_SKIP=1`): opens no store, logs nowhere, sees no memory, and prints `sprig: pando: this process is a worker (DAISUGI_PANDO_SKIP); it logs nowhere and sees no memory` once to `stderr`.
S23. Read-only parent scope (`--readonly` or `--pando-store readonly-parent:<store>` or any `mode: corpus` store): injects the parent/store view (capped at `pando.ContextMax` = `160 KiB`) and exposes read-only tools `mcp__pando__recall`, `mcp__pando__zoom`, and `mcp__pando__date`, while guaranteeing zero writes to `main/`, `tree/`, or `view.json`.
S24. Branch scope (`--pando-store <store>` with `DAISUGI_PANDO_BRANCH=<name>` or `branch:<name>` syntax, plus `SPRIG_PANDO_PARENT=<.|branch>` for `tree run` children): child sees both its parent's view and its own branch's view (up to two cached views per turn), restricts tools to what it sees, logs turns strictly into its own branch (`<store>/branches/<name>/`), and closes its branch on exit.
S25. View caching rule (`ADR-0038`): the Pando view is prepended byte-for-byte identically before the base system prompt on every turn of a run so prompt-cache marks on HTTP wires retain it across turns.
S26. Pando tools inside `sprig` are strictly read-only (`mcp__pando__recall`, `mcp__pando__zoom`, `mcp__pando__date`); no write tool is ever exposed, and every memory tool call is still judged by the Warden under `pando/<tool>`.

## Self-Summary Output Hook
S30. When a Pando store is attached and writable, `sprig` logs the initial task (`TurnMsg{Role: "user"}`) on start and the final answer plus one summary line per tool call (`Tools used:\n- ...`) on end through `pando.HookStore`.
S31. If the model's final reply ends with `<pando-line>...</pando-line>`, `pando.ReplyLine` extracts the trimmed summary into `Message.Line` (`<= 512` bytes), enabling Pando's zero-model level-0 self-summary bypass without invoking any extra model call during the run.

## Provider-Agnostic Wires (HTTP and CLI)
S40. Supported `--wire` values (Go oracle): `anthropic` (Anthropic Messages API, default `https://api.anthropic.com`), `openai` (OpenAI-compatible `/v1/chat/completions`, supporting OpenAI, Gemini OpenAI-compat, Ollama, llama.cpp, vLLM, and Switchyard via `--base-url`), `claude-code` (`claude -p` text-tool protocol), and `agy` (Antigravity CLI).
S41. HTTP wires (`anthropic`, `openai`) refuse HTTP redirects (`MX-R-12`), accept provider keys from `--key-fd` (never reading env when `--key-fd` is set) or profile `key_env`, and send deterministic wire bytes matching `clients/sprig_cases.py` (`LLM-1`..`LLM-15`).
S42. Text-tool wires (`claude-code`, `agy`) refuse `--base-url` (exit `2`), format tool definitions in `sprig-tool` fenced blocks, and pass MCP server configs directly when supported.
S43. `--profile NAME` loads `wire`, `base_url`, `model`, `key_env`, and `pando_store` defaults from `agent_profiles.<NAME>` in `config.yaml`; coworker profiles forbid `work` and `home` as `pando_store`.

## Fixed Parts (Not Regenerated)
S50. `harness/sprig/cli.go` flag names (parsed by `coppice`'s sprig adapter), `pando.NoStoreNotice` / `pando.WorkerNotice` strings, `mcp__pando__*` tool names, `clients/fixtures/sprig/` golden cases, and `phoenix/laws/golden_tri_laws.json` are fixed contracts.
