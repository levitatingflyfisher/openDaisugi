# ADR-0036: Record every model call at the door, and let one improver tend them all

- **Status:** Accepted
- **Date:** 2026-11-21
- **Built so far:** point 1, the record (`daisugi allotment door`, `daisugi calls`). Point 2(b):
  `daisugi improve calls` finds the steps that repeat, replays them and held-out variants on the
  next smaller rung of `improve.ladder`, scores them by the step's own check (point 3), and
  writes a proposal only with `--propose` and `self_improve` on. Points 2(a) and 2(c):
  `daisugi improve calls --kind script` (or `--kind all` below the smallest rung) asks any
  configured HTTP-wire builder profile (`improve.builder` or the top ladder rung) to synthesize
  a pure-stdlib Python `solve(params)` script, either parameterized (`parameterized-script`,
  with an irreversible lexical embedding lookup key, JSON Schema Draft-07 parameter bounds, and
  regex/JSONPath extraction with optional small-model fallback) or plain (`plain-script`, zero
  model extraction). Before proposing, the script is checked by a fail-closed AST purity gate
  and verified inside an offline bubblewrap + isolated Python (`-I -S -E`) sandbox against both
  the 10 stored calls and the 10 held-out mutated variants at a 100% pass bar. Each variant's
  expected answer is the group's own model's answer to it (2 Dec 2026): the stored answer with
  its tokens swapped rejected every step that computes and could pass a script that copies by
  chance.
  `daisugi improve apply` (with `self_improve` on) verifies the script's SHA-256 and purity and
  turns any passed proposal into a rule that every door follows. For 2(a) and 2(c) script rules,
  the door runs the verified script locally on CPU with zero GPU lease and zero token cost,
  synthesizing wire-matching JSON, SSE, or NDJSON answers across all six model routes. Point 4:
  the door sends the first applied call and every 20th to the original model in the background.
  A low-similarity lookup miss on a 2(a) rule passes through to the original model without
  counting a miss. Any matched-call script or small-model error falls back once to the original
  model and counts as a miss. A rule whose misses in its last 10 checks pass the bar is demoted.
  Built and tested with fake upstreams and offline sandboxes. See
  [improve.md](../how-to/improve.md).

## Context

Some daisugi jobs keep asking a large model the same kind of question.
- **Pando's summary step:** about 1,758 waiting nodes, roughly 90 s each on a local model.
- **Steps of other jobs.**
- **The router's routes.**

**What exists, and where it falls short:**
- **`job improve`** (internal/job/improve.go) promotes an llm step to a script only when its stored runs never gave two outputs for one input. A script it writes must reproduce every stored output exactly before the swap. Pando's lines never repeat exactly (the times and ids differ), so promotion never fires on them.
- **ADR-0008** makes agent plans parameterized: it finds a pathway's parameters by diffing a cluster's traces. It does that for plans, not for llm steps.
- **The allotment door** on 127.0.0.1:11435 reads each local model call's request so that it can claim the card. It keeps no answer, and paid calls never pass through it.

**Prior art:** NVIDIA's CPU-ARC (Belcak, Heinrich, Muralidharan, Diao, Molchanov, *CPU-ARC: Agentic Reasoning Caching for on-CPU Reasoning Reuse*, arXiv 2611.09891, 6 Nov 2026) does what this ADR wants, on maths and science problems. How it works:
- A builder model, Claude Opus 4.5 in the paper, turns one reasoning trace into a small network of Python functions. It names the inputs that change as parameters, each with a valid range.
- The entry points are found by embedding similarity.
- At run time, a small target model only extracts the parameter values. The paper uses a fine-tuned Llama 3.2 1B; Claude Haiku 4.5 also worked. CPU code then does the rest.
- A query below the similarity threshold is a miss and goes back to the source model.

**What the paper reports:**
- the cache is as accurate as the source model on 7 of 8 benchmarks;
- it passes 91–98% of rephrased or renumbered variants;
- each call is 16–291× cheaper;
- building it costs 12–84× one source call.

## Decision

Record every model call at one door, and let one improver tend the record for every caller. Today's exact-match promotion becomes a parameterized one.

1. **The record.** The door records each call to an append-only JSONL in the data home, never in a repo and never printed:
   - the caller;
   - the prompt template's hash;
   - the input;
   - the assembled output (stream chunks joined);
   - the model, the seconds and the stop reason.

   It never records a key or an auth header. The same door stands in front of a remote OpenAI-compatible upstream (a Bifrost-style key), so paid calls are recorded too. A caller that bypasses every door is listed as a gap: `claude -p` is the main one.
2. **The improver** tends the record per caller and template, behind `self_improve`. It proposes a replacement in one of three forms, and each must pass verification before use:
   - **(a) a parameterized script:** the CPU-ARC method, and ADR-0008's diff, applied to llm steps. A large model writes the script, with the changing parts as parameters;
   - **(b) the same step on a smaller model;**
   - **(c) a plain script:** where the outputs are deterministic, as today.
3. **Verification before use.** A proposal must reproduce the stored calls that fall in its scope, judged by the step's own check: exact match for structured output, and for prose such as a summary line, the ids and dates kept plus content overlap. It must also pass a held-out set of rephrased and renumbered variants of those inputs, each labelled by the step's own model, as CPU-ARC labels its variants. A proposal that fails is never applied.
4. **Running a proposal.** For (a), a small local model only extracts the parameters and code does the rest. A miss (low similarity, an extraction that fails its schema, or the script refusing the input) goes to the original model, and the call is recorded as a miss.

## Consequences

**What it buys:**
- One record and one improver serve every caller: jobs, Pando, the router, and coworkers' Bifrost calls.
- Promotion works on near-repeats, not only exact ones.

**What it costs:**
- **Storage:** the record holds chat-derived text in the data home, so it has to be kept private, rotated and pruned.
- **Build cost:** each promotion costs large-model calls. CPU-ARC measured 12–84× a single source call, so it pays off only on steps that repeat often enough; the improver needs a reuse threshold.
- **Model-judged checks:** verification by a step's own check is weaker for prose than for structured output. CPU-ARC also leans on model judges.
- **A blind spot:** callers that bypass the door stay invisible until they're routed through it.

**Compared with CPU-ARC, honestly:**
- **Ours, not in the paper:**
  - a single door that records every call on the box, local and paid, so the improver needs no per-task setup;
  - an envelope and warden around every promoted script;
  - a verified job DAG (script, llm and human steps) with stored runs and revisions;
  - demotion back to the model on a miss;
  - the `self_improve` switch, so nothing changes without the owner.
- **Built here from the paper's method:**
  - a provider-agnostic builder that turns stored examples into a pure-stdlib parameterized or plain Python script;
  - entry-point search by irreversible lexical embedding (or `/v1/embeddings`) over cached scripts;
  - regex and JSONPath extraction first, with any configured small HTTP-wire model as fallback extractor;
  - strict offline verification against both stored calls and masked, mutated held-out variants at a 100% pass bar.
- **Not built yet:**
  - real numbers on public benchmarks;
  - merging two similar cached scripts into one.
- **The paper's own limits:** it tests maths and science, not workloads like ours. It doesn't merge similar functions into one. Compiling freezes the cache.

We take its method for (a), and its variant test for verification.

## Alternatives considered

- **A learner only for Pando's summaries.** Rejected: the owner's ruling is that the generic improver does this for every caller, not one feature.
- **Fine-tuning a small model on the recorded pairs.** Out of scope for now. CPU-ARC fine-tunes only the extractor, not the reasoner.
- **Recording inside each caller instead of at the door.** Rejected: every caller would need its own hook, and the callers that were missed would be silent. One door keeps one view and makes the gap explicit.
