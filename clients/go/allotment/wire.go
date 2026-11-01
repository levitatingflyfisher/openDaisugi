package allotment

import "time"

// The wire types are the bodies of the seven verbs: allotment.claim,
// allotment.renew, allotment.release, allotment.status, allotment.ads,
// and the run book's allotment.grant and allotment.grants (ADR-0035). The
// coppice server and every caller use these same
// structs, and testdata/wire.json pins them byte for byte.
//
// Only the arbiter's clock counts. A request carries durations, never
// clock times. A reply carries durations for the caller to act on
// (remaining_s, renew_in_s, yield_in_s) and the arbiter's own time for
// a person to read. A caller never compares its clock with a time in a
// reply, so skew between two hosts changes nothing.

// Refusal is how the ledger says no. It is part of an ok reply, not a
// protocol error: the coppice error codes are a closed list, and a
// refusal of the ledger is an answer, not a failure of the call. Code is
// one of the Code constants.
type Refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ClaimRequest asks for a lease, or repeats a claim to keep its place.
// It names no owner: the arbiter reads the owner from the connection.
type ClaimRequest struct {
	Holder    string  `json:"holder,omitempty"`
	GPU       string  `json:"gpu,omitempty"`
	Model     string  `json:"model,omitempty"`
	Band      string  `json:"band,omitempty"`
	VRAMMB    int     `json:"vram_mb,omitempty"`
	EstimateS int     `json:"estimate_s,omitempty"`
	DueInS    float64 `json:"due_in_s,omitempty"`
	Yield     Yield   `json:"yield,omitempty"`
	// Serves is the endpoint of a serving claim (yield serve).
	Serves   string `json:"serves,omitempty"`
	Operator bool   `json:"operator,omitempty"`
	// Reach is the least private place the job may run in. An arbiter
	// refuses a claim from another machine whose reach does not include
	// it (ADR-0032).
	Reach string `json:"reach,omitempty"`
	// Remote is set by the tailnet route on every claim it forwards. It
	// makes the owner a token owner, so the guard of an offered card
	// applies. A caller that sets it only lowers its own rights.
	Remote bool `json:"remote,omitempty"`
}

// Claim is the claim of this request for the owner the arbiter proved.
func (r ClaimRequest) Claim(owner Owner) (Claim, error) {
	return claimWire{Owner: owner, Holder: r.Holder, GPU: r.GPU, Model: r.Model, Operator: r.Operator,
		Band: r.Band, VRAMMB: r.VRAMMB, EstimateS: r.EstimateS, DueInS: r.DueInS, Yield: r.Yield,
		Serves: r.Serves, Reach: r.Reach}.claim()
}

// LeaseReply is a lease as its holder sees it.
type LeaseReply struct {
	Lease
	// RemainingS is the seconds to the expiry.
	RemainingS int `json:"remaining_s"`
	// RenewInS is when to renew next. A scavenger or idle holder renews
	// often, since a renew is how it learns it must yield.
	RenewInS int `json:"renew_in_s"`
	// YieldInS is the seconds a yielding lease has left. It is absent
	// while the lease is held.
	YieldInS *int `json:"yield_in_s,omitempty"`
}

// NewLeaseReply is the reply form of a lease at now.
func NewLeaseReply(l Lease, p Policy, now time.Time) LeaseReply {
	r := LeaseReply{Lease: l, RemainingS: max(seconds(l.ExpiresAt.Sub(now)), 0), RenewInS: seconds(p.RenewEvery(l.Band))}
	if l.State == Yielding {
		left := max(seconds(l.YieldBy.Sub(now)), 0)
		r.YieldInS = &left
	}
	return r
}

// ClaimReply answers a claim: a lease, a place in the queue, or a
// refusal.
type ClaimReply struct {
	Refused *Refusal     `json:"refused,omitempty"`
	Granted bool         `json:"granted"`
	Lease   *LeaseReply  `json:"lease,omitempty"`
	Queued  *QueueStatus `json:"queued,omitempty"`
	// RetryInS is when a waiter repeats its claim, to keep its place and
	// to learn of its grant.
	RetryInS int `json:"retry_in_s,omitempty"`
	// Notes say what was lowered: the band, or the estimate.
	Notes []string `json:"notes,omitempty"`
	// Card is the card of the lease: its endpoint and its backend are
	// what the holder releases through.
	Card *Card `json:"card,omitempty"`
	// Resident is what is loaded on the card. A holder that needs
	// another model unloads what no lease accounts for.
	Resident       []Loaded `json:"resident,omitempty"`
	ResidentSource string   `json:"resident_source,omitempty"`
	// Unleased is what is loaded that no lease accounts for: what a dead
	// holder or a stray load left. A claimant that needs another model
	// unloads it first.
	Unleased []Loaded  `json:"unleased,omitempty"`
	Now      time.Time `json:"now"`
}

// RenewRequest extends a lease. LoadS is the load time the holder
// measured for its model after a swap.
type RenewRequest struct {
	Token uint64  `json:"token"`
	LoadS float64 `json:"load_s,omitempty"`
}

// RenewReply is the lease as it now stands. A state of yielding is the
// signal to stop. A refusal with the code lease_lost means the lease is
// gone: it ran out, or it was revoked.
type RenewReply struct {
	Refused *Refusal    `json:"refused,omitempty"`
	Lease   *LeaseReply `json:"lease,omitempty"`
	Now     time.Time   `json:"now"`
}

// ReleaseRequest drops a lease.
type ReleaseRequest struct {
	Token uint64 `json:"token"`
	// Run is what the holder measured of its run (ADR-0035): the ledger
	// keeps it for a memory lease.
	Run *RunWire `json:"run,omitempty"`
}

// RunWire is a RunReport on the wire.
type RunWire struct {
	Kind   string `json:"kind"`
	PeakMB int    `json:"peak_mb"`
	End    string `json:"end"`
}

// Report reads the wire form. A missing run is nil; an end the ledger
// does not know is an error.
func (w *RunWire) Report() (*RunReport, error) {
	if w == nil {
		return nil, nil
	}
	end, err := ParseRunEnd(w.End)
	if err != nil {
		return nil, err
	}
	return &RunReport{Kind: w.Kind, PeakMB: w.PeakMB, End: end}, nil
}

// GrantRequest asks the memory grant of --ram auto for a kind of command
// (ADR-0035). FallbackMB is the caller's own size for a kind with too few
// runs: the measured table's.
type GrantRequest struct {
	Kind       string `json:"kind"`
	FallbackMB int    `json:"fallback_mb"`
}

// GrantReply is the grant, and how many runs that ended by themselves it
// rests on; with fewer than three it is the fallback, or more after a
// kill at the cap.
type GrantReply struct {
	Refused *Refusal  `json:"refused,omitempty"`
	MB      int       `json:"mb"`
	Runs    int       `json:"runs"`
	Now     time.Time `json:"now"`
}

// GrantsReply is the run book, kind by kind, for `daisugi allotment
// grants`.
type GrantsReply struct {
	Refused *Refusal    `json:"refused,omitempty"`
	Kinds   []KindGrant `json:"kinds"`
	Now     time.Time   `json:"now"`
}

// KindGrant is one kind of the run book: its runs, how many ended by
// themselves and how many at the cap, the largest natural peak, and the
// grant it gets now with no fallback of its own (the table's 5G).
type KindGrant struct {
	Kind    string `json:"kind"`
	Runs    int    `json:"runs"`
	Natural int    `json:"natural"`
	Killed  int    `json:"killed"`
	PeakMB  int    `json:"peak_mb"`
	GrantMB int    `json:"grant_mb"`
}

// ReleaseReply says whether the holder must unload its model, and
// where. Unload is false when the next holder wants the same model, and
// always for a token that names no live lease.
type ReleaseReply struct {
	Refused  *Refusal  `json:"refused,omitempty"`
	Unload   bool      `json:"unload"`
	Model    string    `json:"model,omitempty"`
	Endpoint string    `json:"endpoint,omitempty"`
	Backend  string    `json:"backend,omitempty"`
	Now      time.Time `json:"now"`
}

// StatusReply is the status, with notes from the arbiter, such as that
// it runs the default policy because the config could not be read.
type StatusReply struct {
	Refused *Refusal `json:"refused,omitempty"`
	Status
	Notes []string `json:"notes,omitempty"`
}

// ConfigReply is what `daisugi allotment config --json` prints: the
// allotment section of the config as this machine's arbiter must run
// it. The coppice server reads it, so the section is parsed in one
// place. Mode is auto, on or off; it governs the hooks, not the arbiter.
type ConfigReply struct {
	Mode   string `json:"mode"`
	Policy Policy `json:"policy"`
	Cards  []Card `json:"cards"`
}

// AdsReply is the resource ad of each card of this arbiter.
type AdsReply struct {
	Refused *Refusal  `json:"refused,omitempty"`
	Ads     []Ad      `json:"ads"`
	Now     time.Time `json:"now"`
}
