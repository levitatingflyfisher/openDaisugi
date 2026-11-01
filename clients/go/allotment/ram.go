package allotment

import "context"

// Memory is a resource of the ledger (ADR-0031, the memory guard). The
// machine's RAM for heavy jobs is one card named RAMCard whose size is
// the budget, so the rule that lets several leases share a card by size
// lets several heavy jobs run together while their grants fit.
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
