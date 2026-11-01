# Golden traces of the allotment ledger

Each `*.jsonl` file is a recorded run of the ledger. `TestGoldenTraces` replays every file from
an empty ledger and compares the effects of every step with the file. The ledger's core is a
pure function, so a trace replays exactly.

The traces are synthetic. They prove the ledger agrees with its statement
([docs/spec/allotment.md](../../../../../docs/spec/allotment.md)). They say nothing about
usefulness on real work.

## File shape

- A line that starts with `#` is a comment. It says what the scenario shows.
- The first JSON line is the header: `{"policy": {...}, "cards": [...]}`. The policy is written
  over the defaults, so only the keys that differ are there. With no `cards`, the trace runs on
  one card, `box` gpu `0`, of 10,000 MiB.
- Every other line is one step: `{"now": ..., "event": {...}, "effects": [...]}`.
- An event and an effect are objects with one key, the kind: `{"claim": {...}}`,
  `{"grant": {...}}`.
- A `start` event is a real restart: the replay writes the ledger to its file form and reads it
  back before the step.

## The traces

| File | What it pins |
|---|---|
| `swap-per-task` | A lease swaps per task. A lead preempts the summarizer, which releases and is told to unload. |
| `lead-preempts-scavenger` | The minimum run window, the grace, and the revocation of a holder that ignores a yield. |
| `interactive-preempts-lead` | A person waits: a lead that declared a hold is still asked to yield. |
| `scavenger-floor` | A floored scavenger counts as a waiter for a lead, takes the vacancy, and has its window. |
| `hold-and-estimate` | A declared hold is capped, and a waiter of the same band is not served before it ends. |
| `affinity-and-switch-cost` | A waiter for the loaded model goes first, for at most the cost of a swap. |
| `offered-card-low-ram` | The guard of an offered card: the remote ceiling, and the host's free RAM. |
| `restart-with-live-leases` | A restart raises the epoch, refreshes every TTL, and keeps tokens rising. |
| `stale-release-is-fenced` | A dead holder's late release unloads nothing. |

## Changing a trace

```bash
go test ./allotment/ -run TestGoldenTraces -update
```

This writes the effects the ledger gives now into every file. **Read the diff of each file line
by line before you commit it.** An update that was not read pins a bug as the expected
behaviour. A changed line needs a reason in the commit message.

To add a trace: write the comment, the header, and one line for each step with
`"effects": []`. Run the update, then read every line it wrote. One of these nine was first
written with a renew that came one second too late; only reading the recorded effects showed
it.

## Keeping a failing property test

A property test that fails names its seed. To keep the failure as a trace, replay that seed
with `genTrace`, write each step with `EncodeTraceLine`, and add the file here.
