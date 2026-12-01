---
name: daisugi-kaggle
description: Run frozen-holdout Kaggle-style agent competitions on Sprig + PandoR2 + Willow + Warden hooks with hard DQ checks, blind Candidate A/B/C judging, and defect-driven nudge rounds until >= 9.0/10 with zero DQs (zero external host-CLI lock-in).
---

# daisugi-kaggle

Native openDaisugi Kaggle-style agent competition harness built directly on **Sprig** (`--wire gemini`), **PandoR2** isolated branches, **Willow** shared competition rooms, and **Warden-enforced deterministic hooks**, with zero external host-CLI lock-in.

This skill stays unloaded until a coordinator calls `load_skill("daisugi-kaggle")`, keeping baseline session prompts clean.

## Why Native Warden Hooks Beat Honor-System Competitions

A single agent working on a hard ML, offline voice, UI, or systems problem usually settles for its first plausible patch. A Kaggle competition breaks that ceiling by running 3 to 5 isolated hypotheses against a **cryptographically frozen holdout**, blocking cheating mechanically via **Warden hooks**, filtering through hard **Disqualification (DQ) checks**, and judging anonymized **`Candidate A / B / C`** packets blind until one candidate clears `>= 9.0 / 10.0` with zero DQs.

- **Tamper-Proof Holdout:** `hooks.json` runs `kaggle_hook.py verify-freeze` on every pre-tool call. Any write inside the frozen eval directory (or any hash mismatch against `eval_manifest.json`) triggers fail-closed exit `2` and automatic `DQ`. Pair `hooks.json` with read-only OS permissions (`chmod -R a-w`) and `daisugi fence`; `verify_manifest` acts as the cryptographic tamper-detection backstop.
- **Single-Pane Visibility:** Round results emit the exact `kaggle` object from the frozen v1 Wire Contract (`docs/architecture/GRAND_UNIFICATION_V1.md` §7.3 `/api/v1/swarm`), updating Canopy's `Swarm` leaderboard live on desktop and phone.
- **Trace-to-Pathway Harvest:** Once a winner merges, its verified `sprig` trace feeds `dagcompile` / `TraceRooflineCompiler` to distill repeated wins into `$0` pathways or tiny-model training packs.

## Tooling Layout (Stdlib Only, Zero Dependencies)

- `scripts/kaggle_hook.py`:
  - `freeze`: Hashes every file in `--eval-dir` into an immutable SHA-256 `eval_manifest.json`.
  - `verify-freeze`: Fail-closed pre-tool Warden hook (`exit 0` clean, `exit 2` tampered or write targeting `--eval-dir`).
  - `dq-check`: Deterministic Disqualification check (`exit 0` PASS, `exit 2` DQ with machine-readable reasons) supporting `ml-model`, `voice-stt-tts`, `app-ui-ux`, and `systems-code` presets.
  - `blind-shuffle`: Shuffles competitors into `Candidate A / B / C` per round with a fresh seed and writes `.judge_key.json` strictly outside the judge packet directory.
  - `score-round`: Applies weighted blind judge scores, enforces hard `DQ -> 0.0` override (even if a judge tried to score a DQ candidate), computes `WINNER_FOUND | CONTINUE_NUDGE | ROUND_CAP_WINNER | ALL_DQ_STOP`, and emits `/api/v1/swarm`-compatible leaderboard JSON.
- `hooks.json`: Ready-to-use `sprig --hooks-config` file locking every competitor against holdout tampering.

## 5-Step Competition Protocol

### Step 1: Freeze the Holdout Outside All Worktrees

Place the holdout dataset, deterministic evaluator, and baseline scores strictly outside the repository (e.g. `/tmp/kaggle-eval-<slug>/`), remove write permissions, and record the cryptographic manifest:

```bash
chmod -R a-w /tmp/kaggle-eval-tts/
python3 skills/daisugi-kaggle/scripts/kaggle_hook.py freeze \
  --eval-dir /tmp/kaggle-eval-tts \
  --manifest /tmp/kaggle-run-tts/eval_manifest.json
```

### Step 2: Launch 3–5 Isolated Competitors (`sprig --wire gemini`, Distinct Hypotheses)

Create one git worktree per competitor (`git worktree add`) and assign each a **distinct architectural hypothesis** so competitors do not write three clones of the same patch. Launch each competitor with `hooks.json` armed and a clean Pando branch:

```bash
DAISUGI_KAGGLE_EVAL_DIR=/tmp/kaggle-eval-tts \
DAISUGI_KAGGLE_MANIFEST=/tmp/kaggle-run-tts/eval_manifest.json \
sprig --wire gemini \
  --model gemini-4-neon \
  --thinking-level high \
  --pando-store work \
  --skill-dir skills/ \
  --hooks-config skills/daisugi-kaggle/hooks.json \
  --json \
  "Hypothesis A: Silero-VAD chunking + INT8 ONNX with punctuation splitting. Target branch: main."
```

> **Host RAM & CPU Discipline:** Run at most **3 heavy build/benchmark competitors concurrently**. Always run latency benchmarks (`p95_ms`, `rtf`) sequentially on a calm CPU so neighbor contention never skews scores.

### Step 3: Run Deterministic Hard DQ Checks (`exit 0` PASS, `exit 2` DQ)

Before any judge reads a single line of diff, run `dq-check` on every competitor worktree. Any single violation is an automatic `0.0 / DQ`:

- **`ml-model`:** Frozen eval hash intact, `f1/accuracy >= baseline`, `p95_ms <= cap`, `peak_ram_mb <= cap`, `model_mb <= cap`, zero cloud/network imports (`requests`, `httpx`, `openai`, `android.permission.INTERNET`), zero stubs/conflict markers.
- **`voice-stt-tts`:** Frozen eval hash intact, `wer <= cap`, `rtf <= 0.35`, audio hygiene (`clipping_ratio <= 0.01`, `0.0 <= silence_ratio <= 0.35`, `-24.0 <= lufs <= -12.0`), zero cloud voice APIs (ElevenLabs, Deepgram, OpenAI, Cartesia, PlayHT), zero stubs.
- **`app-ui-ux`:** Build + tests pass, `filmstrip_frames >= 2`, `workmanlike_pass == true`, `slop_audit_pass == true`, `console_errors == 0`, `layout_errors == 0`.
- **`systems-code`:** Clean build + full tests pass, `regressions == 0`, latency/improvement meets threshold, zero debugger leftovers (`breakpoint()`, `pdb.set_trace()`, `debugger`), zero stubs or conflict markers.

```bash
python3 skills/daisugi-kaggle/scripts/kaggle_hook.py dq-check \
  --preset systems-code \
  --worktree /tmp/wt-cand-1 \
  --eval-dir /tmp/kaggle-eval-tts \
  --manifest /tmp/kaggle-run-tts/eval_manifest.json \
  --metrics /tmp/kaggle-run-tts/round1_metrics/cand1.json \
  --out /tmp/kaggle-run-tts/round1_dq/cand1.json
```

### Step 4: Blind Anonymized Shuffling & Independent Blind Judging

Reshuffle competitor identities every round with a fresh seed and store `.round<N>_judge_key.json` **strictly outside** the packet directory:

```bash
python3 skills/daisugi-kaggle/scripts/kaggle_hook.py blind-shuffle \
  --round 1 \
  --seed 20261215 \
  --competitors cand1,cand2,cand3 \
  --packet-dir /tmp/kaggle-run-tts/round1_packet \
  --key-out /tmp/kaggle-run-tts/.round1_judge_key.json
```

Invoke two independent read-only blind judges (`sprig --wire gemini --tools read --model gemini-4-neon`) seeing **only** `/tmp/kaggle-run-tts/round1_packet` (diffs, metrics, and media; zero branch names, commit authors, or competitor IDs). Judges output weighted 10-point scores, concrete defects, and actionable nudges.

### Step 5: Score Round, Nudge Loop & Auto-Merge

```bash
python3 skills/daisugi-kaggle/scripts/kaggle_hook.py score-round \
  --run-id kag-tts-01 \
  --round 1 \
  --max-rounds 4 \
  --win-threshold 9.0 \
  --key /tmp/kaggle-run-tts/.round1_judge_key.json \
  --dq-dir /tmp/kaggle-run-tts/round1_dq \
  --scores /tmp/kaggle-run-tts/round1_scores.json \
  --out /tmp/kaggle-run-tts/round1_leaderboard.json
```

Decision outcomes:
- **`WINNER_FOUND`** (`score >= 9.0` and `dq == false`): Rebase winning branch onto target, re-run frozen eval + `dq-check` once after rebase, merge cleanly, remove losing worktrees, and publish final standings to `/api/v1/swarm`.
- **`CONTINUE_NUDGE`** (`round < max_rounds`): Broadcast anonymized standings + per-competitor concrete defects back to each worktree for Round `N + 1` with a fresh blind shuffle seed.
- **`ROUND_CAP_WINNER`** (`round == max_rounds` with at least one DQ-free candidate): Surface delta over baseline to the operator before merging.
- **`ALL_DQ_STOP`**: Halt immediately, leave target branch untouched, and report the exact DQ table.
