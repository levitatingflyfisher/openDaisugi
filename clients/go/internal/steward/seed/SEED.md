# SEED: the pure Pando R2 steward

This file holds the goal and the decisions that came from it. The spec is in SPEC.md; the
checkable rules are in LAWS.md.

## The goal (18 Nov 2026)

A steward that runs on Pando R2 alone and works without gaps. Build it whole: finished,
polished and tested through. Spend tokens with care.

## Why

The floor's steward is one long Claude Code session. Each turn carries about 469k
tokens of context, measured on 13 Nov. Most of it is old conversation the turn does not need,
and the session forgets what fell out of its window anyway.

The pure steward has no session. Each event (a lead's message, a timer, an owner line)
starts one fresh model call, built from a small turn that holds what the event needs. When the
call ends, the runner writes the results back, and nothing else stays in memory. Pando R2
is the memory of conversations; one SQLite file is the steward's working state.

## Decisions (18 Nov 2026)

1. **One event, one fresh call.** No session. A turn built the same way every time.
2. **Go, in openDaisugi:** `clients/go/internal/steward`, run as
   `daisugi steward serve | send | run-once | ledger | inbox | shadow`. Go only, like
   `allotment` and `job`.
3. **State in one SQLite file** in the steward's state folder: the inbox, the ledger, the
   notes, the replies and the call log.
4. **BitterPhoenix for the runner.** The runner and the turn builder can be regenerated
   from SPEC.md and LAWS.md by a new model and compared. The store's tables and the
   write-back block are fixed contracts and are not regenerated.
5. **The memory is Pando R2.** The turn reads its view and a recall on the event's words
   and ids. The call's summary line goes back in with `pando.Add`.
6. **Exact recall is tested.** A commit id, a cmd id or a quoted owner ruling that the
   ledger or the notes hold reaches the turn word for word. A model is never needed to
   check that.
7. **Side by side before the switch.** `daisugi steward shadow` replays the messages the long
   session received, drafts replies and sends nothing. The owner says yes before the switch,
   because the steward is a shared service.

## Rulings made while building (18 Nov 2026)

- Replies reach a lead's pane through `coppice pane send-text`, which any shell on the box
  can run. Every reply is first written to `outbox/<to>/<event>-<n>.md`, so a reply is
  never lost when coppice is down. A reply to the owner goes to `coppice floor note`.
- The valid write-back block is stored and the ledger changes are applied in one
  transaction before any reply goes out. A runner that dies after that point finishes the
  event without a second call and without sending a reply twice.
- `shadow --dry` makes no model call at all: it extracts the messages and builds each turn,
  so the turn sizes can be checked for nothing. Without `--dry` it drafts with the model.
  Shadow never delivers and never writes to Pando.

## The cut of 18 Nov 2026 (cut card rows 1 to 4, approved by the board)

The goal of the cut: fast, through the API, and very light on tokens, with the single pure
Pando R2 turn on. The turn holds what the event needs and nothing it does not, and the
context never grows without bound.

The measured fact: steward turns cost about 1.5 bytes a token (a 45 KB shadow turn cost
29.6k tokens). The old caps summed to 120 KiB, about 80k tokens, where this file said 30k.

1. **The turn fills by need.** The threads and notes that hold the event's ids, the
   sender's threads, the notes that share words with the event, recall and a short view
   tail; one count line for the rest (S21a).
2. **24 KiB a turn, 6 KiB a simple event** (about 16k and 4k tokens), with exact recall
   kept (S20, L17). The simple-event cap was dropped on 19 Nov; see below.
3. **The real call drops Claude Code's defaults:** its own short system prompt, only the
   configured tools, no MCP server, four turns, and 25k tokens an event before the owner
   is told (S13a, S17a, L18).
4. **The shared part first.** The rules and the contract lead the turn and go as the
   call's system text, so the prompt cache can reuse them; the event comes last (S20a).

## The view turn of 19 Nov 2026 (the lead's card, approved)

The owner, 18 Nov, on the cut: the turn had missed the Pando R2 memory build "based on
OptChat". The foreman's design (docs/plans/2026-09-24-omarchy/design-foreman.md, M3 and
M3c) says the view is the memory: every turn carries a fixed-size view of the whole chat,
fine near now and coarse in the past, so the steward knows the shape of everything without
having to think to search; zoom and date drill down; recall is an extra. The cut had made
the view a 1.5 KiB tail and filled the turn from threads and recall hits: a chat with a
search box.

1. **The foreman's cache layout.** System prompt: the steward line, the rules, the
   contract and the frozen view at `view_bytes` (64 KiB). User turn: the view's newer
   lines, the ledger slice, the notes, recall and the event last (S20, S20c).
2. **The freeze rule of M3c.** The view is frozen again only on a merge, after 16 KiB of
   newer lines, or when the newer lines no longer fit the user turn, so consecutive events
   send byte-identical system prompts (L21).
3. **The 24 KiB cap is on the user turn.** The simple-event cap goes: a simple event still
   needs the fine end of the view (L17).
4. **The live call gets Pando's zoom and date,** read only, and so does the shape run; the
   shadow gets no tools (S13a, S36).
5. **Cost is priced, with the cache.** Each call keeps its four token counts; `steward cost`
   prices them (S17b). The event budget counts input, cache writes and output, not cache
   reads and not the system prompt's own cache write (S17a, L18).
6. **"Knows the shape" is tested** by the shape run: plain answers from the view, with zoom
   and date for detail, scored by kind, with where each call zoomed and what the run cost
   (S36). The question set is written apart, blind to this code.
   Exact-recall F1 stays as a second score (L19).
7. **The view budget is chosen by test:** shadow and shape take `--view-bytes`, so one rerun
   tries 32, 64 and 96 KiB.

Rulings made while building (the lead's helper, 19 Nov 2026):

- Pando's view can be larger than `view_bytes` (its own bounds are 64 to 128 KiB), and a
  coarser view needs merges, which are model calls. The steward fits the frozen lines to
  the budget by clipping the longest lines first, all to one length, so every line keeps
  its id and the start of its text and the whole chat stays in sight. Setting Pando's own
  ViewMin and ViewMax at the budget would give real summaries in place of clipped ones.
- `pando serve --lookup` lists zoom and date only; the live call's server is that.
- The shape run asks every question in one store on one frozen view, for a plain answer
  with no write-back, so the cache is written once a run and no answer reaches the next
  question (18 Nov: the fair test the owner asked for).
- ScoreTurn now finds a hyphenated lead name whole (a regression test pins it).
