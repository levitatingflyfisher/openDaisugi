<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.png">
    <img alt="openDaisugi: as simple as the job allows, but no simpler" src="docs/assets/logo.png" width="560">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/levitatingflyfisher/openDaisugi/actions/workflows/ci.yml"><img src="https://github.com/levitatingflyfisher/openDaisugi/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <img src="https://img.shields.io/badge/python-3.12%2B-blue.svg" alt="Python 3.12+">
  <img src="https://img.shields.io/badge/license-MIT-green.svg" alt="MIT">
</p>

New here? Read [Start here](docs/start-here.md) or the [3-Minute Coworker Quickstart](docs/COWORKER-QUICKSTART.md).

**openDaisugi is a runtime-assurance and script-compilation stack for AI agents.** **Warden Verifier** proves every tool call stays inside your rules with Z3 before execution, while **Gardener Script Compiler** compiles repeated traces into plain scripts with zero model calls.

Separate **what is _allowed_** from **what is _decided_**: a model proposes the action, your envelope sets the bounds, and Warden Verifier proves the fit.

## The parts

Every agent setup needs the same core layers: **PandoR2 Memory**, **Gardener Script Compiler**, **Warden Verifier**, **Daisugi Router**, a harness (**Sprig Harness** or yours), and **Willow Multiplayer**. Adopt one slot or swap any layer without throwing away the rest.

| Layer | The question it answers | Our part |
|---|---|---|
| Attention & Workspace | How do people follow many agents? | **Coppice** (calm 2-state terminal + unified web app), standalone **Canopy** (`isometric-canopy/` 3-pane stream + spatial floor), and **Canopy Mobile** (`apps/canopy-app/` Flutter Android APK) |
| Context & Multiplayer | What does this team and its agents know? | **PandoR2 Memory** ([standalone pure-Go repo](https://github.com/levitatingflyfisher/pando)), **Willow Multiplayer** (shared CRDT rooms with 2-phase causal bot leases), and the journal |
| Safety | Can I do this? | **Warden Verifier** checks each action with Z3; `daisugi fence` limits where code runs |
| Script compilation | Is there a checked set of steps already? | **Gardener Script Compiler** & **`dagcompile`** ([ADR-0039](docs/adr/0039-unified-self-compiling-dag.md)): 5-tier JIT + CPU-ARC compiler that turns repeated traces into plain scripts (replayed with no model call) |
| Harness | Who runs the agent loop? | **Sprig Harness** (`sprig --wire gemini` direct over `GEMINI_API_KEY` with zero `agy` dependency, offline `--dry-run`, plus `anthropic`/`openai`/`claude-code`/`agy`/`opencode`) or bring Claude Code, Codex, pi, OpenCode |
| Model routing | Which model takes this turn? | **Daisugi Router**; the model itself is yours |
| Hardware | Who gets the GPU now? | allotment |

Each part works alone and any part can be left out.

### Willow Multiplayer (Humans + Bots in One Shared PandoR2 Memory Tree)

**Willow Multiplayer** runs shared team rooms over stateless **PandoR2 Memory** with no central lock server in **Sprig Harness**, **Coppice Console**, and **Canopy**:

- Partition convergence hits **50/50 (100%)** across 15 replicas (5 humans + 10 bots) using a content-addressed CRDT hash graph and monotonic summary G-set (zero raw leaves lost).
- Two-phase causal leases cut redundant bot calls by **90%**, electing 1 responder per prompt across 10 listening bots before calling paid LLM APIs.
- Shared room views stay capped at **32 KiB**, built on **497.8x** real **PandoR2 Memory** dogfood compression (`52.69 MiB` across `37,952` verbatim messages down to `110.98 KiB`).

```mermaid
flowchart LR
  you([you]) --> view[view]
  view --> mux[coppice]
  mux --> harness[harness]
  harness -->|model turn| gw
  subgraph gw [router]
    mode[routing mode]
  end
  gw --> model([model])
  model --- allot[allotment]
  harness -->|tool call| warden{{warden}}
  warden -->|proved safe| tools([your tools and files])
  warden -. trace .-> journal[(journal)]
  journal --> garden[garden]
  garden --> pathways[pathways]
  pathways -. MCP tool .-> harness
  pathways -. reuse .-> gw
  mux --- steward[steward and its worker tree]
  steward --- convmem[(Pando R2)]
  harness --- knowmem[(semantic memory)]
  classDef ours fill:#dff0d8,stroke:#3c763d,color:#000
  classDef soon fill:#fff,stroke:#3c763d,color:#000
  classDef byo fill:#fff,stroke:#999,stroke-dasharray:4 3,color:#000
  class view,mux,warden,mode,journal,garden,pathways,steward,convmem ours
  class allot soon
  class harness,knowmem,model,tools byo
```

Solid green blocks are openDaisugi components, dashed blocks are bring-your-own slots, and the warden is optional.

## Start with one command

Each line works alone.

```bash
claude --settings "$(daisugi warden settings)"      # the warden alone (run `daisugi warden init` once first)
sprig --wire gemini --dry-run "check status"        # direct native Gemini wire offline dry-run (set GEMINI_API_KEY for live)
daisugi router serve                                # the router alone; then ANTHROPIC_BASE_URL=http://127.0.0.1:8787 claude
coppice                                             # every agent on one screen, alone
```

`daisugi install` makes the warden permanent. For Claude Code it writes the warden hook in audit
mode, a capture hook, the MCP server, the `opendaisugi-checklist` skill, a note in
`~/.claude/CLAUDE.md`, and Pando R2, the chat memory (its MCP server, chat hooks and a user
service file). Audit mode records every tool call and blocks only what breaks a standing rule,
which guards the warden and its records; `daisugi install --enforce` makes the warden deny calls
outside your envelope. `daisugi install --uninstall` reverses it all. `daisugi install --only
warden` writes the warden hook alone. The full list, and how to choose the agent, the build, the
fence and the model: [Start here](docs/start-here.md).

## What fills each part

Full comparison table with links: [comparable tools](docs/explanation/landscape.md).

| Part | Ours | Other good choices |
|---|---|---|
| Worker tree | **Coppice Console**, with the steward and its tree of checked workers | your harness's subagents ([Claude Code](https://code.claude.com/docs/en/subagents), [Codex](https://developers.openai.com/codex/subagents)), [Gas Town](https://github.com/steveyegge/gastown), [claude-flow](https://github.com/ruvnet/ruflo), OpenAI Agents SDK, CrewAI, LangGraph |
| View & Multiplayer | **Coppice Console** (terminal, web, phone), **Canopy** (`isometric-canopy/` desktop/web + `apps/canopy-app/` Flutter Android APK), and **Willow Multiplayer** shared team rooms | tmux, [Herdr](https://github.com/ogulcancelik/herdr), [Claude Squad](https://github.com/smtg-ai/claude-squad), [tenex](https://github.com/Mockapapella/tenex), [graith](https://github.com/d0ugal/graith), [initech](https://github.com/nmelo/initech); skins: [Pixel Agents](https://github.com/pablodelucca/pixel-agents), [AgentCraft](https://github.com/blendi-remade/agentcraft) |
| Semantic memory (facts) | none: bring your own, mounted beside daisugi as an MCP server | [Mem0](https://github.com/mem0ai/mem0), [Graphiti](https://github.com/getzep/graphiti), [Zep](https://www.getzep.com/), [Cognee](https://github.com/topoteretes/cognee), [Supermemory](https://github.com/supermemoryai/supermemory), [Hindsight](https://github.com/vectorize-io/hindsight), [Letta](https://www.letta.com/), [LangMem](https://langchain-ai.github.io/langmem/), [GraphRAG](https://arxiv.org/abs/2404.16130), plain RAG |
| Script compilation (how to do it) | **Gardener Script Compiler** & **`dagcompile`** ([ADR-0039](docs/adr/0039-unified-self-compiling-dag.md)): 5-tier JIT + CPU-ARC compiler turning repeated traces into proved plain scripts and skills (not RL or neural distillation) | [Hermes Agent skills](https://hermes-agent.nousresearch.com/docs), [Agent Skills](https://www.anthropic.com/engineering/equipping-agents-for-the-real-world-with-agent-skills), [Voyager](https://arxiv.org/abs/2305.16291), [GEPA](https://arxiv.org/abs/2507.19457), [ACE](https://arxiv.org/abs/2510.04618), [OpenPipe ART](https://github.com/OpenPipe/ART); idea: [do-nothing scripting](https://blog.danslimmon.com/2019/07/15/do-nothing-scripting-the-key-to-gradual-automation/) |
| Episodic memory: what agents did | the journal: every action, verdict and token count, kept across harnesses | Hermes Agent keeps past sessions in SQLite with full-text search |
| Episodic memory: what was said | **PandoR2 Memory** (Reversible Recollections): every message is kept word for word, older stretches fold into a binary summary tree, and any line opens back to the exact messages | [OptMem and OptChat](https://github.com/VictorTaelin/OptMem) by Victor Taelin (the recipe ours follows), [Hermes OptChat plugin](https://hermes-agent.nousresearch.com/docs/plugins/optchat) |
| Verifier | **Warden Verifier** (`daisugi warden`): an LLM writes an envelope for the task, Z3 proves each tool call stays inside it, and an action it cannot prove is denied | harness permission prompts and rules, policy engines ([AWS AgentCore Policy](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/policy.md), [OPA](https://www.openpolicyagent.org)), guardrails ([Lakera](https://www.lakera.ai), [Invariant Labs](https://invariantlabs.ai), [NeMo Guardrails](https://github.com/NVIDIA-NeMo/Guardrails), [LlamaFirewall](https://arxiv.org/abs/2505.03574)) |
| Sandbox | `daisugi fence`, opt-in: a Landlock ruleset around any harness, set by the kernel ([how to](docs/how-to/fence.md)) | [Claude Code /sandbox](https://code.claude.com/docs/en/sandboxing) (bubblewrap), [Codex](https://developers.openai.com/codex) (bubblewrap), Cursor (Landlock and seccomp), containers |
| Harness (the agent loop) | **Sprig Harness** (`sprig`): active native stateless CLI/API loop with direct `--wire gemini` (`GEMINI_API_KEY`, zero `agy` required), offline `--dry-run`, Warden Verifier, and PandoR2 Memory; daisugi also plugs into any existing harness on Linux | [Claude Code](https://code.claude.com/docs), [Codex](https://developers.openai.com/codex), [Hermes Agent](https://hermes-agent.nousresearch.com/docs), [pi](https://pi.dev), [OpenCode](https://opencode.ai) |
| Router | **Daisugi Router** (`daisugi router serve`), a proxy between harness and model; routing modes: off, rules, switchyard, knn (learns from outcomes) or model (a model picks); a grader model can score turns | [NVIDIA NeMo Switchyard](docs/how-to/routing-mode-switchyard.md) (plugs into our routing mode), [RouteLLM](https://github.com/lm-sys/RouteLLM), [Not Diamond](https://www.notdiamond.ai) |
| Model | none: bring your own, any API model or a local one | any API model; local runners such as [Ollama](https://ollama.com), [llama.cpp](https://github.com/ggml-org/llama.cpp) and llamafile |
| GPU sharing | allotment, a lease ledger in the coppice server: it decides which caller gets the graphics card next, so local models stop pushing each other off it. It is not in a release yet | the queue in your model server, such as Ollama's; [llama-swap](https://github.com/mostlygeek/llama-swap); [Slurm](https://slurm.schedmd.com) on a cluster |

Other tools rely on static rules, sandboxes, ML classifiers, plus fixed policies. Our survey found no other system that proves each call against a per-task envelope before execution.
The warden checks action semantics beyond syntax schemas: see [what it proves that schemas and rules do not](docs/explanation/modular-stack.md#the-warden-checks-meaning-not-shape).

![Sixteen scenarios, each a real refusal](docs/assets/gallery-grid.gif)

## Go on

- [Recipes](docs/recipes/README.md): four ways to mix our pieces with others.
- [Start here](docs/start-here.md): install in 5 minutes with the Python package, or build Go
  (the default) or Rust. Python is the reference the others are checked against.
- [Honest limits](docs/limitations.md) and the [scorecard](VISION.md).
- [Docs hub](docs/README.md) and [AGENTS.md](AGENTS.md).

MIT. See [LICENSE](LICENSE).
