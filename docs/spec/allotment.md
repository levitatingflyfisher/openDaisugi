# Allotment: the formal statement

*The yellow-paper statement of the allotment ledger: its objects, its core as a pure function,
its invariants and its liveness properties.*

- **Status:** Built and tested against synthetic cases; not yet used on real work. The pure core, the backend interface
  and the wire types are in `clients/go/allotment` and are tested against synthetic traces
  (section 5). The driver in the coppice server, the client and its session, and the CLI are
  built and tested against fakes, as are the hooks in the router, the model client and Pando.
  The tailnet routes are built; one test runs a real coppice server, the routes and the client
  together. The Alloy model was run on 2026-11-09 and gave the results it must (section 5). A
  live trial on 2026-11-10 gave the times of section 6: single readings on one machine.
- **Date:** 2026-11-08
- **Decision:** [ADR-0031](../adr/0031-allotment-gpu-lease-ledger.md)
- **Origin:** Part 4 of [the board's review](../explanation/allotment-board-review.md), with the
  changes listed in section 7 below.
- **Beside:** [the yellow paper](yellow-paper.md), which states the verifier. Allotment is not
  part of the verifier and admits no action, so it has a page of its own.

The ledger is small enough that its statement is also its best test plan. The core is to be
written so that this page is literally true of the code. This page is not a machine-checked
proof. Section 5 says which statement is checked by which method.

Reference keys such as [Slurm-FS] are listed in ADR-0031.

## 1. Definitions

- A **card** c has a capacity `cap(c)` in MiB and belongs to exactly one **arbiter** a(c).
- An **owner** o is a proven identity: `pane:<id>` or `plugin:<id>` on the socket,
  `local:<name>` or `local` for any other process of the user on the socket, and `token:<name>`
  over HTTP.
- A **band** b is one of interactive, lead, scavenger, idle, totally ordered
  interactive > lead > scavenger > idle. An owner has a **ceiling** `ceil(o)`. The band of a
  claim is `min(asked, ceil(o))`.
- A **claim** k = (o, holder, c, b, vram, model, estimate, yield, due), where
  `yield ∈ {interruptible, hold, serve}`, `estimate ≤ max_declared_hold` (0 for `serve`), and `vram = 0` means
  `cap(c)`. `holder` is a label and takes part in no rule except the identity of a repeated
  claim.
- A **lease** ℓ = (k, token, epoch, acquired, expires, state), with
  `state ∈ {held, yielding, revoked}`. `token` rises strictly over all grants of a(c), across
  epochs.
- The **usage** `U(o)` of an owner is a decayed sum of `held seconds × vram / cap`, with
  half-life `h`. Its **share** is `S(o)`. **Fair-share** is `F(o) = 2^(−Ū/S̄)` with the
  normalisations of [Slurm-FS]. **Age** is `A = min(1, wait / age_full)`. **Effective** is
  `E = w_f·F + w_a·A`. **Bucket** is `B = ⌊E / 0.25⌋`.
- **Laxity** is `L = due − now − estimate`, with `estimate = 0` when none is declared, and
  `L = +∞` when there is no `due`.
- The **switch cost** `σ(m)` of a model is the last load time a holder reported for it, or
  `switch_cost` when none was reported.
- **Affinity** of a queued claim on card c is 1 when its model is loaded on c, or when it has
  waited longer than `σ(model)`. Otherwise it is 0.
- The **order** on the queued claims of a card is the lexicographic tuple
  `(b desc, B desc, L asc, affinity desc, enqueued asc, seq asc)`. `seq` is a number the arbiter
  gives each queue entry, unique for the arbiter, so the order is strict and total.

## 2. The core as a pure function

```
step : State × Event × Now → State × [Effect]

Event  ::= Claim(k, o) | Renew(token, load_s?) | Release(token) | Tick
         | Observe(c, loaded, ram_free) | ArbiterStart
Effect ::= Grant(ℓ) | Queue(k) | Lower(k, b') | Refuse(code) | Renewed(ℓ) | LeaseLost(token)
         | Yield(ℓ, by) | Revoke(ℓ) | Unload(c, model) | Persist | Notify
```

`Refuse`, `Renewed` and `LeaseLost` are the answers to a claim the ledger will not take, to a
renew, and to a renew whose token names no live lease. The board's draft left them implicit.

`State` is the set of leases, the queue, the resident record of each card, the usage table,
the switch costs, the epoch, and the policy with its cards. `step` performs no I/O and reads
no clock. `Observe` carries what the backend has loaded on a card and the host's free RAM.

The coppice server drives it. It maps socket and HTTP requests to events, reads what the
backend has loaded and sends it as `Observe`, runs `step`, and performs the effects. Every
statement in section 3 is a property of `step` alone. That is why it can be tested by
replaying a trace and searched by a model finder.

Every `step` first brings the state up to `Now` (usage, expiry, revocation at `yield_by`),
then handles its event, then serves the queue. On each card it grants the longest prefix of
the order that fits and stops at the first claim that does not. Only that first blocked claim
may cause a `Yield`: by preemption, or under the hold rule.

## 3. Invariants (safety)

- **I1 Capacity.** For every card c and every reachable state, the sum of `vram(ℓ)` over the
  leases ℓ held or yielding on c is at most `cap(c)`.
- **I2 Fencing.** A `Release(token)` whose token is not the token of a live lease produces no
  `Unload`. A `Renew(token)` with such a token answers `lease_lost` and changes no lease.
- **I3 Bands are admission.** No event produces a lease whose band is above `ceil(o)`. Aging
  never changes a band: `b` is fixed at claim time.
- **I4 No preemption within a band.** A `Yield` effect for a lease ℓ is produced only by (a) a
  claim of a strictly higher band than ℓ; (b) the hold rule, for a waiter of ℓ's own band or a
  floored scavenger, which is a cooperative yield at ℓ's call boundary and not an eviction; or
  (c) the RAM guard of the host, for a `token:` owner.
- **I5 Idle is idle.** A claim in band idle never produces a `Yield` and never takes the floor
  (L3 does not apply to it).
- **I6 Reservation.** Capacity freed by a `Yield` that claim k caused is granted to k or to a
  claim ahead of k in the order, never to a claim behind it.
- **I7 Determinism.** `step` is a function: the same `(State, Event, Now)` gives the same
  `(State, Effects)`. Replaying the event log from the empty state gives the current state.
- **I8 Epoch.** After `ArbiterStart`, every loaded lease has `expires > now`, and `epoch` is
  greater than any epoch in the file.

## 4. Liveness

These hold under fairness: events are delivered; a holder renews or expires; a holder that
uses a hook obeys a yield; the backend unloads when asked.

- **L1 Interactive bound.** An interactive claim that fits `cap(c)` is granted, and the card
  is free for its load, within:
  - `notice + T_cancel + T_unload` when the card is held by scavenger or idle leases, because
    such a holder cancels its call when it learns of the yield;
  - `grace_lead` when a lead holds it, for the grant only. A lead is never cancelled (board
    ruling, 2026-11-08): the ledger revokes it at `yield_by` and grants the waiter, the lead
    finishes its call, and its next renew gets `lease_lost`. A call still running at `yield_by`
    keeps the card, and the new load queues behind it for the rest of that call.

  `notice` is the renew interval of the lower bands. `T_cancel` and `T_unload` are the
  backend's times. The bound does not hold for a holder that ignores the yield, for a router
  stream in flight, or for the child of `allotment run`; there the ledger still revokes at
  `yield_by`, and the new load queues behind the old call.
- **L2 Dead holder.** A lease whose holder stops renewing is expired within `ttl`, and its
  capacity is available at the next event.
- **L3 Scavenger floor.** A scavenger claim that has waited `scavenger_floor` is granted at the
  next vacancy ahead of lead claims, for one window of `floor_window`, with no `Yield` caused
  by it.
- **L4 Turn within a band.** With `yield: interruptible`, a holder with a waiter of its own
  band is asked to yield within `max_hold`. With `yield: hold`, within
  `min(estimate, max_declared_hold)`. With `yield: serve` (ADR-0037), never: only a higher band
  preempts a serving lease, so L3 and L4 do not bound a wait behind one.
- **L5 Progress within a band.** `A` saturates at 1 within `age_full`, affinity passes a claim
  only during the first `σ(model)` of its wait, and the order ends in `enqueued, seq`. So no
  queued claim is passed for ever by later claims of the same band and bucket. Starvation
  across bands is permitted by design for idle, bounded by L3 for scavenger, and impossible for
  interactive by I4 and L1.

## 5. What is checked, and how

Checked means: a test in the repository holds it. All of it is against synthetic traces. It
shows that the core agrees with this page. It says nothing about usefulness on real work.

| Statement | Method | State | Where |
|---|---|---|---|
| I1 to I8 | Property tests: each invariant is checked after every step of 5,000 random traces (`testing/quick`, a fixed seed; 200 traces with `-short`). A restart in a trace goes through the ledger file. | Built. Each property was seen to fail when its rule was broken: 13 one-line breaks of the core. | `prop_test.go`, `gen_test.go` |
| The traces reach the rules | A test fails if 400 traces miss any kind of effect, a forced or a cooperative yield, a floor grant, or a stale release. | Built. | `prop_test.go` |
| The order is strict and total | A property test that the order is irreflexive, one-way and transitive on random claims. | Built. | `prop_test.go` |
| L1, the ledger's half | The holder is asked in the step of the claim, and the card changes hands no later than the holder's grace, even when the holder never answers. | Built. | `live_test.go` |
| L1, the holder's half | A background holder cancels its call when it learns of a yield. A lead is never cancelled. | Built. | `session_test.go` |
| L2 to L5 | Trace tests with a clock the test moves. Each was seen to fail when its rule was broken. | Built. | `live_test.go` |
| Each rule alone | Table tests for each effect of `step`. | Built. | the other `*_test.go` |
| Golden traces | Nine recorded runs with every effect of every step, read line by line when recorded. | Built. | `testdata/traces/` |
| The wire | One golden fixture, decoded and encoded again byte for byte. | Built. | `testdata/wire.json` |
| The Ollama backend | The release and the status read, against a stub. No test talks to a real model server. | Built. | `backend_test.go` |
| I1 to I6, I8, and the handoff with a holder and the model server | An Alloy 6 model over small scopes (3 owners, 2 cards, 4 claims, 8 steps): a search for counterexamples, not a proof [Jackson12]. | Run on 2026-11-09, Alloy 6.2.0: every command gave the result it must. | `docs/spec/allotment.als` |

All these tests are in `clients/go/allotment`. The Python oracle has no part in the ledger,
because this module is Go only by ruling.

Two things outside the ledger are held by the conformance cases, where the oracle does take
part: the `allotment` section of the config is a field all three ports keep when they save
the config (five cases in `clients/fixtures/cli/`), and `daisugi modules` shows the allotment
stage (the `modules` and `dashboard` cases in `clients/fixtures/k4/`, seven of them new). The Go
binary agrees with the oracle on these. The Rust binary's rows are written and were not built
on the reference box.

### The Alloy model

The value of a model is not in the ledger alone, which is small and is held by the property
tests. It is in the ledger together with one holder and the model server, because that
composite is where a revoked lease whose call keeps running does its harm. The model has a
`Backend` with the calls in flight. Its check `L1_Handoff_WithoutCancel` must find a
counterexample, and `L1_Handoff_WithCancel` must find none.

**Run on 2026-11-09** with Alloy 6.2.0 and its default solver (SAT4J), on the reference box,
in about two and a half minutes. Scopes: 3 owners, 2 cards, 4 claims, 5-bit integers, traces of
up to 8 steps.

| Command | Must give | Gave |
|---|---|---|
| `run interactiveTakesTheCard` | an instance | an instance |
| `run aSameBandWaiterGetsATurn` | an instance | an instance |
| `run aDeafHolderIsRevoked` | an instance | an instance |
| `check I1_Capacity` | no counterexample | none |
| `check I2_Fencing` | no counterexample | none |
| `check I3_Ceiling` | no counterexample | none |
| `check I4_NoPreemptionWithinABand` | no counterexample | none |
| `check I5_IdleIsIdle` | no counterexample | none |
| `check I6_Reservation` | no counterexample | none |
| `check I8_Epoch` | no counterexample | none |
| `check L1_Handoff_WithCancel` | no counterexample | none |
| `check L1_Handoff_WithoutCancel` | **a counterexample** | a counterexample |
| `check NoCallOutlivesItsLease` | no counterexample | none |

The counterexample without cancel on yield is the hole the board's review named: a scavenger
starts a call, is asked to yield, is revoked at the end of its grace with the call still
running, and the interactive claim is granted onto a card that call still holds.

What to read into this, and what not:

- **It is a search, not a proof.** No counterexample exists within these scopes. Nothing is said
  about larger ones.
- **It checks the design, not the code.** The model is written by hand from this page. The Go
  code is held by the property tests.
- **The three `run` commands guard against an empty pass.** A model whose transitions are too
  tight has no behaviours, and then every check passes for nothing. Each run shows that the
  behaviour its checks are about can happen.
- **Three broken copies were each caught.** With the fit check removed, `I1_Capacity` found a
  counterexample. With the in-order grant removed, `I6_Reservation` did. With preemption
  allowed inside a band, `I4_NoPreemptionWithinABand` did.
- **The first run found a false counterexample to `I1_Capacity`,** and the model was changed.
  The solver's 5-bit integers wrap, so two claims of 8 on a card of 8 summed to -16 and
  "fitted". The model now holds a card's capacity to 7, so no sum in a reachable state wraps.
  The real ledger's integers do not wrap at these sizes. This was a fault of the model.
- **A lead's call may outlive its lease, by ruling,** so the handoff checks speak of scavenger
  and idle calls only.

To run it again, with an Alloy 6 jar:

```bash
java -jar org.alloytools.alloy.dist.jar exec -f -t text -o OUT docs/spec/allotment.als
```

Run it at each change to the order or to the preemption rule, and record the results here. It
is not part of CI: Alloy is not vendored.

The model leaves out time, fair-share, buckets, laxity, affinity, the scavenger floor and the
RAM guard. Its queue is ordered by band, then arrival. Those rules are held by the Go tests.

## 6. Numbers from the live trial

Read on 2026-11-10 on the reference box: one RTX 3080 (10 GB), Ollama 0.40.7, models on a
spinning disk. **Each is a single reading on this machine,** not a distribution. The models
are `gemma4-12b:q4_0` at its default context and `olmo-3:7b-instruct` at a context of 20,000.

| Measure | gemma4-12b | 7B at 20k |
|---|---|---|
| Cold load (first load of the night) | 56.6 s | 49.2 s |
| Warm load (the file is in the page cache) | 3.4 to 7.4 s | 2.8 to 7.1 s |
| `T_unload`: `keep_alive: 0` on `/api/generate` until `/api/ps` is empty | 0.17 s | 0.23 s |
| `T_cancel`: the client drops a call in flight until the card is idle | under 0.28 s | under 0.57 s |
| On the card | all 7.8 GB | 5.6 of 6.1 GB |

- `T_cancel` is a bound: the card's utilization was read every 0.25 s.
- `/v1/chat/completions` also honours `keep_alive: 0` on this version. The backend still
  uses `/api/generate`.
- A call to the second model while the first was loaded took 4.2 s. The stall of Ollama
  issue #19182 did not show in that one swap.

With the ledger on a real coppice server and the same card:

| Property | Reading |
|---|---|
| L1, a scavenger that obeys: from the yield notice to a free card | 0.05 s (cancel, release, unload) |
| The minimum run window | a lead that came 8 s after the grant made the scavenger yield at its first renew after 30 s |
| A scavenger that ignores the yield | revoked 30 s after the request, which is `grace_scavenger_s` |
| A holder that dies | its lease was gone after 66 s with no renew (`ttl_s` is 60) |
| A release with a stale token | did not unload the new holder's model |
| A model left by a revoked holder | unloaded before the next holder's model loaded |

**A waiter sees more than L1.** The ledger grants a waiter when the card is free; the waiter
learns of it when it repeats its claim. So the time a waiter sees is the bound of section 4
plus up to one repeat interval. In the trial that interval was 20 s for a `lead`, and in both
runs the lead's command started 40 s after the lead came: 15 s after an obeyed yield, and
10 s after a revoke. The interval is now 2 s for an `interactive` or `lead` waiter
(`Policy.WaitEvery`; `TestAWaitingLeadOrInteractiveClaimRepeatsWithinTwoSeconds`) and
`notice_s` for the two lower bands. The 2 s is tested, not yet read on the card.

Still to measure: the summarizer's call-length distribution, mean and second moment, for the
bound of [Cobham54]. It needs the follower running with the ledger on.

## 7. Where this page differs from the board's draft

| The board's Part 4 | This page | Why |
|---|---|---|
| An owner is `pane:<id>`, `token:<name>` or `local` | `local:<name>` and `plugin:<id>` as well | Local services need separate accounts; a process outside every pane is already the operator in coppice's role model |
| The order ends in `(enqueued, holder)` | It ends in `(enqueued, seq)` | A holder is now a label, and two owners may use the same one |
| `resident_match` in the tuple, and a separate hysteresis rule | One key, affinity, that does both | The rule stays inside the order, so I6 needs no exception |
| Events: Claim, Renew, Release, Tick, ArbiterStart | `Observe` as well | What the backend has loaded enters the core as data |
| L1: `T_cancel + T_unload` | `notice + T_cancel + T_unload` | A holder learns of a yield at its next renew |
| I4 lists two causes of a `Yield` | Three: the RAM guard of an offered card as well | The owner's ruling on offered cards |
| I2: a token "less than the current token of its card" | A token that "is not the token of a live lease" | Two leases can share a card, so a card has no single current token |
| Tests in `testing/quick` or `rapid` | `testing/quick` | No new dependency without the owner's word |
