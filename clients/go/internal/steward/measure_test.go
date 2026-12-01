package steward

import (
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
)

// The turn-size measure (cut card rows 1 and 2): turn bytes over the same
// synthetic stores, and the exact-id score at two cap sets. It prints a
// table and checks nothing; run it with
//
//	STEWARD_MEASURE=1 go test ./internal/steward/ -run TestMeasureTurnBytes -v

// capsOf120K is the caps before the cut of 18 Nov: 120 KiB in all, with
// no smaller bound for a simple event.
func capsOf120K() Caps {
	return Caps{Frame: 4 << 10, Rules: 16 << 10, Event: 24 << 10, Ledger: 24 << 10, Notes: 8 << 10,
		Recall: 16 << 10, User: 120 << 10}
}

// capsOf24K is the cut's caps: 24 KiB in all.
func capsOf24K() Caps {
	return DefaultCaps()
}

var measureLeads = []string{"worker", "larch", "alder", "maple", "birch", "pine", "elm", "ash", "willow", "hazel",
	"spruce", "sumac"}

var measureWords = strings.Fields(`epub build release review page site board drone allotment card memory warden
	shadow steward pando recall ledger thread note owner ruling commit merge branch worktree test suite green red
	trefoil harbor gatehouse beacon fleet install hook budget token turn event reply pane coppice floor`)

func measureText(rng *rand.Rand, n int) string {
	var b strings.Builder
	for b.Len() < n {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(measureWords[rng.Intn(len(measureWords))])
	}
	return b.String()
}

// measureStore seeds threads (2 to 3 refs each, about 350 bytes a line)
// and notes (about 200 bytes each), and returns the refs it wrote so an
// event can name them.
func measureStore(t *testing.T, threads, notes int) (*Store, []string, []string) {
	rng := rand.New(rand.NewSource(int64(threads*7919 + notes)))
	s, _ := newStore(t)
	var refs, noteIDs []string
	var ops []string
	flush := func(ns []string) {
		if len(ops) == 0 && len(ns) == 0 {
			return
		}
		q := make([]string, len(ns))
		for i, n := range ns {
			q[i] = fmt.Sprintf("%q", n)
		}
		seed(t, s, fmt.Sprintf(`{"replies": [], "ledger": [%s], "notes": [%s], "summary": "seeded"}`,
			strings.Join(ops, ","), strings.Join(q, ",")))
		ops = nil
	}
	for i := range threads {
		c := fmt.Sprintf("%07x", rng.Int31())
		cmd := fmt.Sprintf("cmd-%016x", rng.Int63())
		refs = append(refs, c, cmd)
		ops = append(ops, fmt.Sprintf(`{"op": "open", "title": %q, "lead": %q, "next": %q, "refs": [%q, %q, "board-%04d"]}`,
			measureText(rng, 70), measureLeads[i%len(measureLeads)], measureText(rng, 140), c, cmd, i%10000))
		if len(ops) == 20 {
			flush(nil)
		}
	}
	flush(nil)
	var ns []string
	for i := range notes {
		cmd := fmt.Sprintf("cmd-%016x", rng.Int63())
		noteIDs = append(noteIDs, cmd)
		ns = append(ns, fmt.Sprintf("%s refused %s on %d", measureText(rng, 150), cmd, i))
		if len(ns) == 8 {
			flush(ns)
			ns = nil
		}
	}
	flush(ns)
	return s, refs, noteIDs
}

// measureMemory is a Pando with a 96 KiB view (the size the session-start
// hook pushes) and 8 recall hits of about 400 bytes.
func measureMemory() *fakeMemory {
	rng := rand.New(rand.NewSource(1))
	var v, r strings.Builder
	for v.Len() < 96<<10 {
		fmt.Fprintf(&v, "2026-11-18 lead %s: %s\n", measureLeads[rng.Intn(len(measureLeads))], measureText(rng, 100))
	}
	for i := range 8 {
		fmt.Fprintf(&r, "%d\t0.%d\t%s\n", i+1, 9-i, measureText(rng, 390))
	}
	return &fakeMemory{view: v.String(), recall: r.String()}
}

func TestMeasureTurnBytes(t *testing.T) {
	if os.Getenv("STEWARD_MEASURE") == "" {
		t.Skip("set STEWARD_MEASURE=1 to measure")
	}
	mem := measureMemory()
	sizes := []struct {
		name           string
		threads, notes int
	}{{"small", 0, 0}, {"typical", 20, 50}, {"large", 500, 2000}}
	capSets := []struct {
		name string
		caps Caps
	}{{"120K", capsOf120K()}, {"24K", capsOf24K()}}
	fmt.Println("| Store | Event | Caps | User turn bytes | Held |")
	fmt.Println("|---|---|---|---|---|")
	for _, sz := range sizes {
		s, refs, noteIDs := measureStore(t, sz.threads, sz.notes)
		simple := "can you look at the page when you have a minute"
		heavy := "did 1a2b3c4 land? and cmd-0011223344556677, board-9099"
		if len(refs) > 0 {
			heavy = fmt.Sprintf("did %s land? %s was refused; see board-9003, th-2 and %s", refs[0], refs[3], noteIDs[0])
		}
		for _, e := range []struct{ name, sender, body string }{{"simple", "newlead", simple}, {"id-heavy", "worker", heavy}} {
			send(t, s, e.sender, e.body)
			ev, _ := s.Claim()
			threads, _ := s.Threads(true)
			notes, _ := s.Notes()
			for _, c := range capSets {
				turn, err := BuildTurn(*ev, DefaultRules, threads, notes, mem, 8, c.caps)
				if err != nil {
					fmt.Printf("| %s (%d threads, %d notes) | %s | %s | error: %v | |\n", sz.name, sz.threads, sz.notes, e.name, c.name, err)
					continue
				}
				fmt.Printf("| %s (%d threads, %d notes) | %s | %s | %d | %d |\n", sz.name, sz.threads, sz.notes, e.name, c.name,
					len(turn.User()), len(turn.Held))
			}
			_ = s.finish(ev.ID)
		}
	}
	for _, c := range capSets {
		f1, rec, failed := exactRecallScore(t, c.caps)
		fmt.Printf("exact recall at %s caps: mean F1 %.3f, mean recall %.3f, turns not built %d\n", c.name, f1, rec, failed)
		var pool TurnScore
		exactRecallTurns(t, c.caps, func(_ string, want []string, turn *Turn, _ error) {
			if turn != nil {
				pool.Add(ScoreTurn(turn.Section("ledger")+turn.Section("notes"), want, []string{"larch", "alder"}, "worker"))
			}
		})
		fmt.Printf("  the seven cases by ScoreTurn, pooled: P %.3f R %.3f F1 %.3f\n", pool.All.Precision, pool.All.Recall, pool.All.F1)
		exactRecallTurns(t, c.caps, func(body string, want []string, turn *Turn, err error) {
			if turn == nil {
				fmt.Printf("  %q: no turn: %v\n", body, err)
				return
			}
			sc := Score(turn.Section("ledger")+turn.Section("notes"), want)
			fmt.Printf("  %q: F1 %.3f recall %.3f (%d ids in the sections)\n", body, sc.F1, sc.Recall, sc.Predicted)
		})
	}
}
