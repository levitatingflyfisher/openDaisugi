# Keep the floor alive when memory runs out

Status: built, and tested on fakes. The third proof run on the reference box (10 November
2026) passed all 17 checks. Not installed.

On 10 November 2026 `systemd-oomd` killed the coppice server's unit on the reference box,
twice. Every pane was a child of the server and so in its one cgroup, and all of its
processes died together: 919 the first time. The server came back ten seconds later with
an empty floor.

The memory guard is five things. Each is off until the config turns it on.

## 1. One pane, one cgroup

```toml
# coppice.toml
[memory]
pane_scope = "on"
slice = "app-coppice.slice"
pane_high = "4G"
pane_max = "6G"
pane_swap_max = "2G"

[memory.label.Cedar]
max = "12G"
```

The server starts each pane behind `systemd-run --user --scope`, with `MemoryHigh`,
`MemoryMax` and `MemorySwapMax`. The pane stays the server's child and keeps its
terminal; only its cgroup changes. Past `pane_max` the kernel kills the largest process
in that pane, and no other pane is touched.

- **Past `pane_high` the pane slows hard.** Measured on the reference box: a process
  that took 300 MB under a 150 MB cap was killed in 0.05 s with no `MemoryHigh`, and in
  68 s with `MemoryHigh=100M`. A pane between the two lines can sit there a long time.
  Set `pane_high` close to `pane_max` if a runaway pane should die fast.
- A `[memory.label.<label>]` table gives one pane other caps.
- `pane_cpu_weight` (100) and `pane_oomd` (`avoid`) set the scope's `CPUWeight` and
  `ManagedOOMPreference`. Nothing crashes for CPU, so CPU is weighed and not queued.
- With no `systemd-run` on `PATH` the panes start bare and the server says so on stderr.
- A pane scope is outside the server's cgroup, so systemd does not end it with the
  server. The server ends every pane scope that carries its own tag and belongs to no
  live pane: at start, before any session starts again, and when it closes.
- The pane caps are first numbers from a quiet floor: a pane at rest held 0.3 to 0.4 G.

## 2. A pane comes back by itself

```toml
[recover]
auto = true
order = ["Steward", "Cedar"]
mem_floor_mb = 8000
sleep_after_minutes = 120
```

A pane's record says why it ended (`ended_by`, shown by `coppice pane list --ended`):

| Word | Meaning | Comes back |
|---|---|---|
| `exit` | its process ended by itself | no |
| `server` | it was live when the server stopped | yes, at the next start |
| `memory` | signal 9 that the server did not send | yes, after 30 s |
| `shed` | the floor ended it to free memory (section 4) | yes, when the pressure is down |
| `sleep` | it was quiet for `sleep_after_minutes` (section 2a) | when a send or a timer comes for it |

A pane you close has no record, so it stays closed.

- **After a server stop** the panes come back one at a time: the steward, then the labels
  of `order`, then the rest. The next one starts when the last reads ready (90 s at
  most) and `MemAvailable` is over `mem_floor_mb`. A planned restart brings them back too.
- **Each pane gets one line** through its prompt queue: what happened, that its start-up
  text is a replay, and to run `git status` first.
- **Three kills in a row** for memory and the pane stays down, with a note. A pane that
  lived 30 minutes before a kill starts the count again. Bring a held pane back with
  `coppice pane resume ID`.
- The floor cannot see who sent a signal 9. It reads any signal 9 it did not send as a
  kill for memory.

## 2a. A quiet pane sleeps

A Claude session holds about 290 MB, even when it does nothing. A pane that stays quiet
for `sleep_after_minutes` (120 when the key is absent, 0 turns it off) is ended to free
that memory. Its record stays, ended `sleep`, with its session id. It sleeps only with
`[recover] auto` on, so it can wake.

- **A pane stays awake** while it is the steward, is held down, has no session to resume,
  has not ended its turn (by the warden's or the headless stream's report), reads working
  on its screen (background agents too), waits on a prompt or a question, has prompts
  waiting, has a half-typed line, has a subagent running, or its scope used more than 2 s
  of CPU in the last minute (a job in the background). A pane with no scope of its own
  never sleeps: the floor cannot read its CPU.
- **A send wakes it.** `coppice agent prompt` or `coppice pane run` to its id is kept on
  disk first, then the pane comes back on the same session (`pane.resume`), and what was
  sent follows its wake line in order. A send to the old id after the wake goes to the new
  pane. A timer for its label wakes it too.
- `coppice pane list` names each pane asleep by label, with the time it fell asleep. The
  Status view shows the lead as `asleep since 09:05`.
- A message between Claude Code sessions does not pass through coppice, so it cannot wake a
  pane. Send through coppice to reach a pane asleep.

## 3. Prompts and timers that last

- A prompt that waits for a pane is written to `prompts.json` in the data dir. It follows
  the pane back after a kill or a restart, after the recovery line. A prompt for a pane
  that does not come back is dropped with a note.
- Timers live in the server, in `timers.json`:

```bash
coppice timer add --label Steward --at 04:30 check the daily brief   # every day
coppice timer add --label Larch --every 30m look at the queue
coppice timer add --label Larch --in 2h the build should be done
coppice timer list
coppice timer remove t1
```

  A timer sends its line to the pane with that label, with `{date}` in it replaced by the
  date it fires (YYYY-MM-DD). One that came due while the server
  was down goes once at start, after the panes are back. With no live pane of the label
  it wakes the newest ended one; with none at all it waits ten minutes, then says so.
  A plugin and a named web token may list timers and may not set or remove them.

## 4. The early warning and the order of loss

```toml
[memory]
warn_pressure = 15
shed_pressure = 25
shed_below_mb = 8000
shed_order = ["Ash", "Larch", "Steward"]
```

The server reads the figure oomd reads: `memory.pressure`, `full avg10`, of the user's
`app.slice`. oomd on the reference box acts at 50 % held for 20 s.

- **At `warn_pressure`** the floor gets one line that names the largest pane, and the
  allotment grants no memory until the pressure has stayed low for 30 s.
- **At `shed_pressure`, held for 20 s, with `MemAvailable` under `shed_below_mb`** (8000 MB
  unless set), the floor ends one thing every 10 s and reads the pressure again. Both
  conditions matter: on 11 November one 10-second reading over 25 shed a test suite three
  times while the box had 28 GB free. With that much free, a spike of "full" pressure is a
  few tasks waiting on swap, not a shortage. The order of loss:
  1. a heavy job in a scope of its own that nobody claimed for (a hand-made
     `systemd-run --scope`), the newest first, never its pane;
  2. the pane that is over its own `pane_high`; this kill counts toward its three;
  3. a heavy job run through `daisugi allotment run`, the newest first. It holds a claim the
     ledger granted and keeps to its cap, so it goes after the two above. Its scope is
     named `allotment-<holder>-<pid>`, which is how the floor tells it apart;
  4. whole panes by `shed_order`, first to last. A pane whose label is not listed goes
     before any that is. In one place an idle pane goes before a working one.
- With no `shed_order` the order is the reverse of `recover.order`.
- The floor ends only a job scope or a pane scope. It cannot choose the server or any
  other unit of the machine.
- oomd has three levels and not a list, so it agrees only roughly: a pane scope is
  `avoid`, a job scope has no level. Set `ManagedOOMPreference=omit` on the server unit.
- The early warning runs only with `pane_scope = "on"`.
- Each shed writes one line to the server log, which is the journal:
  `journalctl --user -u coppice-server.service | grep "memory guard:"` shows what was ended,
  the pressure and MemAvailable the floor read. The pane told of a shed job gets the same
  two figures.
- The shedding has run on the floor since 11 November 2026. That night it ended eight small
  jobs with 26 GB free, on single pressure spikes from swap-in; the 20 s hold and
  `shed_below_mb` now stop that.

## 5. Memory in the allotment

```yaml
# the allotment section of the daisugi config
allotment:
  ram_budget_mb: 20000
  ram_reserve_mb: 6000
```

```bash
daisugi allotment run --ram 4G -- flutter test
daisugi allotment run --ram auto -- flutter build apk --release   # 10G, from the table below
# a job that also uses the graphics card names its card size (or its model) too:
daisugi allotment run --band scavenger --vram-mb 7000 --ram 8G -- python sim.py
```

Memory is a card named `ram` in the [allotment](allotment.md) ledger, and the budget is
its size. Several heavy jobs hold it together while their grants fit. A job waits when
its grant does not fit, when the machine would have less than `ram_reserve_mb` free after
it, and while the early warning is on. The order of waiting is the ledger's own, so an
owner's `share` applies.

**Backfill.** When the job at the head of the queue waits for the machine, not for
another job's grant, a later job that fits the budget and the machine's free memory runs
ahead of it. Nobody can give back memory the allotment doesn't hold, so without this one
large claim held every job behind it for days. Backfill stops once the head would fit if
the backfilled jobs ended, so the head waits only for those to end. A head that waits for
other jobs' grants keeps strict order.

- `--ram` alone claims memory and no graphics card. With `--vram-mb`, `--model` or `--gpu`
  as well, `run` claims both, memory first and the card last, and starts the command only
  when both are granted. `--band` alone does not ask for the card.
- `run --ram` starts the command in a scope of its own with `MemoryMax` at the grant,
  `MemorySwapMax=1G` and `CPUWeight=20`. A job that takes more is killed in its scope
  (exit 137) and its pane lives.
- `claim --ram` only claims, for a caller that caps itself.
- A claim that names no card still means the graphics card.
- A job started outside the allotment is held by its pane's cap.
- **How much to ask for.** `--ram auto` takes the grant from a table in the code
  (`clients/go/allotment/grant.go`). The table is measured: the memory peak of every
  capped scope that ended on the reference box from 2 to 10 November 2026, from the
  journal. A grant is the largest peak seen, rounded up with room to spare.

| Kind of job | Runs | Median | Largest | Grant |
|---|---|---|---|---|
| `flutter build apk`, `appbundle`, gradle | 52 | 5.1 G | 8.6 G | 10G |
| the Android emulator | 1 | 6.0 G | 6.0 G | 8G |
| training (`train*.py`, or a script in a `train` folder) | 44 | 3.0 G | 6.0 G | 7G |
| `flutter build web` | 11 | 3.3 G | 4.0 G | 5G |
| `flutter test`, `dart test` | 150 | 1.3 G | 4.0 G | 5G |
| pytest | 34 | 0.1 G | 2.3 G | 3G |
| other `flutter` and `dart` commands | 83 | 0.3 to 0.6 G | 1.5 G | 2G |
| `go test`, `go build`, `go vet` | 229 | 0.3 G | 1.6 G | 2G |
| any other command | | | | 5G |

  - Three `flutter build apk` runs died under a 4 G cap. The emulator and the largest
    training job reached their 6 G cap, so their true need may be more.
  - A training job that the table cannot name by its script (one started through a
    wrapper script, say) gets 5G from `auto`. Give it `--ram 7G`.
  - A benchmark run that asks a model server (Ollama) holds little memory itself: the
    analysis of one such benchmark peaked at 0.6 G. The model's memory is in the server's own
    unit, outside this budget. Give that unit a cap of its own and count it beside the
    budget: on the reference box the unit has reached its cap.

## What to look at

- `coppice server status` says whether each pane has its own scope, whether recovery is
  on, whether the pressure warning holds grants now, which panes are held down, and how
  many timers and kept prompts there are.
- `coppice pane list --ended` shows why each pane ended and whether it is held.
- `journalctl --user -u coppice-server.service | grep "sleep:"` shows each sleep and wake.
- A live pane's scope is a unit named `coppice-pane-...`:
  `systemctl --user list-units 'coppice-pane-*'` lists one for each pane.

## Limits

- The tests use a stand-in for `systemd-run` and a fake machine for the pressure. One
  test of the real cgroup code runs only when asked for.
- A server crash still ends every pane: the server holds the terminals.
- Only a heavy job that runs in its own scope and descends from a pane's process is
  found for shedding.
