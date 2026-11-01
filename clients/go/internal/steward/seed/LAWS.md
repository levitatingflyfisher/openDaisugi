# LAWS: the pure steward

Each law is one rule a machine checks, with its test in `clients/go/internal/steward`
(`laws_test.go` unless named). A build session never edits a law or its test. Run them:
`go test ./internal/steward/ -run 'TestL[0-9]'`.

| Id | Law | Spec | Test |
|---|---|---|---|
| L1 | A send is stored on disk before it is acknowledged. | S4 | `TestL1ASendIsStoredBeforeItIsAcknowledged` |
| L2 | The same request id is never stored twice. | S5 | `TestL2TheSameRequestIDIsStoredOnce` |
| L3 | Events run oldest first, one at a time; a second runner is refused. | S7 | `TestL3EventsRunOldestFirstOneAtATime` |
| L4 | A crash leaves a running event to be picked up again, attempts kept; an applied event is finished without a new call. | S8, S16 | `TestL4ACrashedEventIsPickedUpAgain` |
| L5 | One call per event; a failed call is retried once; a second failure fails the event and queues one owner notice. | S14, S15 | `TestL5OneCallAndOneRetryThenTheOwnerIsTold` |
| L6 | The user turn is never over its budget. | S20 | `TestL6TheTurnIsNeverOverBudget` |
| L7 | The event and the rules are never cut: an over-cap body is refused at send, an over-cap rules file at config. | S6, S20 | `TestL7TheEventAndTheRulesAreNeverCut` |
| L8 | Every thread or note that holds an id of the event is in the turn with the held form, word for word; held lines may use the whole turn's room, and only when they pass it is no turn built. | S21–S23 | `TestL8EveryHeldIDReachesTheTurn` (and the exact-recall cases in `recall_test.go`) |
| L9 | Only an applied write-back changes the ledger, and every change is logged with its event id. | S10 | `TestL9OnlyTheWriteBackChangesTheLedger` |
| L10 | A call with no valid block is retried once with the reason; nothing is sent before the block is valid. | S14, S18 | `TestL10NothingIsSentBeforeTheBlockIsValid` |
| L11 | A note over 280 bytes is refused. | S12, S19 | `TestL11ANoteOver280BytesIsRefused` |
| L12 | The summary line goes to Pando once per event. | S16 | `TestL12TheSummaryGoesToPandoOnce` |
| L13 | Shadow never delivers and never writes to Pando. | S32 | `TestL13ShadowSendsNothing` (`shadow_test.go`) |
| L14 | The same store and event give the same turn, byte for byte. | S25 | `TestL14TheTurnIsTheSameEveryTime` |
| L15 | A reply is in the outbox before coppice is asked to deliver it, and a coppice failure loses no reply. | S26 | `TestL15AReplyIsInTheOutboxFirst` (`deliver_test.go`) |
| L16 | A reply goes only to the event's sender, the owner, or a lead with a pane; any other name makes the block invalid and the retry says who may be written to. | S18 | `TestL16ARepliesGoesOnlyToTheSenderTheOwnerOrAKnownPane` |
| L17 | The frozen view's section is at most `view_bytes`; the user turn is at most 24 KiB, a retry included; the system prompt at most frame, rules and `view_bytes`; at 32, 64 and 96 KiB over random stores, events and views. The 24 KiB user turn keeps every needed id, with exact-id F1 no lower than at the 120 KiB caps. | S20, S20c, S21a | `TestL17TheViewFitsItsBudgetAndTheUserTurnIs24KiB`, `TestB2ExactRecallHoldsAtTheSmallerCaps` |
| L18 | An event whose calls count more tokens than `max_event_tokens` (uncached input, cache writes and output; not cache reads, nor the system prompt's own cache write up to a token a byte) has the call that took it over marked, and one owner notice is queued; a notice queues none. | S17a | `TestL18AnEventOverItsTokenBudgetIsMarkedAndTheOwnerTold` |
| L19 | The turn knows what the event needs and not what it does not: on the typed set (45 events over 200 threads and 800 notes, with decoys), the ledger and notes sections score F1 0.9 or better overall and 0.85 or better for each of commit ids, cmd ids, board numbers, quoted rulings and names. | S21a, S21b, S34a | `TestL19TheTurnKnowsWhatTheEventNeeds` (the set is in `recall_test.go`) |
| L20 | `note-open` never writes: over every name, refused or not, and a config with no `memory_dir`, the state folder, the memory folder and the data home keep the same files, sizes, mtimes and bytes, and a missing state folder is not made. A refused name exits 2; the print is cut at 8 KiB with a line that says so. | S35 | `TestL20NoteOpenNeverWrites` (`internal/cli/stewardnote_test.go`) |
| L21 | The system prompt is byte-identical from one event to the next between freezes; the view is frozen again only when there is none, on a new budget, on a merge, after 16 KiB of newer lines, or when the newer lines do not fit the user turn; every freeze is stored with its reason. | S20a, S20c | `TestL21TheSystemPromptHoldsBetweenFreezes` |
| L22 | The cost report prices each call's input, cache writes, cache reads and output at the config's prices, per event and in all; a call with no usage is counted as unknown, never as free. | S17b | `TestTheCostReportPricesEachKindOfToken` (`cost_test.go`) |
| L23 | A shape run's questions share one store and one system prompt, byte for byte; each turn is plain (no write-back, recall, ledger or notes), one call with no retry, and writes no ledger, note or reply; the answer is scored by kind, with where the call zoomed and the priced cost. | S36 | `TestShapeAsksEachQuestionForAPlainAnswerInOneStore`, `TestShapeScoresWhereTheCallZoomedAndWhatItCost` (`shape_test.go`) |

Paired "must still" checks, so a law is not met by doing nothing:

- With L6 and L7: the turn still holds every section's heading, the ledger still holds the
  sender's threads when there is room, and both sections count what they leave out
  (`TestL6...`).
- With L19: every turn of the set is built, and recall is in the F1, so a turn that drops
  what the event needs fails as surely as one that carries noise (`TestL19...`).
- With L17: L8 holds in every random turn, the event is whole and last, and every line of
  the view is in sight by its id while a short form of each fits; past that, the cut is
  counted and the newest lines stay (`TestL17...`).
- With L21: in every call each view line is in the system prompt or among the user turn's
  newer lines, never both and never neither (`TestL21...`).
- With L10: a valid block is still delivered and applied on the first try (`TestL10...`).
- With L13: shadow still drafts one reply file per reply (`TestL13...`).
