# ADR-0033: Allotment, a model's usage limit as a card

- **Status:** Proposed (2026-11-11). Part built: the meter of decision 2, `daisugi allotment
  tokens`, reads the transcripts and reports each model's use over 1 h, 5 h, 24 h and 7 d, and
  the use before each limit hit. It counts the four kinds of token apart; their weights are not
  built. The pace line of decision 4 is in the core (`allotment.Pace`), but nothing uses it yet.
  Not built: the token cards, the limit learned from hits, the pacing of claims, and
  `allotment run --tokens`.
- **Date:** 2026-11-11
- **Builds on:** [ADR-0031](0031-allotment-gpu-lease-ledger.md) (the ledger; a card shared by
  size), [ADR-0032](0032-allotment-reach.md) (reach)

## Context

The floor's agents run on subscription models with a usage limit. On the night of 10 November
the floor hit its limit for one model seven times between 21:03 and 22:01 box time, and every
pane on that model stopped mid-task. The owner ruled the same day that the credit is there to be used. So
the limit hurts in two ways: work stops when it runs out, and credit left at the reset is lost.

What the floor can see, checked on 11 November:

- **Every Claude Code transcript records each reply's model and usage**: input, cache writes,
  cache reads and output tokens. 438 transcripts were touched since 9 November.
- **A limit hit leaves a message in the transcript**: "You've reached your ... limit." with its
  time. That is a measured point where the meter stood at the limit.
- **What it cannot see:** the limit's size, its window, and how the service weighs the four
  kinds of token. From 19:00 to the first hit at 21:03 on 10 November the floor recorded, for
  that model, 3.65 M output, 24.2 M cache-write and 536 M cache-read tokens over 3,060 replies.
  In the 24 hours before 19:00 it recorded 6.4 M output with no hit. So the window is not the
  one the board noted (19:00), or the weights are not the obvious ones. A meter must be
  calibrated from hits, not configured from a guess.
- **What it cannot stop:** an agent's own turns. They go straight from Claude Code to the
  service. The ledger can only hold work that asks it.

The owner's earlier words on this, from a laptop summary of 21 October: "I didn't really mean we
want to autoswitch models ... And maybe auto continue only local workers where possible while
other models pause? And have things that were paused go back in the queue (don't waste
compute ...". And on 8 November: "WHAT THE HECK I DID NOT SAY YOU COULD SWAP THE TREE
SUMMARIZING MODEL".

## Decision

1. **Each limited model is a card,** named `tokens:<model>`, on the arbiter of the machine whose
   panes use it. Its size is the limit, in the meter's units.
2. **The meter reads the transcripts and keeps numbers only:** time, model, and the four token
   counts of each reply, counted once per reply. No text is kept. It reads new lines as they
   are written. The unit is a weighted sum of the four counts; the weights are configuration.
3. **The limit and its window are learned from hits.** At each limit message the meter's sum
   over the configured window is one measurement of the limit. The card's size is the smallest
   such measurement of the last four weeks, until the owner sets one. Two hits in one window
   that disagree mean the window or the weights are wrong, and the floor says so.
4. **The card paces, it does not block.** The pace line is the limit times the share of the
   window that has passed.
   - **Ahead of the line:** claims of band `scavenger` and `idle` on the card wait. `lead` and
     `interactive` work is never held or cut; the floor gets one line.
   - **Behind the line near the end of the window:** the floor gets one line that credit will
     be lost, and waiting `scavenger` and `idle` claims are granted. This is "use our credits".
   - **Out:** every new claim on the card waits until the reset; work on local models goes on.
5. **Work that is planned claims the card:** a fan-out of helpers, a workflow, a sweep
   (`daisugi allotment run --tokens <model>:<estimate> -- ...`). An agent's own turns are
   counted by the meter, not claimed.
6. **The ledger never changes a job's model.** When a card is out, the job waits. A job that
   can run on a local model is a different job, chosen by its lead, not by the ledger.

## Consequences

- The floor sees, in one place, how fast each model's limit is going and when it resets, and
  low-priority work stops spending before the leads' own work runs out.
- Credit near the reset goes to waiting background work instead of being lost.
- The meter counts what the transcripts record. A model used outside Claude Code (the API, the
  router to a cloud model) is not counted until it records its usage the same way.
- The first weeks are calibration. Until two hits agree, the card's size is a measurement with
  one point, and the floor says so.
- Reading transcripts touches every agent's conversation files. The meter keeps four numbers
  per reply and nothing else; a test checks that no text leaves the parser.

## Alternatives considered

- **Ask the service for the remaining limit.** No such interface was found on this box. If one
  appears, it replaces the learned size and the meter stays as the pace.
- **Switch to another model when one runs out.** Ruled out by the owner's ruling above.
- **Block an agent's turns at the limit's edge.** The ledger cannot see or hold them, and
  holding a lead's own work is what the bands forbid.
