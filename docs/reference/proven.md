# What is proven, and how

The Python package is the oracle. It writes golden cases; each port must agree with it. The
protocol in full is [the conformance spec](../spec/conformance.md); every disagreement and its
ruling is in [clients/ADJUDICATIONS.md](../../clients/ADJUDICATIONS.md).

## The numbers

Numbers below are from the reference box, 2026-09-25 and 2026-09-26, from `clients/go/README.md`,
`clients/rust/README.md` and the build ledger. They prove the ports agree with the oracle
(correctness). They say nothing about usefulness on real work.

They were measured before five oracle fixes committed late on 2026-09-26 (the security queue in
[VISION.md](../../VISION.md#honest-scorecard-2026-09-26)). Go and Rust have since mirrored all five,
with tests or golden cases (checked 2026-11-14; [roadmap, problem 3](../roadmap.md)).

A refusal (exit 2, one line, nothing changed) is allowed only by a ruling and is never counted as
agreement.

| Suite | Cases | Go | Rust |
|---|---|---|---|
| warden cases (`clients/fixtures/warden/`) | 3,741 | 0 disagreements (2026-11-02) | 0 disagreements (2026-11-02) |
| CLI cases (`clients/fixtures/cli/`) | 863 | 842 agree, 4 not ported, 17 refused, 0 disagreements (2026-11-02) | 842 agree, 4 not ported, 17 refused, 0 disagreements (2026-11-02, a real `cli_compare.py` run) |
| pathway commands, matcher queries, verify messages | 158, 380, 577 | 0 disagreements | 0 disagreements |
| garden cases | 215 | 0 disagreements; at 200 cases: 188 agree, 12 refused | the same |
| router cases | 223 | 0 disagreements; 1 refused (GW-8) | the same |
| weave cases (`clients/fixtures/weave/`, 2026-09-30) | 88 | 86 agree, 2 refused (WV-R-10), 0 disagreements | the same |

- **Fuzz.** Seeded differential fuzz against the in-process oracle, for example 36,000 shell
  commands plus 24,000 heredoc, multi-line, non-ASCII and envelope calls for the Go warden
  ([clients/go/README.md](../../clients/go/README.md)). No run found a call a binary allowed and the
  oracle denied.
- **The verifier corpus.** 11,450 cases recorded from real use. It holds local paths, so it is
  frozen on the owner's box and never published. Rust matches 11,450 of 11,450
  ([clients/rust/README.md](../../clients/rust/README.md)). TypeScript and Lean 4 clients check the
  verifier core too ([client diversity](../client-diversity.md)).
- **Adjudications.** Every disagreement, and every oracle bug a port found, has an entry in
  `clients/ADJUDICATIONS.md`. Several were fail-open bugs in the oracle itself, now fixed.
- **Speed.** A warden call, cold process, p50: Go 8.8 ms, Rust 6.1 ms, Python about 430 ms. A call
  that needs the Z3 vacuity check takes about 20 ms. From tarball to the first warden decision:
  0.52 s. The budgets each surface must meet are in
  [speed-budgets.json](speed-budgets.json) ([how they are set](speed-budgets.md)).

## The method

Python is the oracle. The Go and Rust binaries are standalone (no Python at run time) and must
agree with it.

1. **The oracle writes the golden cases.** Each component has a case writer
   (`clients/warden_cases.py`, `cli_cases.py`, `pathway_cases.py`, `garden_cases.py`,
   `router_cases.py`). It runs the Python code and records stdin, argv, env and files in, and
   exit code, stdout, stderr, logs and files out. Cases are synthetic (fake paths such as
   `/work`), so they are committed, pinned by a manifest. `clients/fixture_paths.py` fails a
   generator that leaks a local path.
2. **A compare script runs a binary over the cases.** `clients/<component>_compare.py --binary B`
   compares structurally. `--oracle` reruns the oracle live to catch a stale fixture.
   `--fuzz N --seed S` runs seeded differential fuzz. A difference is **fail-open** (the binary
   allowed what the oracle denied: a blocker), **stricter**, or **record** (same verdict, a field
   differs).
3. **Every disagreement gets an adjudication.** Write a dated entry in
   `clients/ADJUDICATIONS.md`: what disagreed, which side is wrong, the ruling. When the oracle
   is wrong, fix the oracle first, regenerate the cases, then match the ports.
4. **Refusals count apart.** A binary may refuse a case (exit 2, one line, nothing changed) only
   where a ruling allows it. A refusal is never an agreement.

The frozen verifier corpus (11,450 cases, `daisugi conformance run`) holds real local paths. It
stays on the owner's box and is never committed or published.
