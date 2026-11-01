/*
 * Allotment: an Alloy 6 model of the lease ledger, of one call for each
 * holder, and of the model server as the set of calls in flight.
 *
 * STATUS: RUN on 2026-11-09 with Alloy 6.2.0, the default solver (SAT4J),
 * at the scopes of the commands at the end. Every command gave the
 * result written beside it there. The results are recorded in
 * docs/spec/allotment.md, section 5. Run it again after any change to
 * the order or to the preemption rule, and record the new results.
 *
 * To run it (Alloy 6, about two and a half minutes):
 *
 *     java -jar org.alloytools.alloy.dist.jar exec -f -t text -o OUT docs/spec/allotment.als
 *
 * The model is written by hand from docs/spec/allotment.md. It is not
 * derived from the Go code, so it checks the design, not the code.
 *
 * What it is for. The ledger alone is small and is held by the property
 * tests in clients/go/allotment. The model adds what those tests cannot
 * reach: the ledger together with a holder and the model server. That
 * composite is where a revoked lease whose call keeps running does its
 * harm. The check L1_Handoff_WithoutCancel must find a counterexample,
 * and L1_Handoff_WithCancel must find none. A search over small scopes
 * finds counterexamples. It proves nothing.
 *
 * What it leaves out, on purpose: time (TTLs, graces, max_hold are
 * events here, not durations), fair-share, buckets, laxity, affinity,
 * the scavenger floor and the RAM guard. The order of the queue is the
 * band, then the arrival. Those rules are held by the Go tests.
 *
 * Names follow docs/spec/allotment.md.
 */
module allotment

open util/ordering[Band] as B
open util/boolean

-- ---------------------------------------------------------------- objects

abstract sig Band {}
one sig Idle, Scavenger, Lead, Interactive extends Band {}

fact BandOrder {
  B/first = Idle
  B/next = Idle -> Scavenger + Scavenger -> Lead + Lead -> Interactive
}

-- An owner is a proven identity. It has a ceiling.
sig Owner { ceiling: one Band }

-- A card has a capacity. Small integers stand for MiB. The capacity is
-- at most 7 because the solver's integers wrap: with 5 bits, 8 + 8 is
-- -16. With cap <= 7, the sum of a card's leases and one more claim is at
-- most 14, so no sum in a reachable state wraps. The real ledger's
-- integers do not wrap at these sizes. Without this bound the first run
-- of I1_Capacity found a false counterexample: two claims of 8 on a card
-- of 8.
sig Card { cap: one Int } { cap > 0 and cap <= 7 }

-- A claim, with the band it was admitted under: the lower of the band
-- it asked for and its owner's ceiling. A claim atom is used once.
sig Claim {
  owner:   one Owner,
  card:    one Card,
  asked:   one Band,
  band:    one Band,
  need:    one Int,
  arrival: one Int
} {
  need > 0
  need <= card.cap
  B/lte[asked, owner.ceiling] implies band = asked else band = owner.ceiling
}

fact DistinctArrivals { all disj a, b: Claim | a.arrival != b.arrival }

-- ------------------------------------------------------------------ state

one sig Ledger {
  var queue:       set Claim,            -- the waiting claims
  var held:        set Claim,            -- the leases, held or yielding
  var yielding:    set Claim,            -- the leases that were asked to yield
  var cooperative: set Claim,            -- of those, the ones asked under the hold rule
  var causedBy:    Claim -> lone Claim,  -- a yielding lease -> the waiter it yields to
  var token:       Claim -> lone Int,    -- the token of a live lease
  var nextToken:   one Int,
  var epoch:       one Int,
  var over:        set Claim             -- claims that are finished
}

-- The model server: the calls in flight, each named by the lease that
-- made it. A call on the card keeps its VRAM until it ends.
one sig Backend { var running: set Claim }

fun used[k: Card]: Int { sum c: Ledger.held & card.k | c.need }

pred fits[c: Claim] { plus[used[c.card], c.need] <= c.card.cap }

-- a is served before b: a higher band, then an earlier arrival.
pred ahead[a, b: Claim] {
  a.card = b.card
  B/gt[a.band, b.band] or (a.band = b.band and a.arrival < b.arrival)
}

-- c is the first waiter of its card.
pred head[c: Claim] {
  c in Ledger.queue
  no w: Ledger.queue | ahead[w, c]
}

-- ---------------------------------------------------------------- frames

pred sameQueue    { Ledger.queue' = Ledger.queue }
pred sameLeases   {
  Ledger.held' = Ledger.held
  Ledger.token' = Ledger.token
  Ledger.nextToken' = Ledger.nextToken
}
pred sameYields   {
  Ledger.yielding' = Ledger.yielding
  Ledger.cooperative' = Ledger.cooperative
  Ledger.causedBy' = Ledger.causedBy
}
pred sameEpoch    { Ledger.epoch' = Ledger.epoch }
pred sameOver     { Ledger.over' = Ledger.over }
pred sameCalls    { Backend.running' = Backend.running }

-- ------------------------------------------------------------ transitions

pred init {
  no Ledger.queue
  no Ledger.held
  no Ledger.yielding
  no Ledger.cooperative
  no Ledger.causedBy
  no Ledger.token
  no Ledger.over
  Ledger.nextToken = 1
  Ledger.epoch = 0
  no Backend.running
}

-- Claim(k, o): a new claim joins the queue.
pred claim[c: Claim] {
  c not in Ledger.queue + Ledger.held + Ledger.over
  Ledger.queue' = Ledger.queue + c
  sameLeases and sameYields and sameEpoch and sameOver and sameCalls
}

-- Grant: the first waiter of a card is granted when it fits. The queue
-- is served strictly in order (I6).
pred grant[c: Claim] {
  head[c]
  fits[c]
  Ledger.queue' = Ledger.queue - c
  Ledger.held' = Ledger.held + c
  Ledger.token' = Ledger.token + c -> Ledger.nextToken
  Ledger.nextToken' = plus[Ledger.nextToken, 1]
  sameYields and sameEpoch and sameOver and sameCalls
}

-- Yield by preemption: the first waiter is blocked, and a lease of a
-- strictly lower band is asked to yield. With cancel on yield, a
-- scavenger or idle holder cancels its call in the same step.
pred preempt[v, w: Claim, cancel: Bool] {
  head[w]
  not fits[w]
  v in Ledger.held - Ledger.yielding
  v.card = w.card
  B/gt[w.band, v.band]
  Ledger.yielding' = Ledger.yielding + v
  Ledger.cooperative' = Ledger.cooperative
  Ledger.causedBy' = Ledger.causedBy + v -> w
  (cancel = True and v.band in Idle + Scavenger)
    implies Backend.running' = Backend.running - v
    else sameCalls
  sameQueue and sameLeases and sameEpoch and sameOver
}

-- Yield under the hold rule: a waiter of the lease's own band gets a
-- turn. It is cooperative, so the holder finishes its call. An
-- interactive lease owes nobody a turn.
pred turn[v, w: Claim] {
  head[w]
  not fits[w]
  v in Ledger.held - Ledger.yielding
  v.card = w.card
  w.band = v.band
  v.band != Interactive
  Ledger.yielding' = Ledger.yielding + v
  Ledger.cooperative' = Ledger.cooperative + v
  Ledger.causedBy' = Ledger.causedBy + v -> w
  sameQueue and sameLeases and sameEpoch and sameOver and sameCalls
}

-- What every end of a lease does to the ledger.
pred endLease[c: Claim] {
  Ledger.held' = Ledger.held - c
  Ledger.yielding' = Ledger.yielding - c
  Ledger.cooperative' = Ledger.cooperative - c
  Ledger.causedBy' = Ledger.causedBy - (c -> Claim)
  Ledger.token' = Ledger.token - (c -> Int)
  Ledger.nextToken' = Ledger.nextToken
  Ledger.over' = Ledger.over + c
  sameQueue and sameEpoch
}

-- Release(token): a holder releases after its call has ended.
pred release[c: Claim] {
  c in Ledger.held
  c not in Backend.running
  endLease[c]
  sameCalls
}

-- Revoke: the grace of a yielding lease ends. The ledger can only mark
-- the lease gone. With cancel on yield a scavenger or idle holder's hook
-- has cancelled the call by now. A lead is never cancelled (board ruling,
-- 2026-11-08), so its call keeps running on the card.
pred revoke[c: Claim, cancel: Bool] {
  c in Ledger.yielding
  endLease[c]
  (cancel = True and c.band in Idle + Scavenger)
    implies Backend.running' = Backend.running - c
    else sameCalls
}

-- Expiry: a holder died. Its connection is gone, and its call with it.
pred expire[c: Claim] {
  c in Ledger.held
  endLease[c]
  Backend.running' = Backend.running - c
}

-- A waiter stops repeating its claim and drops out.
pred dropWaiter[c: Claim] {
  c in Ledger.queue
  Ledger.queue' = Ledger.queue - c
  Ledger.over' = Ledger.over + c
  sameLeases and sameYields and sameEpoch and sameCalls
}

-- A holder starts a call. A holder that was asked to yield starts none.
pred startCall[c: Claim] {
  c in Ledger.held - Ledger.yielding
  c not in Backend.running
  Backend.running' = Backend.running + c
  sameQueue and sameLeases and sameYields and sameEpoch and sameOver
}

pred endCall[c: Claim] {
  c in Backend.running
  Backend.running' = Backend.running - c
  sameQueue and sameLeases and sameYields and sameEpoch and sameOver
}

-- ArbiterStart: the epoch rises. Leases, waiters and tokens are kept.
pred restart {
  Ledger.epoch' = plus[Ledger.epoch, 1]
  sameQueue and sameLeases and sameYields and sameOver and sameCalls
}

-- A tick with nothing due, a renew, or a release or renew with a token
-- that names no live lease: nothing changes (I2).
pred stutter {
  sameQueue and sameLeases and sameYields and sameEpoch and sameOver and sameCalls
}

pred step[cancel: Bool] {
  stutter
  or restart
  or (some c: Claim |
        claim[c] or grant[c] or release[c] or revoke[c, cancel] or expire[c]
        or dropWaiter[c] or startCall[c] or endCall[c])
  or (some v, w: Claim | preempt[v, w, cancel] or turn[v, w])
}

pred system[cancel: Bool] { init and always step[cancel] }

-- ------------------------------------------------------------- invariants

-- I1 Capacity.
assert I1_Capacity {
  system[True] implies always (all k: Card | used[k] <= k.cap)
}

-- I2 Fencing, the part a model with no stale events can state: a token
-- names one lease, tokens are below the next token, and a new lease
-- gets the next token, so no token is given twice.
assert I2_Fencing {
  system[True] implies always {
    all disj a, b: Ledger.held | Ledger.token[a] != Ledger.token[b]
    all c: Ledger.held | one Ledger.token[c] and Ledger.token[c] < Ledger.nextToken
    all c: Ledger.held' - Ledger.held | Ledger.token'[c] = Ledger.nextToken
    Ledger.nextToken' >= Ledger.nextToken
  }
}

-- I3 Bands are admission.
assert I3_Ceiling {
  system[True] implies always (all c: Ledger.held + Ledger.queue | B/lte[c.band, c.owner.ceiling])
}

-- I4 No preemption within a band: a lease that starts to yield does so
-- for a waiter of a strictly higher band, or cooperatively for a waiter
-- of its own band. An interactive lease never yields.
assert I4_NoPreemptionWithinABand {
  system[True] implies always (all v: Ledger.yielding' - Ledger.yielding |
    let w = Ledger.causedBy'[v] {
      one w
      w in Ledger.queue
      v.band != Interactive
      v in Ledger.cooperative' implies w.band = v.band else B/gt[w.band, v.band]
    })
}

-- I5 Idle is idle: an idle claim preempts nobody.
assert I5_IdleIsIdle {
  system[True] implies always (all v: Ledger.yielding' - Ledger.yielding |
    v not in Ledger.cooperative' implies Ledger.causedBy'[v].band != Idle)
}

-- I6 Reservation: a lease is never granted while a claim ahead of it in
-- the order still waits. So capacity a claim caused to be freed goes to
-- it or to a claim ahead of it.
assert I6_Reservation {
  system[True] implies always (all c: Ledger.held' - Ledger.held |
    no w: Ledger.queue - c | ahead[w, c])
}

-- I8 Epoch: the epoch never goes back, and a restart raises it.
assert I8_Epoch {
  system[True] implies always {
    Ledger.epoch' >= Ledger.epoch
    restart implies Ledger.epoch' > Ledger.epoch
  }
}

-- ---------------------------------------------------------------- handoff

-- The card is clean for a lease when no call of a background lease that
-- is gone is still in flight on it. A lead's call may outlive its lease
-- by ruling, so it is left out: the bound for a lead covers the grant.
pred cleanFor[c: Claim] {
  no ((Backend.running & card.(c.card) & band.(Idle + Scavenger)) - Ledger.held)
}

-- L1, the handoff: when an interactive lease is held, its card is
-- clean. With cancel on yield this must hold.
assert L1_Handoff_WithCancel {
  system[True] implies always (all c: Ledger.held | c.band = Interactive implies cleanFor[c])
}

-- The same, with no cancel on yield. THIS CHECK MUST FAIL: the
-- counterexample is a lease revoked at the end of its grace whose call
-- keeps the card. That is hole H2 of the board's review.
assert L1_Handoff_WithoutCancel {
  system[False] implies always (all c: Ledger.held | c.band = Interactive implies cleanFor[c])
}

-- With cancel on yield, no background call outlives its lease.
assert NoCallOutlivesItsLease {
  system[True] implies always (Backend.running & band.(Idle + Scavenger) in Ledger.held)
}

-- ------------------------------------------------------------------ sanity

-- The model can do something: an interactive claim preempts a
-- scavenger, the scavenger is revoked, and the claim is granted. If
-- this run finds no instance, the transitions are over-constrained and
-- every check above passes for nothing.
pred interactiveTakesTheCard {
  system[True]
  some v, w: Claim {
    v.band = Scavenger and w.band = Interactive
    eventually (v in Ledger.yielding and eventually (w in Ledger.held))
  }
}

-- The hold rule is reachable: a lease yields cooperatively to a waiter
-- of its own band. Without an instance, I4's cooperative half would
-- pass for nothing.
pred aSameBandWaiterGetsATurn {
  system[True]
  eventually (some v: Ledger.yielding & Ledger.cooperative | Ledger.causedBy[v].band = v.band)
}

-- A revocation is reachable: a lease that was asked to yield is removed
-- while the waiter still waits, and the waiter is then granted.
pred aDeafHolderIsRevoked {
  system[True]
  some v, w: Claim {
    eventually (v in Ledger.yielding and w in Ledger.queue
      and after (v not in Ledger.held and v in Ledger.over and w in Ledger.queue
        and eventually w in Ledger.held))
  }
}

-- ---------------------------------------------------------------- commands
--
-- Scopes: 3 owners, 2 cards, 4 claims, integers -16..15, traces of up to
-- 8 steps. The results each command must give, and gave on 2026-11-09:
--
--   run   interactiveTakesTheCard     an instance is found
--   run   aSameBandWaiterGetsATurn    an instance is found
--   run   aDeafHolderIsRevoked        an instance is found
--   check I1, I2, I3, I4, I5, I6, I8  no counterexample
--   check L1_Handoff_WithCancel       no counterexample
--   check L1_Handoff_WithoutCancel    A COUNTEREXAMPLE IS FOUND
--   check NoCallOutlivesItsLease      no counterexample
--
-- A run that finds no instance means the transitions are too tight, and
-- every check then passes for nothing.

run interactiveTakesTheCard for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
run aSameBandWaiterGetsATurn for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
run aDeafHolderIsRevoked    for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps

check I1_Capacity               for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check I2_Fencing                for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check I3_Ceiling                for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check I4_NoPreemptionWithinABand for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check I5_IdleIsIdle             for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check I6_Reservation            for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check I8_Epoch                  for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check L1_Handoff_WithCancel     for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check L1_Handoff_WithoutCancel  for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
check NoCallOutlivesItsLease    for 3 Owner, 2 Card, 4 Claim, 5 Int, 8 steps
