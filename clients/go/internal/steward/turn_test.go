package steward

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// S21: the ids in a text; a cmd id's hex is not a commit id.
func TestExtractIDsFindsEachKindOnce(t *testing.T) {
	got := ExtractIDs(`fix 1a2b3c4 and 1a2b3c4 again; cmd-0123456789abcdef; board-9171; th-12; the “owner said this one” and "keep it simple, always"; short "abc"`)
	want := []ID{{KindCommit, "1a2b3c4"}, {KindCmd, "cmd-0123456789abcdef"}, {KindBoard, "board-9171"},
		{KindThread, "th-12"}, {KindRuling, "keep it simple, always"}, {KindRuling, "owner said this one"}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for _, w := range want {
		found := false
		for _, g := range got {
			found = found || g == w
		}
		if !found {
			t.Fatalf("%v missing from %v", w, got)
		}
	}
}

// S22: how a ref holds an id.
func TestHeldInMatchesPrefixesQuotesAndExactIDs(t *testing.T) {
	cases := []struct {
		text string
		id   ID
		want string
	}{
		{"merged 1a2b3c4d5e6f", ID{KindCommit, "1a2b3c4"}, "1a2b3c4d5e6f"},
		{"1a2b3c4", ID{KindCommit, "1a2b3c4d5e6f"}, "1a2b3c4"},
		{"1a2b3c5", ID{KindCommit, "1a2b3c4"}, ""},
		{"cmd-0123456789abcdef", ID{KindCommit, "0123456789abcdef"}, ""},
		{`"No card claims  at night"`, ID{KindRuling, "no card claims at night"}, `"No card claims  at night"`},
		{`"no card claims at night, ever"`, ID{KindRuling, "no card claims at night"}, `"no card claims at night, ever"`},
		{"board-9171 and board-9172", ID{KindBoard, "board-9172"}, "board-9172"},
		{"th-123", ID{KindThread, "th-12"}, ""},
	}
	for _, c := range cases {
		if got := heldIn(c.text, c.id); got != c.want {
			t.Errorf("heldIn(%q, %v) = %q, want %q", c.text, c.id, got, c.want)
		}
	}
}

func turnFor(t *testing.T, s *Store, sender, body string, mem Memory) Turn {
	t.Helper()
	send(t, s, sender, body)
	ev, _ := s.Claim()
	threads, _ := s.Threads(true)
	notes, _ := s.Notes()
	turn, err := BuildTurn(*ev, DefaultRules, threads, notes, mem, 8, DefaultCaps())
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

// S20, S21a: a closed thread is shown only when it holds an id of the
// event; the sender's threads are shown and other leads' are only counted.
func TestTheLedgerSectionShowsClosedThreadsOnlyWhenHeld(t *testing.T) {
	s, _ := newStore(t)
	seed(t, s, `{"replies": [], "ledger": [
		{"op": "open", "title": "closed one", "lead": "alder", "refs": ["abcdef1"]},
		{"op": "open", "title": "worker's", "lead": "worker"},
		{"op": "open", "title": "alder's", "lead": "alder"}], "notes": [], "summary": "s"}`)
	seed(t, s, `{"replies": [], "ledger": [{"op": "close", "id": "th-1"}], "notes": [], "summary": "s"}`)
	ledger := turnFor(t, s, "worker", "hello", &fakeMemory{}).Section("ledger")
	if has(ledger, "closed one") {
		t.Fatalf("an unheld closed thread is shown:\n%s", ledger)
	}
	if !has(ledger, "worker's") || has(ledger, "alder's") || !has(ledger, "(1 other open thread not shown") {
		t.Fatalf("the ledger is not the sender's threads and a count:\n%s", ledger)
	}
	if ledger = turnFor(t, s, "worker", "what about abcdef1?", &fakeMemory{}).Section("ledger"); !has(ledger, "closed one") {
		t.Fatalf("a held closed thread is missing:\n%s", ledger)
	}
}

// S21a: the turn holds what the event needs: held lines, the sender's
// threads, and notes that share two words with the event. Everything else
// is one count line, however big the store.
func TestTheTurnFillsByNeed(t *testing.T) {
	s, _ := newStore(t)
	var ops []string
	for i := range 40 {
		ops = append(ops, fmt.Sprintf(`{"op": "open", "title": "work item %d of %s", "lead": %q, "refs": []}`, i,
			[]string{"worker", "alder", "larch", "maple"}[i%4], []string{"worker", "alder", "larch", "maple"}[i%4]))
	}
	seed(t, s, `{"replies": [], "ledger": [`+strings.Join(ops[:20], ",")+`], "notes": [], "summary": "s"}`)
	seed(t, s, `{"replies": [], "ledger": [`+strings.Join(ops[20:], ",")+`], "notes": ["the epub build for trefoil is green", "larch moved the card queue", "unrelated words only"], "summary": "s"}`)
	turn := turnFor(t, s, "worker", "is the trefoil epub out yet?", &fakeMemory{})
	ledger, notes := turn.Section("ledger"), turn.Section("notes")
	if strings.Count(ledger, "lead=worker") != 10 || has(ledger, "lead=alder") || !has(ledger, "(30 other open threads not shown") {
		t.Fatalf("ledger:\n%s", ledger)
	}
	if !has(notes, "the epub build for trefoil is green") || has(notes, "card queue") || !has(notes, "(2 other notes not shown)") {
		t.Fatalf("notes:\n%s", notes)
	}
}

// S20a: the rules, the write-back contract and the frozen view come
// first and are the same bytes for every event under one view, so they
// can be the call's system prompt and its cache; the event comes last.
func TestTheSharedPartComesFirstAndTheEventLast(t *testing.T) {
	s, _ := newStore(t)
	a := turnFor(t, s, "worker", "first event", &fakeMemory{view: "v1"})
	b := turnFor(t, s, "alder", "second event", &fakeMemory{view: "v1"})
	if a.Shared == "" || a.Shared != b.Shared || !strings.HasPrefix(a.Text, a.Shared) {
		t.Fatalf("shared parts differ or do not lead:\n%q\n%q", a.Shared, b.Shared)
	}
	if !has(a.Shared, "## Rules") || !has(a.Shared, "## Write-back") || !has(a.Shared, "<chat>\nv1\n</chat>") ||
		has(a.Shared, "first event") {
		t.Fatalf("shared:\n%s", a.Shared)
	}
	last := a.Sections[len(a.Sections)-1]
	if last.Name != "event" || !strings.HasSuffix(a.Text, last.Text) || !has(last.Text, "first event") {
		t.Fatalf("the event is not last: %q", last.Name)
	}
}

// S24: when Pando cannot be read, its sections say so and the turn is built.
func TestAnUnreadablePandoIsOneLine(t *testing.T) {
	s, _ := newStore(t)
	turn := turnFor(t, s, "worker", "hello", &fakeMemory{err: errors.New("store locked")})
	if !has(turn.Section("newer"), "Pando view unavailable: store locked") ||
		!has(turn.Section("recall"), "Pando recall unavailable: store locked") {
		t.Fatalf("%s%s", turn.Section("newer"), turn.Section("recall"))
	}
}

// S14, L6: a retry turn, with the longest reason, is still in budget.
func TestARetryTurnStaysInBudget(t *testing.T) {
	s, _ := newStore(t)
	caps := DefaultCaps()
	send(t, s, "worker", strings.Repeat("b", MaxBody(caps)))
	ev, _ := s.Claim()
	turn, err := BuildTurn(*ev, strings.Repeat("r", MaxRules(caps)), nil, nil,
		&fakeMemory{view: strings.Repeat("v\n", 1e5), recall: strings.Repeat("h\n", 1e5)}, 8, caps)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.TrimPrefix(turn.WithRetry(strings.Repeat("why ", 5000)), turn.Shared)); n > caps.Budget() {
		t.Fatalf("a retry turn is %d bytes, over %d", n, caps.Budget())
	}
}

// The recall query leads with the event's ids.
func TestTheRecallQueryLeadsWithTheIDs(t *testing.T) {
	ev := Event{Body: "did 1a2b3c4 land, per board-9171?"}
	got := recallQuery(ev, ExtractIDs(ev.Body))
	if !strings.HasPrefix(got, "1a2b3c4 board-9171 did") {
		t.Fatalf("query %q", got)
	}
	if !reflect.DeepEqual(ExtractIDs(""), []ID(nil)) {
		t.Fatal("ids in an empty text")
	}
}

// S21b: a held thread with more than three refs shows the refs that hold
// the event's ids, its rulings, and the refs of a kind the event asks for;
// the rest are counted. A short thread, or one named by th-N, is whole.
func TestAHeldThreadShowsWhatTheEventNeeds(t *testing.T) {
	s, _ := newStore(t)
	seed(t, s, `{"replies": [], "ledger": [
		{"op": "open", "title": "long one", "lead": "alder", "refs": ["aaaaaaa1111", "bbbbbbb2222", "cmd-1111111111111111", "cmd-2222222222222222", "board-9001", "\"keep it plain and short\""]},
		{"op": "open", "title": "short one", "lead": "alder", "refs": ["ccccccc3333", "cmd-3333333333333333", "board-9002"]}],
		"notes": [], "summary": "s"}`)
	ledger := turnFor(t, s, "worker", "why was cmd-1111111111111111 refused?", &fakeMemory{}).Section("ledger")
	if !has(ledger, "refs: cmd-1111111111111111, \"keep it plain and short\" (+4 refs not shown)") || has(ledger, "aaaaaaa1111") {
		t.Fatalf("a long held thread is not cut to its need:\n%s", ledger)
	}
	ledger = turnFor(t, s, "worker", "which commit fixed cmd-1111111111111111?", &fakeMemory{}).Section("ledger")
	if !has(ledger, "refs: aaaaaaa1111, bbbbbbb2222, cmd-1111111111111111, \"keep it plain and short\" (+2 refs not shown)") {
		t.Fatalf("the asked kind is missing:\n%s", ledger)
	}
	ledger = turnFor(t, s, "worker", "what is left on th-1 and board-9002?", &fakeMemory{}).Section("ledger")
	if !has(ledger, "board-9001, \"keep it plain and short\"\n") || !has(ledger, "refs: ccccccc3333, cmd-3333333333333333, board-9002\n") {
		t.Fatalf("a named or short thread is not whole:\n%s", ledger)
	}
}

// S21b: the sender's own threads carry no refs; their next steps only
// when the event names no id.
func TestTheSendersThreadsCarryNoRefs(t *testing.T) {
	s, _ := newStore(t)
	seed(t, s, `{"replies": [], "ledger": [{"op": "open", "title": "my work", "lead": "worker", "next": "rerun cmd-4444444444444444", "refs": ["ddddddd4444", "board-9004"]}],
		"notes": [], "summary": "s"}`)
	ledger := turnFor(t, s, "worker", "what is next for me?", &fakeMemory{}).Section("ledger")
	if !has(ledger, "my work | next: rerun cmd-4444444444444444 (+2 refs not shown)") || has(ledger, "ddddddd4444") {
		t.Fatalf("no-id event:\n%s", ledger)
	}
	ledger = turnFor(t, s, "worker", "is board-9999 done?", &fakeMemory{}).Section("ledger")
	if !has(ledger, "lead=worker") || has(ledger, "cmd-4444444444444444") || has(ledger, "board-9004") {
		t.Fatalf("id event:\n%s", ledger)
	}
}

// S21b: words bring a note in only when the event names no id; then the
// note must share two thirds of the event's words, and the closest note
// comes first.
func TestWordsBringInCloseNotesOnlyWithoutIDs(t *testing.T) {
	s, _ := newStore(t)
	notes := []string{"the harbor tiles render fine on the phone"}
	for i := range 6 {
		notes = append(notes, fmt.Sprintf("harbor tiles phone render map review build order status green proof weekly table %d", i))
	}
	notes = append(notes, "the harbor tiles are slow")
	q := make([]string, len(notes))
	for i, n := range notes {
		q[i] = fmt.Sprintf("%q", n)
	}
	seed(t, s, `{"replies": [], "ledger": [], "notes": [`+strings.Join(q, ",")+`], "summary": "s"}`)
	got := turnFor(t, s, "worker", "do the harbor tiles render on the phone?", &fakeMemory{}).Section("notes")
	first := strings.Index(got, "the harbor tiles render fine on the phone")
	if first < 0 || first > strings.Index(got, "harbor tiles phone render map") || has(got, "the harbor tiles are slow") {
		t.Fatalf("the closest note is not first, or a far note is in:\n%s", got)
	}
	got = turnFor(t, s, "worker", "do the harbor tiles render on the phone since board-9999?", &fakeMemory{}).Section("notes")
	if has(got, "harbor") || !has(got, "(8 other notes not shown)") {
		t.Fatalf("words brought a note into an id event:\n%s", got)
	}
}
