# openDaisugi: White Paper

*Runtime assurance for the outputs of unverifiable models: separating what is
allowed from what is decided.*

**Status:** conceptual/strategic overview, refreshed December 2026. For the
invariants see [VISION.md](../VISION.md); for the mechanics,
[architecture/OVERVIEW.md](architecture/OVERVIEW.md); for the formal semantics, the
[yellow paper](spec/yellow-paper.md); for our terms in other fields' words,
[correspondence.md](correspondence.md). This document is honest about the line between
what is built and what is aspirational (§7). §9 gives the direction (dialects) and §10
the related work.

---

## Abstract

Capable AI systems (LLM agents, robot foundation models) are *unverifiable* in the
formal sense: stochastic, opaque, with undefined behavior outside their training
distribution. Formal systems are *verifiable* but limited. This is the verification
gap. openDaisugi is a runtime-assurance layer that bridges it not by verifying the
model, but by having the model **generate a verifiable specification** (a safety
*envelope*) and then checking proposed actions against that envelope, with an SMT
solver, before anything executes. The generated spec is checkable even though the
generation process is not. The architecture is Runtime Assurance (RTA) from
aerospace control; the novelty is applying it to LLM agents and robot policies,
which today deploy with no such layer.

## 1. The problem

Every agent framework treats a model's output as trustworthy-enough to act on. It
is not. An LLM agent that decides to `rm -rf` the wrong directory just does it. A
vision-language-action (VLA) model that grips at the wrong angle just does it. There
is no warden between "the model decided X" and "X happens to the world." The two
honest options have each been unsatisfying:

- **Verify the model.** Intractable. You cannot prove properties of a 100B-parameter
  black box, and its most useful behavior is precisely the un-prespecified kind.
- **Constrain the model so tightly it can't surprise you.** Then you didn't need a
  model. This is the tension at the heart of every "DSL for agents": the more you can
  pre-specify, the less you need the agent.

## 2. The idea

**Separate what is _allowed_ from what is _decided._**

- *Decided* comes from the black box. Keep it a black box. Let it be as capable as it is.
- *Allowed* comes from a space of verifiable calculations: a specification.

The load-bearing move: **the black box generates the specification, and a
deterministic layer enforces it.** An LLM can't be verified, but a *safety envelope
an LLM writes* can be. So can the claim that a proposed plan stays inside it.
We shift the burden of trust off the model and onto a checkable artifact.

This resolves the DSL tension. The specification isn't pre-written by a human
anticipating every case (impossible) nor is it the model's raw output (untrusted).
It's model-generated *and* independently checkable, with a human-set ceiling it can
only tighten.

The unit of proof is small on purpose. Deciding whether every program written in some
language stays inside a policy is undecidable, by Rice's theorem: any non-trivial
property of what a program does has no general decision procedure. The warden does not
try. It asks one question about one plan and one envelope: does this plan stay inside
this envelope? That question is decidable for the fragments of the kernel we use, and Z3
usually answers it in milliseconds. Where it cannot, it says unknown and the warden
denies (§9). The schema is fixed, so the set of things an envelope can say
is fixed. The content is new for each task. We do not define a general language for models
to write programs in.

The boundary also carries a cost story, and it is worth stating precisely because it
is easy to get backwards. The envelope is not itself a token-saving trick. It is the
**trust substrate** that makes token-saving *safe*: once an action is proven
in-bounds, you can compile a batch you would never run unverified, route to a smaller
model you would not otherwise trust, and compact context that no longer needs to hold
the policy. So openDaisugi is a verifiable-execution substrate plus a small family of
cost *levers* it underwrites. Five blind
architects reached this framing independently in a [convergence experiment](exploration/2026-08-blind-design-gauntlet/)
and it is recorded as [ADR-0011](adr/0011-verifiable-execution-substrate.md). All three
levers are now built to the mechanism line: the deed ledger (v0.41), within-instance
batch compilation with a net-token meter (v0.42), and the rationale store (v0.43)
([roadmap.md](roadmap.md), Stages 8 to 10). Their savings at scale are not yet
measured (§7).

## 3. The lineage: Runtime Assurance

This is not a new architecture. It is a 30-year-old one from a new angle. Runtime
Assurance (RTA) is the discipline of deploying an unverified advanced system safely
by monitoring and constraining it at runtime. Four established patterns:

1. **Simplex** (Sha, 2001, building on early work from 1996): an advanced (unverified) controller plus a
   conservative (verified) baseline, with a decision module that switches to the
   baseline when a safety boundary is approached.
2. **NN-tuned classical control**: a neural net adjusts a PID/MPC's parameters; the
   system inherits the classical controller's guarantees within bounds.
3. **Verified envelope**: define the permitted action space and reject anything
   outside it. Verify *actions* rather than perception.
4. **Compiled policy / live DSL**: high-level reasoning generates a constraint spec
   dynamically; a simpler system executes within it. The generated constraints are
   verifiable even though generation isn't.

RTA is deployed in F-16 collision avoidance, spacecraft, and autonomous vehicles.
Few published LLM-agent systems name the Simplex lineage. Robotics work such as
RoboGuard is the closest, and solver-checked agent policies such as Progent and ActGov
are near neighbours (§10). We found no system that applies one RTA warden to both
software agents and robot foundation models. "Not found" is not "does not exist". That
gap is the opportunity. openDaisugi maps each pattern onto AI action: the compiled pathway is
the advanced controller, full-model reasoning is the baseline, the supervisor is the
decision module, and the envelope is the verified action space.

## 4. The architecture

One pipeline carries the whole system:

```
task ─▶ generate envelope ─┐
                           ▼
        plan ─▶ verify(plan ⊆ envelope) ─▶ supervise each step ─▶ journal ─▶ distill
                    │ fail → reject           │ receipts, integrity        │
                    └ (fail closed)           └ per-step re-check          └ reusable pathway
```

- **Envelope**: a `Permission` spec (allowed file/network/shell/MCP/robot
  capabilities) + invariants + postconditions + stakes. A checkable artifact.
- **Verify**: a staged check (permissions → skill-subsumption → Z3 → predicate
  algebra → DAG). The proofs are SMT (Z3), not string matching; an unprovable or
  unknown result is treated as a *violation*. Delegation safety is the same proof
  applied to two envelopes: `envelope_subsumes(caller, contract)`.
- **Supervise**: execute step-by-step; re-verify each step; write a tamper-evident
  receipt; check run-end integrity so a silently-skipped step is detectable.
- **Journal → distill**: successful runs become traces; repeated traces distill
  into signed, reusable *pathways* (a plan template + the envelope that provably
  covers it), so recurring work skips the expensive model. The same
  verification stack supervises it.

The pipeline above checks a declared plan. Most agents today declare no plan; they
emit tool calls one at a time inside a host harness. For them, the **warden**
([ADR-0007](adr/0007-call-time-gate.md), `src/opendaisugi/warden.py`) checks each call
against a registered envelope before it runs, and answers allow, deny or ask. It runs
in audit mode by default: it logs what it would deny and allows. The yellow paper §8
states what a per-call check can and cannot promise.

Two cost parts sit beside the spine:

- **Daisugi Router** ([ADR-0012](adr/0012-gateway-reuse-and-answer-store.md),
  [ADR-0015](adr/0015-cache-aware-sticky-routing.md), `src/opendaisugi/router.py`) is
  a `base_url` proxy. It routes whole turns to a model tier, meters each turn, and
  offers reuse of stored answers and pathways. It can hand the model choice to NVIDIA
  NeMo Switchyard and stay the meter ([how-to](how-to/routing-mode-switchyard.md)). The
  honest ceiling for routing is about 3× on a blended day rather than 100×
  ([how-to](how-to/router.md)).
- **Gardener Script Compiler** compiles repeated traces into Tier 0 pathways (plain
  scripts, separate from reinforcement learning or neural distillation) that run with no
  model call. A reused pathway is re-verified against the **caller's** envelope, never
  its own (yellow paper §5). A router that learns from verified results is designed, not
  built (design-router.md (archived plan)).

### 4.1 The JIT analogy

A just-in-time compiler interprets first, profiles, and compiles the hot paths.
openDaisugi does the same with agent work:

| JIT part | openDaisugi part | State |
|---|---|---|
| Interpreter (slow, general, always works) | the frontier model, reasoning from scratch | rented |
| Profiler | the journal: every action, verdict and token | Built (`journal.py`) |
| Tiered compilation | the routing ladder: pathway (0 tokens), local model, warm cache, cheap model, frontier | Built in part (`routing.py`, the router); the learned router is Designed |
| Profile-guided optimizer | Gardener Script Compiler, which turns repeated traces into plain scripts | Built (`distiller.py`, `gardener/`) |
| Type checker | Z3 and the envelope, before anything runs | Built (`verify.py`) |
| Deoptimization | fail closed: a failed proof falls back to the frontier or to a human | Built as re-verification plus deny or ask; no explicit pathway guards yet ([correspondence.md](correspondence.md), Part C, gap 8) |
| The runtime's sandbox | Warden Verifier | Built (`warden.py`) |
| Debugger and console | Coppice Console (and Canopy visual workspace) | Built (`harness/coppice/`) |

The pitch in one breath: *the first time, a frontier model does the work and a formal
proof checks every action before it runs. The tenth time, it runs as a verified script
for free.* The second sentence describes a mechanism while real-world savings remain to
be measured (roadmap Stage 4; §7).

### 4.2 The same idea under older names

The JIT compiler is the picture we use. The idea that work done once by a general,
slow method can be kept as a fast, special one is older than that picture, and several
fields have their own exact term for it:

| Field | Term | What it means there | The part of openDaisugi it resembles |
|---|---|---|---|
| Programming languages | Partial evaluation (Futamura, 1971; Jones, Gomard and Sestoft, 1993) | A general program is specialized to the inputs that are already known, which leaves a smaller, faster residual program | A pathway is what is left of a task once its fixed parts are settled, with slots for the parts that vary |
| Cognitive architectures | Chunking in Soar (Laird, Rosenbloom and Newell, 1986) | When problem solving in a subgoal reaches a result, a rule is stored that gives that result directly the next time | The garden distils a group of like runs into a pathway that is served without planning again |
| Cognitive architectures | Production compilation in ACT-R (Taatgen and Lee, 2003) | Two rules that fire one after the other are merged into one rule, with the fact they looked up built in | Steps that always follow each other become one stored step sequence |
| AI planning | Macro-operators (Fikes, Hart and Nilsson, 1972; Korf, 1985) | A sequence of operators that solved a problem is stored and reused as a single operator | A pathway is a stored sequence of steps reused as one unit |
| Program synthesis | Library learning in DreamCoder (Ellis and others, 2021) | Solved programs are refactored to find the parts they share, and those parts join a library | Dialect words that a model grows from the journal, which are designed and not built |

One thing is not in those older systems and is the point of this one: every reuse is
checked again. A pathway served from the store is verified against the caller's own
envelope before it runs, so a stored shortcut can never carry more permission than the
task in hand allows. The table compares ideas. It claims none of those systems' measured
results for openDaisugi.

Two looser comparisons help some readers. Distilling a group of traces has a family likeness
to RANSAC: a candidate is built from part of the data, the older 60% of the traces, and scored
on the newest 40%, which it has not seen. The likeness is partial. The split is by date, the fit
runs once with no random resampling, and a low score earns one attempt to improve the envelope.
A candidate is dropped only when its template fails to verify against its envelope. The pathway
store is searched the way a vector store is: a new task is embedded, and the closest stored
pathway above a threshold comes back. What comes back is a plan and an envelope, and it is
checked before it runs.

## 5. Three-Layer Architecture and Willow Multiplayer

openDaisugi splits into three cleanly decoupled layers ([ADR-0020](adr/0020-layer-floor-loop.md)). Every agent setup needs the same core pieces: memory, script compilation, safety checks, model routing, a harness, and multiplayer rooms. Because each layer speaks plain local files and standard hooks, teams can adopt one slot or run the whole stack together.

1. **Core substrate (`daisugi`):** **Warden Verifier** (Z3 runtime assurance and envelope checking), **Pando R2 Memory** (append-only verbatim logs folded into a reversible binary summary tree), **Gardener Script Compiler** (trace-to-script pathway compiler, separate from reinforcement learning or neural distillation), and **Daisugi Router** (cache-aware model routing). It imports nothing above it and plugs directly into Claude Code, Codex, pi, and OpenCode through hooks, extensions, and MCP.
2. **Supervision and shared workspace (`Coppice Console` & `Canopy`):** **Coppice Console** is a clean Go supervision daemon for terminal, browser, and phone panes that reads every pane state from Warden Verifier first. **Canopy** adds a visual village and grid workspace where teammates and agents inspect repositories, Pando R2 Memory trees, and live rooms side by side.
3. **Native stateless loop (`Sprig Harness`):** **Sprig Harness** is our active, first-class stateless CLI and API loop (`--wire gemini|anthropic|openai|claude-code|agy|opencode`, `--route auto|gemini|agy|claude|opencode|local`, plus offline `--dry-run`) built directly over Warden Verifier and Pando R2 Memory. It sits on top of the exact same boundary any third-party harness uses, so teams can mix Sprig Harness turns with Claude Code, Codex, pi, or OpenCode without lock-in.

- **Beside external harnesses (Claude Code, Codex, OpenClaw, Hermes, Gas Town):** They own their interactive loop and skills while daisugi supplies checkable envelopes, proved delegation, fail-closed checks, and Pando R2 Memory. Policy engines such as AWS AgentCore on Cedar target a similar safety boundary (§10).
- **Beside prompt caching:** Caching cuts the price of repeated context prefixes while Gardener Script Compiler removes repeated reasoning calls altogether by compiling proven traces into plain scripts. Both stack cleanly.

### 5.1 First-Class Willow Multiplayer (Humans and Bots in One Shared Memory Tree)

Single-cursor chat threads break down when five coworkers and ten agents work in the same project. Concurrent replies fight over one lock, stateless turns pay quadratic replay costs, and rolling truncation erases exact hashes and error traces.

**Willow Multiplayer** makes multi-human, multi-bot rooms a first-class option across Sprig Harness, Coppice Console, and Canopy by lifting stateless Pando R2 Memory onto a three-layer CRDT and capability protocol with zero central lock server:

- **Kleppmann Hash-Graph Event DAG:** Every human message, bot reply, and tool call is addressed by `SHA-256` with minimal direct parent hashes and `before(u)` validity checks, guaranteeing Strong Eventual Consistency across arbitrary partitions and Byzantine peers.
- **Monotonic Summary G-Set & Bounded 32 KiB Views:** Concurrent Pando R2 Memory summaries merge by set union (`S1 U S2`) with zero raw leaves lost. Every stateless turn opens from a bounded **32 KiB** shared room view (`view.json`), building on Pando R2 Memory's measured **497.8x** dogfood compression (**37,952** verbatim messages across **52.69 MiB** raw JSONL down to **110.98 KiB**).
- **Willow Namespaces, Keyhive E2EE, and 2-Phase Causal Bot Leases:** Ephemeral presence and leases live under Willow hierarchical paths with prefix pruning and Meadowcap scoped capabilities, encrypted in causal chunks via Keyhive/BeeKEM for untrusted relay sync. When a human posts a prompt to a room with 10 listening bots, eligible bots run a 2-phase causal lease claim so exactly **1** elected responder calls the LLM, preventing **90%** of redundant stampede calls.

Verified simulation results across **5 humans and 10 bots (15 replicas)**: 3-way network partitions converge to **1** identical state digest across all 15 replicas, randomized out-of-order and duplicate replay achieves **50/50 (100%)** bitwise-identical convergence, and 10-bot concurrent prompt races cut LLM calls from 10 to 1 (**90.0%** saved).

## 6. Two domains, one core

The same domain-agnostic core (envelope, verify, supervisor, journal, distiller)
serves two applications of very different magnitude:

- **LLM agents (real but incremental).** Makes something that exists cheaper and
  safer. Genuine value; not, on its own, a novel contribution.
- **Robot foundation models (novel).** We found no Simplex-style RTA warden for
  VLA models; RoboGuard, the nearest, repairs LLM plans against temporal-logic
  rules (§10). π0 and its kin output motor commands from pixels with no quality
  warden, no fallback controller, no safety envelope. The same architecture applies. The VLA
  proposes a trajectory, a constraint layer checks joint/velocity/force/collision
  bounds and deconflicts a swarm's airspace, a conservative baseline takes over when
  the envelope is violated. It is straightforward to describe, maps directly onto
  published aerospace patterns, and we found no build of it for robot foundation models.

## 7. What is built, and what is not

A white paper that overclaims is marketing. Honestly, as of December 2026:

**Built and tested.**

- The spine: envelope → verify → supervise → journal → distill. Z3-backed checks
  cover shell, file, network, MCP and robot capabilities. Delegation subsumption,
  inheritance tightening, the supervisor with receipts and run integrity, pathway
  distillation with signing, the forward orchestrator, `daisugi weave` plan trees,
  and swarm airspace deconfliction (analytic geometry, plan level). It runs as a
  library, as an MCP server, or from the CLI, with no API key.
- The call-time warden ([ADR-0007](adr/0007-call-time-gate.md)), audit mode by
  default on `daisugi install` (enforce mode by default in `sprig` and `sprig-mcp`),
  with ask tiers and a resident process (`daisugi warden serve`).
- Security campaigns keep closing fail-opens. SEC-3 session binding (a hook payload's
  session id never selects an envelope), SEC-4 edited-call re-checks, hard-deny rules,
  subsumption checks on stakes, custom step types, and budgets (Z3 timeout denies in
  every mode), and one-pass definition substitution all landed in Python, Go, and Rust
  with 0 disagreements on committed warden and resident `sec3` cases.
- **Ranking (`daisugi rank`) and the delegation tree (`daisugi tree`).** Ranking of
  N attempts (Bradley-Terry fit, elimination, review queue, judge trust) and the
  delegation tree (`edge_ok` proof on every parent-to-child edge, deadlines, tree
  ledger, `tree run` branching, mixed-provider agent profiles, and coppice tree view)
  are built and parity-tested in Python, Go, and Rust (181 rank cases, 252 tree cases,
  0 disagreements; see [feature-status.md](feature-status.md)).
- **Unified `dagcompile` (ADR-0039) and direct Gemini Sprig.** The 5-tier JIT + CPU-ARC
  self-compiling DAG engine (`src/opendaisugi/dagcompile.py`, `clients/go/internal/dagcompile/`)
  and Go `sprig --wire gemini` (`gemini-4-neon`, multimodal `--attach-b64`, lazy
  `--skill-dir`, deterministic `--hooks-config`, wire-aware `1M` context ceiling,
  offline `--dry-run`) are built and tested.
- The router: whole-turn routing by rules or by NeMo Switchyard, a per-turn meter,
  and reuse of answers and pathways (ADR-0012, ADR-0015).
- The three cost levers of ADR-0011, to the mechanism line: the deed ledger (v0.41),
  batch compilation with a net-token meter (v0.42), and the rationale store with
  constraint promotion (v0.43). The within-instance meter already reports the honest
  finding: the win is the proven blast radius, not tokens ([roadmap.md](roadmap.md)).
- **Three implementations.** Python is the oracle. Go and Rust each ship a
  standalone `daisugi` binary that never calls Python at run time. Both link a real
  Z3 (5.1.0, built from pinned source, linked statically) and parse shell with the
  same tree-sitter-bash grammar as the oracle ([clients/go/README.md](../clients/go/README.md),
  [clients/rust/README.md](../clients/rust/README.md)). The binaries are compared with
  the oracle on committed golden cases: **4,443** golden warden cases (Go agrees on all of
  them; the frozen Rust warden allows 184 that the oracle denies, so it should not guard
  an agent), plus 609 CLI, 243 router, 228 garden, 161 pathway CLI, 181 rank, and
  252 tree cases (manifests in `clients/fixtures/`), alongside a local verifier corpus
  of 11,450 cases that is never published because it holds real paths. Where a port
  differs from the oracle or a frozen Rust port (`clients/rust`, `harness/sprig-rs`)
  lags post-freeze Go additions, the ruling is recorded in
  [clients/ADJUDICATIONS.md](../clients/ADJUDICATIONS.md).
- **Install.** One script (`scripts/install.sh`) builds and installs `daisugi`,
  Coppice Console (`coppice`) and Sprig Harness (`sprig`). A floor then takes two commands: `daisugi install`, then
  `coppice` (or `coppice web` for a browser or a phone).

These case counts come from synthetic cases. They show that the three
implementations agree and that the checks are correct on those cases. They do not
show that Warden Verifier is useful on real work: its false-deny rate, Daisugi Router's savings
on real traffic, and Coppice Console across many projects are the next measurements (the
"dogfood week" in the strategy notes (archived plan)).

**Designed (unbuilt or partial).** A router that learns from verified results
(parts 1 to 3; design-router.md (archived plan)). Grafts beyond shape (c) deny-and-redirect:
install-time proof, shapes (a) and (b), and automatic promotion (design-grafts.md (archived plan)).
Mined population dialects beyond the built Stage 0 system dialect (§9).
Advanced `weave` extensions remain Proposed
([ADR-0022](adr/0022-weave-runner-for-verified-plan-trees.md)), while core `daisugi weave`
and Sprig Harness are built and active.

**Aspirational.** The *empirical* claim (what fraction of real usage is compilable,
and how much compilation actually saves) has never been measured, though the
machinery to measure it exists (roadmap Stage 4). Robotics is **sim-only and plan-level** (no 100Hz CBF-QP, no hardware, no π0
in the loop). That needs a collaborator with an arm. Papers, defense/SBIR revenue, and
a pathway marketplace are optionality with nothing built toward them.

The honest boundary matters: swarm deconfliction uses analytic geometry rather than a
flight-safety certificate (waypoint-in-box ≠ path-in-box; set margins accordingly).
The verification is *sound for what it checks*; it verifies **actions rather than
understanding**. An envelope can prove the arm stayed under 5N, never that the model
understood the task. That gap is bounded while remaining open.

## 8. Why it's worth doing

Because the alternative (deploying capable, unverifiable models with no warden between
decision and effect) is what everyone does now, and it doesn't scale to physical
stakes or to agents with real permissions. The contribution is the architecture that
lets a capable black box operate under a formal safety bound *that the black box itself
helped write*, and the demonstration that this same architecture spans LLM agents and
robot policies, which are the same problem wearing different clothes.

There is a second reason, less obvious yet real: the architecture appears to be the
*convergent* one. Five independent architects, each given a neutral statement of the
problem and told nothing about openDaisugi, rebuilt its spine: enforcement outside
the context window, fail-closed pre-execution checking, a human floor a model may only
tighten. Two of the pieces they reinvented were never hinted at in their brief
(the monotone-narrowing subsumption law and within-instance compilation). Convergence
that was not planted is the cheapest strong evidence a design is right. The
[record](exploration/2026-08-blind-design-gauntlet/) is public, adversarial critiques
and sober scores included.

## 9. Direction: one kernel, many dialects

*Status: Designed (design-dialects.md (archived plan)),
not built, except the definitions it grows from.*

RTA pattern 4 (§3) was the early dream: a model writes a small language for one
situation, and a simple checked system runs inside it. The envelope and the predicate
algebra are that language, and Z3 is the checker under it. But the language is fixed:
one grammar for a coding task and for a drone. The direction is to let models write
the **vocabulary** for a domain, while the grammar and the proofs stay fixed.

- **One kernel.** The `Permission` record and the predicate algebra stay small and
  fixed. The guarantees live there.
- **Many dialects.** A dialect is a list of named words, each defined only in kernel
  terms: `read_only_inspection` or `must_not_modify(target)` for a software team;
  `within_geofence(zone)` or `keep_separation(d)` for a swarm, once the kernel can say
  them. The checker never trusts a word. It **unfolds** each word to its kernel
  definition and checks the kernel term with the same code as today.
- **A definitional extension.** Because every word is an abbreviation that can be
  eliminated, a dialect proves nothing new about the kernel. Every soundness property
  of the verifier carries over unchanged. Only the unfolding function joins the
  trusted code (yellow paper §2.4).
- **Learned from the journal.** No person writes a dialect (owner ruling: the bots
  write the policy). The garden mines the journal for repeated sub-policies, a model
  names them, and Z3 proves two words equal so the vocabulary does not grow
  duplicates. This is library learning (§10) applied to the policy that governs
  actions. A word is promoted only when it is reused on held-out envelopes, the bar
  the library-learning sceptics set.
- **Checked names.** A name carries no meaning for the checker, but a misleading
  name misleads the human who reads a deny. A second model sees only the name and
  writes the claims it implies; Z3 proves each claim from the definition or returns a
  counterexample.
- **Dialects meet at the kernel.** Two dialects unfold to the same kernel, so their
  words can be compared by the relations that exist today: equivalence, subsumption
  and disjointness.

The honest limits:

- **The kernel is not decidable as a whole.** Set and glob membership over finite
  allowlists and linear arithmetic are decidable. String constraints with regular
  expressions and lengths are decidable only in restricted fragments, and our
  encoding is not shown to lie in one. Z3 can answer "unknown" on legal input, and
  unknown means deny. Unfolding adds no theory, so a question in a dialect is exactly as
  hard as the same question in the kernel.
- **Robot words need kernel work first.** Today the kernel has one bounding box per
  envelope, no force field on gripper steps, and no cross-agent predicate. Nonlinear
  dynamics may make Z3 answer unknown, and the warden then denies.
- **Shell writes are not visible to predicates.** `must_not_modify` can cover
  `file_write` steps only, until each shell step's decomposed write paths become a
  field the algebra can read.

**Evidence so far (in-sample, small).** A greedy pass over 294 real envelopes from
the owner's journal cut their permission sets from 2,769 atoms to 2,284, word
definitions included: 17.5% with 15 words that read like a dialect (read-only
inspection, build and test, code forges, config files). A second count found that
the models already write a dialect with no definitions: 0 of 322 invariants in those
envelopes carry a checkable expression, and `file_unchanged` alone appears 75 times.
Today such an invariant is not enforced at low or medium stakes: with no expression
and no handler, it is documentation, and strict mode (on by default only at high and
physical stakes) is what would refuse it. So the first payoff of dialects is not
compression. It is to give the invariants the
models already write one kernel definition, so they are enforced.

## 10. Related work

This section draws on two surveys made on 2026-09-26:
[research/prior-art-2026-09-26.md](research/prior-art-2026-09-26.md) and
[correspondence.md](correspondence.md), plus the router and grafts notes named below.
Most rows rest on abstracts; a claim here is no deeper than the survey that read it.
Where the survey marked a source "search listing", so does this section. For each
neighbour we say what we borrow and what differs.

### 10.1 Runtime assurance and shields

- **Simplex** (Sha, *Using Simplicity to Control Complexity*, IEEE Software
  2001; early work 1996, [slides](https://engineering.purdue.edu/dcsl/reading/2007/foob-using_simplicity_to_control_complexity.pdf);
  [Black-Box Simplex](https://arxiv.org/abs/2102.12981)). We borrow the split: an
  untrusted, capable controller beside a simple, trusted check. What differs: Simplex
  keeps the plant where a safe controller can recover it over time. Our warden only
  prevents single actions and makes no recoverable-state promise (yellow paper §8.6).
- **ASTM F3269** ([store page](https://store.astm.org/f3269-21.html), search listing),
  the aviation RTA standard. We borrow the frame of bounding a function that cannot be
  certified by design. We have no certification claim.
- **Shields** (Alshiekh et al. 2017, [arXiv 1708.08611](https://arxiv.org/abs/1708.08611)).
  A shield enforces a temporal-logic specification on a learning agent, by listing safe
  actions first or by correcting an unsafe one. Our warden is a blocking shield, and a
  graft (designed) would be a correcting one. Our specification checks one step at a
  time.
- **RoboGuard** ([arXiv 2503.07885](https://arxiv.org/abs/2503.07885)) grounds fixed
  safety rules into temporal logic for the current scene and repairs unsafe plans by
  control synthesis; unsafe plan execution fell from over 92% to below 3%. It is the
  closest robotics neighbour. We borrow the idea of grounding rules per scene. What
  differs: one warden for software agents and robots, and model-written envelopes.
  Reachability checks of LLM commands ([arXiv 2503.03911](https://arxiv.org/abs/2503.03911))
  compute reachable sets; our swarm check uses static boxes rather than reachability.

### 10.2 Reference monitors and capabilities

- **Reference monitor** ([Wikipedia](https://en.wikipedia.org/wiki/Reference_monitor))
  and **execution monitors** (Schneider 2000,
  [PDF](https://www.cs.cornell.edu/fbs/publications/EnfSecPols.pdf)). The warden is a
  reference monitor, and Schneider's result tells us exactly what it can enforce:
  safety properties (yellow paper §8.1). "Always invoked" holds only while the host
  fires the hook (yellow paper §8.5).
- **Fail-safe defaults** (Saltzer and Schroeder,
  [text](https://www.cs.virginia.edu/~evans/cs551/saltzer/)). "Fail closed" is this
  principle: base access on explicit permission rather than exclusion.
- **Capabilities and attenuation** (Macaroons,
  [Google Research](https://research.google/pubs/macaroons-cookies-with-contextual-caveats-for-decentralized-authorization-in-the-cloud/);
  [UCAN spec](https://github.com/ucan-wg/spec)). Each delegation must restate or
  narrow its authority. We borrow the rule for skills and for a tree of agents. What
  differs: containment is proved by Z3 over envelope languages (globs, shell heads,
  predicates, robot bounds), not checked by string match on a token list.

### 10.3 Skill libraries

- **Voyager** ([arXiv 2305.16291](https://arxiv.org/abs/2305.16291)) keeps a growing
  library of code skills that compose. **Agent Workflow Memory**
  ([arXiv 2409.07429](https://arxiv.org/abs/2409.07429)) and **Memp**
  ([arXiv 2508.06433](https://arxiv.org/abs/2508.06433)) induce reusable workflows and
  retire stale ones. We borrow online induction and deprecation. What differs: a
  pathway must fit an envelope before reuse, and the warden re-checks every step.
- **Newer learners.** SkillGen ([arXiv 2605.10999](https://arxiv.org/html/2605.10999v1))
  counts repairs against regressions on identical inputs before a skill goes live;
  SkillForge ([arXiv 2608.24747](https://arxiv.org/html/2608.24747)) and SkillOps
  ([arXiv 2605.13716](https://arxiv.org/html/2605.13716v1)) score and maintain skill
  banks. Their "verified" means "it helped the task succeed". We borrow SkillGen's
  paired count as a stronger test for Gardener Script Compiler. What differs: our check verifies
  safety alongside task success.
- **Anthropic Agent Skills**
  ([engineering post](https://www.anthropic.com/engineering/equipping-agents-for-the-real-world-with-agent-skills))
  load a skill by progressive disclosure: name first, body on demand. We borrow that
  for listing dialect words in a prompt. What differs: Warden Verifier decides what a skill
  may do instead of trusting skill metadata. The need is measured: one study found a
  vulnerability in 26.1% of 31,132 marketplace skills
  ([arXiv 2601.10338](https://arxiv.org/abs/2601.10338)).

### 10.4 Library learning

- **DreamCoder** ([arXiv 2006.08381](https://arxiv.org/abs/2006.08381)) and **Stitch**
  ([arXiv 2211.16605](https://arxiv.org/abs/2211.16605)) compress a corpus of programs
  into named abstractions; Stitch is 3 to 4 orders of magnitude faster than DreamCoder's
  compressor. We plan to use the Stitch CLI, offline, for mining words over predicate
  and plan trees. What differs: our terms are policy, and Z3 proves two words equal.
- **LILO** ([arXiv 2310.19791](https://arxiv.org/abs/2310.19791)) has a model write
  names and docstrings for learned abstractions. We borrow that. What differs: we add
  a check of each name against its definition, which LILO does not have.
- **babble** ([arXiv 2212.04596](https://arxiv.org/abs/2212.04596)) learns libraries
  modulo an equational theory with e-graphs. We use Z3 equivalence over the kernel in
  place of a hand-written theory; babble is a later option for mining.
- **The sceptics.** "Library Learning Doesn't" ([arXiv 2410.20274](https://arxiv.org/abs/2410.20274))
  finds function reuse "extremely infrequent"; a LEGO-Prover study
  ([arXiv 2504.03048](https://arxiv.org/abs/2504.03048)) finds gains vanish once compute
  is counted; an EACL 2026 paper ([ACL Anthology](https://aclanthology.org/2026.eacl-long.163/))
  asks for equal budgets and behavioural checks. We adopt their bar: a word must be
  reused on held-out envelopes, with its cost counted, before we claim anything.

### 10.5 Model-written policies checked by a solver

- **Cedar and SymCC** ([arXiv 2403.04651](https://arxiv.org/abs/2403.04651);
  [cedar-policy-symcc](https://github.com/cedar-policy/cedar/tree/main/cedar-policy-symcc)).
  Cedar is designed for a sound and complete SMT encoding; SymCC checks always-allows,
  always-denies, subsumption, equivalence and disjointness with counterexamples, and
  its encoder is verified in Lean. AWS AgentCore uses Cedar for agent tool calls
  (finding 4 of [formal-methods-2026-09-23.md](research/formal-methods-2026-09-23.md)). We
  borrow the lint set and the small, analysable kernel. What differs: per-action
  proofs, model-written envelopes, learned pathways. Cedar is ahead on a verified
  encoder.
- **Progent** ([arXiv 2504.11703](https://arxiv.org/abs/2504.11703)). An LLM writes and
  updates policies; Z3 decides whether an update narrows (automatic) or widens (needs
  approval). We have the same narrowing law (`src/opendaisugi/subsumption.py`) and
  borrow the approval rule for dialect changes. What differs: shell effects, a journal,
  a garden.
- **ActGov** ([arXiv 2609.24446](https://arxiv.org/html/2609.24446v2)). An LLM drafts
  rules from tool specs, benign traces and attack failures; Z3 searches offline for a
  record that satisfies the policy and breaks a safety assertion. Attack success is at
  or below 0.007 on AgentDyn. We borrow learning rules from failures. What differs: its
  named rules are hand-organized over finite values; our words would be mined, named by
  a model, deduplicated by proof, and checked per action.
- **Others.** A solver-aided compliance checker runs Z3 per planned call and returns the
  unsat core as the reason ([arXiv 2603.20449](https://arxiv.org/html/2603.20449v1));
  VeriGuard proves the policy code itself ([arXiv 2510.05156](https://arxiv.org/html/2510.05156));
  Agent-C checks order constraints during decoding ([arXiv 2512.23738](https://arxiv.org/abs/2512.23738));
  C-Trace checks predicates over the event stream ([arXiv 2606.19242](https://arxiv.org/html/2606.19242v1));
  AgentSpec uses Python predicates, no solver ([arXiv 2503.18666](https://arxiv.org/abs/2503.18666));
  CaMeL tracks data flow against prompt injection ([arXiv 2503.18813](https://arxiv.org/abs/2503.18813)).
  We borrow the unsat core as a deny reason (not built). The others cover order,
  history and data flow, which our per-step envelope does not.

### 10.6 Token-saving routers

- **RouteLLM** ([arXiv 2406.18665](https://arxiv.org/abs/2406.18665)) and **FrugalGPT**
  ([arXiv 2305.05176](https://arxiv.org/abs/2305.05176)) route or cascade across model
  tiers. The designed router borrows "cheap first, escalate". What differs: it would
  escalate on external signals (a warden deny, a failed postcondition), never on the
  cheap model's own report.
- **NVIDIA NeMo Switchyard** ([GitHub](https://github.com/NVIDIA-NeMo/Switchyard), read
  at tag v0.3.0) is a trained chooser. We do not compete with it: the router can run
  Switchyard behind it and stay the meter, so each saving is tied to the model that
  served the turn ([how-to](how-to/routing-mode-switchyard.md)).
- **Spotify's shunt** ([post](https://engineering.atspotify.com/2026/9/portal-by-spotify-cut-my-claude-code-token-usage-by-90);
  [code](https://github.com/spotify/portal-ai-plugins/tree/main/plugins/shunt), Apache-2.0)
  blocks large file reads in Claude Code with a hook and redirects the model to a skill
  that asks a cheaper model. It denies and redirects; it does not rewrite the call. Its
  82% to 94% savings are the author's own, count tokens rather than billed cost, and
  report no task success rate ([grafts inputs](research/grafts-inputs-2026-09-26.md)).
  We borrow the pattern for grafts (designed): a rewrite verdict, proved against the
  envelope at install and learned from the journal.

### 10.7 Where neighbours are ahead

- **Envelope lint.** Cedar SymCC lints whole policies and has a Lean-verified encoder.
  We check one predicate at a time for vacuity (`src/opendaisugi/vacuity.py`), and our
  SMT encoders are trusted code, checked only by differential tests across three
  implementations.
- **Temporal properties.** Agent-C, C-Trace and ContrAgent (see
  [formal-methods-2026-09-23.md](research/formal-methods-2026-09-23.md)) check order
  and history.
  Our envelope is per step.
- **Benchmarks.** The neighbours report AgentDojo, AgentDyn and tau2-bench numbers. We
  report none; our numbers come from synthetic cases.
- **Adversarial skills.** We have not tested the warden against a corpus of malicious
  skills.

### 10.8 Where we may be first

We did not find these in the surveys. "Not found" is not "does not exist".

1. Learned, proved dialects for the policy that governs agent actions (§9).
2. Skills that must fit an envelope before reuse, with every step re-checked.
3. One verifier that checks both software agents and robots.
4. Per-action SMT proof across harnesses, with a journal that feeds a distiller.

---

## References

- Sha, L. (2001). *Using Simplicity to Control Complexity.* IEEE Software 18(4). It is the canonical Simplex Architecture paper. Earlier Simplex work from the same group dates to 1996.
- Schierman, J. et al. (2015). *Runtime Assurance for Aerospace Systems* (survey of flight-control assurance patterns).
- Wood, G. *Ethereum Yellow Paper*. It is the formal-specification register this project's [yellow paper](spec/yellow-paper.md) borrows.
- Black, K. et al. (2024). *π0: A Vision-Language-Action Flow Model for General Robot Control.* Physical Intelligence.
- de Moura, L. & Bjørner, N. (2008). *Z3: An Efficient SMT Solver.* It is the solver behind the verification core.
- Diátaxis (Procida, D.): the documentation framework this project's [docs](README.md) follow.
- Schneider, F. B. (2000). *Enforceable Security Policies.* ACM TISSEC 3(1). What an execution monitor can enforce.
- Alshiekh, M. et al. (2017). *Safe Reinforcement Learning via Shielding.* [arXiv 1708.08611](https://arxiv.org/abs/1708.08611).
- Cutler, J. W. et al. (2024). *Cedar: A New Language for Expressive, Fast, Safe, and Analyzable Authorization.* [arXiv 2403.04651](https://arxiv.org/abs/2403.04651).
- Bowers, M. et al. (2023). *Top-Down Synthesis for Library Learning* (Stitch). [arXiv 2211.16605](https://arxiv.org/abs/2211.16605).
- The other works in §10 are cited inline, with the URL each survey read.

*Verify every claim and command against the source tree and test suite before relying on it in production.*
