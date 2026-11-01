package allotment

import "time"

// Yield is how a holder holds the card when a waiter of its own band
// appears.
type Yield string

const (
	// YieldInterruptible yields at the next call boundary once the lease
	// has run for max_hold.
	YieldInterruptible Yield = "interruptible"
	// YieldHold is not asked until the declared estimate has passed.
	YieldHold Yield = "hold"
	// YieldServe is a long-lived model server. A waiter of its own band
	// never asks it to yield; only a higher band preempts it. It names the
	// endpoint it serves, so a caller of that endpoint does not claim the
	// card the server already holds.
	YieldServe Yield = "serve"
)

// Card is one GPU of this arbiter.
type Card struct {
	Host        string   `json:"host"`
	GPU         string   `json:"gpu"`
	Endpoint    string   `json:"endpoint"`
	Backend     string   `json:"backend"`
	VRAMTotalMB int      `json:"vram_total_mb"`
	Models      []string `json:"models"`
}

// Loaded is one model a card holds in memory.
type Loaded struct {
	Model  string `json:"model"`
	VRAMMB int    `json:"vram_mb"`
}

// Claim is what a caller asks for. Owner is set by the driver from the
// connection; a request never names its own owner.
type Claim struct {
	Owner  Owner
	Holder string
	GPU    string
	Model  string
	// Operator is the explicit operator claim of the CLI. It is honoured
	// only for a local owner.
	Operator bool
	Band     Band
	// VRAMMB 0 means unknown, and reserves the whole card.
	VRAMMB int
	// EstimateS is the expected total hold in seconds, 0 for none.
	EstimateS int
	// DueIn is the time to the deadline, 0 for none.
	DueIn time.Duration
	Yield Yield
	// Serves is the endpoint a serving claim answers on, "" for none.
	Serves string
	// Reach is the least private place the job may run in.
	Reach Reach
}

// Event is an input of Step.
type Event interface{ event() }

// EvClaim asks for a lease, or repeats a claim to keep its place.
type EvClaim struct{ Claim Claim }

// EvRenew extends a lease. LoadS is the load time the holder measured
// for its model after a swap, 0 for none.
type EvRenew struct {
	Token uint64
	LoadS float64
}

// EvRelease drops a lease. Run, when set, is what the holder measured of
// its run; the ledger keeps it for a memory lease (ADR-0035).
type EvRelease struct {
	Token uint64
	Run   *RunReport
}

// EvTick only brings the state up to the time.
type EvTick struct{}

// EvObserve carries what the backend has loaded on a card, and the
// host's free RAM. A field that could not be read says so.
type EvObserve struct {
	GPU         string
	Loaded      []Loaded
	LoadedKnown bool
	RAMFreeMB   int
	RAMKnown    bool
}

// EvArbiterStart is the first event of an arbiter process.
type EvArbiterStart struct{}

func (EvClaim) event()        {}
func (EvRenew) event()        {}
func (EvRelease) event()      {}
func (EvTick) event()         {}
func (EvObserve) event()      {}
func (EvArbiterStart) event() {}

// The codes of a refusal.
const (
	CodeBadClaim   = "bad_claim"
	CodeNoSuchCard = "no_such_card"
	CodeNotOffered = "not_offered"
	CodeLowRAM     = "low_ram"
	// CodeLeaseLost answers a renew whose token names no live lease.
	CodeLeaseLost = "lease_lost"
	// CodeNotArbiter answers every verb of a server that is not the
	// arbiter of its data dir.
	CodeNotArbiter = "not_arbiter"
)

// Effect is an output of Step. The driver performs it.
type Effect interface{ effect() }

// FxRefuse answers a claim the ledger will not take.
type FxRefuse struct{ Code, Message string }

// FxLower says a claim was lowered: its band to the ceiling, or its
// estimate to the cap. It is a note, never a refusal.
type FxLower struct{ Note string }

func (FxRefuse) effect() {}
func (FxLower) effect()  {}
