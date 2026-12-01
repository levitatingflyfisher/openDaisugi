# Sprig Harness (`sprig`)

**Sprig Harness** is openDaisugi's active, native stateless CLI and API agent loop in Go, built directly on **Warden Verifier**, **Pando R2 Memory**, and **Willow Multiplayer** shared rooms.

| Binary | What it is |
|---|---|
| `sprig` (`cmd/sprig`) | The loop: one model, a small tool set, each tool call checked by the warden. |
| `sprig-hook` (`cmd/sprig-hook`) | The loop run inside a host's hook path. |
| `sprig-mcp` (`cmd/sprig-mcp`) | The loop's tools served over MCP. |
| `weave` (`cmd/weave`) | A JSON graph of steps, run one step at a time. |

Each entry point checks every tool call with `daisugi warden check` by default (`--warden enforce`
on `sprig`, `wardenOn := true` on `sprig-mcp`). With no `daisugi` on PATH every tool call is denied
and the run fails closed (exit code `3` on warden deny); a dead warden never allows. Opt-out is
`--warden=off` (or `--warden=false` on `sprig`, `weave`, `sprig-mcp`), which prints a notice to
stderr and runs with `AllowAll`; opting out is refused (exit `2`) whenever `--warden-narrow` or a
persona envelope is active. `sprig-hook` is the warden, so it has no opt-out.

Three flags shape one run of `sprig`:

- `--tools LIST` is the tool wall: a comma list of `read`, `write`, `edit` and `bash` (all four by
  default). A tool not in the list is not offered to the model, and a call to it is refused as an
  unknown tool. An empty list or another name exits 2 with one line.
  `--tools none` offers no tool at all, for a one-shot call: no tool schema is sent (on `claude -p`,
  every built-in is off and the MCP config is empty), and a tool call from the model fails the run.
- `--system-file F` uses the bytes of F as the system prompt, in place of sprig's own, on every wire.
- `--mcp-config F` is the MCP servers whose tools the model may call: a file, or inline JSON
  `{"mcpServers": {name: {command, args, env}}}`. Only stdio servers run; another kind exits 2.
  sprig starts each in a process group of its own, offers its tools as `mcp__<server>__<tool>`,
  and relays the calls. A tool error or a dead server is a tool result, not a crash. A call waits
  30 s, and a message may hold 32 MiB. The groups die when the run ends. With `--tools none` the
  model sees only these tools. On the claude-code wire claude runs the servers from the same JSON.
- On the anthropic wire a `--system-file` is one system block with a `cache_control: ephemeral`
  mark (never on an empty block). When the run can call a tool (the wall's, or an MCP
  server's), the last block of the request that has text carries a mark too, and it moves with
  each tool round, so the next call of the loop reads everything before it. A one-shot call
  (`--tools none` with no MCP) marks the system block only. The other wires send no mark.
- `--model M` is the model to ask. The `claude -p` backend passes `--model=M` (default `haiku`); the
  API backend uses it over `SPRIG_MODEL`.
- `--max-tokens N` stops the run before a model call once its turns have used N tokens or more
  (all four usage counts added up); it exits 1 with `sprig: used T tokens of the N allowed`. One
  turn may go past N. The default, -1, is no cap.
- `--json` prints `answer`, `turns` (integer count of history messages), `model_turns` (integer
  count of model replies), `model`, and `usage` (`input_tokens`, `output_tokens`,
  `cache_read_input_tokens`, `cache_creation_input_tokens`, and on Gemini `thought_tokens` plus
  `context_ceiling` / optional `soft_compact_tokens`). On `--wire gemini` or `--dry-run`, `--json`
  also includes `wire`, `thinking_level`, `dry_run`, `warden` (`verdict`, `checks`, `denies`),
  `trace`, and (when active) `hook_receipts` and `harness_telemetry`.
- `--max-context-tokens N` sets the wire/model-aware hard single-turn context ceiling (defaults:
  `1,000,000` on `--wire gemini` / `gemini-4-neon`, `180,000` on 200k Anthropic models, `240,000`
  on frontier OpenAI). `--soft-compact-tokens N` (default `0` = off) sets an optional non-blocking
  advisory threshold (e.g. `160000` on Neon) for clean Pando zoom session rotation.
- `--skill-dir DIR` / `--skills-dir DIR` (repeatable) loads only YAML frontmatter (`name` +
  `description`) into the static prefix and exposes `load_skill` to pull full `SKILL.md` bodies on
  demand.
- `--hooks-config PATH` runs deterministic `pre_tool` and `post_tool` shell hooks beside the warden;
  schema errors or hook exit `2` deny fail-closed before tool execution. A hook runs in the hooks
  file's own folder, never in the folder sprig works in; that one is `cwd` in the JSON on its stdin.
- `--attach REF` and `--attach-b64 <mime>:<b64>` (repeatable) attach PNG/JPEG/WebP/audio payloads
  natively (inline `inlineData` on `--wire gemini`) with fail-closed validation.

The model wire and the key:

- `--wire gemini|anthropic|openai|claude-code|agy|opencode` picks the wire (`--route
  auto|gemini|agy|claude|opencode|local` selects the router backend):
  - `gemini` (zero-`agy` direct REST API, default model `gemini-4-neon`): calls
    `{base_url}/v1beta/models/{model}:generateContent` (or `:streamGenerateContent?alt=sse` with
    `--stream`) using `GEMINI_API_KEY` (or `--key-fd N`). A key in the
    environment goes to its provider's own host only, on every wire; another `--base-url` gets a key
    only from `--key-fd` or a profile's `key_env`. Supports `--thinking-level
    low|medium|high|xhigh` (default `high`), `--cached-content REF`, native function calling,
    inline multimodal attachments, and `--dry-run` (deterministic offline in-process fake Gemini
    wire with zero API key and zero network calls).
  - `claude-code` runs `claude -p`. `anthropic` speaks the Messages API (`SPRIG_BACKEND=api` picks
    it too). `openai` speaks chat completions with native function calls: OpenAI, Ollama,
    llama.cpp, vLLM, or a router such as Switchyard. `agy` (`SPRIG_BACKEND=agy` picks it too) is
    switched off until a recorded turn proves that agy denies its outward tools, and `--route auto`
    passes it over. When on, it runs
    `agy` over `--input-format stream-json --output-format stream-json`: one child
    process stays open across the turns of a run so later steps send only the new tool results,
    while every tool call still rides as a `sprig-tool` block and executes in sprig behind the
    warden. `opencode` drives `opencode run`. The model id is free text on every wire.
- `--base-url U` overrides the API server for `gemini`, `anthropic`, or `openai`. A key is required
  for the default cloud endpoint; a local server without a key gets no auth header.
- `--key-fd N` reads the key from descriptor N (3 or more) and closes it. With it, sprig reads no
  key from the environment. A key with a control character is refused.
- Every process sprig starts (a bash call, hooks, the `claude -p` backend, the warden) gets sprig's
  environment less `GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `OPENAI_API_KEY`,
  `SPRIG_API_KEY` and the names in `--scrub-env A,B`. None inherits a descriptor above 2. The key
  in a provider's error text reads `[key]`.

The memory (Pando R2, [ADR-0038](../../docs/adr/0038-sprig-carries-pando.md)):

- `--pando-store NAME` (default `SPRIG_PANDO_STORE`) names the Pando store the run logs into
  and reads. sprig links daisugi's `pando` package in process: no hook and no MCP config.
- Every turn carries the store's view before the system prompt, the same bytes each turn, at
  most `pando.ContextMax` bytes a view.
- The model gets `mcp__pando__recall`, `mcp__pando__zoom` and `mcp__pando__date`. The warden
  judges them under those names; an envelope lists `pando/recall` and so on. No write tool.
- The task is logged when the run starts; the answer, with a line for each tool call, when it
  ends. Both go through the code of `daisugi pando hook`. No model call is added.
- With no store, or in a worker (`DAISUGI_PANDO_SKIP`), the run logs nowhere and says so once
  on stderr. The `claude -p` call carries `DAISUGI_PANDO_SKIP`: it is a model call, not a chat.
- The spawn tool passes the store and the parent's scope to the tree command, which gives the
  child a branch of its own (see `docs/how-to/pando.md`, "sprig").

The spawn tool:

- `--tools ...,spawn --tree-cmd CMD --session S` offers `spawn`: start a child agent on a task in
  a narrower envelope, wait, and return its answer. CMD is the one starter, `daisugi tree run`,
  split at whitespace as `--warden-cmd` is. The warden sees the call as `mcp__sprig__spawn`, so only
  an envelope whose `mcp_allowlist` names `sprig/spawn` lets it run.
- The parent of every child is sprig's own `--session`, never a value from the call. sprig's own
  use so far goes as `--parent-tokens-used` and `--parent-turns-used`; the call's profile, model,
  tokens and turns go as flags; the task, envelope, tools and max_turns go on stdin.
- `--spawn-keys-fd N` reads the resolved agent profiles, with their keys, and hands them to the
  tree command on a fresh pipe as its descriptor 3. They are never in an argv, a log or a prompt.
- The result is the child's answer, `refused: ` and the reasons, or `sent to the operator as ask
  ID`. A child's branch use counts toward `--max-tokens`. Children run one at a time.

This is not an OS sandbox: a tool the warden allows still runs as the same user.

daisugi's agentic steps can run on sprig (`daisugi weave|run|orchestrate --agent sprig`): daisugi
starts `sprig --json --warden --warden-cmd ... --tools ... --model ...` in the step's workspace, with
the warden pinned to a private warden root and a session daisugi picks.

grove, the fleet view over many sprigs, is retired. coppice (`../coppice`) replaced it: coppice
holds every session in one server with thin TUI, web and phone clients, for any harness.

Build and test:

```sh
go build ./...
go test -p 1 ./...
```

The designs are in `docs/harness/harness-designs.md`.

## The Rust sprig (frozen)

`harness/sprig-rs` is a second sprig, written in Rust and **frozen at commit `7ee916b8`
(2026-11-23)** per `AGENTS.md`. It carries the four binaries for the pre-Wave-5 wires
(`claude-code`, `anthropic`, `openai`, `agy`) and matched Go on the baseline suite
(`clients/ADJUDICATIONS.md`, SP-R-1 to SP-R-6). It does **not** carry the Wave 5 Go additions
(`--wire gemini`, `--route gemini`, `--thinking-level`, `--cached-content`, `--stream`,
`--dry-run`, `--attach-b64`, `--skill-dir`, `--hooks-config`, `--max-context-tokens`,
`--soft-compact-tokens`, `thought_tokens`, expanded `--json`) or December 2026 Go CLI defaults
(`--route auto`, grouped `--help`, `--pando-store`; see rulings `SP-R-8` and `SP-R-9` in
`clients/ADJUDICATIONS.md`). Go stays the default, and `scripts/install.sh` installs only the Go
binary; to build the frozen Rust binary by hand (you need cargo):

```sh
cd ../sprig-rs && cargo build --release
```

`SPRIG_PORT=rust scripts/release.sh VERSION` puts it in the release tarball in place of the Go one,
with its own `NOTICE`. It links `libgcc_s` as well as libc. `harness/sprig-rs/PINS.md` lists its
crates and why each is there.
