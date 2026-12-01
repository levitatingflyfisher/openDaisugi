# Allotment: the board's review of the design, with the yellow-paper draft

- **From:** the board, 2026-11-08, at the owner's request: the vision, the review with citations, and the formal part
- **Reviews:** the allotment design and the draft of [ADR-0031](../adr/0031-allotment-gpu-lease-ledger.md) as they stood on 2026-11-08, before any code. It is a record of that review, kept as written. Part 6 says what the design did with it.
- **Status of allotment:** Built and tested against synthetic cases; not yet used on real work. See [docs/spec/allotment.md](../spec/allotment.md) for what is checked.
- **The formal part in force:** [docs/spec/allotment.md](../spec/allotment.md). Part 4 below is the board's draft of it.

This review owes you a plain verdict first. The design is right. The ledger belongs in the process that is always running, there is no new daemon, the bands are admission and the tuple is ordering, the wire format carries durations only, and the release reply decides the unload under a fencing token. Those are the decisions that are hard to get right and you got them right. What follows is three holes, one missed win, the lineage every piece should cite, and the formal object that makes the whole thing smaller rather than larger.

## Part 1. The vision, in the words the docs should use

An allotment is a plot of shared ground. A town owns a field, divides it into plots, and leases them to households under a few plain rules: a waiting list, a fair turn, a notice period, and no plot left idle while someone waits. Nobody polices the field. The rules live in a small ledger and in the people who hold the plots. That is what this module is for the family's cards. The field is the GPU, the plots are leases, the ledger is the allotment, and the storehouse keeper who holds the key is the kuraban (蔵番), in the same 番 family as the steward (bantō) and the warden (bannin).

The reason it exists is stated once in the ADR and nowhere else: **the number of agents will grow faster than the hardware.** That is the owner's premise. A household runs one card, maybe two, and a laptop, and one day a Mac. The agents that want those cards will be many, and every one of them is "interactive to some degree". So the design cannot be a lock. It is a negotiation with rules: a caller declares what it is (band), how much it expects to need (estimate), whether it may be interrupted (yield policy), and by when it needs an answer (deadline). The ledger validates the declaration against ceilings the owner set, orders the claims by a tuple, and grants. Policy lives in the callers and in the owner's config. The ledger only keeps the book. That is Omega's lesson [Omega], and it is the house's lesson too: separate what is allowed from what is decided (ADR-0020).

Three house values bind it. **Local-first:** the ledger lives on the machine that owns the card, works with no network, and a laptop off the tailnet still arbitrates its own card. **No daemon, one config section, one CLI noun:** Minimalist Linux simplicity. **Coordination, not security:** a stray `ollama run` bypasses it, and the spec says so. The warden and the fail-closed rule are untouched.

## Part 2. The review

### 2.1 Three holes

**H1. Admission and fair-share are keyed by a self-declared name.** A claim says `holder: phone-interviewer` and inherits that holder's `ceiling: interactive` and its share. Any remote token can say so. A lead can also split itself into ten holder names and draw ten shares. Both close with one rule: **ceilings and shares are keyed by the proven owner** (the pane id on the socket, the token name on the tailnet), and `holder` is a label for display, affinity and the floor. Slurm's fair-share is hierarchical by account for exactly this reason [Slurm-FS], and Kay and Lauder's original fair-share scheduler charged usage to the user, never to the process name [KayLauder88]. In config, `holders:` becomes `owners:` with the same fields, and a holder may optionally be pinned to an owner for the display.

**H2. Preemption latency is advisory.** The victim is asked to let its in-flight call finish. The grace only marks the lease revoked while the call keeps the VRAM, and Ollama queues the new load behind it. Under a non-preemptive priority discipline the high-class wait is the residual service time of whatever is running, which is E[S²]/(2E[S]) [Cobham54]; for heavy-tailed call lengths that residual is large, and summarizer calls are heavy-tailed. Ollama stops generation when the client closes the connection [Ollama-API]. So the two lower bands (scavenger and idle) **cancel their in-flight call on yield** by cancelling the request context, instead of finishing it. Pando re-summarizes the same node later; a cancelled summary costs nothing but time already spent. Lead keeps finishing its call, because a lead's call may carry a tool result that is expensive to redo. Handoff to an interactive claim then drops from grace plus a call to roughly the unload time, and the bounded grace becomes a guarantee the yellow paper can state.

**H3. The ledger ignores the switch cost it exists to manage.** Measured cold loads are 37 to 164 s on the box's one spinning disk (pass 2, section C). Nothing in the arbiter's ordering prefers a waiter whose model is already resident. Add two things. A **resident-match tie-break** inside a bucket: `(band, bucket, laxity or deadline, resident_match, enqueued_at, holder)`. And a **switch hysteresis** inside a band: when the card holds model A and the best waiter wants model B while an A-waiter is also queued within the same bucket, serve the A-waiter first unless the B-waiter has waited longer than `switch_cost_s` (default: the last measured load time for B, else 60). This is cache-affinity scheduling from SMP kernels [SquillanteLazowska93], and on this hardware it is the largest single win on the table.

### 2.2 One stale view

**The resident record is a shadow of state Ollama will tell you in a millisecond.** `GET /api/ps` returns the loaded models, their VRAM and their expiry [Ollama-API]. The spec forbids the arbiter from calling a model server, citing ADR-0020. A status read is not a model call. Read ground truth at grant time through the backend interface (`Backend.Resident()`), and only fall back to holder reports when the backend is unreachable. This removes the stale-resident blind spot and most of the stray-load problem. It also gives the floor an honest `resident` line.

### 2.3 Rediscoveries, named so the ADR can cite them

| In the spec | What it is | Cite |
|---|---|---|
| TTL, renew at ttl/3, expiry clears a dead holder | The lease, as defined for distributed caches | [GrayCheriton89] |
| `epoch` rising at arbiter start, `token` rising across grants, stale release fenced | Chubby's sequencer; GFS chunk leases; the fencing token | [Chubby06], [GFS03], [DDIA17 ch. 8] |
| Durations on the wire, only the arbiter's clock counts | Standard lease discipline; also why Chubby clients keep a local lease timeout | [Chubby06] |
| Ledger of allocations plus one importance scale, policy in callers, claim then retry on conflict | Omega's shared state with optimistic concurrency | [Omega13] |
| Bands as admission ceilings, no preemption inside the top band, admission separate from ordering | Borg's priority bands and quota | [Borg15] |
| Preempt only when blocked, victims get grace, the waiter holds a reservation | Kubernetes preemption with `nominatedNodeName`; `preemptionPolicy: Never` for the non-preempting tier | [K8s-Preempt] |
| `F = 2^(-U/S)`, usage decays with a half-life, aging adds a term | Slurm multifactor priority with the classic fair-share formula; both weights fixed at one here, so make `weight_fairshare` and `weight_age` config and say so | [Slurm-MF], [Slurm-FS], [KayLauder88] |
| Scavenger with a bounded floor, idle that may wait forever | `SCHED_BATCH` and `SCHED_IDLE` | [sched(7)] |
| Declared `estimate_s`, capped by `max_declared_hold_s` | Slurm's `--time` and the partition `MaxTime`; the same estimate is what makes EASY backfill possible later | [Lifka95] |
| Deadline as an ordering key | EDF; with an estimate available, least-laxity-first (laxity = deadline − now − estimate) is the classic refinement and is a better in-band key than a deadline that only breaks ties inside a 0.25 bucket | [LiuLayland73], [Mok83] |
| Resource and job ads, matching in the caller, closed rank vocabulary | HTCondor matchmaking without the ClassAd language | [Raman98] |

None of these is a mark against the design. A rediscovery with the right citation is a design that will survive its author.

### 2.4 Clever, keep

- The `allotment.release` reply decides the unload and is fenced by `token`. Two bugs prevented at once: the needless swap and the stale holder unloading the new holder's model.
- "Stopping new calls is the real release; the unload only frees the VRAM sooner." That is the correct reading of Ollama's `keep_alive` semantics.
- Ceilings lower a claim instead of refusing it. A caller never has to know the bands to get served.
- Writes debounced and never on renew, because the disk spins.
- The `vram_mb: 0` default reserves the whole card: the safe default for the degenerate case, which is today's case.

### 2.5 Correctly not built

Co-tenancy of several holders on one resident model (Ollama's parallel slots) is a real efficiency, but KV memory on a 10 GB card needs measurement first. A ClassAd language, a matchmaker daemon, forced preemption, bidding markets: all correctly out. Keep the list.

## Part 3. The changes, in the order to apply them

1. **Owner-keyed admission and share** (H1). `owners:` in config, `holder` a label. Closes the spoof and the Sybil hole together.
2. **Cancel on yield for scavenger and idle** (H2). Lead finishes its call. The grace becomes a bound the yellow paper states.
3. **Resident-match tie-break and switch hysteresis** (H3), with `switch_cost_s` learned from the last measured load per model, default 60.
4. **Ground truth from the backend at grant time** (2.2), through `Backend.Resident()`; holder reports are the fallback.
5. **The pure core** (Part 4). One function, event replay, property tests, golden traces, an Alloy model of the invariants.
6. **Named weights** `weight_fairshare`, `weight_age` (default 1, 1), and `laxity` as the in-band key when an estimate is present, deadline otherwise.

These fold into the spec and ADR before the plan. The four owner answers and the backend interface from the earlier messages stand.

## Part 4. Yellow-paper draft: the allotment

The house writes a yellow paper where a rigorous statement is warranted. The ledger is small enough that its statement is also its best test plan. Write the core so this section is literally true of the code.

### 4.1 Definitions

- A **card** c has capacity `cap(c)` in MiB and belongs to exactly one **arbiter** a(c).
- An **owner** o is a proven identity: `pane:<id>` on the socket, `token:<name>` on the tailnet, or `local`.
- A **band** b ∈ {interactive, lead, scavenger, idle}, totally ordered interactive > lead > scavenger > idle. Owner o has a **ceiling** ceil(o); a claim's band is min(claimed, ceil(o)).
- A **claim** k = (o, holder, c, b, vram, model, estimate, yield, due) where `yield ∈ {interruptible, hold}`, `estimate ≤ max_declared_hold`, `vram = 0` means `cap(c)`.
- A **lease** ℓ = (k, token, epoch, acquired, expires, state) with `state ∈ {held, yielding, revoked}` and `token` strictly increasing over all grants of a(c) across epochs.
- The **usage** of owner o is `U(o)`, a decayed sum of `held seconds × vram/cap`, half-life `h`. Its **share** is `S(o)`. Fair-share `F(o) = 2^(−Ū/S̄)` with the normalisations of [Slurm-FS]. **Age** `A = min(1, wait/age_full)`. **Effective** `E = w_f·F + w_a·A`, **bucket** `B = ⌊E/0.25⌋`. **Laxity** `L = due − now − estimate` when both are known, else `+∞`.
- The **order** on queued claims within a card is the lexicographic tuple `(b desc, B desc, L asc, resident_match desc, enqueued asc, holder asc)`. It is a strict total order because `(enqueued, holder)` is unique per card.

### 4.2 The core as a pure function

```
step : State × Event × Now → State × [Effect]

Event  ::= Claim(k, o) | Renew(token) | Release(token) | Tick | ArbiterStart
Effect ::= Grant(ℓ) | Queue(k) | Lower(k, b') | Yield(ℓ, by) | Revoke(ℓ)
         | Unload(c, model) | Persist | Notify(status)
```

`State` is the set of leases, the queue, the resident record per card, the usage table and the epoch. `step` performs no I/O. The coppice server drives it: it maps socket and HTTP requests to events, runs `step`, and performs the effects. Everything in 4.3 is a property of `step` alone, which is why it can be tested by replaying a trace and checked by a model finder.

### 4.3 Invariants (safety)

- **I1 Capacity.** For every card c and every reachable state, `Σ vram(ℓ) over ℓ held or yielding on c ≤ cap(c)`.
- **I2 Fencing.** A `Release(token)` with `token` less than the current token of its card produces no `Unload`. A `Renew(token)` with a stale token answers `lease_lost` and changes no lease.
- **I3 Bands are admission.** No event produces a lease whose band exceeds `ceil(o)`. Aging never changes a band: `b` is fixed at claim time.
- **I4 No preemption within a band.** A `Yield` effect for lease ℓ is produced only by a claim of strictly higher band than ℓ, or by `max_hold`/`hold` expiry for a same-band waiter at ℓ's call boundary (which is a cooperative yield, not an eviction).
- **I5 Idle is idle.** A claim in band idle never produces a `Yield`, and never takes the floor (4.4 L3 does not apply to it).
- **I6 Reservation.** Capacity freed by a `Yield` caused by claim k is granted to k or to a claim ahead of k in the order, never to a claim behind it.
- **I7 Determinism.** `step` is a function: the same `(State, Event, Now)` yields the same `(State, Effects)`. Replaying the event log from an empty state yields the current state.
- **I8 Epoch.** After `ArbiterStart`, every loaded lease has `expires > now` and `epoch` is greater than any epoch in the file.

### 4.4 Liveness (under fairness: events are delivered, holders renew or expire, the backend unloads when asked)

- **L1 Interactive bound.** An interactive claim that fits `cap(c)` is granted within `grace_lead + T_unload` of its claim, where `T_unload` is the backend's unload time, because every lower lease is either cancelled on yield (scavenger, idle) or revoked at `yield_by` (lead). With change 2 the bound for a card held by scavenger or idle is `T_cancel + T_unload`.
- **L2 Dead holder.** A lease whose owner stops renewing is expired within `ttl` and its capacity is available at the next event.
- **L3 Scavenger floor.** A scavenger claim that has waited `scavenger_floor` is granted at the next vacancy ahead of lead claims for one window of `floor_window`, without any `Yield`.
- **L4 Lead turn.** With `yield: interruptible`, a lead holder with a same-band waiter is asked to yield within `max_hold`; with `yield: hold`, within `min(estimate, max_declared_hold)`.
- **L5 Progress within a band.** Because `A` saturates at 1 within `age_full` and the order ends in `enqueued`, no queued claim is passed indefinitely by later claims of the same band and bucket. (Starvation across bands is permitted by design for idle, bounded by L3 for scavenger, and impossible for interactive by I4 and L1.)

### 4.5 What is proved how

| Statement | Method | Where |
|---|---|---|
| I1 to I8 | Property-based tests over random event traces against `step` with a fake clock (`testing/quick` or `pgregory.net/rapid`), plus table tests for each effect | `clients/go/allotment/*_test.go` |
| I1, I2, I4, I6, I8 | An Alloy model of `step` over small scopes (3 owners, 2 cards, 6 events): counterexample search, not proof [Jackson12]. The model is checked in CI only if Alloy is vendored; otherwise it is a documented artefact under `docs/spec/allotment.als` and re-run by hand at each change to the ordering or the preemption rule | `docs/spec/allotment.als` |
| L1 | Follows from I4, change 2, and the backend contract; stated, with the measured `T_unload` from the trial filled in | yellow paper |
| L2 to L5 | Trace tests with a fake clock that advance past `ttl`, `scavenger_floor`, `max_hold`, `age_full` | tests |
| The order is a strict total order | A ten-line Lean or Alloy lemma if anyone wants it; otherwise a property test that `less` is irreflexive, transitive and total on random claims. Cheap either way; mostly for the record | tests |
| Golden traces | Recorded event logs with expected effects, kept as fixtures; the Python oracle is not involved because this module is Go-only by ruling | `testdata/traces/` |

The alpha is not in proving the ledger, which is small. It is in modelling the ledger **together with one holder and the backend as a queue**, because that composite is where hole H2 lives: a revoked lease whose call keeps running. The Alloy model should include a `Backend` signature with a queue of loads, and the property "an interactive grant's load starts within the bound" should fail before change 2 and pass after it. That is the one model worth the afternoon.

### 4.6 Numbers the trial must fill in

`T_unload` and `T_cancel` for gemma4-12b and a 7B at 20k; the summarizer's call-length distribution (mean and second moment, for the Cobham bound); cold and warm load per model, which seeds `switch_cost_s`. The spec's defaults are estimates until these exist, and the yellow paper says so.

## Part 5. Compatibility and the backend

The ledger is backend-neutral; the release path is a `Backend` interface with Ollama as the only implementation now, per the board's addendum. Name llama.cpp (`/models/unload` in server mode), llama-swap, vLLM sleep mode and MLX as the next implementations in the ADR, so a Mac with unified memory can be a resource later. The ads already carry `backend`; a claim's `requirements.backend` filters on it.

## Part 6. What the design did with this review

All six changes of Part 3 are in the design and in ADR-0031. The design differs from the text
above in these places, each argued in [docs/spec/allotment.md](../spec/allotment.md), section 7:

- **Owners.** A process of the user outside every pane may name its account: `local:<name>`.
  With `local` alone, the follower, the router and a phone interviewer running as services
  would be one owner.
- **The handoff bound (L1).** It has one more term, the time a holder takes to learn of a
  yield. A lead is never cancelled, as the board ruled after this review: the bound for a
  lead covers the grant only.
- **The order.** One key, affinity, does the work of the resident-match tie-break and of the
  switch hysteresis. The tuple ends in a sequence number, since a holder is now a label.
- **Events.** `Observe` carries what the backend has loaded into the pure core.
- **The package.** `clients/go/allotment`, one package for both Go modules, as the table in
  4.5 already names it.
- **Property tests.** `testing/quick`, so that no dependency is added.
- **The Alloy model.** It is not vendored and not in CI. It was run by hand on 2026-11-09 and
  gave the results it must; `docs/spec/allotment.md` records them.

## References

- [GrayCheriton89] C. Gray, D. Cheriton. "Leases: An Efficient Fault-Tolerant Mechanism for Distributed File Cache Consistency." SOSP 1989.
- [Chubby06] M. Burrows. "The Chubby Lock Service for Loosely-Coupled Distributed Systems." OSDI 2006.
- [GFS03] S. Ghemawat, H. Gobioff, S.-T. Leung. "The Google File System." SOSP 2003.
- [DDIA17] M. Kleppmann. *Designing Data-Intensive Applications.* O'Reilly 2017, ch. 8, "fencing tokens".
- [Omega13] M. Schwarzkopf, A. Konwinski, M. Abd-El-Malek, J. Wilkes. "Omega: Flexible, Scalable Schedulers for Large Compute Clusters." EuroSys 2013.
- [Borg15] A. Verma et al. "Large-Scale Cluster Management at Google with Borg." EuroSys 2015.
- [Raman98] R. Raman, M. Livny, M. Solomon. "Matchmaking: Distributed Resource Management for High Throughput Computing." HPDC 1998.
- [KayLauder88] J. Kay, P. Lauder. "A Fair Share Scheduler." CACM 31(1), 1988.
- [Lifka95] D. Lifka. "The ANL/IBM SP Scheduling System." JSSPP 1995 (EASY backfill).
- [LiuLayland73] C. L. Liu, J. W. Layland. "Scheduling Algorithms for Multiprogramming in a Hard-Real-Time Environment." JACM 20(1), 1973.
- [Mok83] A. K. Mok. *Fundamental Design Problems of Distributed Systems for the Hard-Real-Time Environment.* PhD thesis, MIT, 1983 (least laxity first).
- [Cobham54] A. Cobham. "Priority Assignment in Waiting Line Problems." Operations Research 2(1), 1954.
- [SquillanteLazowska93] M. Squillante, E. Lazowska. "Using Processor-Cache Affinity Information in Shared-Memory Multiprocessor Scheduling." IEEE TPDS 4(2), 1993.
- [Jackson12] D. Jackson. *Software Abstractions: Logic, Language, and Analysis.* Rev. ed., MIT Press 2012 (Alloy; the house has a lens for it).
- [sched(7)] Linux manual, `sched(7)`: `SCHED_BATCH`, `SCHED_IDLE`.
- [Slurm-MF] SchedMD. "Multifactor Priority Plugin." Slurm documentation (`priority_multifactor.html`).
- [Slurm-FS] SchedMD. "Classic Fairshare Algorithm" (`F = 2^(−U/S)`) and "Fair Tree" (`fair_tree.html`).
- [K8s-Preempt] Kubernetes documentation. "Pod Priority and Preemption" (`nominatedNodeName`, `preemptionPolicy: Never`).
- [Ollama-API] Ollama. API documentation: `keep_alive`, `GET /api/ps`, unload with an empty prompt and `keep_alive: 0`; generation stops when the client disconnects.
- [Pass1], [Pass2] The two research reports of 2026-11-08, kept outside the repository (verified claims only; the refuted list in pass 2 stands).
- ADR-0020 (daisugi, floor, loop), ADR-0026 (names), ADR-0030.
