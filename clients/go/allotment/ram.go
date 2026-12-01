package allotment

import "context"

// Memory is a resource of the ledger (ADR-0031, the memory guard). The
// machine's RAM for heavy jobs is one card named RAMCard whose size is
// the budget, so the rule that lets several leases share a card by size
// lets several heavy jobs run together while their grants fit. Hard OOM
// enforcement belongs in Linux cgroups v2 (systemd-run --scope -p MemoryMax=);
// this ledger provides advisory admission accounting only.
const (
	// RAMCard is the name of the memory card.
	RAMCard = "ram"
	// BackendRAM is its backend: there is no model to unload.
	BackendRAM = "ram"
)

// ramBackend is the backend of the memory card. A job frees its memory
// by ending; the ledger only counts.
type ramBackend struct{}

func (ramBackend) Name() string                                       { return BackendRAM }
func (ramBackend) Release(context.Context, string, string) error      { return nil }
func (ramBackend) Resident(context.Context, string) ([]Loaded, error) { return nil, nil }

func init() { backends[BackendRAM] = ramBackend{} }

// isRAM reports whether a card is the memory card.
func isRAM(c Card) bool { return c.Backend == BackendRAM }

// ramShort reports whether a grant of needMB on the memory card must
// wait for the machine: free memory is known and is less than the grant
// plus the reserve. The budget says what the jobs may take together; this
// says what the machine has now, whatever else is running on it.
func (s State) ramShort(needMB int) bool {
	return s.RAMKnown && s.RAMFreeMB < needMB+s.Policy.RAMReserveMB
}

// ramShort is State.ramShort less what this step has granted already.
func (st *stepper) ramShort(needMB int) bool {
	s := st.s
	return s.RAMKnown && s.RAMFreeMB-st.ramGranted < needMB+s.Policy.RAMReserveMB
}

// backfill serves the claims behind a memory head that waits for the
// machine (Steward's ruling, 1 Dec 2026). Strict order is there so that
// capacity a lease frees goes to the claim it was freed for. Memory
// held outside the allotment is freed for nobody, and no lease can
// yield it, so a head short of it froze the whole queue: one agent's
// large claim held every small test run for days.
//
// A later claim that fits the budget and the machine now runs ahead,
// in order, skipping those that do not fit. Backfill stops once the
// head would fit if every backfilled lease on the card ended, so the
// head waits at most for those to end, and never for new ones.
func (st *stepper) backfill(card Card, head Entry, rest []Entry) {
	headNeed := need(head.VRAMMB, card) + st.s.Policy.RAMReserveMB
	for _, e := range rest {
		if st.s.RAMFreeMB-st.ramGranted+st.s.backfilled(card) >= headNeed {
			return
		}
		n := need(e.VRAMMB, card)
		if n > st.s.free(card) || st.ramShort(n) {
			continue
		}
		st.unqueue(e.Seq)
		l := st.grant(e, card)
		l.Backfill = true
		st.s.Leases[len(st.s.Leases)-1].Backfill = true
		st.granted[len(st.granted)-1].Backfill = true
		st.emit(FxGrant{Lease: l})
	}
}

// backfilled is the memory that backfilled leases hold on a card.
func (s State) backfilled(c Card) int {
	n := 0
	for _, l := range s.Leases {
		if l.GPU == c.GPU && l.Backfill {
			n += need(l.VRAMMB, c)
		}
	}
	return n
}
