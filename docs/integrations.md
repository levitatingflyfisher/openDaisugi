# Integrations

openDaisugi is a library, not a framework. It ships narrow adapters
for four external surfaces so agent frameworks, training pipelines,
and simulators can consume it without reimplementation.

## Enforcement class, stated first (roadmap Stage 5)

A runtime-assurance layer must be honest about *where it can actually
block*, per harness and per host version — claiming hard enforcement while
delivering observation would be the fail-open this project exists to prevent,
committed at the level of documentation. Three classes:

| Class | Meaning |
|---|---|
| **Hard enforcement** | A denied tool call is *blocked* before it runs, proven per version by a committed contract test. |
| **Soft enforcement** | The block path exists but is unverified at this version, or its timeout can fail open. |
| **Observation** | The passive capture path only — calls are journaled, never blocked. |

| Harness | Plan-time verify | Call-time warden | Basis |
|---|---|---|---|
| **Claude Code** | Hard (library call) | **Hard**, contract-tested | `tests/test_hook_warden_contract.py` on the pinned CLI: `--settings` hooks fire in `-p`, exit-2 blocks, the real warden denies a real Read, and a crashed warden still denies (`\|\| exit 2`). |
| **Codex** | Hard (library call) | **Soft** (deny works; the host fails open) | `hooks.json` PreToolUse (v0.114+, experimental): same stdin shape and exit-2 deny as Claude Code, installed by `daisugi install --runtime codex`. Codex documents hooks as fail-open — a crashed or timed-out hook lets the call run — so this can never be classed Hard, and no live contract test exists yet. |
| **Hermes** | Hard (library call) | **Unverified** (soft/observation) | Block-shape emitted belt-and-braces (both `decision` and `action` keys); no live contract test yet. Treat as observation until one exists. |
| **OpenClaw** | Hard (library call) | **Unverified** (soft/observation) | Block-shape emitted; no live contract test yet. |

### Where each harness's calls are recorded

| Harness | Recorder | Captures land in | How they reach the journal |
|---|---|---|---|
| Claude Code | the capture hook `install` writes | `<data>/captures` | `hook auto-tend` |
| Codex | the resident warden's mirror | `<data>/warden/captures` | `hook auto-tend`; `journal parse --format codex` for old chats |
| pi | the resident warden's mirror | `<data>/warden/captures` | `hook auto-tend`; `journal parse --format pi` for old chats |
| OpenCode | the resident warden's mirror | `<data>/warden/captures` | `hook auto-tend`; `journal parse --format opencode` for old chats |
| Hermes | the shell hook `install` writes | `<data>/captures` | `hook auto-tend` |
| OpenClaw | the `before_tool_call` plugin `install` writes | `<data>/captures` | `hook auto-tend` |

Only a run on a real Hermes, OpenClaw, pi or OpenCode install proves that its
recorder fires. The tool names and fields come from each project's docs; see
[hook integration](hook-integration.md) for the unverified ones.

Where the class is *observation* or *unverified*, the passive journaling path
(`daisugi hook record`) remains fully supported — observation is a first-class
mode, not a degraded one. The per-host call-time warden is the
[warden how-to](how-to/warden.md); its non-guarantees are
[yellow paper §8](spec/yellow-paper.md).

## Hermes (Python, direct import)

Hermes is a Python skill framework. The adapter is a plain module:

```python
from opendaisugi.integrations import hermes

envelope = hermes.envelope_from_yaml("./robin.envelope.yaml")
violations = hermes.verify_step(completed_step, envelope)  # Stage 2
result = hermes.verify_plan(proposed_plan, envelope)  # Stage 1
registry = hermes.load_household_aliases("./household_aliases.yaml")
```

Four functions cover the lifecycle — load envelope from disk, Stage 1
structural verify, Stage 2 post-execution verify, household-tier
definition overrides.

**When to use:** any Python agent that runs in the same process as
openDaisugi.

## OpenClaw (Node.js, MCP over stdio)

OpenClaw runs Node. openDaisugi runs Python. They bridge through MCP:

```bash
uv add 'opendaisugi[mcp] @ git+https://github.com/levitatingflyfisher/openDaisugi'
cd examples/integrations/openclaw && npm install && npm run demo
```

The Node client spawns `daisugi mcp serve` as a subprocess and calls
three tools:

```js
import { OpenDaisugiClient } from "./client.mjs";
const od = new OpenDaisugiClient();
await od.connect();
const env = await od.envelopeFor("send email");
const result = await od.verifyPlan(plan, env);
const violations = await od.verifyCompletedStep(step, env);
```

**When to use:** any non-Python agent, or any Python agent that needs
process-boundary isolation.

The same MCP server works for Claude Code and any other MCP client.

## LoRA (GPU box, training script)

The dataset side ships in `opendaisugi.lora.dataset`:

```python
from opendaisugi.lora import emit_jsonl

stats = emit_jsonl(journal, Path("train.jsonl"), format="alpaca")
```

The trainer is a CLI on the GPU box:

```bash
uv add 'opendaisugi[lora]'
python -m opendaisugi.lora.train \
    --jsonl train.jsonl \
    --output adapters/robin \
    --qlora
```

With no `--base-model`, the trainer uses the model `daisugi models use`
recorded, else the catalog default for this hardware:
`ibm-granite/granite-4.1-3b` on a box with 8 GB of RAM or a 6 GB GPU,
`ibm-granite/granite-4.0-1b` on a smaller one. `daisugi models list`
shows the curated models, and `daisugi models search QUERY` finds others
on the Hugging Face API. Any id, local path or GGUF file works, by name
or through `models use`.

If you train from a Llama base model (`meta-llama/...`), the Llama
license asks you to show "Built with Llama" with the model you share.

Heavy deps are lazy-imported: the trainer module itself is importable on the
development laptop; only `_train` touches `torch`, `peft`, `trl`,
`bitsandbytes`.

**When to use:** distilling a fine-tuned model of one agent's
envelope-generation behavior, so Tier-1 weights (not Tier-1 prompts)
encode the conventions.

## MuJoCo (physical executor + smoke kit)

MuJoCo is an optional extra:

```bash
uv add 'opendaisugi[robotics]'
python examples/integrations/mujoco/smoke.py
```

The smoke kit closes the envelope/executor loop: declared bounds in
the envelope, real `mj_step` rollout, post-rollout asserts that the
qpos stayed inside the declared bounds.

The full executor (`opendaisugi.executor_mujoco.MuJoCoExecutor`)
handles `JointMoveStep`, `CartesianMoveStep` via IK, `GripperStep`,
and `SimulationResetStep`. Torque violations and contact violations
are flagged as return codes from `run()`.

**When to use:** physical agents where stakes include real-world
actuation; development of robotics envelopes before deployment.

## Cross-integration story

All four surfaces call the same verifier. The Hermes adapter in
Python, the OpenClaw client in Node, and any MCP client all hit the
same `verify()` and `verify_completed_step()` functions. No parallel
implementation, no drift. The LoRA trainer consumes a journal
produced by that same verifier. The MuJoCo executor sits behind the
same `Envelope` model as the rest.

One verifier, four consumers. Keep it that way.
