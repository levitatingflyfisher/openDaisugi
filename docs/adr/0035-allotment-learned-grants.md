# ADR-0035: Allotment, memory grants learned from runs

- **Status:** Proposed (2026-11-15)
- **Date:** 2026-11-15
- **Builds on:** [ADR-0031](0031-allotment-gpu-lease-ledger.md) (the ledger and its memory
  card)

## Context

A job that runs through `daisugi allotment run --ram auto` claims memory on the memory card,
and its systemd scope is capped at what it claimed. The size comes from a fixed table of kinds
of command (`allotment/grant.go`), measured once, on 2 to 10 November. A kind the table does
not name gets 5 GB.

On 15 November the box ran 660 capped jobs. The median peak was 638 MB, 397 jobs stayed under
1 GB, and one passed 4 GB (the journal's "memory peak" line of each scope). The journal
does not say what each one claimed. But the leads' rule names 5 GB for a heavy job, and a kind
the table does not name gets 5 GB. A job that claims 5 GB and peaks under 1 GB holds four fifths
of its claim idle, and the next heavy job waits for memory that is free. The owner's order of 10
November: "You can do more than one heavy job at a time, but RAM has to be managed."

The table's comment already sets the rule for learning: only a run that ended by itself may
count. A run the floor or the kernel ended stopped early, so its peak says nothing about what
the job needs.

## Decision

1. **A run measures itself.** `allotment run` reads its own scope's `memory.peak` and
   `memory.events` while the command runs. At the end it knows the peak and how the run ended:
   by itself (any exit code), killed at its cap (`oom_kill`), or stopped by a signal.
2. **The release carries the measurement:** the kind of command, the peak in MB, and the end.
   A kind is a short name read from the command: the program's base name, its first word
   that is not an option for a program with subcommands, through `env`, `timeout`, `nice`,
   `uv run`, `python -m` and the like (`go test`, `pytest`, `flutter build`), and a short hash
   of its target words. The targets are the words after that which are not options, by base
   name. So `go test ./...` and `go test ./internal/x` are two kinds: three small runs of one
   package never teach the grant of the whole module, whose run would then die at the cap.
   One test file run from two clones is one kind. The repository's name joins the hash (the
   base name of its origin, which every clone and worktree shares), so `pytest tests` in a
   big repo and in a small one are two kinds. Only the hash is kept, never a path, a name, a
   value or any text of the command.
3. **The ledger keeps, per kind, the last 20 runs** in its file, and drops runs older than 30
   days.
4. **The grant of `--ram auto`:**
   - With three or more runs of the kind that ended by themselves: the largest of their peaks
     × 1.25 + 256 MB, rounded up to 256 MB, at least 512 MB and at most the card's size.
   - Otherwise: the measured table, as today.
   - Either way, never below twice the cap of the kind's last run that was killed at its cap.
     A kill raises the next grant and never lowers it.
5. **A size the caller names stays the caller's.** `--ram 5G` claims 5 GB, as today. The
   learned grant applies to `--ram auto`.
6. **`daisugi allotment grants`** prints each kind's runs, its largest natural peak and the
   grant it gets now.

## Consequences

- Jobs that use little claim little, so more heavy jobs run at once within the same budget.
- A kind whose jobs grow gets a bigger grant after its runs show it. A kind killed at its cap
  gets double, at once.
- The first runs of a new kind still get the table's size, or 5 GB. A kind is one command
  shape, so a new target (another package, the whole suite) is a new kind.
- A pane could report false peaks for a kind. A too-small report makes that kind's next jobs
  die at their cap, which then doubles the grant. A too-large report wastes the budget until 20
  honest runs push it out. Both stay inside the memory card, so neither can exhaust memory.
- The learning helps only callers that use `--ram auto`. The leads' rule should say
  `--ram auto` instead of a fixed size.

## Alternatives considered

- **Learn in each client, in a local file.** A fenced pane cannot write outside its workspace,
  and each pane would learn alone. The ledger already sees every run's lease.
- **Reserve the learned size and cap the scope at the named size.** That lends memory the
  budget does not have, and the budget exists so that nothing is killed for memory.
- **Read the peaks from the journal.** The journal does not say which kind or grant a scope
  had, and reading it takes minutes on this box's disk.
