# ADR-0031: Allotment, a lease ledger for shared GPUs

- **Status:** Accepted (2026-11-10, on the board's order, after the live trial of that day
  passed). Built and tested against synthetic traces, and run once on a real card; not yet
  used on real work. The owner's four design
  questions were answered by the board on 2026-11-08, and the board's review of that day is
  applied.
- **Date:** 2026-11-08
- **Builds on:** [ADR-0020](0020-layer-floor-loop.md) (daisugi, the floor, the loop)
- **Formal statement:** [docs/spec/allotment.md](../spec/allotment.md)
- **The board's review:** [docs/explanation/allotment-board-review.md](../explanation/allotment-board-review.md)

## Context

Three consumers share one RTX 3080 (10 GB) through Ollama: the Pando summarizer, long-running
leads, and the router. They evict each other or wait in hand-written gates. The research of
2026-11-08 found no 2026 local-model server with caller priority and preemption. Ollama is
FIFO, picks eviction victims by `keep_alive` only, and unloads a model only after its in-flight
calls finish.

On this box a warm swap costs 1 to 3 s and a cold load 37 to 164 s, and two 7B-class models at
20k context cannot be resident together (measured 2026-11-06 to 2026-11-08, Ollama 0.40.7).

**The number of agents will grow faster than the hardware.** That is the owner's premise, and
it is the reason this part exists. A household has one card, perhaps two, a laptop, and one day a Mac.
The agents that want those cards will be many, and each is "interactive to some degree". So the
design cannot be a lock. It is a negotiation with rules. The owner ruled on 2026-11-08 to build
the full module now, for several machines.

## Name

The board ruled on 2026-11-08 that the part is called **allotment**: a shared plot, leased out
under fair rules, with a waiting list. It stands in the garden line with tend, garden, coppice
and sprig. The lore name is kuraban (蔵番, storehouse keeper). It joins bantō (the steward) and
bannin (the warden) in the 番 family, and is used in docs only, as in
[ADR-0026](0026-names-warden-router-steward-pando.md).

The name is the same on every surface: the command `daisugi allotment`, the config section
`allotment:`, the coppice verbs `allotment.claim`, `allotment.release`, `allotment.renew`,
`allotment.status` and `allotment.ads`, and the Go package `allotment`.

## Decision

1. **One validated ledger of allocations and one importance scale.** Policy lives in the
   callers and in the owner's config. There is no scheduler daemon. This is Omega's shared
   state [Omega13].
2. **The ledger lives in the coppice server of the machine that holds the card.** Each card has
   exactly one arbiter. Local callers use the socket. Remote callers use the tailnet listener. A
   machine with no coppice server is a client.
3. **The core is one pure function,** `step : State × Event × Now → State × [Effect]`. It does
   no I/O and reads no clock. The coppice server maps requests to events, runs `step`, and
   performs the effects. The invariants and liveness properties of
   [docs/spec/allotment.md](../spec/allotment.md) are properties of `step` alone, so they are
   tested by replaying traces and searched with an Alloy model [Jackson12].
4. **A lease has a TTL, an epoch and a fencing token.** It is the lease of [GrayCheriton89]. A
   dead holder clears at expiry. The token rises over every grant, across restarts, and a stale
   release or renew changes nothing [Chubby06] [GFS03] [DDIA17]. Only the arbiter's clock
   counts: requests carry durations.
5. **Admission and share are keyed by the proven owner, never by a name a claim gives itself.**
   An owner is a pane, a plugin, a token, or a local process of the user. A holder is a label
   for the display. This closes two holes at once: a claim that borrows another's ceiling, and
   a caller that splits itself into many names to draw many shares [KayLauder88] [Slurm-FS].
6. **Four bands: `interactive`, `lead`, `scavenger`, `idle`** [Borg15]. No preemption inside a
   band. A band may preempt only the bands below it, and `idle` preempts nothing. `scavenger`
   has a bounded floor: after a long wait it takes the next vacancy for one window, and evicts
   no lead. `idle` has no floor and may wait for ever [sched(7)].
7. **Band ceilings are admission, and are separate from ordering.** Only an owner the config
   names, or an explicit operator claim, reaches `interactive`. Every other owner is capped at
   `lead`. A claim above its ceiling is lowered, never refused.
8. **Priority is the tuple (band, bucket, laxity, affinity, arrival).** The bucket is decayed
   fair-share plus aging, with named weights, in coarse steps [Slurm-MF] [Slurm-FS]. Laxity is
   the deadline less the declared estimate [LiuLayland73] [Mok83]. Affinity prefers a waiter
   whose model is already loaded, for at most the measured cost of a swap
   [SquillanteLazowska93]. On this box a swap costs up to 164 s, so this is the largest single
   gain in the design.
9. **Preempt only when blocked, cooperatively, with a bounded grace** [K8s-Preempt]. The waiter
   holds a reservation. A `scavenger` or `idle` holder cancels its in-flight call when it
   learns it must yield. A `lead` finishes its call and is never cancelled: at the end of its grace the ledger revokes it
   and grants the waiter, and its next renew stops it. Under a
   priority rule that does not preempt, the high class waits for the residual of whatever runs
   [Cobham54]; cancelling removes that residual.
10. **The holder declares how it holds.** `estimate_s` is its expected total hold [Lifka95].
    `yield` is `interruptible` (yield to a waiter of the same band after `max_hold_s`) or `hold`
    (not until the estimate has passed, capped by `max_declared_hold_s`). `interactive` ignores
    both. (Amended 2026-11-22: a third kind, `serve`, is for a long-lived model server; only a
    higher band ends it. See [ADR-0037](0037-allotment-serving-lease.md).)
11. **Leases swap per task, not per call.**
12. **The model server is behind a `Backend` interface, and Ollama is the first
    implementation.** The owner ruled on 2026-11-08: it works with other model servers, and
    Ollama comes first. The interface has a name, `Release` and
    `Resident`. A one-line registry picks the implementation from the `backend` field of the
    card's resource ad. For Ollama, `Release` is the native `POST /api/generate` with
    `keep_alive: 0`, and `Resident` is `GET /api/ps` [Ollama-API]. The next implementations are
    llama.cpp (`POST /models/unload`), llama-swap, vLLM (sleep mode) and MLX. None of them is
    built. A Mac with unified memory will most likely join through llama.cpp or MLX, so this
    interface is what lets a Mac be a resource. A caller never claims a card whose backend it
    cannot release.
13. **The arbiter reads what the backend has loaded. It never loads, unloads or prompts a
    model.** The holder frees the card. The board ruled that a status read is not a model call,
    so the floor stays inside ADR-0020. The ledger's resident record is then ground truth, and
    a stray load is seen.
14. **Cross-host matching runs in the caller,** from resource and job ads with a closed set of
    rank names [Raman98]. There is no expression language.
15. **A machine arbitrates its own card and may offer it to peers under its own guard.** A
    remote owner is capped at `remote_ceiling`, and is refused or asked to yield when the
    host's free RAM is under `min_ram_free_mb`.
16. **One shared Go package, `clients/go/allotment`, outside `internal/`.** Coppice is a
    separate Go module and cannot import an `internal` package of daisugi, and both sides need
    the pure core and the backend interface. `clients/go/pando` and `clients/go/envdefault`
    are placed the same way for the same reason. daisugi reaches the ledger over the wire and
    imports nothing from coppice.
17. **Allotment is its own stage on the module map,** right after "model backend", with the
    rows ledger, peers and hooks. The stage is added to the Python oracle
    (`modules.detect_stages`), so the golden cases stay whole.

## Consequences

- **Buys:** a caller priority no local server offers; one place that shows who holds a card; a
  schema that takes a second machine with no change; a core small enough to state and to
  search; no new daemon and one CLI noun.
- **Costs:** every caller must use a hook. The ledger is one more responsibility for the coppice
  server. A cancelled summary is done again later.
- **Not a security boundary.** Cooperation is the mechanism. A stray `ollama run` is seen but
  not stopped. (Amended 2026-11-10: a stray call did collide with a training job that day.
  `daisugi allotment door` now stands in front of the model server and claims for a caller
  that has no lease, so a call through the server's known port is always in the ledger. The
  door is closed when the ledger is unreachable.) So when the ledger is unreachable, `interactive` and `lead` fail open, and
  `scavenger` and `idle` fail closed. The project's fail-closed rule governs what the warden
  admits. The ledger admits nothing: it orders access to a card that works without it.
- **The handoff bound is conditional.** It holds for a `scavenger` or `idle` holder that uses a
  hook which owns its call. For a lead it covers the grant only, since a lead's call runs on. It
  does not hold for a router stream in flight, for the child of `allotment run`, or
  for a holder that ignores a yield.
- **Each pane is its own owner.** A lead that spawns ten panes has ten accounts. A share tree
  over the delegation tree would close that; it is not built.
- **Forecloses:** a floor module that loads or unloads a model itself, and a single integer
  priority.
- **Go only,** by the owner ruling of 2026-11-06. Two Python edits keep parity whole: the
  config field and the module-map stage. The Rust binary gets the same three display rows and
  no `allotment` command.
- **One trial, single readings.** The live trial of 2026-11-10 ran the ledger on a real
  coppice server and the box's RTX 3080 with Ollama 0.40.7. Every check passed: the unload
  frees the card in about 0.2 s, a dropped call stops in under 0.6 s, a scavenger that obeys
  gives the card up in under a second, one that does not is revoked after its grace, a dead
  holder's lease ends, and a stale release unloads nothing. The times are in
  [the formal statement](../spec/allotment.md), section 6. The default timings are still
  estimates, and the summarizer's call lengths are not measured.
- **Open: one switch cost cannot describe a cold and a warm load.** `switch_cost_s` is 60. A
  cold load took 49 to 57 s and a warm one 3 to 7 s. The order inside a band then overrates
  the cost of a swap to a model that was loaded a moment ago. A cost per model, or a cold and
  a warm value, would fit. Not changed.
- **A waiter learns the card is free only when it claims again.** In the trial a lead
  repeated its claim every 20 s and started 10 and 15 s after the card was free. An
  `interactive` or `lead` waiter now repeats every 2 s, so it starts within about 2 s. This
  is polling: one local call every 2 s for each waiter, and no write. A notice from the
  ledger would remove the wait; it is not built. The 2 s is tested, not yet read on the card.

## Alternatives considered

- **A `flock`'d lease file (pass 1's recommendation).** Rejected: it serves one machine, and the
  owner's ruling of 2026-11-08 widened the scope to several.
- **A separate scheduler daemon.** Rejected: the Borg or Slurm shape for many tenants. The
  evidence does not support it for three consumers.
- **Moving to llama.cpp router mode or llama-swap.** Rejected: static groups or LRU, no dynamic
  priority, a migration off Ollama. llama.cpp's priority PR #22851 closed unmerged.
- **A spooler (`ts`, `gpuq`).** Rejected: a continuous summarizer is not a batch job.
- **SIGSTOP or cgroup freezing.** Rejected: a stopped process keeps its VRAM.
- **ClassAd expressions.** Rejected: a parser for three machines.
- **A fixed cap on every background call.** Rejected: it would cut a call that waits on a cold
  load with nobody waiting for the card. Cancel on yield bounds a call only under contention.
- **Ceilings and shares keyed by the holder's name.** Rejected after the board's review: any
  caller can say any name.
- **A resident record built only from what holders report.** Rejected after the board's review:
  the backend answers in a millisecond, and a report goes stale after a stray load.
- **Two packages, one in each Go module.** Rejected once both sides needed the same core and
  the same backend interface.
- **One ledger on the box for every machine's card.** Rejected by the owner: a laptop off the
  tailnet would lose arbitration of its own card.

## References

- [GrayCheriton89] C. Gray, D. Cheriton. "Leases: An Efficient Fault-Tolerant Mechanism for
  Distributed File Cache Consistency." SOSP 1989.
- [Chubby06] M. Burrows. "The Chubby Lock Service for Loosely-Coupled Distributed Systems."
  OSDI 2006.
- [GFS03] S. Ghemawat, H. Gobioff, S.-T. Leung. "The Google File System." SOSP 2003.
- [DDIA17] M. Kleppmann. *Designing Data-Intensive Applications.* O'Reilly 2017, ch. 8,
  "fencing tokens".
- [Omega13] M. Schwarzkopf, A. Konwinski, M. Abd-El-Malek, J. Wilkes. "Omega: Flexible,
  Scalable Schedulers for Large Compute Clusters." EuroSys 2013.
- [Borg15] A. Verma et al. "Large-Scale Cluster Management at Google with Borg." EuroSys 2015.
- [Raman98] R. Raman, M. Livny, M. Solomon. "Matchmaking: Distributed Resource Management for
  High Throughput Computing." HPDC 1998.
- [KayLauder88] J. Kay, P. Lauder. "A Fair Share Scheduler." CACM 31(1), 1988.
- [Lifka95] D. Lifka. "The ANL/IBM SP Scheduling System." JSSPP 1995 (EASY backfill).
- [LiuLayland73] C. L. Liu, J. W. Layland. "Scheduling Algorithms for Multiprogramming in a
  Hard-Real-Time Environment." JACM 20(1), 1973.
- [Mok83] A. K. Mok. *Fundamental Design Problems of Distributed Systems for the
  Hard-Real-Time Environment.* PhD thesis, MIT, 1983 (least laxity first).
- [Cobham54] A. Cobham. "Priority Assignment in Waiting Line Problems." Operations Research
  2(1), 1954.
- [SquillanteLazowska93] M. Squillante, E. Lazowska. "Using Processor-Cache Affinity
  Information in Shared-Memory Multiprocessor Scheduling." IEEE TPDS 4(2), 1993.
- [Jackson12] D. Jackson. *Software Abstractions: Logic, Language, and Analysis.* Rev. ed., MIT
  Press 2012 (Alloy).
- [sched(7)] Linux manual, `sched(7)`: `SCHED_BATCH`, `SCHED_IDLE`.
- [Slurm-MF] SchedMD. "Multifactor Priority Plugin." Slurm documentation
  (`priority_multifactor.html`).
- [Slurm-FS] SchedMD. "Classic Fairshare Algorithm" (`F = 2^(−U/S)`) and "Fair Tree"
  (`fair_tree.html`).
- [K8s-Preempt] Kubernetes documentation. "Pod Priority and Preemption" (`nominatedNodeName`,
  `preemptionPolicy: Never`).
- [Ollama-API] Ollama. API documentation: `keep_alive`, `GET /api/ps`, unload with an empty
  prompt and `keep_alive: 0`; generation stops when the client disconnects.

The references are as the board's review gave them. They were not fetched again for this ADR.
The two research reports of 2026-11-08 ("pass 1" and "pass 2") are kept outside the repository.
