package router

import (
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"regexp"
	"time"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
)

// This file is the meter of opendaisugi.router (price_turn,
// measure_turn, _strictly_cheaper) and router_journal.record_turn.

// Price is (input, output) USD per million tokens.
type Price struct{ In, Out float64 }

// Prices is a price table; its keys are model ids.
type Prices map[string]Price

// DefaultPrices is _PRICES_PER_MTOK.
func DefaultPrices() Prices {
	return Prices{
		"claude-fable-5-1": {10.0, 50.0},
		"claude-opus-5":    {5.0, 25.0},
		"claude-sonnet-5":  {2.0, 10.0},
		"claude-haiku-5-5": {0.10, 0.50},
		"gemini-4-neon":    {1.25, 10.0},
		"gemini-4-argon":   {0.50, 3.0},
		"gemini-4-carbon":  {0.25, 1.50},
		"claude-opus-4-8":  {15.0, 75.0},
		"claude-haiku-4-5": {1.0, 5.0},
	}
}

// fallbackPrice is _FALLBACK_PRICE: a guess at a cloud model the table
// does not name.
var fallbackPrice = Price{3.0, 15.0}

const (
	cacheReadMult  = 0.1
	cacheWriteMult = 1.25
)

// lookup is prices.get(model, fallback): an unhashable model raises.
func (p Prices) lookup(model any, fallback Price) (Price, error) {
	if !hashable(model) {
		return Price{}, errRaise
	}
	if s, ok := model.(string); ok {
		if pr, has := p[s]; has {
			return pr, nil
		}
	}
	return fallback, nil
}

// has is `model in prices`: an unhashable model raises.
func (p Prices) has(model any) (bool, error) {
	if !hashable(model) {
		return false, errRaise
	}
	s, ok := model.(string)
	if !ok {
		return false, nil
	}
	_, has := p[s]
	return has, nil
}

// StrictlyCheaper is _strictly_cheaper: both models priced and the
// served one cheaper on input and on output.
func (p Prices) StrictlyCheaper(served, requested any) (bool, error) {
	hs, err := p.has(served)
	if err != nil {
		return false, err
	}
	if !hs {
		return false, nil
	}
	hr, err := p.has(requested)
	if err != nil {
		return false, err
	}
	if !hr {
		return false, nil
	}
	s, r := p[served.(string)], p[requested.(string)]
	return s.In < r.In && s.Out < r.Out, nil
}

// Cost is TurnCost.
type Cost struct {
	Model                             any
	In, Out, CacheRead, CacheCreation *big.Int
	Dollars                           float64
}

// priceTurn is price_turn: every bucket priced, in Python's order of
// operations. fallback prices a model the table does not name.
func (p Prices) priceTurn(model any, fallback Price, in, out, cr, cc *big.Int) (Cost, error) {
	pr, err := p.lookup(model, fallback)
	if err != nil {
		return Cost{}, err
	}
	fin, err := intToFloat(in)
	if err != nil {
		return Cost{}, err
	}
	fcr, err := intToFloat(cr)
	if err != nil {
		return Cost{}, err
	}
	fcc, err := intToFloat(cc)
	if err != nil {
		return Cost{}, err
	}
	fout, err := intToFloat(out)
	if err != nil {
		return Cost{}, err
	}
	// Each product is rounded on its own, as Python rounds it: the
	// conversions keep the compiler from fusing a multiply and an add.
	a := float64(fin * pr.In)
	b := float64(float64(fcr*pr.In) * cacheReadMult)
	c := float64(float64(fcc*pr.In) * cacheWriteMult)
	d := float64(fout * pr.Out)
	dollars := float64(float64(float64(a+b)+c)+d) / 1_000_000
	return Cost{Model: model, In: in, Out: out, CacheRead: cr, CacheCreation: cc, Dollars: dollars}, nil
}

// Saving is TurnSaving.
type Saving struct {
	Actual, Counterfactual Cost
	Estimated              bool
}

// FrontierTokensSaved is frontier_tokens_saved: the whole turn when the
// served model differs from the counterfactual's.
func (s Saving) FrontierTokensSaved() *big.Int {
	n := new(big.Int)
	if !pyEqual(s.Actual.Model, s.Counterfactual.Model) {
		n.Add(n, s.Actual.In).Add(n, s.Actual.CacheRead).Add(n, s.Actual.CacheCreation).Add(n, s.Actual.Out)
	}
	return n
}

// measure is measure_turn: the usage block's four buckets, int() each.
func (p Prices) measure(d Decision, usage any, fallback Price) (Saving, error) {
	ints := make([]*big.Int, 4)
	for i, k := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		v, err := get(usage, k, pyjson.Int{Text: "0"})
		if err != nil {
			return Saving{}, err
		}
		n, err := pyInt(v)
		if err != nil {
			return Saving{}, err
		}
		ints[i] = n
	}
	actual, err := p.priceTurn(d.Model, fallback, ints[0], ints[1], ints[2], ints[3])
	if err != nil {
		return Saving{}, err
	}
	if !d.Downgraded {
		return Saving{Actual: actual, Counterfactual: actual}, nil
	}
	cf, err := p.priceTurn(d.RequestedModel, fallback, ints[0], ints[1], ints[2], ints[3])
	if err != nil {
		return Saving{}, err
	}
	return Saving{Actual: actual, Counterfactual: cf, Estimated: true}, nil
}

var whitespaceRun = regexp.MustCompile(`[\t\n\v\f\r\x1c-\x1f \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]+`)

// usageBuckets are the four usage keys the meter reads.
var usageBuckets = []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"}

// UsageUnknown is usage_unknown: a usage dict that names none of the
// meter's buckets is a turn whose usage the upstream never reported.
func UsageUnknown(usage any) bool {
	o, ok := usage.(*pyjson.Object)
	if !ok {
		return false
	}
	for _, k := range usageBuckets {
		if _, has := o.Get(k); has {
			return false
		}
	}
	return true
}

// TurnSignature is turn_signature: SHA-256 of the stripped, lowered,
// whitespace-collapsed ask, 16 hex digits. A lone surrogate raises.
func TurnSignature(task string) (string, error) {
	norm := whitespaceRun.ReplaceAllString(pystr.Lower(pystr.Strip(task)), " ")
	b, exc := pystr.EncodeUTF8(norm)
	if exc != nil {
		return "", errRaise
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16], nil
}

// Record is RouterTurnRecord, as the journal line holds it.
type Record struct {
	CreatedAt      string
	Signature      string
	Task           string
	Tier           string
	RequestedModel any
	Model          any
	Difficulty     float64
	Downgraded     bool
	Estimated      bool
	In, Out        *big.Int
	FrontierSaved  *big.Int
	Actual         float64
	Counterfactual float64
	CacheRead      *big.Int
	CacheCreation  *big.Int
	// Elapsed is elapsed_ms: the turn's time in the proxy, or nil.
	Elapsed *float64
	// Pane and Floor are the coppice pane and floor the turn came from.
	// The journal line has these two keys only when they are set.
	Pane, Floor string
	// TurnID and Reason are the knn router's row id and one-line reason.
	// The journal line has these keys only for a turn routed in knn mode.
	TurnID, Reason string
	// UsageUnknown is set when the upstream reported no usage at all: the
	// token counts are 0 only because nothing was read. The journal line
	// has the key only then.
	UsageUnknown bool
}

// recordTurn is record_turn with created_at stamped now (UTC seconds).
func recordTurn(d Decision, s Saving, task, ask string, now time.Time) (Record, error) {
	sig := ""
	if pystr.Strip(ask) != "" {
		var err error
		if sig, err = TurnSignature(ask); err != nil {
			return Record{}, err
		}
	}
	return Record{
		CreatedAt: now.UTC().Format("2006-01-02T15:04:05Z"), Signature: sig, Task: task, Tier: d.Tier,
		RequestedModel: d.RequestedModel, Model: d.Model, Difficulty: d.Difficulty, Downgraded: d.Downgraded,
		Estimated: s.Estimated, In: s.Actual.In, Out: s.Actual.Out, FrontierSaved: s.FrontierTokensSaved(),
		Actual: s.Actual.Dollars, Counterfactual: s.Counterfactual.Dollars,
		CacheRead: s.Actual.CacheRead, CacheCreation: s.Actual.CacheCreation,
	}, nil
}

// JSON is json.dumps(asdict(record)).
func (r Record) JSON() string {
	o := pyjson.NewObjectCap(16)
	o.Set("created_at", r.CreatedAt).Set("signature", r.Signature).Set("task", r.Task).Set("tier", r.Tier)
	o.Set("requested_model", r.RequestedModel).Set("model", r.Model).Set("difficulty", r.Difficulty)
	o.Set("downgraded", r.Downgraded).Set("estimated", r.Estimated)
	o.Set("input_tokens", bigInt(r.In)).Set("output_tokens", bigInt(r.Out))
	o.Set("frontier_tokens_saved", bigInt(r.FrontierSaved))
	o.Set("actual_dollars", r.Actual).Set("counterfactual_dollars", r.Counterfactual)
	o.Set("cache_read_tokens", bigInt(r.CacheRead)).Set("cache_creation_tokens", bigInt(r.CacheCreation))
	if r.Elapsed != nil {
		o.Set("elapsed_ms", pyjson.Float(*r.Elapsed))
	} else {
		o.Set("elapsed_ms", nil)
	}
	if r.Pane != "" {
		o.Set("pane", r.Pane).Set("floor", r.Floor)
	}
	if r.TurnID != "" {
		o.Set("turn_id", r.TurnID)
	}
	if r.Reason != "" {
		o.Set("reason", r.Reason)
	}
	if r.UsageUnknown {
		o.Set("usage_unknown", true)
	}
	return pyjson.Dumps(o, true)
}

func bigInt(n *big.Int) pyjson.Int { return pyjson.Int{Text: n.String()} }

// PriceMessage is router_status's price of one transcript message: the
// four buckets at the model's list price, or at the fallback price with
// known false when the table does not name the model.
func PriceMessage(model string, in, out, cr, cc int64) (dollars float64, known bool) {
	pr, known := DefaultPrices()[model]
	if !known {
		pr = fallbackPrice
	}
	a := float64(float64(in) * pr.In)
	b := float64(float64(float64(cr)*pr.In) * cacheReadMult)
	c := float64(float64(float64(cc)*pr.In) * cacheWriteMult)
	d := float64(float64(out) * pr.Out)
	return float64(float64(float64(a+b)+c)+d) / 1_000_000, known
}

// LocalTurnLine is the journal line voice/cleanup.py's _journal_cleanup
// writes for one fixed local-model call: tier1-local, never a downgrade,
// priced at zero dollars for its own model, with the text as the task and
// the ask.
func LocalTurnLine(model, text, reason string, in, out *big.Int, now time.Time) (string, error) {
	d := Decision{Tier: "tier1-local", Model: model, RequestedModel: model,
		Difficulty: EstimateDifficulty(text), Reason: reason}
	usage := pyjson.NewObject()
	usage.Set("input_tokens", pyjson.Int{Text: in.String()})
	usage.Set("output_tokens", pyjson.Int{Text: out.String()})
	s, err := Prices{model: {0.0, 0.0}}.measure(d, usage, fallbackPrice)
	if err != nil {
		return "", err
	}
	r, err := recordTurn(d, s, text, text, now)
	if err != nil {
		return "", err
	}
	return r.JSON(), nil
}
