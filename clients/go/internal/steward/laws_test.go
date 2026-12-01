package steward

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var ctx = context.Background()

// L1 (S4): a send is on disk before it is acknowledged: a second
// connection that opens the file after Send returns sees the event.
func TestL1ASendIsStoredBeforeItIsAcknowledged(t *testing.T) {
	s, dir := newStore(t)
	id, dup, err := s.Send(SourceLead, "worker", "r-1", "ship the epub")
	if err != nil || dup {
		t.Fatalf("send: %v %v", err, dup)
	}
	other, err := OpenStore(filepath.Join(dir, "steward.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ev, err := other.Event(id)
	if err != nil || ev.Body != "ship the epub" || ev.Status != StatusQueued || ev.Sender != "worker" {
		t.Fatalf("the second connection reads %+v, %v", ev, err)
	}
}

// L2 (S5): the same request id is never stored twice.
func TestL2TheSameRequestIDIsStoredOnce(t *testing.T) {
	s, _ := newStore(t)
	a, dup, err := s.Send(SourceLead, "worker", "r-7", "first")
	if err != nil || dup {
		t.Fatal(err, dup)
	}
	b, dup, err := s.Send(SourceLead, "worker", "r-7", "first, sent again")
	if err != nil || !dup || b != a {
		t.Fatalf("second send: id %d dup %v err %v, want %d true nil", b, dup, err, a)
	}
	evs, _ := s.Events(true)
	if len(evs) != 1 || evs[0].Body != "first" {
		t.Fatalf("events %+v", evs)
	}
	// Two sends without a request id are two events.
	send(t, s, "alder", "x")
	send(t, s, "alder", "x")
	if evs, _ = s.Events(true); len(evs) != 3 {
		t.Fatalf("%d events, want 3", len(evs))
	}
}

// L3 (S7): oldest first, one at a time; a second runner is refused.
func TestL3EventsRunOldestFirstOneAtATime(t *testing.T) {
	s, dir := newStore(t)
	for _, b := range []string{"alpha body", "beta body", "gamma body"} {
		send(t, s, "worker", b)
	}
	m := &fakeModel{answers: []fakeAnswer{{text: block(okBlock)}, {text: block(okBlock)}, {text: block(okBlock)}}}
	r, _, _ := newRunner(s, m)
	for range 3 {
		if out, err := r.RunOnce(ctx); err != nil || out.Status != StatusDone {
			t.Fatalf("run: %+v %v", out, err)
		}
	}
	for i, want := range []string{"alpha body", "beta body", "gamma body"} {
		if !has(m.prompts[i], want) {
			t.Fatalf("call %d did not carry %q", i, want)
		}
	}
	if out, err := r.RunOnce(ctx); err != nil || out.Event != nil {
		t.Fatalf("an empty inbox ran %+v %v", out, err)
	}
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := Lock(dir); !errors.Is(err, ErrRunnerBusy) {
		t.Fatalf("second lock: %v, want ErrRunnerBusy", err)
	}
}

// L4 (S8, S16): a runner that died leaves its event to be run again, with
// its attempts kept; an applied event is finished with no new call and no
// reply sent twice.
func TestL4ACrashedEventIsPickedUpAgain(t *testing.T) {
	s, _ := newStore(t)
	id := send(t, s, "worker", "crash on me")
	ev, _ := s.Claim()
	if ev == nil || ev.ID != id {
		t.Fatal("no claim")
	}
	if _, err := s.bumpAttempt(id); err != nil { // the dead runner's one call
		t.Fatal(err)
	}
	// The runner died here. A new runner reclaims the event and has one call left.
	m := &fakeModel{answers: []fakeAnswer{{err: errors.New("boom")}, {text: block(okBlock)}}}
	r, d, _ := newRunner(s, m)
	out, err := r.RunOnce(ctx)
	if err != nil || out.Event == nil || out.Event.ID != id || out.Status != StatusFailed || m.calls() != 1 {
		t.Fatalf("after a crash: %+v %v, %d calls", out, err, m.calls())
	}
	if len(d.sent) != 0 {
		t.Fatal("a failed event sent a reply")
	}

	// An applied event: the block is stored, one reply was sent, then the runner died.
	id2 := send(t, s, "alder", "apply then crash")
	for {
		ev, _ = s.Claim()
		if ev.ID == id2 {
			break
		}
		_ = s.finish(ev.ID) // the owner notice from the failure above
	}
	wb, _ := ParseWriteback(block(`{"replies": [{"to": "alder", "text": "one"}, {"to": "alder", "text": "two"}], "ledger": [], "notes": [], "summary": "two replies"}`), s.threadExists)
	if err := s.apply(id2, wb); err != nil {
		t.Fatal(err)
	}
	if err := s.markSent(id2, 0, "fake alder"); err != nil {
		t.Fatal(err)
	}
	m2 := &fakeModel{}
	r2, d2, mem := newRunner(s, m2)
	out, err = r2.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.Event(id2)
	if got.Status != StatusDone || m2.calls() != 0 || len(d2.sent) != 1 || !has(d2.sent[0], "two") || mem.nAdds != 1 {
		t.Fatalf("applied event: %+v, %d calls, sent %v, %d adds", got, m2.calls(), d2.sent, mem.nAdds)
	}
	_ = out
}

// L5 (S14, S15): one call per event; one retry; on a second failure the
// event fails and one owner notice is queued. A failed notice queues none.
func TestL5OneCallAndOneRetryThenTheOwnerIsTold(t *testing.T) {
	s, _ := newStore(t)
	// Good at once: one call.
	send(t, s, "worker", "good")
	m := &fakeModel{answers: []fakeAnswer{{text: block(okBlock)}}}
	r, _, _ := newRunner(s, m)
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone || m.calls() != 1 {
		t.Fatalf("good: %+v, %d calls", out, m.calls())
	}
	// Bad, then good: two calls, done.
	send(t, s, "worker", "flaky")
	m.answers = []fakeAnswer{{err: errors.New("timeout")}, {text: block(okBlock)}}
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone || m.calls() != 3 {
		t.Fatalf("flaky: %+v, %d calls", out, m.calls())
	}
	// Bad twice: failed, and a notice for the owner.
	bad := send(t, s, "worker", "doomed")
	m.answers = []fakeAnswer{{err: errors.New("timeout")}, {err: errors.New("timeout again")}}
	out, _ := r.RunOnce(ctx)
	if out.Status != StatusFailed || m.calls() != 5 || !has(out.Reason, "timeout again") {
		t.Fatalf("doomed: %+v, %d calls", out, m.calls())
	}
	evs, _ := s.Events(false)
	var notices []Event
	for _, e := range evs {
		if e.Source == SourceSteward {
			notices = append(notices, e)
		}
	}
	if len(notices) != 1 || !has(notices[0].Body, fmt.Sprintf("Event %d", bad)) || !has(notices[0].Body, "owner") {
		t.Fatalf("notices %+v", notices)
	}
	// The notice fails twice too: it fails, and no notice of a notice.
	m.answers = []fakeAnswer{{err: errors.New("x")}, {err: errors.New("y")}}
	if out, _ = r.RunOnce(ctx); out.Status != StatusFailed || out.Event.Source != SourceSteward {
		t.Fatalf("notice run: %+v", out)
	}
	if evs, _ = s.Events(false); len(evs) != 0 {
		t.Fatalf("left in the inbox: %+v", evs)
	}
	calls, _ := s.Calls(bad)
	if len(calls) != 2 || calls[0].Outcome != OutcomeCallFailed || calls[1].Attempt != 2 {
		t.Fatalf("calls %+v", calls)
	}
}

// bigStore fills a store with many long threads and notes, some holding
// the ids an event will name.
func bigStore(t *testing.T, rng *rand.Rand, n int) *Store {
	s, _ := newStore(t)
	fill(t, s, rng, n)
	return s
}

// fill adds n long threads, and a note for every 20, newer than what the
// store holds.
func fill(t *testing.T, s *Store, rng *rand.Rand, n int) {
	var ops []string
	for i := range n {
		refs := fmt.Sprintf(`["%07x", "cmd-%016x", "\"ruling number %d is a long quoted thing\""]`, rng.Int31(), rng.Int63(), i)
		ops = append(ops, fmt.Sprintf(`{"op": "open", "title": %q, "lead": "lead%d", "next": %q, "refs": %s}`,
			strings.Repeat("t", 150+rng.Intn(50)), i%7, strings.Repeat("n", 300+rng.Intn(100)), refs))
		if len(ops) == 20 {
			seed(t, s, fmt.Sprintf(`{"replies": [], "ledger": [%s], "notes": [%q], "summary": "seeded"}`,
				strings.Join(ops, ","), strings.Repeat("x", 200+rng.Intn(80))))
			ops = nil
		}
	}
}

// L6 (S20): the turn is never over budget, and it still holds every
// heading, and unheld lines when there is room.
func TestL6TheTurnIsNeverOverBudget(t *testing.T) {
	rng := rand.New(rand.NewSource(6))
	for trial := range 6 {
		s := bigStore(t, rng, 40+trial*40)
		caps := DefaultCaps()
		if trial%2 == 1 {
			caps.Ledger, caps.Notes, caps.Recall = 6000, 1500, 1000
		}
		threads, _ := s.Threads(true)
		mem := &fakeMemory{view: strings.Repeat("a view line\n", 10000), recall: strings.Repeat("1\t0.9\thit\n", 5000)}
		body := fmt.Sprintf("about %s and th-%d", threads[rng.Intn(len(threads))].Refs[0], 1+rng.Intn(len(threads)))
		send(t, s, "lead3", body)
		ev, _ := s.Claim()
		notes, _ := s.Notes()
		turn, err := BuildTurn(*ev, DefaultRules, threads, notes, mem, 8, caps)
		if err != nil {
			t.Fatalf("trial %d: %v", trial, err)
		}
		if len(turn.User()) > caps.Budget() {
			t.Fatalf("trial %d: %d bytes over the budget %d", trial, len(turn.User()), caps.Budget())
		}
		for _, h := range []string{"## Rules", "## Event", "## Ledger", "## Notes", viewHead, newerHead, "## Pando recall", "## Write-back"} {
			if !has(turn.Text, h) {
				t.Fatalf("trial %d: no %s", trial, h)
			}
		}
		// Must still: the sender's threads when there is room, and a count
		// of what was left out (S21a).
		if strings.Count(turn.Section("ledger"), "lead=lead3") < 3 || !has(turn.Section("ledger"), "other open threads not shown") ||
			!has(turn.Section("notes"), "other notes not shown") {
			t.Fatalf("trial %d: the ledger or notes section lacks the sender's threads or the count:\n%s%s", trial,
				turn.Section("ledger"), turn.Section("notes"))
		}
	}
	// Small: everything fits, nothing is cut.
	s, _ := newStore(t)
	seed(t, s, `{"replies": [], "ledger": [{"op": "open", "title": "small", "lead": "worker", "refs": []}], "notes": ["the epub build is a small note"], "summary": "s"}`)
	send(t, s, "worker", "is the epub build done?")
	ev, _ := s.Claim()
	threads, _ := s.Threads(true)
	notes, _ := s.Notes()
	turn, err := BuildTurn(*ev, DefaultRules, threads, notes, &fakeMemory{view: "v1\nv2", recall: "r1"}, 8, DefaultCaps())
	if err != nil || !has(turn.Text, "small") || !has(turn.Text, "the epub build is a small note") || !has(turn.Text, "v1\nv2") || !has(turn.Text, "r1") {
		t.Fatalf("small turn: %v\n%s", err, turn.Text)
	}
}

// L7 (S6, S20): the event and the rules are never cut. A body over the
// cap is refused at send; a rules file over its cap at config; and the
// turn holds both whole.
func TestL7TheEventAndTheRulesAreNeverCut(t *testing.T) {
	s, dir := newStore(t)
	caps := DefaultCaps()
	if _, _, err := s.Send(SourceLead, "worker", "", strings.Repeat("b", MaxBody(caps)+1)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("an over-cap body: %v", err)
	}
	rules := filepath.Join(dir, "rules.md")
	if err := os.WriteFile(rules, []byte(strings.Repeat("r", caps.Rules)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"rules": %q}`, rules)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil || !has(err.Error(), "rules") {
		t.Fatalf("an over-cap rules file: %v", err)
	}
	body := strings.Repeat("word ", MaxBody(caps)/5)
	send(t, s, "worker", body)
	ev, _ := s.Claim()
	myRules := strings.Repeat("rule line\n", MaxRules(caps)/10)
	turn, err := BuildTurn(*ev, myRules, nil, nil, &fakeMemory{view: strings.Repeat("v\n", 1e5)}, 8, caps)
	if err != nil || !has(turn.Text, body) || !has(turn.Text, myRules) || len(turn.User()) > caps.Budget() {
		t.Fatalf("turn: %v, %d bytes", err, len(turn.User()))
	}
}

// L8 (S21-S23): every thread or note that holds an id of the event is in
// the turn, with the held form, even when the ledger is crowded.
func TestL8EveryHeldIDReachesTheTurn(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	s, _ := newStore(t)
	full := "4f1c2a9be07d55aa1e3c9b8d7f6a5e4d3c2b1a09"
	seed(t, s, fmt.Sprintf(`{"replies": [], "ledger": [{"op": "open", "title": "the old fix", "lead": "larch", "refs": [%q, "cmd-00ff00ff00ff00ff", "board-9238", "\"no card claims at night\""]}],
		"notes": ["the ruling on drones is in cmd-abcdefabcdef0123"], "summary": "held"}`, full))
	fill(t, s, rng, 300) // the held rows are the oldest: only their ids bring them in
	send(t, s, "worker", `was 4f1c2a9 the fix? see cmd-00ff00ff00ff00ff, board-9238, cmd-abcdefabcdef0123 and the "No card claims at night" rule`)
	ev, _ := s.Claim()
	threads, _ := s.Threads(true)
	notes, _ := s.Notes()
	caps := DefaultCaps()
	caps.Ledger = 3000 // crowded: most threads cannot fit
	turn, err := BuildTurn(*ev, DefaultRules, threads, notes, &fakeMemory{}, 8, caps)
	if err != nil {
		t.Fatal(err)
	}
	ledger := turn.Section("ledger")
	for _, want := range []string{full, "cmd-00ff00ff00ff00ff", "board-9238", `"no card claims at night"`} {
		if !has(ledger, want) {
			t.Fatalf("the ledger section lacks %q:\n%s", want, ledger)
		}
	}
	if !has(turn.Section("notes"), "the ruling on drones is in cmd-abcdefabcdef0123") {
		t.Fatal("the held note is missing")
	}
	if len(turn.Held) != 5 {
		t.Fatalf("held %+v, want 5", turn.Held)
	}
	// Held lines take the room the other sections do not use: a ledger cap
	// of 300 bytes still builds the turn.
	caps.Ledger = 300
	if turn, err = BuildTurn(*ev, DefaultRules, threads, notes, &fakeMemory{}, 8, caps); err != nil || !has(turn.Text, full) {
		t.Fatalf("held lines over the ledger cap: %v", err)
	}
	// When held lines cannot fit in the whole turn, no turn is built.
	var fat []string
	for i := range 20 {
		fat = append(fat, fmt.Sprintf("%q", fmt.Sprintf("\"ruling %d %s\"", i, strings.Repeat("w", 270))))
	}
	for range 6 {
		seed(t, s, fmt.Sprintf(`{"replies": [], "ledger": [{"op": "open", "title": "fat", "lead": "larch", "refs": ["c0ffee1", %s]}], "notes": [], "summary": "fat"}`,
			strings.Join(fat[1:], ", ")))
	}
	send(t, s, "worker", "what is c0ffee1?")
	ev, _ = s.Claim()
	threads, _ = s.Threads(true)
	if _, err := BuildTurn(*ev, DefaultRules, threads, notes, &fakeMemory{}, 8, DefaultCaps()); !errors.Is(err, ErrHeldOverCap) {
		t.Fatalf("held lines over the whole turn: %v", err)
	}
}

// L9 (S10): only an applied write-back changes the ledger; each change is
// logged with its event id; a failed event changes nothing.
func TestL9OnlyTheWriteBackChangesTheLedger(t *testing.T) {
	s, _ := newStore(t)
	id := send(t, s, "worker", "open a thread")
	m := &fakeModel{answers: []fakeAnswer{{text: block(`{"replies": [], "ledger": [{"op": "open", "title": "epub", "lead": "worker", "next": "build", "refs": ["abc1234"]}], "notes": [], "summary": "opened"}`)}}}
	r, _, _ := newRunner(s, m)
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	id2 := send(t, s, "worker", "move it on")
	m.answers = []fakeAnswer{{text: block(`{"replies": [], "ledger": [{"op": "update", "id": "th-1", "state": "waiting-owner", "refs": ["cmd-0123456789abcdef"]}, {"op": "close", "id": "th-1"}], "notes": [], "summary": "closed"}`)}}
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	log, _ := s.ThreadLog(1)
	if len(log) != 3 || log[0].EventID != id || log[1].EventID != id2 || log[2].EventID != id2 || log[2].Op != "close" {
		t.Fatalf("log %+v", log)
	}
	th, _ := s.Threads(true)
	if th[0].State != StateClosed || len(th[0].Refs) != 2 {
		t.Fatalf("thread %+v", th[0])
	}
	// A block that names a missing thread is invalid twice: nothing changes.
	send(t, s, "worker", "bad update")
	bad := block(`{"replies": [], "ledger": [{"op": "update", "id": "th-9", "next": "x"}], "notes": [], "summary": "x"}`)
	m.answers = []fakeAnswer{{text: bad}, {text: bad}}
	if out, _ := r.RunOnce(ctx); out.Status != StatusFailed || !has(out.Reason, "th-9") {
		t.Fatalf("%+v", out)
	}
	if log2, _ := s.ThreadLog(1); len(log2) != 3 {
		t.Fatal("a failed event changed the log")
	}
}

// L10 (S14, S18): a call with no valid block is retried once with the
// reason; nothing is sent before the block is valid; a valid block is
// sent on the first try.
func TestL10NothingIsSentBeforeTheBlockIsValid(t *testing.T) {
	s, _ := newStore(t)
	send(t, s, "worker", "please answer")
	m := &fakeModel{answers: []fakeAnswer{
		{text: "I think we should ship. " + block(`{"replies": [{"to": "worker", "text": "early"}], "notes": [], "summary": "x"}`)},
		{text: block(okBlock)},
	}}
	r, d, _ := newRunner(s, m)
	r.Known = []string{"worker"} // the third run answers the owner notice of the second, to worker (L16)
	out, _ := r.RunOnce(ctx)
	if out.Status != StatusDone || len(d.sent) != 1 || !has(d.sent[0], "Go ahead.") {
		t.Fatalf("%+v sent %v", out, d.sent)
	}
	if !has(m.prompts[1], "Your last answer had no valid write-back block") || !has(m.prompts[1], "`ledger` is missing") {
		t.Fatalf("the retry did not carry the reason:\n%s", m.prompts[1][len(m.prompts[1])-400:])
	}
	// Prose only, twice: nothing sent.
	send(t, s, "worker", "again")
	m.answers = []fakeAnswer{{text: "no block"}, {text: "still no block"}}
	if out, _ = r.RunOnce(ctx); out.Status != StatusFailed || len(d.sent) != 1 {
		t.Fatalf("%+v sent %v", out, d.sent)
	}
	// Valid on the first try: one call, sent.
	send(t, s, "worker", "third")
	m.answers = []fakeAnswer{{text: block(okBlock)}}
	before := m.calls()
	if out, _ = r.RunOnce(ctx); out.Status != StatusDone || m.calls() != before+1 || len(d.sent) != 2 {
		t.Fatalf("%+v", out)
	}
}

// L11 (S12, S19): a note over 280 bytes is refused; 280 is taken.
func TestL11ANoteOver280BytesIsRefused(t *testing.T) {
	s, _ := newStore(t)
	ok := strings.Repeat("é", 140) // 280 bytes
	if _, why := ParseWriteback(block(fmt.Sprintf(`{"replies": [], "ledger": [], "notes": [%q], "summary": "s"}`, ok)), s.threadExists); why != "" {
		t.Fatalf("280 bytes refused: %s", why)
	}
	long := ok + "x"
	if _, why := ParseWriteback(block(fmt.Sprintf(`{"replies": [], "ledger": [], "notes": [%q], "summary": "s"}`, long)), s.threadExists); !has(why, "280") {
		t.Fatalf("281 bytes: %q", why)
	}
	send(t, s, "worker", "note it")
	m := &fakeModel{answers: []fakeAnswer{
		{text: block(fmt.Sprintf(`{"replies": [], "ledger": [], "notes": [%q], "summary": "s"}`, long))},
		{text: block(fmt.Sprintf(`{"replies": [], "ledger": [], "notes": [%q], "summary": "s"}`, ok))},
	}}
	r, _, _ := newRunner(s, m)
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	notes, _ := s.Notes()
	if len(notes) != 1 || notes[0].Text != ok {
		t.Fatalf("notes %+v", notes)
	}
}

// L12 (S16): the summary line goes to Pando once per event, under the
// event's request id.
func TestL12TheSummaryGoesToPandoOnce(t *testing.T) {
	s, _ := newStore(t)
	if _, _, err := s.Send(SourceLead, "worker", "req-12", "x"); err != nil {
		t.Fatal(err)
	}
	m := &fakeModel{answers: []fakeAnswer{{text: block(okBlock)}}}
	r, _, mem := newRunner(s, m)
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	if mem.nAdds != 1 || mem.adds["steward:req-12"] != "told worker to go ahead" {
		t.Fatalf("adds %v", mem.adds)
	}
	// A finished event is never finished again.
	if err := r.finishApplied(ctx); err != nil || mem.nAdds != 1 {
		t.Fatalf("%v, %d adds", err, mem.nAdds)
	}
}

// L14 (S25): the same store and event give the same turn, byte for byte,
// also from a store opened again.
func TestL14TheTurnIsTheSameEveryTime(t *testing.T) {
	rng := rand.New(rand.NewSource(14))
	s := bigStore(t, rng, 120)
	send(t, s, "lead2", "what is th-7 waiting on?")
	ev, _ := s.Claim()
	mem := &fakeMemory{view: strings.Repeat("view\n", 9000), recall: "1\t0.5\tx"}
	build := func() string {
		threads, _ := s.Threads(true)
		notes, _ := s.Notes()
		turn, err := BuildTurn(*ev, DefaultRules, threads, notes, mem, 8, DefaultCaps())
		if err != nil {
			t.Fatal(err)
		}
		return turn.Text
	}
	a, b := build(), build()
	if a != b {
		t.Fatal("two builds differ")
	}
	r, _, _ := newRunner(s, &fakeModel{})
	r.Memory = mem
	c, err := r.Build(*ev)
	if err != nil || c.Text != a {
		t.Fatalf("the runner's build differs: %v", err)
	}
}

// L16: a reply goes to the event's sender, the owner, or a known pane. The
// shadow run of 18 Nov addressed a lead by an old name it found in Pando
// ("fir" for lead-opendaisugi-dc); live, that reply would go nowhere.
// Any other name makes the block invalid, and the retry names who may be
// written to.
func TestL16ARepliesGoesOnlyToTheSenderTheOwnerOrAKnownPane(t *testing.T) {
	s, _ := newStore(t)
	send(t, s, "worker", "done with the epub")
	m := &fakeModel{answers: []fakeAnswer{
		{text: block(`{"replies": [{"to": "fir", "text": "noted"}], "ledger": [], "notes": [], "summary": "x"}`)},
		{text: block(`{"replies": [{"to": "worker", "text": "noted"}, {"to": "owner", "text": "worker is done"}, {"to": "larch", "text": "fyi"}], "ledger": [], "notes": [], "summary": "x"}`)},
	}}
	r, d, _ := newRunner(s, m)
	r.Known = []string{"larch"}
	out, _ := r.RunOnce(ctx)
	if out.Status != StatusDone || len(d.sent) != 3 {
		t.Fatalf("%+v sent %v", out, d.sent)
	}
	if !has(m.prompts[1], `$.replies[0].to: "fir" is not the sender (worker), the owner, or a known pane`) {
		t.Fatalf("the retry did not carry the reason:\n%s", m.prompts[1][len(m.prompts[1])-400:])
	}
}

// L16's other half: the turn names, word for word, who a reply may go to.
// In the second shadow run (18 Nov) the model wrote "cedar" for
// lead-cedar-f2, twice, because the turn gave no list.
func TestL16TheTurnNamesWhoARepliesMayGoTo(t *testing.T) {
	s, _ := newStore(t)
	send(t, s, "lead-cedar-f2", "page is up")
	r, _, _ := newRunner(s, &fakeModel{})
	r.Known = []string{"larch", "worker"}
	evs, _ := s.Events(false)
	turn, err := r.Build(evs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !has(turn.Text, "Write replies only to: lead-cedar-f2 (the sender), owner, larch, worker.") {
		t.Fatalf("turn:\n%s", turn.Text)
	}
}

// pandoView is a Pando view text: a head, the lines in <chat>, a rest.
func pandoView(lines []string) string {
	return "Pando memory: the view of every chat. Fine detail is near now; the past is coarse.\n\n<chat>\n" +
		strings.Join(lines, "") + "</chat>\nNot in the view yet:\n9999: a raw message not summarized yet\n\nAsk line.\n"
}

// viewLines is n view lines of 30 to 500 bytes, named first+1 from first.
func viewLines(rng *rand.Rand, first, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%d+1|%s\n", first+i, measureText(rng, 30+rng.Intn(470)))
	}
	return out
}

// L17 (S20, S20c): the frozen view's section is at most view_bytes, and the
// per-event part (the user turn, a retry included) at most the user cap,
// 24 KiB, over random stores, events, views and the three budgets the
// rerun tries. Must still: L8 holds in each turn, and every line of the
// view is in sight (whole or clipped, by its id) in the system prompt.
func TestL17TheViewFitsItsBudgetAndTheUserTurnIs24KiB(t *testing.T) {
	caps := DefaultCaps()
	if caps.User != 24<<10 || DefaultViewBytes != 64<<10 {
		t.Fatalf("user cap %d, view bytes %d", caps.User, DefaultViewBytes)
	}
	rng := rand.New(rand.NewSource(17))
	for trial := range 9 {
		viewBytes := []int{32 << 10, 64 << 10, 96 << 10}[trial%3]
		lines := viewLines(rng, 0, 100+trial*150)
		mem := &fakeMemory{view: pandoView(lines), recall: strings.Repeat("1\t0.9\ta recall hit, longer than a view line\n", 200)}
		s, _ := newStore(t)
		fill(t, s, rng, trial*40)
		threads, _ := s.Threads(true)
		notes, _ := s.Notes()
		body := measureText(rng, 64+rng.Intn(900))
		if len(threads) > 0 {
			var named []string
			for range 1 + rng.Intn(5) {
				named = append(named, threads[rng.Intn(len(threads))].Refs[rng.Intn(2)])
			}
			body = "about " + strings.Join(named, " and ") + " " + measureText(rng, rng.Intn(4000))
		}
		send(t, s, fmt.Sprintf("lead%d", rng.Intn(7)), body)
		ev, _ := s.Claim()
		turn, err := buildTurn(turnIn{ev: *ev, rules: DefaultRules, threads: threads, notes: notes, mem: mem, k: 8,
			caps: caps, viewBytes: viewBytes})
		if err != nil {
			t.Fatalf("trial %d: %v", trial, err)
		}
		if n := len(turn.Section("view")); n > viewBytes {
			t.Fatalf("trial %d: a view section of %d bytes, over %d", trial, n, viewBytes)
		}
		if n := len(strings.TrimPrefix(turn.WithRetry(strings.Repeat("why ", 5000)), turn.Shared)); n > caps.User {
			t.Fatalf("trial %d: a user turn of %d bytes with its retry, over %d", trial, n, caps.User)
		}
		if n := len(turn.Shared); n > caps.Frame+caps.Rules+viewBytes {
			t.Fatalf("trial %d: a system prompt of %d bytes", trial, n)
		}
		for _, h := range turn.Held {
			if !has(turn.User(), h.Form) {
				t.Fatalf("trial %d: held %q is not in the user turn", trial, h.Form)
			}
		}
		// Every line is in sight when a short form of each fits; past that
		// the oldest go, counted, and the newest stay.
		first := 0
		if len(lines)*minViewLine > viewBytes-1024 {
			if !has(turn.Shared, "oldest lines cut to fit the view budget") {
				t.Fatalf("trial %d: lines were cut with no count", trial)
			}
			first = len(lines) - (viewBytes-1024)/minViewLine
		}
		for i := first; i < len(lines); i++ {
			if !has(turn.Shared, fmt.Sprintf("\n%d+1|", i)) {
				t.Fatalf("trial %d: view line %d of %d is out of sight", trial, i, len(lines))
			}
		}
		if !has(turn.User(), body) || !strings.HasSuffix(turn.Text, turn.Section("event")) {
			t.Fatalf("trial %d: the event is not whole and last", trial)
		}
	}
}

// eventBlock is a valid write-back that answers the owner.
const eventBlock = `{"replies": [{"to": "owner", "text": "Noted."}], "ledger": [], "notes": [], "summary": "noted"}`

// L21 (S20c): the system prompt is the same bytes from one event to the
// next between freezes, and the view is frozen again only on a merge (the
// frozen lines are no longer the view's first lines), after 16 KiB of newer
// lines, or when the newer lines do not fit the user turn. Must still:
// in every call each line of the view is in sight, in the system prompt
// or among the newer lines of the user turn, and no newer line is in both.
func TestL21TheSystemPromptHoldsBetweenFreezes(t *testing.T) {
	rng := rand.New(rand.NewSource(21))
	s, _ := newStore(t)
	m := &fakeModel{}
	r, _, mem := newRunner(s, m)
	r.ViewBytes = 32 << 10
	lines := viewLines(rng, 0, 120)
	step := func(body string) {
		t.Helper()
		mem.view = pandoView(lines)
		send(t, s, "lead-a", body)
		m.answers = append(m.answers, fakeAnswer{text: block(eventBlock)})
		if out, err := r.RunOnce(ctx); err != nil || out.Status != StatusDone {
			t.Fatalf("%+v %v", out, err)
		}
		i := len(m.systems) - 1
		for _, l := range lines {
			id := l[:strings.IndexByte(l, '|')+1]
			inSys, inUser := has(m.systems[i], "\n"+id), has(m.prompts[i], "\n"+id)
			if !inSys && !inUser || inSys && inUser {
				t.Fatalf("call %d: line %s in the system %v, in the user turn %v", i, id, inSys, inUser)
			}
		}
	}
	step("first")
	// Lines of 1 KiB, one an event: the system prompt holds until the
	// newer lines pass 16 KiB.
	grownAt := -1
	for i := range 20 {
		lines = append(lines, fmt.Sprintf("%d+1|%s\n", 1000+i, strings.Repeat("g", 1000)))
		step(fmt.Sprintf("event %d", i))
		n := len(m.systems)
		if m.systems[n-1] != m.systems[n-2] {
			grownAt = i
			break
		}
		if !has(m.prompts[n-1], fmt.Sprintf("\n%d+1|", 1000+i)) {
			t.Fatalf("event %d: the newest line is not in the user turn", i)
		}
	}
	if grownAt != 16 {
		t.Fatalf("the system prompt changed at line %d, want 16 (the 17th KiB)", grownAt)
	}
	// Two events with no change send byte-identical system prompts.
	step("same one")
	step("same two")
	n := len(m.systems)
	if m.systems[n-1] != m.systems[n-2] || m.systems[n-2] != m.systems[n-3] {
		t.Fatal("the system prompt changed with no change to the view")
	}
	// A merge below the fine end freezes again.
	lines = append([]string{"0+2|the first two lines, merged\n"}, lines[2:]...)
	step("after a merge")
	n = len(m.systems)
	if m.systems[n-1] == m.systems[n-2] || !has(m.systems[n-1], "0+2|the first two lines, merged") {
		t.Fatal("a merge did not freeze again")
	}
	// Newer lines that do not fit beside a long event move into the
	// system prompt.
	for i := range 15 {
		lines = append(lines, fmt.Sprintf("%d+1|%s\n", 2000+i, strings.Repeat("h", 1050)))
	}
	step(strings.Repeat("a long event body ", 388))
	n = len(m.systems)
	if m.systems[n-1] == m.systems[n-2] || !has(m.systems[n-1], "\n2014+1|") {
		t.Fatal("newer lines that did not fit stayed out of the system prompt")
	}
	frs, err := s.Freezes()
	if err != nil {
		t.Fatal(err)
	}
	var why []string
	for _, f := range frs {
		why = append(why, f.Reason)
	}
	if strings.Join(why, " ") != "first grown merge room" {
		t.Fatalf("freezes %v", why)
	}
	// The user turns stay in their cap.
	for i, p := range m.prompts {
		if len(p) > DefaultCaps().User {
			t.Fatalf("call %d: a user turn of %d bytes", i, len(p))
		}
	}
}

// B2 (with L17): the smaller caps keep every needed id; the exact-id F1
// of the ledger and notes sections is no lower than at the 120 KiB caps.
func TestB2ExactRecallHoldsAtTheSmallerCaps(t *testing.T) {
	oldF1, oldRecall, oldFailed := exactRecallScore(t, capsOf120K())
	newF1, newRecall, newFailed := exactRecallScore(t, DefaultCaps())
	t.Logf("120 KiB caps: F1 %.3f recall %.3f failed %d; 24 KiB caps: F1 %.3f recall %.3f failed %d",
		oldF1, oldRecall, oldFailed, newF1, newRecall, newFailed)
	if oldFailed != 0 || newFailed != 0 || newRecall < oldRecall || newF1 < oldF1 {
		t.Fatal("the smaller caps lost exact recall")
	}
	// And every needed string, id or whole note, is in the turn word for word.
	exactRecallTurns(t, DefaultCaps(), func(body string, want []string, turn *Turn, err error) {
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		for _, w := range want {
			if !has(turn.Section("ledger")+turn.Section("notes"), w) {
				t.Errorf("%q: the turn lacks %q", body, w)
			}
		}
	})
}

// L19 (S34a): the turn knows what the event needs and not what it does
// not. On the typed set (recall_test.go: 45 events over 200 threads and
// 800 notes, with decoys), the per-event part scores F1 0.9 or better
// overall, and 0.85 or better for each of commit ids, cmd ids, board
// numbers, quoted rulings and names. Every turn is built.
func TestL19TheTurnKnowsWhatTheEventNeeds(t *testing.T) {
	pool, _, _, failed := typedScore(t, DefaultCaps())
	if failed != 0 {
		t.Fatalf("%d turns not built", failed)
	}
	t.Logf("overall P %.3f R %.3f F1 %.3f", pool.All.Precision, pool.All.Recall, pool.All.F1)
	if pool.All.F1 < 0.9 {
		t.Errorf("overall F1 %.3f is under 0.9", pool.All.F1)
	}
	for _, k := range []string{KindCommit, KindCmd, KindBoard, KindRuling, KindName} {
		sc := pool.ByKind[k]
		t.Logf("%s: P %.3f R %.3f F1 %.3f (%d expected)", k, sc.Precision, sc.Recall, sc.F1, sc.Expected)
		if sc.Expected == 0 || sc.F1 < 0.85 {
			t.Errorf("%s F1 %.3f over %d expected is under 0.85", k, sc.F1, sc.Expected)
		}
	}
}

// L18 (S17a): an event whose calls count more tokens than its budget has
// that call marked over-budget, and one owner notice is queued, however
// many of its calls are over. The count is uncached input, cache writes
// and output; cache reads are not counted, and neither is the system
// prompt's own cache write, up to a token a byte of it: the frozen view is
// written on each freeze and each cache expiry, and its size is set by
// view_bytes, not by the event. An event under the budget is left alone.
func TestL18AnEventOverItsTokenBudgetIsMarkedAndTheOwnerTold(t *testing.T) {
	s, _ := newStore(t)
	under := send(t, s, "lead-a", "cheap")
	big := Usage{Input: 20000, CacheRead: 900000, Output: 3000}
	m := &fakeModel{answers: []fakeAnswer{{text: block(eventBlock), usage: &big}}}
	r, _, _ := newRunner(s, m)
	r.MaxEventTokens = 25000
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	calls, _ := s.Calls(under)
	if calls[0].Outcome != OutcomeOK || *calls[0].Tokens != 23000 || *calls[0].Usage != big {
		t.Fatalf("a call with 900k cache reads: %+v", calls[0])
	}
	// The system prompt's own cache write is not counted; a write past it is.
	sys := len(m.systems[0])
	excused := send(t, s, "lead-a", "a fresh freeze")
	m.answers = []fakeAnswer{{text: block(eventBlock), usage: &Usage{Input: 1000, CacheWrite: int64(sys), Output: 500}}}
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	if calls, _ = s.Calls(excused); calls[0].Outcome != OutcomeOK || *calls[0].Tokens != 1500 {
		t.Fatalf("the system's own cache write was counted: %+v", calls[0])
	}
	over := send(t, s, "lead-a", "dear")
	m.answers = []fakeAnswer{{text: "no block", usage: &Usage{Input: 2000, CacheWrite: int64(sys) + 23000, Output: 1000}},
		{text: block(eventBlock), usage: &Usage{Input: 3000}}}
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	calls, _ = s.Calls(over)
	if len(calls) != 2 || calls[0].Outcome != OutcomeInvalid || !has(calls[0].Reason, "26000 tokens, over the event budget of 25000") ||
		calls[1].Outcome != OutcomeOverBudget || !has(calls[1].Reason, "29000 tokens") {
		t.Fatalf("calls %+v", calls)
	}
	evs, _ := s.Events(false)
	var notices []Event
	for _, e := range evs {
		if e.Source == SourceSteward {
			notices = append(notices, e)
		}
	}
	if len(notices) != 1 || !has(notices[0].Body, fmt.Sprintf("Event %d", over)) || !has(notices[0].Body, "29000") ||
		!has(notices[0].Body, "owner") {
		t.Fatalf("notices %+v", notices)
	}
	// The notice's own call over budget queues no notice of a notice.
	m.answers = []fakeAnswer{{text: block(`{"replies": [], "ledger": [], "notes": [], "summary": "told"}`), tokens: 30000}}
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone || out.Event.Source != SourceSteward {
		t.Fatalf("%+v", out)
	}
	if evs, _ = s.Events(false); len(evs) != 0 {
		t.Fatalf("left in the inbox: %+v", evs)
	}
}

// S13a: the call gets the turn's shared part (the rules and the contract)
// as its system text and the rest as its prompt; the retry note goes in
// the prompt.
func TestTheCallCarriesTheSharedPartAsItsSystem(t *testing.T) {
	s, _ := newStore(t)
	send(t, s, "worker", "please answer")
	m := &fakeModel{answers: []fakeAnswer{{text: "no block"}, {text: block(okBlock)}}}
	r, _, _ := newRunner(s, m)
	if out, _ := r.RunOnce(ctx); out.Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	for i := range 2 {
		if !has(m.systems[i], "## Rules") || !has(m.systems[i], "## Write-back") || has(m.prompts[i], "## Rules") ||
			!has(m.prompts[i], "please answer") {
			t.Fatalf("call %d: system %q prompt %q", i, m.systems[i], m.prompts[i])
		}
	}
	if !has(m.prompts[1], "Your last answer had no valid write-back block") {
		t.Fatal("the retry note is not in the prompt")
	}
	calls, _ := s.Calls(1)
	if calls[0].TurnBytes != len(m.systems[0])+len(m.prompts[0]) {
		t.Fatalf("turn bytes %d", calls[0].TurnBytes)
	}
}

// S2: the cut's defaults: four turns a call, 25k tokens an event; a
// budget out of range is refused.
func TestTheConfigDefaultsAreTheCutOnes(t *testing.T) {
	c := DefaultConfig()
	if c.MaxTurns != 4 || c.MaxEventTokens != 25000 || c.Caps != DefaultCaps() {
		t.Fatalf("%+v", c)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"max_event_tokens": 10}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil || !has(err.Error(), "max_event_tokens") {
		t.Fatalf("a budget of 10: %v", err)
	}
}
