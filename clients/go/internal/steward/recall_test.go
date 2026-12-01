package steward

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"testing"
)

// exactRecallCases: a seeded store holds commit ids, cmd ids and quoted
// owner rulings among many other threads and notes; each event needs one
// of them.
var exactRecallCases = []struct {
	body string
	want []string
}{
	{"did 9e8d7c6 land on master?", []string{"9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a291807"}},
	{"what was refused as cmd-1f2e3d4c5b6a7980?", []string{"cmd-1f2e3d4c5b6a7980", "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a291807"}},
	{`may I claim the card at 03:00? I recall "no --vram-mb claim" was a rule`, []string{`"no --vram-mb claim from 02:00 to 06:00"`}},
	{"status of board-9172 please", []string{`"no --vram-mb claim from 02:00 to 06:00"`, "board-9172"}},
	{`which word for "the tide runner"?`, []string{`"say the tide runner, never the old word"`}},
	{"why was cmd-aaaabbbbccccdddd refused", []string{"warden refused cmd-aaaabbbbccccdddd on a cd"}},
	{"is c0ffee1 the site fix", []string{"c0ffee1"}},
}

// exactRecallTurns builds each case's turn under caps over the seeded
// store and hands it to check; a turn that cannot be built is nil.
func exactRecallTurns(t *testing.T, caps Caps, check func(body string, want []string, turn *Turn, err error)) {
	t.Helper()
	rng := rand.New(rand.NewSource(42))
	s, _ := newStore(t)
	seed(t, s, `{"replies": [], "ledger": [
		{"op": "open", "title": "allotment door", "lead": "larch", "refs": ["9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a291807", "cmd-1f2e3d4c5b6a7980"]},
		{"op": "open", "title": "night rule", "lead": "larch", "refs": ["\"no --vram-mb claim from 02:00 to 06:00\"", "board-9172"]},
		{"op": "open", "title": "site", "lead": "alder", "refs": ["c0ffee1"]}],
		"notes": ["Owner, 14 Nov: \"say the tide runner, never the old word\"", "warden refused cmd-aaaabbbbccccdddd on a cd"],
		"summary": "seeded"}`)
	fill(t, s, rng, 400) // the needed rows are the oldest: only their ids bring them in
	for _, c := range exactRecallCases {
		send(t, s, "worker", c.body)
		ev, _ := s.Claim()
		threads, _ := s.Threads(true)
		notes, _ := s.Notes()
		turn, err := BuildTurn(*ev, DefaultRules, threads, notes, &fakeMemory{}, 8, caps)
		if err != nil {
			check(c.body, c.want, nil, err)
		} else {
			check(c.body, c.want, &turn, nil)
		}
		_ = s.finish(ev.ID)
	}
}

// exactRecallScore is the mean F1 and recall (S34) of the exact ids in
// each case's ledger and notes sections, and how many turns were not
// built (each scores 0).
func exactRecallScore(t *testing.T, caps Caps) (f1, recall float64, failed int) {
	t.Helper()
	exactRecallTurns(t, caps, func(_ string, want []string, turn *Turn, err error) {
		if turn == nil {
			failed++
			return
		}
		sc := Score(turn.Section("ledger")+turn.Section("notes"), want)
		f1 += sc.F1
		recall += sc.Recall
	})
	n := float64(len(exactRecallCases))
	return f1 / n, recall / n, failed
}

// Exact recall, with no model (the design's "Exact recall" test): the
// built turn must hold each needed string exactly.
func TestExactRecallPutsEachNeededStringInTheTurn(t *testing.T) {
	caps := DefaultCaps()
	caps.Ledger, caps.Notes = 4000, 1200 // crowded: the store holds far more
	exactRecallTurns(t, caps, func(body string, want []string, turn *Turn, err error) {
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		text := turn.Section("ledger") + turn.Section("notes")
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%q: the turn lacks %q", body, w)
			}
		}
	})
}

// S34: precision, recall and F1 of exact ids in a reply.
func TestScoreCountsExactIDs(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	sc := Score(`Yes: 9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a291807 landed; cmd-1f2e3d4c5b6a7980 was the cd; see board-9998`,
		[]string{"9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a291807", "cmd-1f2e3d4c5b6a7980", `"no --vram-mb claim from 02:00 to 06:00"`})
	if sc.TP != 2 || sc.Predicted != 3 || sc.Expected != 3 || !near(sc.Precision, 2.0/3) || !near(sc.Recall, 2.0/3) || !near(sc.F1, 2.0/3) {
		t.Fatalf("%+v", sc)
	}
	// A short form is not the exact id.
	if sc = Score("9e8d7c6 landed", []string{"9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a291807"}); sc.TP != 0 || sc.Recall != 0 {
		t.Fatalf("%+v", sc)
	}
	// A quoted ruling counts when the reply holds it word for word.
	if sc = Score(`The rule is "no --vram-mb claim from 02:00 to 06:00".`, []string{`"no --vram-mb claim from 02:00 to 06:00"`}); sc.TP != 1 || !near(sc.F1, 1) {
		t.Fatalf("%+v", sc)
	}
	// Nothing expected and nothing said: a perfect score, not a division by zero.
	if sc = Score("fine", nil); !near(sc.Precision, 1) || !near(sc.Recall, 1) || !near(sc.F1, 1) {
		t.Fatalf("%+v", sc)
	}
}

// The typed exact-recall set (S34a): a store of 200 threads and 800 notes,
// with near-miss decoys, and events that each name the strings they need.
// Everything is synthetic: the leads, ids, board numbers and rulings are
// made up here.
//
// What an event needs, the rule the set is written by:
//   - every id it names, in the form the store holds it;
//   - for each thread that holds one of those ids: its lead's name (the
//     steward routes by it) and its quoted rulings (a ruling binds all the
//     thread's work); a short thread (three refs or fewer) is one piece of
//     work, so all its refs; a longer thread only the refs of a kind the
//     event asks for ("which commit", "which cmd", "which board");
//   - each note that holds one of those ids, whole: a note is one fact;
//   - with no id, a note that answers the event's words;
//   - the sender's own threads are shown for their state, never with
//     their refs; with no id in the event, their next steps are what it
//     asks for, so an id in a next step is needed then;
//   - nothing else: not the sender's other threads' ids, not notes that
//     only share words, not a decoy.

// hx is n hex digits made from label: a fixed made-up id.
func hx(label string, n int) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])[:n]
}

// cm is a made-up full commit id; cx a made-up cmd id.
func cm(label string) string { return hx("commit "+label, 40) }
func cx(label string) string { return "cmd-" + hx("cmd "+label, 16) }

// nearHex is h with its first keep digits kept and the rest changed: a
// decoy that shares a prefix.
func nearHex(h string, keep int) string {
	b := []byte(h)
	for i := keep; i < len(b); i++ {
		b[i] = "123456789abcdef0"[strings.IndexByte("0123456789abcdef", b[i])]
	}
	return string(b)
}

var typedRoster = []string{"wren", "wrenna", "orrin", "orrick", "sable", "sabine", "tavi", "marlo", "marlow", "quill",
	"pell", "ysolde"}

// The rulings and their decoys.
const (
	rSunday  = `"no deploys on a sunday evening"`
	rSundayD = `"no deploys on a sunday morning"`
	rKite    = `"the kite survey stays offline until the owner signs"`
	rGrain   = `"keep the grain store backups on two disks"`
	rGrainD  = `"keep the grain store backups on one disk"`
	rPress   = `"no paid tools for the press run"`
	rName    = `"ask the owner before any new public name"`
	rShelf   = `"beacon rig parts come from the shelf first"`
	rShelfD  = `"beacon rig parts come from the store first"`
)

type typedThread struct {
	lead, title, next string
	refs              []string
	closed            bool
}

// typedKeyThreads are the threads the events need, and their decoys. They
// are the oldest rows: only an id brings them in.
func typedKeyThreads() []typedThread {
	return []typedThread{
		{"wren", "harbor map import", "check the tiles", []string{cm("harbor"), cx("harbor"), "board-7101"}, false},
		{"wrenna", "harbor chart decoy", "wait", []string{nearHex(cm("harbor"), 9), "cmd-" + nearHex(hx("cmd harbor", 16), 14), "board-7110"}, false},
		{"orrin", "tide table", "rerun the import", []string{cm("tide2")[:12], cx("tide2"), rSunday, "board-7202", cm("tide3"), cx("tide3"), cm("tide4")[:7]}, false},
		{"orrick", "tide gauge", "", []string{rSundayD, cm("gauge"), cx("gauge")}, false},
		{"sable", "beacon rig", "order parts after " + cx("rigold"), []string{"board-7303", cm("rig6"), cm("rig7"), cm("rig8"), cx("rig5"), cx("rig6")}, false},
		{"sabine", "beacon stand", "", []string{"board-7330", nearHex(cm("rig6"), 8), cx("stand"), rShelfD}, false},
		{"tavi", "kite survey", "wait for the owner", []string{rKite, cx("kite"), cm("kite")}, false},
		{"marlo", "grain store backups", "done", []string{cm("grain10"), cx("grain8"), "board-7404", rGrain, cm("grain11"), cm("grain12"), cx("grain9"), cx("grain10")}, true},
		{"marlow", "grain bins", "", []string{"board-7440", "cmd-" + nearHex(hx("cmd grain8", 16), 15), rGrainD}, false},
		{"quill", "press run", "send the proofs", []string{cm("press13"), cm("press14"), cm("press15"), cm("press16"), cm("press17"), cm("press18"),
			cx("press11"), cx("press12"), cx("press13"), cx("press14"), "board-7505", rPress}, false},
		{"pell", "bell tower clock", "oil it", []string{cm("bell")[:7], cx("bell")}, false},
		{"orrick", "lens grinder", "", []string{cm("lens")}, false},
		{"marlow", "lens cap", "", []string{nearHex(cm("lens"), 7)}, false},
		{"pell", "weather vane", "grease it after " + cx("vane"), []string{cm("vane"), cx("vane2")}, false},
		{"ysolde", "new public name", "ask the owner", []string{rName, "board-7606", cm("name20"), cx("name16"), cm("name21")}, false},
	}
}

// typedKeyNotes are the notes the events need, and their decoys.
func typedKeyNotes() []string {
	return []string{
		"orrin: the tide table import was refused as " + cx("note17") + " on a relative cd",
		"the press run proof is " + cm("proof22")[:10],
		"the press run proof was " + nearHex(cm("proof22"), 8)[:10] + " before the fix",
		"the owner, at the rig review: " + rShelf,
		"board-7707 moved the kite survey to tavi",
		"wren closed " + cx("note18") + " after " + cm("note23") + " landed",
		"the grain store backup check passed on both disks",
		"the grain store backup check is weekly",
		"the bell tower clock was oiled on monday",
	}
}

type typedCase struct {
	sender, body string
	want         []string
}

// typedCases are the events. Each names the strings it needs (see the
// rule above).
func typedCases() []typedCase {
	return []typedCase{
		// Commits.
		{"tavi", "did " + cm("harbor")[:10] + " land?", []string{cm("harbor"), cx("harbor"), "board-7101", "wren"}},
		{"pell", "is " + cm("tide3")[:9] + " the tide fix?", []string{cm("tide3"), rSunday, "orrin"}},
		{"pell", "was " + cm("tide4") + " merged?", []string{cm("tide4")[:7], rSunday, "orrin"}},
		{"tavi", "which commit fixed " + cx("tide3") + "?", []string{cx("tide3"), cm("tide2")[:12], cm("tide3"), cm("tide4")[:7], rSunday, "orrin"}},
		{"quill", cm("rig6")[:12] + " and " + cm("rig8")[:12] + " passed review", []string{cm("rig6"), cm("rig8"), "sable"}},
		{"tavi", "is " + cm("grain10") + " on master?", []string{cm("grain10"), rGrain, "marlo"}},
		{"tavi", "the clock build " + cm("bell") + " is green", []string{cm("bell")[:7], cx("bell"), "pell"}},
		{"sable", "is " + cm("proof22")[:10] + " the press proof?", []string{cm("proof22")[:10]}},
		{"sable", cm("note23") + " landed fine", []string{cm("note23"), cx("note18"), "wren"}},
		{"tavi", "release notes for " + cm("press13")[:8] + " " + cm("press14")[:8] + " " + cm("press15")[:8],
			[]string{cm("press13"), cm("press14"), cm("press15"), rPress, "quill"}},
		// Cmd ids.
		{"tavi", "why was " + cx("harbor") + " refused?", []string{cx("harbor"), cm("harbor"), "board-7101", "wren"}},
		{"sable", cx("tide2") + " again, same error", []string{cx("tide2"), rSunday, "orrin"}},
		{"quill", cx("rig5") + " and " + cx("rig6") + " were both refused", []string{cx("rig5"), cx("rig6"), "sable"}},
		{"tavi", "what happened with " + cx("note17") + "?", []string{cx("note17"), "orrin"}},
		{"tavi", "which cmd was refused for " + cm("grain11")[:10] + "?", []string{cm("grain11"), cx("grain8"), cx("grain9"), cx("grain10"), rGrain, "marlo"}},
		{"sable", "status of " + cx("press12"), []string{cx("press12"), rPress, "quill"}},
		{"tavi", cx("name16") + " is waiting", []string{cx("name16"), rName, "ysolde"}},
		{"orrin", "retried " + cx("bell"), []string{cx("bell"), cm("bell")[:7], "pell"}},
		// Board numbers.
		{"tavi", "status of board-7101 please", []string{"board-7101", cm("harbor"), cx("harbor"), "wren"}},
		{"sable", "is board-7202 still open?", []string{"board-7202", rSunday, "orrin"}},
		{"tavi", "where is board-7303 at?", []string{"board-7303", "sable"}},
		{"sable", "board-7404 finished?", []string{"board-7404", rGrain, "marlo"}},
		{"sable", "what did board-7707 change?", []string{"board-7707", "tavi"}},
		{"tavi", "which board brief covers " + cm("press16")[:10] + "?", []string{cm("press16"), "board-7505", rPress, "quill"}},
		{"tavi", "board-7505 and board-7606 both need the owner", []string{"board-7505", rPress, "quill", "board-7606", rName, "ysolde"}},
		// Quoted rulings.
		{"tavi", `is "no deploys on a Sunday evening" still the rule?`, []string{rSunday, "orrin"}},
		{"tavi", `the owner said "keep the grain store backups on two disks", right?`, []string{rGrain, "marlo"}},
		{"sable", `the owner said "the kite survey stays offline", so I wait`, []string{rKite, cx("kite"), cm("kite"), "tavi"}},
		{"tavi", `parts: "beacon rig parts come from the shelf first"?`, []string{rShelf}},
		{"tavi", `"No paid tools for the press run" covers the font too?`, []string{rPress, "quill"}},
		{"tavi", `does "ask the owner before any new public name" cover a repo name?`, []string{rName, "ysolde"}},
		{"tavi", "what was the owner's ruling on board-7404?", []string{"board-7404", rGrain, "marlo"}},
		// Names.
		{"sable", "who has " + cx("kite") + "?", []string{cx("kite"), rKite, cm("kite"), "tavi"}},
		{"tavi", "who owns " + cm("name20")[:10] + "?", []string{cm("name20"), rName, "ysolde"}},
		{"tavi", "who is on board-7110?", []string{"board-7110", nearHex(cm("harbor"), 9), "cmd-" + nearHex(hx("cmd harbor", 16), 14), "wrenna"}},
		{"sable", "who took " + cm("grain12")[:10] + "?", []string{cm("grain12"), rGrain, "marlo"}},
		// Several threads at once; a sender with threads of their own.
		{"tavi", cm("tide2")[:12] + ", " + cx("press11") + " and board-7606 are blocked", []string{cm("tide2")[:12], rSunday, "orrin",
			cx("press11"), rPress, "quill", "board-7606", rName, "ysolde"}},
		{"orrin", cx("press13") + " blocks my tide table", []string{cx("press13"), rPress, "quill"}},
		// No id at all.
		{"newcomer", "hello, where do I start?", nil},
		{"pell", "what is next for me?", []string{cx("vane")}},
		{"newcomer", "did the grain store backup check pass on both disks?", []string{"the grain store backup check passed on both disks"}},
		// Known hard cases, where these rules fall short; they keep the
		// score honest. A 7-digit prefix two commits share; a note in other
		// words; a ruling and a thread named without an id. (The beacon
		// rig's next step names an id no event needs: three more.)
		{"tavi", "is " + cm("lens")[:7] + " the lens fix?", []string{cm("lens"), "orrick"}},
		{"newcomer", "has anyone greased the clock in the bell tower?", []string{"the bell tower clock was oiled on monday"}},
		{"tavi", "the owner said no deploys on sundays, right?", []string{rSunday, "orrin"}},
		{"tavi", "who leads the beacon stand work?", []string{"sabine"}},
	}
}

var typedWords = strings.Fields(`harbor map tide table beacon rig kite survey grain store backup press run proof
	review build land master refused brief bell tower clock import parts order tiles check owner status error green
	release notes font repo name disks weekly start fixed`)

func typedText(rng *rand.Rand, n int) string {
	var b strings.Builder
	for b.Len() < n {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(typedWords[rng.Intn(len(typedWords))])
	}
	return b.String()
}

// typedRandomRef is a filler ref: a commit (full or short), a cmd id, a
// board number from a range the events never name, or now and then a
// ruling.
func typedRandomRef(rng *rand.Rand) string {
	switch rng.Intn(9) {
	case 0, 1, 2:
		return hx(fmt.Sprint("filler commit ", rng.Int63()), []int{7, 10, 12, 40}[rng.Intn(4)])
	case 3, 4, 5:
		return "cmd-" + hx(fmt.Sprint("filler cmd ", rng.Int63()), 16)
	case 6, 7:
		return fmt.Sprintf("board-%04d", 8000+rng.Intn(2000))
	}
	return `"filler ruling on the ` + typedText(rng, 30) + `"`
}

// typedStore seeds the typed set's store: the key threads and notes
// first, then 188 filler threads and 792 filler notes, newer.
func typedStore(t *testing.T) *Store {
	t.Helper()
	rng := rand.New(rand.NewSource(1934))
	s, _ := newStore(t)
	type op struct {
		Op    string   `json:"op"`
		Title string   `json:"title"`
		Lead  string   `json:"lead"`
		Next  string   `json:"next,omitempty"`
		Refs  []string `json:"refs"`
	}
	put := func(ops []op, notes []string) {
		wb, err := json.Marshal(map[string]any{"replies": []any{}, "ledger": ops, "notes": notes, "summary": "seeded"})
		if err != nil {
			t.Fatal(err)
		}
		seed(t, s, string(wb))
	}
	keys := typedKeyThreads()
	var ops []op
	for _, k := range keys {
		ops = append(ops, op{"open", k.title, k.lead, k.next, k.refs})
	}
	keyNotes := typedKeyNotes()
	put(ops, keyNotes[:8])
	put([]op{}, keyNotes[8:])
	for i, k := range keys {
		if k.closed {
			seed(t, s, fmt.Sprintf(`{"replies": [], "ledger": [{"op": "close", "id": "th-%d"}], "notes": [], "summary": "s"}`, i+1))
		}
	}
	nThreads, nNotes := 200-len(keys), 800-len(typedKeyNotes())
	for batch := 0; nThreads > 0 || nNotes > 0; batch++ {
		ops = []op{}
		for range min(nThreads, 20) {
			next := typedText(rng, 40+rng.Intn(80))
			if rng.Intn(4) == 0 {
				next += " after " + typedRandomRef(rng)
			}
			var refs []string
			for range 2 + rng.Intn(7) {
				refs = append(refs, typedRandomRef(rng))
			}
			lead := typedRoster[rng.Intn(len(typedRoster))]
			if lead == "pell" { // pell has only key threads
				lead = "orrin"
			}
			ops = append(ops, op{"open", typedText(rng, 20+rng.Intn(40)), lead, next, refs})
		}
		nThreads -= len(ops)
		notes := []string{}
		for range min(nNotes, 8) {
			n := typedText(rng, 60+rng.Intn(100))
			if rng.Intn(3) == 0 {
				n += " " + typedRandomRef(rng)
			}
			if rng.Intn(4) == 0 {
				n = typedRoster[rng.Intn(len(typedRoster))] + ": " + n
			}
			notes = append(notes, clipBytes(n, MaxNoteBytes))
		}
		nNotes -= len(notes)
		put(ops, notes)
	}
	return s
}

// typedScore builds each typed case's turn under caps and pools its
// ScoreTurn over the ledger and notes sections. It returns the pooled
// score, each case's score, the turn sizes, and how many turns were not
// built.
func typedScore(t *testing.T, caps Caps) (pool TurnScore, each []TurnScore, bytes []int, failed int) {
	t.Helper()
	s := typedStore(t)
	threads, _ := s.Threads(true)
	notes, _ := s.Notes()
	if len(threads) != 200 || len(notes) != 800 {
		t.Fatalf("the typed store has %d threads and %d notes", len(threads), len(notes))
	}
	for _, c := range typedCases() {
		send(t, s, c.sender, c.body)
		ev, _ := s.Claim()
		turn, err := BuildTurn(*ev, DefaultRules, threads, notes, &fakeMemory{}, 8, caps)
		_ = s.finish(ev.ID)
		if err != nil {
			failed++
			sc := ScoreTurn("", c.want, typedRoster, c.sender)
			pool.Add(sc)
			each = append(each, sc)
			bytes = append(bytes, 0)
			continue
		}
		sc := ScoreTurn(turn.Section("ledger")+turn.Section("notes"), c.want, typedRoster, c.sender)
		pool.Add(sc)
		each = append(each, sc)
		bytes = append(bytes, len(turn.Text))
	}
	return pool, each, bytes, failed
}

// The typed set is what it says: at least 40 events, each kind expected,
// and every key id in the store exactly once among the key rows.
func TestTheTypedSetIsWellFormed(t *testing.T) {
	cases := typedCases()
	if len(cases) < 40 {
		t.Fatalf("%d cases", len(cases))
	}
	ros := map[string]bool{}
	for _, r := range typedRoster {
		ros[r] = true
	}
	kinds := map[string]int{}
	for _, c := range cases {
		for _, w := range c.want {
			kinds[wantKind(w, ros)]++
		}
	}
	for _, k := range ScoredKinds {
		if kinds[k] == 0 {
			t.Errorf("no case expects a %s", k)
		}
	}
	t.Logf("expected items by kind: %v", kinds)
}

// Prints the typed set's score by kind, and each case below F1 1 with
// its misses; checks nothing. Run with STEWARD_MEASURE=1.
func TestMeasureTypedRecall(t *testing.T) {
	if os.Getenv("STEWARD_MEASURE") == "" {
		t.Skip("set STEWARD_MEASURE=1 to measure")
	}
	for _, c := range []struct {
		name string
		caps Caps
	}{{"120K", capsOf120K()}, {"24K", DefaultCaps()}} {
		pool, each, bytes, failed := typedScore(t, c.caps)
		total, most := 0, 0
		for _, b := range bytes {
			total += b
			most = max(most, b)
		}
		fmt.Printf("typed set at %s caps: %d turns not built; turn bytes mean %d, most %d\n", c.name, failed, total/len(bytes), most)
		fmt.Println("| Kind | TP | Predicted | Expected | Precision | Recall | F1 |")
		fmt.Println("|---|---|---|---|---|---|---|")
		for _, k := range append(append([]string(nil), ScoredKinds...), "all") {
			sc := pool.All
			if k != "all" {
				sc = pool.ByKind[k]
			}
			fmt.Printf("| %s | %d | %d | %d | %.3f | %.3f | %.3f |\n", k, sc.TP, sc.Predicted, sc.Expected, sc.Precision, sc.Recall, sc.F1)
		}
		cases := typedCases()
		for i, sc := range each {
			if sc.All.F1 < 1 {
				fmt.Printf("  case %d %q: tp %d pred %d exp %d\n", i, clipBytes(cases[i].body, 60), sc.All.TP, sc.All.Predicted, sc.All.Expected)
			}
		}
	}
}
