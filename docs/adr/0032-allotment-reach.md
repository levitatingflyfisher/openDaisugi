# ADR-0032: Allotment, how far a job may go

- **Status:** Proposed (2026-11-11). Built and tested on the branch `privacy-reach-on-47625afb`;
  not reviewed, not installed.
- **Date:** 2026-11-11
- **Builds on:** [ADR-0031](0031-allotment-gpu-lease-ledger.md) (the ledger), point 14 (matching
  runs in the caller) and point 15 (a machine offers its card to peers under its own guard)

## Context

A job can already run on another machine's card: the caller reads the ads of its peers, ranks
the cards, and claims the best one (ADR-0031, point 14). Nothing says which machines a job may
go to. Today every peer is a machine of the household on its tailnet, so this has not
mattered. It will: the long-run plan has rented cards and cloud models in the same ledger.

The household's apps already have a law for this. DomovoiDiscernment ADR-0004: "a degradation
from a private tier to a less private one is a user decision, every time." No fallback chain,
no "smart" routing, so that "what leaves your device" stays statically true. The owner's own
words on a barcode lookup (1 August 2026): "why the freak would barcode lookup touch the
network? how is that 'local first' to you?"

A ledger that picks a place by free memory and resident models would break that law the first
time a less private card was the freest.

## Decision

1. **Every place has a privacy class, and the classes are ordered:** `device` (this machine),
   `house` (another machine of the household), `rented` (a machine the household pays for or
   borrows), `cloud` (a model service). A place is never more private than its class.
2. **Every job has a reach:** the least private class it may run in. A job never runs in a
   place past its reach. There is no fallback: a job with no place inside its reach waits or is
   refused, and the answer says why.
3. **The default reach is `house`.** That is what the ledger does today, so nothing changes
   until a reach is set. Whether any work may go past `house` is the owner's to decide.
4. **An owner rule can lower the reach** (`owners: {pane:<id>: {reach: device}}`). The job's
   reach is the more private of its own and its owner's. A job can lower its reach. It can
   never raise it past its owner's rule.
5. **The caller decides a peer's class from its own config, not from the peer's ad.**
   `peer_places: {URL: rented}`; a peer not listed is `house`. If the ad says a less private
   class than the config, the ad wins: the stricter of the two counts. A peer cannot make
   itself look more private than the caller was told it is.
6. **The arbiter checks too.** An arbiter knows its own class toward its peers (`place`,
   default `house`). It refuses a remote claim whose reach does not include its class. So the
   law holds even against a caller with a wrong config: the check is on both sides of the wire.
7. **The filter is one function.** Matching keeps only the places inside the reach before it
   ranks. Ranking never sees a place it may not choose, so no rank can pick one.

## Consequences

- The law holds by construction for every job that goes through the ledger. A program that
  calls a cloud model straight, with no claim, is outside it; the door covers only the local
  model server.
- A job with reach `device` never leaves its machine, even when the local card is busy and a
  peer's is free. It waits. That is slower, and it is the point.
- Two new config keys (`peer_places`, `place`), one new owner field (`reach`), one new claim
  field (`reach`). Old callers send no reach and get `house`, as before.
- `rented` and `cloud` places do not exist yet. The classes are defined now so that the first
  one to arrive cannot arrive without them.

## Alternatives considered

- **A privacy flag on the job only** (private or not). Two levels cannot say "the house's
  machines, but no rented card".
- **Let the router decide.** The router picks a model; picking the place too would put the
  law in a second place. ADR-0031 already puts matching in the caller's client, so the filter
  goes there.
- **Trust the peer's ad for its class.** A rented or compromised machine could then claim to
  be `house`. The caller's config is what the owner wrote; the ad can only make a place look
  less private, never more.
