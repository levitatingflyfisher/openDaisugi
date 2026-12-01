# ADR-0037: Allotment, a serving lease for a model server

- **Status:** Proposed (2026-11-22)
- **Date:** 2026-11-22
- **Builds on:** [ADR-0031](0031-allotment-gpu-lease-ledger.md) (decision 10, how a holder
  holds)

## Context

A model server that runs for hours, such as a llama-server for the night's Pando drain, held
the card through `allotment run` with an `interruptible` lease. On 21 November it was asked to
yield after about two hours while no Payments job waited. Under the hold rule (`turn` in
`allotment/preempt.go`) a lease held past its limit owes a turn to any waiter of its own band.
For an `interruptible` lease the limit is `max_hold` (30 minutes); `--hold` would only have
moved it to the estimate, capped at `max_declared_hold` (2 hours). So any scavenger claim on
either of the server's cards, the card or the memory card, could stop it.

The code rules out the drain's own claim in the default setup: a Pando profile claims the card
only when its base URL is the allotment's `endpoint` (`pandocmd.go`, `onCard`), and the server
is on 8091, not on the door's 11435. If the config names 8091 as the endpoint, the drain does
claim, and then it asks its own server to yield. The ledger kept no history of yields, so the
waiter of 21 November cannot be named.

A server is not a job. It has no planned end, and the callers it serves are of its own band.
The hold rule exists so that one job does not keep the card from another job of its band for
ever. For a server that is the purpose.

## Decision

1. **A third yield kind, `serve`,** for a long-lived model server. A claim of yield `serve`
   names the endpoint it serves (`serves`, an http URL). Only such a claim may name one.
2. **The hold rule skips a serving lease.** A waiter of its own band never asks it to yield,
   and nor does a floored scavenger for a serving lead. A higher band preempts it as it
   preempts any lease below it. The RAM guard of an offered card applies as before.
3. **Admission drops a serving claim's estimate.** A server has no planned end, so
   `max_declared_hold` does not apply and status foresees no release for it.
4. **A caller of a served endpoint makes no claim.** Before it claims, the leaser reads the
   status. When a serving lease or a waiting serving claim names the same scheme, host and
   port, the call goes ahead with no claim, and any place the leaser kept is given up.
5. **`allotment run --serve URL`** makes both of a run's claims, the card and the memory,
   serving claims. Status shows the lease as `SERVING` with its endpoint.
6. **The ledger keeps the last 50 yields** with the time, the yielding lease (holder, band,
   kind, time held), the waiter (holder, band) and the rule (`preempt`, `hold` with its limit,
   `low_ram`). They are in the ledger file and the status, the coppice server logs each one,
   and `daisugi allotment status --yields N` prints the last N.

## Consequences

- A server under `--serve` runs until a higher band needs the card or the memory, or until it
  stops. A drain that uses it waits for nothing.
- Other scavenger and idle work cannot have the card while a scavenger server runs. The
  scavenger floor (L3) no longer bounds their wait. That is the choice made by starting the
  server, and stopping the server ends it.
- A lead job that runs short of memory still preempts the server's memory lease, so a busy
  day of heavy builds can stop the server. That is the existing order of bands, unchanged.
- A serving claim is honoured from any owner whose ceiling allows its band. A caller could
  name an endpoint it does not serve, and a caller of that endpoint would then skip its claim.
  The allotment is cooperative (ADR-0031), and the door still gates its own endpoint.
- Each claim on the allotment's endpoint costs one more local status read.
- A ledger file with the new fields cannot be read by an older binary; it is moved aside and
  the ledger starts empty, as for any unknown field.

## Alternatives considered

- **`--hold` with a long `max_declared_hold`.** The hold rule would still fire at the end, and
  a longer cap would also let any job hold for that long.
- **A renew that extends the estimate.** A server would renew for ever: the same rule as
  `serve`, hidden in a timer.
- **Only skip the drain's claim.** That fixes the case of the endpoint set to 8091 and leaves
  the server open to every other scavenger claim, which is what the code allows in the
  default setup.
