# Documentation

Organized on the [Diátaxis](https://diataxis.fr/) model: four kinds of docs for
four different needs. Find what you need by *what you're trying to do*, not by
guessing a filename.

| I want to… | I need | Go to |
|---|---|---|
| **learn by doing** | a Tutorial | [Tutorials](#tutorials) |
| **accomplish a specific task** | a How-to guide | [How-to guides](#how-to-guides) |
| **look up exact details** | Reference | [Reference](#reference) |
| **understand why** | Explanation | [Explanation](#explanation) |

New here? Read [Start here](start-here.md) first. Then the [README quickstart](../README.md), then the
[Tutorials](#tutorials), then [Explanation § concepts](../docs/concepts.md).

Names the owner changed on 2026-09-28: **audit mode** was shadow mode (the flag
is `--mode audit`), the **delegation tree** was the agent tree, and a
**definition** was called an alias in prose (the `alias` field and op keep
their name). Plans, research and ADRs dated before that day keep the old names.

---

## Tutorials
*Learning-oriented: take me by the hand through my first success.*

This is the quadrant we're actively growing. Today the entry points are:
- **[Protect an agent you're already running](tutorials/protect-your-existing-session.md)**:
  one command to a working audit-mode warden over a live session, then one flag
  to enforce.
- The **[README quickstart](../README.md)**: install, then verify an LLM's plan and
  watch an out-of-envelope action refused (no API key).
- The runnable **[examples/](../examples/)**: end-to-end scripts you can read and
  run (orchestrator, safe sub-agent, swarm tasking, robotics sims, the
  [injection-denied](../examples/injection-denied/) live demo).

*Gap (contributions welcome):* a hand-held "verify your first plan and watch it
reject an unsafe one in 10 minutes" tutorial, and a "distill your first pathway"
tutorial. If you write one, put it in `docs/tutorials/`.

## How-to guides
*Task-oriented: how do I accomplish X (assumes you know the basics)?*

- **[Deployment](deployment.md)**: run it in the modes it supports.
- **[Integrations](integrations.md)**: wire it into a harness (per-harness adapters).
- **[Hook integration](hook-integration.md)**: the passive-hook path.
- **[Warden a live session](how-to/warden.md)**: the call-time warden runs audit → report → enforce → disarm.
- **[Bring your own steward](how-to/bring-your-own-steward.md)**: any harness that speaks MCP can be the steward and still get the checked `spawn` and `status`.
- **[Run the steward on any model](how-to/steward-any-model.md)**: `[steward] turn_profile` picks the Anthropic API, an OpenAI-style server on any machine, or Claude Code.
- **[Add a GPU box to the floor](how-to/add-a-gpu-box.md)**: join the tailnet, run a model server, add a profile, and read the Machines panel.
- **[Share a GPU among several callers](how-to/allotment.md)**: `daisugi allotment status|run|claim|door`, the four bands, owners and ceilings, the door that lets no model call pass without a lease, and how a second machine joins. Built and tested on synthetic cases; not yet used on real work.
- **[Keep the floor alive when memory runs out](how-to/memory-guard.md)**: one cgroup per pane with memory caps, panes that come back by themselves, prompts and timers that last, the early warning with the order of loss, and memory as a card in the allotment. Built and tested on fakes; not installed.
- **[Use the phone](how-to/phone.md)**: the PWA coppice serves, both certificate paths, the token QR, and ntfy push.
- **[Let the steward work in a known project](how-to/default-permission.md)**: the default permission, the trusted roots, the deny list (push, release, deploy, money), and when a card appears.
- **[Answer from the floor](how-to/needs-you.md)**: the Needs you cards, how ended agents tidy themselves, and why the floor never answers a prompt by itself.
- **[Back up and restore](how-to/backup.md)**: one file for your journal, pathways, steward memory and config; no key, token or credential files go in; your chat and logs do, so keep the file as private as the data.
- **[Train a LoRA adapter from the Go or Rust daisugi](how-to/ml-pack.md)**: `daisugi pack install train`, then `daisugi lora train`; bundles for machines with no network, and the AUR `daisugi-ml`.
- **[Bring your old Claude Code and Codex chats into the steward](how-to/import-old-chats.md)**: opt-in, one message at a time, never ahead of a live message.
- **[The steward answers aloud](how-to/steward-aloud.md)**: replies read aloud by the browser's voice, or by one speech server named with `[voice] speak_url`.
- **[Record anywhere, land it in a pane](how-to/voice.md)**: `daisugi voice serve|ptt|arm|disarm`, previewed by default, direct send only when a pane is armed.
- **[Hand model choice to NeMo Switchyard](how-to/routing-mode-switchyard.md)**: `daisugi router serve --routing-mode switchyard` runs Switchyard behind the router, and the router meters each turn by the target that served it.
- **[Let `a && b` through](how-to/compound-shell.md)**: the compound-shell opt-in. It shows what it admits, what stays rejected, what it recovers.
- **[Branch one task into several attempts](how-to/branching.md)**: `tree run` with `attempts` and `why`: worktrees, a hard budget, ranking by `daisugi rank`, one card for the choice.
- **[Review the choices daisugi made for you](how-to/review-cards.md)**: `rank queue`, `rank show`, `rank record`, `rank pivot` and `tree adopt`: answer a card from the terminal.
- **[Try a repeated model step on a smaller model](how-to/improve.md)**: `daisugi improve calls` groups the call record by caller and template, replays a step that repeats on the next smaller model of `improve.ladder`, with renumbered variants, and scores each answer by the step's own check. It writes a proposal only with `--propose` and `self_improve` on, and applies nothing. Go only; tested with a fake record and a fake model server.
- **[Run a repeated job as a graph of steps](how-to/jobs.md)**: `daisugi job validate|run|answer|runs`: script, model and human steps that pass files, one envelope per job, a record of every run. Python only so far; tested with fake models.
- **[Run the pure steward](how-to/pure-steward.md)**: `daisugi steward send|inbox|ledger|run-once|serve|shadow|shape|cost`: one fresh model call per event, Pando's view of the whole chat frozen into the cached system prompt and a user turn of at most 24 KiB (about 16k tokens) with the view's newer lines and what the event needs; the inbox and ledger in one SQLite file, the summary in Pando R2. Go only; tested with fake models.
- **[Fence any harness with Landlock](how-to/fence.md)**: `daisugi fence -- claude`. The kernel keeps the harness out of your keys and the warden's state; what it grants, what it does not limit.
- **[π0 / VLA integration](pi-vla-integration.md)**: the robotics integration path.
- Agent-guidance for working *in* this repo: **[AGENTS.md](../AGENTS.md)**.
- **[Install daisugi](how-to/install.md)**: the install commands, the binaries to get, the Python package.
- **[Coworker setup](how-to/coworker-setup.md)**: core-only or full install, provider-agnostic `agent_profiles` and `default_profile`, running `sprig` with a private Pando store, and verifying the warden and fence.
- **[Shared Willow CRDT rooms](how-to/willow-rooms.md)**: `daisugi room init|post|sync|view|status|log|serve`, zero-conflict sync over GitHub, SSH, shared directories, or a self-hosted HTTP relay, bounded 32 KiB views, and the canonical JSON hashing spec.
- **[Build and test from a clone](how-to/build.md)**: the build lines, the memory rules, the lockfiles.

## Reference
*Information-oriented: tell me exactly, precisely, completely.*

- **[Step vocabulary](step-vocabulary.md)**: every step type + its metadata keys.
- **[Envelope templates](reference/envelope-templates.md)**: six copy-paste JSON envelope ceilings and witness-preview recipes for human review and bot tightening.
- **[Pathway / skill bundle format](pathway-skill-format.md)**: the on-disk contract.
- **[Feature status](feature-status.md)**: what's shipped, per version.
- **[The binaries](reference/binaries.md)**: which commands the Python, Go and Rust `daisugi` carry.
- **[What is proven, and how](reference/proven.md)**: the conformance numbers per port and the method.
- **[Formal specification (yellow paper)](spec/yellow-paper.md)**: the rigorous
  verification semantics (envelope algebra, subsumption soundness, fail-closed law).
- **[Allotment, the formal statement](spec/allotment.md)**: the GPU lease ledger as a pure
  function, with its invariants and liveness properties. Designed, not built.
- **[Concepts across fields](correspondence.md)**: each openDaisugi term mapped to its name in
  functional programming, formal methods, compilers, control theory and machine learning, with
  a glossary, the gaps, and rename candidates.
- **[Conformance protocol](spec/conformance.md)**: the language-neutral corpus,
  wire protocol, and differential runner that independent verifier clients
  (Rust, Go, Lean4, TypeScript) are checked against.
- The public API is the `opendaisugi` package surface (`Daisugi`, `verify`,
  `generate_envelope`, `orchestrate`). See the docstrings and the
  [architecture module map](architecture/OVERVIEW.md#module-map-where-to-look).
- **[coppice](../harness/coppice/README.md)**, the Go floor daemon: panes, harness
  processes and merged pane state over a uid-checked unix socket. Its own
  [PINS.md](../harness/coppice/PINS.md) names what it depends on and why.
- **[Harness research](harness/)**: the comparison, design and synthesis notes
  from choosing coppice's and sprig's own shape.

## Explanation
*Understanding-oriented: help me understand the ideas and the why.*

- **[Vision](../VISION.md)**: the one idea, the invariants, the honest scorecard.
- **[Roadmap](roadmap.md)**: the problems we cannot yet solve, each paired with
  the evidence that would prove it solved.
- **[The modular stack](explanation/modular-stack.md)**: the slots, the slot rule, the three token savers and history, knowledge and skills, and the warden that checks meaning.
- **[The landscape](explanation/landscape.md)**: the other tools that fill each slot, with links.
- **[How the idea grew](explanation/history.md)**: the path from the first question to the current design, the four runtime-assurance patterns, the open research questions, and the name.
- **[Allotment: the board's review](explanation/allotment-board-review.md)**: why the GPU lease ledger has its shape, what the review changed, and the papers each piece comes from.
- **[Recipes](recipes/README.md)**: four ways to mix our pieces with others.
- **[Architecture overview](architecture/OVERVIEW.md)**: the spine + diagrams.
- **[Architecture Decision Records](adr/)**: why each load-bearing choice was made.
- **[Concepts](concepts.md)**: envelopes, the predicate algebra, Z3 compilation,
  subsumption, verification stages.
- **[Security model](security-model.md)**: the threat model and fail-closed posture.
- **[Robotics](robotics.md)**: the runtime-assurance-for-VLA thesis (experimental).
- **[Limitations](limitations.md)**: read before adopting. What it does *not* do.
- **[Case study: AI council](case-studies/ai-council.md)**: a worked example.
- **[Verifier client diversity](client-diversity.md)**: the verifier built five
  times over in five languages; the differential harness that found three oracle
  bugs; and the checked campaign that took the machine-checked Lean client from
  8,882 to 11,097 / 11,450 without ever letting an unsafe case through.
- **[Exploration: the blind-design gauntlet](exploration/2026-08-blind-design-gauntlet/)**:
  the convergence experiment (five independent, closed-book architects) that
  reframed openDaisugi as a substrate + cost levers ([ADR-0011](adr/0011-verifiable-execution-substrate.md)).
- **[Research: the token-saving landscape](research/token-saving-landscape-2026-08.md)**:
  an external survey of routing/caching/serving economics, and
  **[its mapping onto openDaisugi](research/token-saving-landscape-mapping.md)**:
  the routing ladder, which levers we ship, which we deliberately reject, and why
  verification is the column every router comparison table is missing.

---

### The white paper & yellow paper

Two long-form documents complement this tree:
- **[White paper](whitepaper.md)**: the conceptual/strategic case (why this
  matters, the RTA lineage, the three-layer architecture and Willow Multiplayer).
- **[Yellow paper / formal spec](spec/yellow-paper.md)**: the rigorous
  specification of the verification semantics.

*(A "beige paper", a plain-language restatement of the yellow paper, would live
here too, if/when the formal spec warrants an accessible companion.)*
