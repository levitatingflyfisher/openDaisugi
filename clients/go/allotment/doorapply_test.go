package allotment

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The door's half of an applied rule (ADR-0036, points 2(b) and 4): a
// call of the rule's caller, template and model goes to the rule's
// smaller model, and now and then the original model answers the same
// call in the background so the two can be held against each other.

// fakeRules is a rule book with one rule and a judge that answers what
// the test sets.
type fakeRules struct {
	mu      sync.Mutex
	caller  string
	tmpl    string
	model   string
	route   DoorRoute
	verdict ShadowResult
	judged  []string // small output + " | " + original output
	// fallback is what Fallback answers; fellBack the reasons it got.
	fallback ShadowResult
	fellBack []string
}

func (f *fakeRules) Fallback(_ DoorRoute, reason string) ShadowResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fellBack = append(f.fellBack, reason)
	return f.fallback
}

func (f *fakeRules) fallbacks() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.fellBack...)
}

func (f *fakeRules) Route(caller, template, model string) (DoorRoute, bool) {
	if caller == f.caller && template == f.tmpl && model == f.model {
		return f.route, true
	}
	return DoorRoute{}, false
}

func (f *fakeRules) Judge(_ DoorRoute, small Answer, smallStatus int, orig Answer, origStatus int) ShadowResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.judged = append(f.judged, small.Output+" | "+orig.Output)
	return f.verdict
}

func (f *fakeRules) judgedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.judged...)
}

// modelStub is a model server that answers a chat call with a text of its own
// and notes what reached it.
type modelStub struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []modelHit
	// delay holds the answer to a call of this holder.
	delay       map[string]time.Duration
	answer      string
	contentType string
	// status, when set, is the answer to every call: a body that says so.
	status int
}

type modelHit struct {
	model, holder, auth, apiKey, applied, path string
}

func newModelStub(t *testing.T, answer string) *modelStub {
	t.Helper()
	s := &modelStub{answer: answer, delay: map[string]time.Duration{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		var body struct {
			Model string `json:"model"`
		}
		json.Unmarshal(b, &body)
		c := modelHit{model: body.Model, holder: q.Header.Get(DoorHolderHeader), auth: q.Header.Get("Authorization"),
			apiKey: q.Header.Get("X-Api-Key"), applied: q.Header.Get(AppliedHeader), path: q.URL.Path}
		s.mu.Lock()
		s.calls = append(s.calls, c)
		d := s.delay[c.holder]
		s.mu.Unlock()
		if d > 0 {
			time.Sleep(d)
		}
		if s.status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(s.status)
			io.WriteString(w, `{"error":"the small server says `+http.StatusText(s.status)+`"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": s.answer + " from " + body.Model}, "finish_reason": "stop"}},
		})
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *modelStub) got() []modelHit {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]modelHit(nil), s.calls...)
}

const (
	applyBody  = `{"model":"big-m","messages":[{"role":"system","content":"Extract the id."},{"role":"user","content":"Ticket 4f3a9b21 has 3 parts."}]}`
	otherBody  = `{"model":"big-m","messages":[{"role":"system","content":"Describe the run."},{"role":"user","content":"Run 7."}]}`
	callerKey  = "sk-caller-key-0123456789"
	profileKey = "sk-profile-key-9876543210"
	applyGroup = "0123456789abcdef"
)

// applyRig is a door in front of the big model's server, a second server
// for the small model, a rule book and a record.
type applyRig struct {
	big, small *modelStub
	rules      *fakeRules
	door       *Door
	srv        *httptest.Server
	dir        string
}

func newApplyRig(t *testing.T, ledger DoorLedger, sameServer bool) *applyRig {
	t.Helper()
	r := &applyRig{big: newModelStub(t, "big answer"), small: newModelStub(t, "small answer"), dir: filepath.Join(t.TempDir(), "calls")}
	var err error
	if ledger == nil {
		r.door, err = NewRecordDoor("paid", r.big.srv.URL)
	} else {
		r.door, err = NewDoor(r.big.srv.URL, ledger)
	}
	if err != nil {
		t.Fatal(err)
	}
	base := r.small.srv.URL + "/v1"
	if sameServer {
		base = r.big.srv.URL + "/v1"
	}
	r.rules = &fakeRules{caller: "jobs", tmpl: TemplateHash([]byte(applyBody)), model: "big-m",
		route:   DoorRoute{Group: applyGroup, Stamp: "s1", BaseURL: base, Model: "small-m", Key: profileKey, ShadowEvery: 3},
		verdict: ShadowResult{Verdict: "pass"}}
	r.door.Rules = r.rules
	r.door.Recorder = NewRecorder(r.dir, func(string) {})
	r.srv = httptest.NewServer(r.door)
	t.Cleanup(r.srv.Close)
	return r
}

func (r *applyRig) call(t *testing.T, caller, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", r.srv.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set(DoorHolderHeader, caller)
	req.Header.Set("Authorization", "Bearer "+callerKey)
	req.Header.Set("X-Api-Key", callerKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// finish waits for the shadows, closes the record and reads it.
func (r *applyRig) finish(t *testing.T) ([]CallRecord, string) {
	t.Helper()
	// Close waits for the handlers, which add the records after the
	// caller has its answer.
	r.srv.Close()
	r.door.WaitShadows()
	r.door.Recorder.Close()
	raw, err := os.ReadFile(CallsFile(r.dir, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	var recs []CallRecord
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var c CallRecord
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, c)
	}
	return recs, string(raw)
}

func TestAnAppliedRuleSendsItsGroupToTheSmallerModelAndNoOtherCall(t *testing.T) {
	r := newApplyRig(t, nil, false)
	code, out := r.call(t, "jobs", applyBody)
	if code != 200 || !strings.Contains(out, "small answer from small-m") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	// Another caller with the same template, and the same caller with
	// another template, go to the model they asked for.
	r.call(t, "router", applyBody)
	r.call(t, "jobs", otherBody)

	small := r.small.got()
	if len(small) != 1 || small[0].model != "small-m" || small[0].path != "/v1/chat/completions" || small[0].applied != applyGroup {
		t.Fatalf("the small model's server got %+v", small)
	}
	// The small model is another server: the caller's keys stay behind,
	// and the profile's own key goes.
	if small[0].auth != "Bearer "+profileKey || small[0].apiKey != "" {
		t.Fatalf("the small model's server got Authorization %q, X-Api-Key %q", small[0].auth, small[0].apiKey)
	}
	recs, raw := r.finish(t)
	// The first applied call is shadowed: the big model answers it too,
	// in the background, named as the improver.
	big := r.big.got()
	if len(big) != 3 {
		t.Fatalf("the big model's server got %+v", big)
	}
	shadows := 0
	for _, c := range big {
		if c.model != "big-m" || c.auth != "Bearer "+callerKey {
			t.Fatalf("the big model's server got %+v", c)
		}
		if c.holder == "improver" {
			shadows++
		}
	}
	if shadows != 1 {
		t.Fatalf("%d shadow calls, want 1: %+v", shadows, big)
	}
	if j := r.rules.judgedCalls(); len(j) != 1 || j[0] != "small answer from small-m | big answer from big-m" {
		t.Fatalf("judged %v", j)
	}
	if len(recs) != 4 {
		t.Fatalf("%d records: %s", len(recs), raw)
	}
	var applied, shadow, plain int
	for _, c := range recs {
		switch {
		case c.Caller == "improver":
			shadow++
			if c.Applied != applyGroup || c.Model != "big-m" || c.Shadow != "pass" || c.Output != "big answer from big-m" {
				t.Fatalf("the shadow's record is %+v", c)
			}
		case c.Applied != "":
			applied++
			if c.Applied != applyGroup || c.Model != "small-m" || c.AskedModel != "big-m" || c.Caller != "jobs" || c.Output != "small answer from small-m" {
				t.Fatalf("the applied call's record is %+v", c)
			}
		default:
			plain++
			if c.Model != "big-m" || c.AskedModel != "" {
				t.Fatalf("a call with no rule was recorded as %+v", c)
			}
		}
	}
	if applied != 1 || shadow != 1 || plain != 2 {
		t.Fatalf("applied %d shadow %d plain %d", applied, shadow, plain)
	}
	// No key is recorded on any path.
	for _, k := range []string{callerKey, profileKey} {
		if strings.Contains(raw, k) {
			t.Fatalf("the record holds a key: %s", raw)
		}
	}
}

func TestTheDoorShadowsTheFirstAppliedCallAndEveryNthAfter(t *testing.T) {
	r := newApplyRig(t, nil, false)
	for i := 0; i < 7; i++ {
		r.call(t, "jobs", applyBody)
		// One shadow at a time: let each finish before the next call. The
		// handler starts the judge after the caller has the answer.
		time.Sleep(50 * time.Millisecond)
		r.door.WaitShadows()
	}
	r.finish(t)
	// ShadowEvery 3: calls 1, 4 and 7.
	if j := r.rules.judgedCalls(); len(j) != 3 {
		t.Fatalf("%d shadows of 7 calls, want 3", len(j))
	}
	if n := len(r.small.got()); n != 7 {
		t.Fatalf("the small model got %d of 7 calls", n)
	}
}

func TestTheShadowNeverDelaysTheCaller(t *testing.T) {
	r := newApplyRig(t, nil, false)
	r.big.delay["improver"] = 1500 * time.Millisecond
	start := time.Now()
	code, out := r.call(t, "jobs", applyBody)
	took := time.Since(start)
	if code != 200 || !strings.Contains(out, "small answer") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	if took > 700*time.Millisecond {
		t.Fatalf("the caller waited %s for the shadow", took)
	}
	if j := r.rules.judgedCalls(); len(j) != 0 {
		t.Fatalf("judged before the shadow answered: %v", j)
	}
	r.finish(t)
	if j := r.rules.judgedCalls(); len(j) != 1 {
		t.Fatalf("judged %v after the shadow answered", j)
	}
}

func TestADemotionIsWrittenInTheShadowsRecord(t *testing.T) {
	r := newApplyRig(t, nil, false)
	r.rules.verdict = ShadowResult{Verdict: "miss", Demoted: "2 misses in the last 2 shadows; the prose bar allows 1 in 10"}
	r.call(t, "jobs", applyBody)
	recs, raw := r.finish(t)
	for _, c := range recs {
		if c.Caller == "improver" {
			if c.Shadow != "miss" || !strings.Contains(c.Demoted, "2 misses") {
				t.Fatalf("the shadow's record is %+v", c)
			}
			return
		}
	}
	t.Fatalf("no shadow record: %s", raw)
}

// shadowLedger is a fake ledger that also takes the scavenger claims of
// shadows.
type shadowLedger struct {
	*fakeDoorLedger
	shadows []string
}

func (s *shadowLedger) HoldShadow(_ context.Context, holder, model string) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shadows = append(s.shadows, holder+" "+model)
	return context.Background(), func() {}, nil
}

func TestOnTheLocalDoorARuleOnTheSameServerSwapsTheModelAndClaimsForIt(t *testing.T) {
	ledger := &shadowLedger{fakeDoorLedger: &fakeDoorLedger{runs: map[string]bool{}}}
	r := newApplyRig(t, ledger, true)
	code, out := r.call(t, "jobs", applyBody)
	if code != 200 || !strings.Contains(out, "small answer") && !strings.Contains(out, "from small-m") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	r.finish(t)
	if got := ledger.claims(); len(got) != 1 || got[0] != "door:jobs small-m" {
		t.Fatalf("the door claimed %v", got)
	}
	// The shadow takes a scavenger claim on the original model: it never
	// takes the card from a lead.
	if len(ledger.shadows) != 1 || ledger.shadows[0] != "improver big-m" {
		t.Fatalf("the shadow claimed %v", ledger.shadows)
	}
	var models []string
	for _, c := range r.big.got() {
		models = append(models, c.model+" "+c.holder)
		// The same server: the caller's headers go unchanged.
		if c.auth != "Bearer "+callerKey {
			t.Fatalf("Authorization %q", c.auth)
		}
	}
	if len(models) != 2 || models[0] == models[1] {
		t.Fatalf("the server got %v", models)
	}
	if len(r.small.got()) != 0 {
		t.Fatal("the other server was called")
	}
}

func TestACallThatCameThroughAnAppliedRuleIsNotRuledAgain(t *testing.T) {
	r := newApplyRig(t, nil, false)
	req, _ := http.NewRequest("POST", r.srv.URL+"/v1/chat/completions", strings.NewReader(applyBody))
	req.Header.Set(DoorHolderHeader, "jobs")
	req.Header.Set(AppliedHeader, applyGroup)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	recs, _ := r.finish(t)
	if len(r.small.got()) != 0 || len(recs) != 1 || recs[0].Applied != applyGroup || recs[0].Model != "big-m" {
		t.Fatalf("small %v, records %+v", r.small.got(), recs)
	}
}

func TestAClosingDoorStopsItsShadowsWithNoVerdict(t *testing.T) {
	r := newApplyRig(t, nil, false)
	r.big.delay["improver"] = 5 * time.Second
	r.call(t, "jobs", applyBody)
	r.srv.Close()
	start := time.Now()
	r.door.StopShadows()
	r.door.WaitShadows()
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the closing door waited %s for its shadow", took)
	}
	if j := r.rules.judgedCalls(); len(j) != 0 {
		t.Fatalf("a stopped shadow was judged: %v", j)
	}
	recs, _ := r.finish(t)
	for _, c := range recs {
		if c.Caller == "improver" && !strings.HasPrefix(c.Shadow, "none") {
			t.Fatalf("the stopped shadow's record is %+v", c)
		}
	}
}

// An improvement must never break a caller that worked: a rerouted call
// the small model cannot answer goes once to the original model.

// fallbackRig is an apply rig whose rule never shadows, so the only call
// to the big model is a fallback.
func fallbackRig(t *testing.T, ledger DoorLedger, sameServer bool) *applyRig {
	t.Helper()
	r := newApplyRig(t, ledger, sameServer)
	r.rules.route.ShadowEvery = 1000
	// The first applied call is shadowed: count it as made, so the call
	// under test is not.
	r.door.sample(r.rules.route)
	return r
}

func checkFellBack(t *testing.T, r *applyRig, reason string) {
	t.Helper()
	recs, raw := r.finish(t)
	if len(recs) != 1 {
		t.Fatalf("%d records: %s", len(recs), raw)
	}
	c := recs[0]
	if c.Applied != applyGroup || !strings.Contains(c.Fallback, reason) || c.Model != "big-m" || c.Status != 200 || c.Output != "big answer from big-m" {
		t.Fatalf("the record is %+v", c)
	}
	for _, k := range []string{callerKey, profileKey} {
		if strings.Contains(raw, k) {
			t.Fatalf("the record holds a key: %s", raw)
		}
	}
	if fb := r.rules.fallbacks(); len(fb) != 1 || !strings.Contains(fb[0], reason) {
		t.Fatalf("the rule book was told %v", fb)
	}
	big := r.big.got()
	if len(big) != 1 || big[0].model != "big-m" || big[0].holder != "jobs" || big[0].auth != "Bearer "+callerKey || big[0].applied != "" {
		t.Fatalf("the big model's server got %+v", big)
	}
}

func TestARefusedSmallModelFallsBackToTheOriginal(t *testing.T) {
	r := fallbackRig(t, nil, false)
	r.small.srv.Close()
	code, out := r.call(t, "jobs", applyBody)
	if code != 200 || !strings.Contains(out, "big answer from big-m") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	checkFellBack(t, r, "could not be reached")
}

func TestASmallModelThatAnswers503FallsBackToTheOriginal(t *testing.T) {
	r := fallbackRig(t, nil, false)
	r.small.status = 503
	code, out := r.call(t, "jobs", applyBody)
	if code != 200 || !strings.Contains(out, "big answer from big-m") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	checkFellBack(t, r, "answered 503")
	if n := len(r.small.got()); n != 1 {
		t.Fatalf("the small model was asked %d times", n)
	}
}

func TestASmallModelThatTimesOutFallsBackToTheOriginal(t *testing.T) {
	old := ruleHeaderWait
	ruleHeaderWait = 200 * time.Millisecond
	t.Cleanup(func() { ruleHeaderWait = old })
	r := fallbackRig(t, nil, false)
	r.small.delay["jobs"] = time.Second
	code, out := r.call(t, "jobs", applyBody)
	if code != 200 || !strings.Contains(out, "big answer from big-m") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	checkFellBack(t, r, "did not answer within")
}

func TestA400FromTheSmallModelGoesToTheCaller(t *testing.T) {
	r := fallbackRig(t, nil, false)
	r.small.status = 400
	code, out := r.call(t, "jobs", applyBody)
	if code != 400 || !strings.Contains(out, "Bad Request") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	recs, _ := r.finish(t)
	if len(r.big.got()) != 0 || len(r.rules.fallbacks()) != 0 || len(recs) != 1 || recs[0].Fallback != "" || recs[0].Status != 400 {
		t.Fatalf("big %v, fallbacks %v, records %+v", r.big.got(), r.rules.fallbacks(), recs)
	}
}

func TestAFallbackThatDemotesIsWrittenInTheRecord(t *testing.T) {
	r := fallbackRig(t, nil, false)
	r.small.status = 502
	r.rules.fallback = ShadowResult{Verdict: "miss", Demoted: "2 miss(es)"}
	r.call(t, "jobs", applyBody)
	recs, _ := r.finish(t)
	if len(recs) != 1 || recs[0].Demoted != "2 miss(es)" {
		t.Fatalf("records %+v", recs)
	}
}

func TestOnTheLocalDoorAFallbackClaimsTheOriginalModel(t *testing.T) {
	ledger := &shadowLedger{fakeDoorLedger: &fakeDoorLedger{runs: map[string]bool{}}}
	r := fallbackRig(t, ledger, false)
	r.small.srv.Close()
	code, out := r.call(t, "jobs", applyBody)
	if code != 200 || !strings.Contains(out, "big answer from big-m") {
		t.Fatalf("the caller got %d %s", code, out)
	}
	r.finish(t)
	if got := ledger.claims(); len(got) != 1 || got[0] != "door:jobs big-m" {
		t.Fatalf("the door claimed %v", got)
	}
}

// fakeScriptRules is a rule book with a local script rule.
type fakeScriptRules struct {
	fakeRules
	scriptRoute DoorScriptRoute
}

func (f *fakeScriptRules) ScriptRoute(caller, template, model string) (DoorScriptRoute, bool) {
	if caller == f.caller && template == f.tmpl && model == f.model {
		return f.scriptRoute, true
	}
	return DoorScriptRoute{}, false
}

func TestAScriptRuleServesLocallyWithZeroGPULeaseAndShadows(t *testing.T) {
	ledger := &shadowLedger{fakeDoorLedger: &fakeDoorLedger{runs: map[string]bool{}}}
	big := newModelStub(t, "big answer")
	door, err := NewDoor(big.srv.URL, ledger)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "calls")
	rules := &fakeScriptRules{
		fakeRules: fakeRules{
			caller:  "jobs",
			tmpl:    TemplateHash([]byte(applyBody)),
			model:   "big-m",
			verdict: ShadowResult{Verdict: "pass"},
		},
		scriptRoute: DoorScriptRoute{
			Group:       applyGroup,
			Stamp:       "s1",
			Form:        "parameterized-script",
			ShadowEvery: 20,
			Run: func(_ context.Context, _ []byte) ScriptOutcome {
				return ScriptOutcome{Answer: Answer{Output: `{"id":"4f3a9b21","parts":3}`}}
			},
		},
	}
	door.Rules = rules
	door.Recorder = NewRecorder(dir, func(string) {})
	srv := httptest.NewServer(door)
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(applyBody))
	req.Header.Set(DoorHolderHeader, "jobs")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `\"id\":\"4f3a9b21\"`) {
		t.Fatalf("got %d %s", resp.StatusCode, b)
	}
	srv.Close()
	door.WaitShadows()
	door.Recorder.Close()

	// Zero primary GPU lease claimed for script execution; shadow uses scavenger.
	if got := ledger.claims(); len(got) != 0 {
		t.Fatalf("script rule claimed GPU lease: %v", got)
	}
	if len(ledger.shadows) != 1 || ledger.shadows[0] != "improver big-m" {
		t.Fatalf("shadows %v", ledger.shadows)
	}
	if j := rules.judgedCalls(); len(j) != 1 || !strings.HasPrefix(j[0], `{"id":"4f3a9b21","parts":3} | `) {
		t.Fatalf("judged %v", j)
	}
	raw, err := os.ReadFile(CallsFile(dir, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"model":"script"`) || !strings.Contains(string(raw), `"asked_model":"big-m"`) || !strings.Contains(string(raw), `"tokens_in":0`) {
		t.Fatalf("unexpected record: %s", raw)
	}
}

func TestAScriptPassThroughDoesNotCountAsMissOrDemote(t *testing.T) {
	big := newModelStub(t, "big answer")
	door, err := NewRecordDoor("paid", big.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	rules := &fakeScriptRules{
		fakeRules: fakeRules{
			caller: "jobs",
			tmpl:   TemplateHash([]byte(applyBody)),
			model:  "big-m",
		},
		scriptRoute: DoorScriptRoute{
			Group:       applyGroup,
			Stamp:       "s1",
			Form:        "parameterized-script",
			ShadowEvery: 20,
			Run: func(_ context.Context, _ []byte) ScriptOutcome {
				return ScriptOutcome{PassThrough: true}
			},
		},
	}
	door.Rules = rules
	srv := httptest.NewServer(door)
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(applyBody))
	req.Header.Set(DoorHolderHeader, "jobs")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "big answer from big-m") {
		t.Fatalf("got %d %s", resp.StatusCode, b)
	}
	if fb := rules.fallbacks(); len(fb) != 0 {
		t.Fatalf("pass-through counted as fallback miss: %v", fb)
	}
}

func TestAScriptErrorFallsBackOnceClaimsGPUAndCountsMiss(t *testing.T) {
	ledger := &shadowLedger{fakeDoorLedger: &fakeDoorLedger{runs: map[string]bool{}}}
	big := newModelStub(t, "big answer")
	door, err := NewDoor(big.srv.URL, ledger)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "calls")
	rules := &fakeScriptRules{
		fakeRules: fakeRules{
			caller:   "jobs",
			tmpl:     TemplateHash([]byte(applyBody)),
			model:    "big-m",
			fallback: ShadowResult{Verdict: "miss", Demoted: "1 miss(es) in the last 1 check(s)"},
		},
		scriptRoute: DoorScriptRoute{
			Group:       applyGroup,
			Stamp:       "s1",
			Form:        "parameterized-script",
			ShadowEvery: 20,
			Run: func(_ context.Context, _ []byte) ScriptOutcome {
				return ScriptOutcome{Err: "parameter extraction failed"}
			},
		},
	}
	door.Rules = rules
	door.Recorder = NewRecorder(dir, func(string) {})
	srv := httptest.NewServer(door)
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(applyBody))
	req.Header.Set(DoorHolderHeader, "jobs")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "big answer from big-m") {
		t.Fatalf("got %d %s", resp.StatusCode, b)
	}
	srv.Close()
	door.WaitShadows()
	door.Recorder.Close()

	if got := ledger.claims(); len(got) != 1 || got[0] != "door:jobs big-m" {
		t.Fatalf("fallback claims %v", got)
	}
	if fb := rules.fallbacks(); len(fb) != 1 || fb[0] != "parameterized-script: parameter extraction failed" && fb[0] != "parameter extraction failed" {
		t.Fatalf("fallbacks %v", fb)
	}
	raw, _ := os.ReadFile(CallsFile(dir, time.Now()))
	if !strings.Contains(string(raw), `"fallback":"parameter extraction failed"`) || !strings.Contains(string(raw), `"demoted":"1 miss(es)`) {
		t.Fatalf("record %s", raw)
	}
}
