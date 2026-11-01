package callimprove

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

var applyAt = time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)

const applyReq = `{"model":"big-m","messages":[{"role":"system","content":"Extract the id as JSON."},{"role":"user","content":"Ticket 4f3a9b21 has 3 parts."}]}`

// applyHome is a data home with self_improve set, and one proposal of the
// given kind that passed: caller jobs, applyReq's template, big-m to
// small-m on the profile small.
func applyHome(t *testing.T, selfImprove bool, kind string) (string, string) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(fmt.Sprintf("self_improve: %v\n", selfImprove)), 0o600); err != nil {
		t.Fatal(err)
	}
	tmpl := allotment.TemplateHash([]byte(applyReq))
	id := GroupID("jobs", tmpl, "big-m")
	rep := Report{Since: "2026-11-15T00:00:00Z", Candidates: []Candidate{{ID: id, Caller: "jobs", Template: tmpl, Model: "big-m",
		Route: "/v1/chat/completions", Calls: 24, To: &Rung{Profile: "small", Model: "small-m"}, Kind: kind, Passed: true}}}
	if _, err := WriteProposals(ProposalDir(home), rep, applyAt); err != nil {
		t.Fatal(err)
	}
	return home, id
}

func setSelfImprove(t *testing.T, home string, on bool) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(fmt.Sprintf("self_improve: %v\n", on)), 0o600); err != nil {
		t.Fatal(err)
	}
}

var smallTarget = Target{Profile: "small", Model: "small-m", BaseURL: "http://127.0.0.1:9/v1"}

func TestApplyWritesARuleAndMarksTheProposal(t *testing.T) {
	home, id := applyHome(t, true, Structured)
	r, err := Apply(home, id, smallTarget, applyAt)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != StateOn || r.ToModel != "small-m" || r.ShadowEvery != DefaultShadowEvery || r.Window != DefaultWindow || r.Bar != 1 || r.Allowed() != 0 {
		t.Fatalf("rule %+v", r)
	}
	rs, err := ReadRules(home)
	if err != nil || len(rs.Rules) != 1 || rs.Rules[0].Group != id {
		t.Fatalf("rules %+v %v", rs, err)
	}
	if fi, _ := os.Stat(AppliedPath(home)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	p, _ := ReadProposal(home, id)
	if !p.Applied || p.AppliedAt == "" {
		t.Fatalf("proposal %+v", p)
	}
	// The profile's model changed since the check: no apply.
	if _, err := Apply(home, id, Target{Profile: "small", Model: "tiny-m"}, applyAt); err == nil || !strings.Contains(err.Error(), "run daisugi improve calls --propose again") {
		t.Fatalf("err %v", err)
	}
	if _, err := Apply(home, "00000000000000aa", smallTarget, applyAt); err == nil || !strings.Contains(err.Error(), "no proposal") {
		t.Fatalf("err %v", err)
	}
	if _, err := Apply(home, "../x", smallTarget, applyAt); err == nil {
		t.Fatal("a path was taken for a group")
	}
}

func TestRevertTakesTheRuleOutAndMarksTheProposal(t *testing.T) {
	home, id := applyHome(t, true, Prose)
	if _, err := Apply(home, id, smallTarget, applyAt); err != nil {
		t.Fatal(err)
	}
	if _, err := Revert(home, id, applyAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rs, _ := ReadRules(home)
	p, _ := ReadProposal(home, id)
	if len(rs.Rules) != 0 || p.Applied || p.Reverted == "" {
		t.Fatalf("rules %+v proposal %+v", rs, p)
	}
	if _, err := Revert(home, id, applyAt); err == nil || !strings.Contains(err.Error(), "no rule") {
		t.Fatalf("err %v", err)
	}
}

func TestTheBookFollowsTheFileAndSelfImprove(t *testing.T) {
	home, id := applyHome(t, true, Structured)
	book := NewBook(home, func(p string) string { return "key-of-" + p }, nil)
	tmpl := allotment.TemplateHash([]byte(applyReq))
	if _, ok := book.Route("jobs", tmpl, "big-m"); ok {
		t.Fatal("a route before any apply")
	}
	// Applied while the door runs: the next call reads it, no restart.
	if _, err := Apply(home, id, smallTarget, applyAt); err != nil {
		t.Fatal(err)
	}
	rt, ok := book.Route("jobs", tmpl, "big-m")
	if !ok || rt.Model != "small-m" || rt.BaseURL != smallTarget.BaseURL || rt.Key != "key-of-small" || rt.Group != id || rt.ShadowEvery != 20 {
		t.Fatalf("route %+v %v", rt, ok)
	}
	for _, c := range [][3]string{{"router", tmpl, "big-m"}, {"jobs", "ffffffffffffffff", "big-m"}, {"jobs", tmpl, "small-m"}} {
		if _, ok := book.Route(c[0], c[1], c[2]); ok {
			t.Fatalf("%v was routed", c)
		}
	}
	// self_improve off: the door follows no rule.
	setSelfImprove(t, home, false)
	if _, ok := book.Route("jobs", tmpl, "big-m"); ok {
		t.Fatal("routed with self_improve off")
	}
	setSelfImprove(t, home, true)
	if _, ok := book.Route("jobs", tmpl, "big-m"); !ok {
		t.Fatal("not routed with self_improve on again")
	}
	if _, err := Revert(home, id, applyAt); err != nil {
		t.Fatal(err)
	}
	if _, ok := book.Route("jobs", tmpl, "big-m"); ok {
		t.Fatal("routed after revert")
	}
}

func chat(s string) allotment.Answer { return allotment.Answer{Output: s} }

func TestAStructuredRuleIsDemotedAtItsFirstMiss(t *testing.T) {
	home, id := applyHome(t, true, Structured)
	Apply(home, id, smallTarget, applyAt)
	book := NewBook(home, nil, nil)
	tmpl := allotment.TemplateHash([]byte(applyReq))
	rt, _ := book.Route("jobs", tmpl, "big-m")
	if res := book.Judge(rt, chat(`{"id":"4f3a9b21"}`), 200, chat(`{"id":"4f3a9b21"}`), 200); res.Verdict != "pass" || res.Demoted != "" {
		t.Fatalf("%+v", res)
	}
	// The original model did not answer: no verdict, nothing counted.
	if res := book.Judge(rt, chat(`{"id":"x"}`), 200, chat(""), 503); !strings.HasPrefix(res.Verdict, "none") {
		t.Fatalf("%+v", res)
	}
	res := book.Judge(rt, chat(`{"id":"4f3a9b22"}`), 200, chat(`{"id":"4f3a9b21"}`), 200)
	if res.Verdict != "miss" || !strings.Contains(res.Demoted, "structured bar of 100% allows 0 in 10") {
		t.Fatalf("%+v", res)
	}
	if _, ok := book.Route("jobs", tmpl, "big-m"); ok {
		t.Fatal("a demoted rule still routes")
	}
	rs, _ := ReadRules(home)
	r := rs.Rules[0]
	if r.State != StateDemoted || r.Shadows != 2 || r.ShadowsPassed != 1 || r.DemotedAt == "" {
		t.Fatalf("rule %+v", r)
	}
	// A shadow of the demoted rule counts for nothing.
	if res := book.Judge(rt, chat("x"), 200, chat("x"), 200); res.Verdict != "none: the rule is demoted" {
		t.Fatalf("%+v", res)
	}
}

func TestAProseRuleKeepsOneMissInTenAndIsDemotedAtTheSecond(t *testing.T) {
	home, id := applyHome(t, true, Prose)
	Apply(home, id, smallTarget, applyAt)
	book := NewBook(home, nil, nil)
	rt, _ := book.Route("jobs", allotment.TemplateHash([]byte(applyReq)), "big-m")
	good := chat("Run 4f3a9b21 had 3 errors on 2026-11-02.")
	bad := chat("Something happened.")
	if res := book.Judge(rt, bad, 200, good, 200); res.Verdict != "miss" || res.Demoted != "" {
		t.Fatalf("first miss: %+v", res)
	}
	// Ten passes push the miss out of the window.
	for i := 0; i < 10; i++ {
		if res := book.Judge(rt, good, 200, good, 200); res.Verdict != "pass" {
			t.Fatalf("%+v", res)
		}
	}
	if res := book.Judge(rt, bad, 500, good, 200); res.Verdict != "miss" || res.Demoted != "" {
		t.Fatalf("a miss alone in the window demoted: %+v", res)
	}
	res := book.Judge(rt, bad, 200, good, 200)
	if res.Verdict != "miss" || !strings.HasPrefix(res.Demoted, "2 miss(es) in the last 10 check(s)") {
		t.Fatalf("%+v", res)
	}
}

// fakeModels is two model servers: the big model answers right, the
// small one answers wrong, and each notes the model it was asked for.
type fakeModels struct {
	mu     sync.Mutex
	models []string
}

func (f *fakeModels) server(t *testing.T, answer string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct{ Model string }
		json.Unmarshal(b, &req)
		f.mu.Lock()
		f.models = append(f.models, req.Model+" "+r.Header.Get(allotment.DoorHolderHeader))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeModels) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.models...)
}

func TestAShadowThatMissesDemotesTheRuleAndTheNextCallGoesToTheOriginal(t *testing.T) {
	home, id := applyHome(t, true, Structured)
	models := &fakeModels{}
	big := models.server(t, `{"id":"4f3a9b21","parts":3}`)
	small := models.server(t, `{"id":"4f3a9b21","parts":4}`)
	if _, err := Apply(home, id, Target{Profile: "small", Model: "small-m", BaseURL: small.URL + "/v1"}, applyAt); err != nil {
		t.Fatal(err)
	}
	door, err := allotment.NewRecordDoor("paid", big.URL)
	if err != nil {
		t.Fatal(err)
	}
	door.Rules = NewBook(home, nil, nil)
	srv := httptest.NewServer(door)
	defer srv.Close()
	call := func() string {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(applyReq))
		req.Header.Set(allotment.DoorHolderHeader, "jobs")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	// The first applied call goes to the small model and is shadowed.
	if out := call(); !strings.Contains(out, `\"parts\":4`) {
		t.Fatalf("the first call got %s", out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		rs, _ := ReadRules(home)
		if rs.Rules[0].State == StateDemoted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not demoted: %+v", rs.Rules[0])
		}
		time.Sleep(10 * time.Millisecond)
	}
	if out := call(); !strings.Contains(out, `\"parts\":3`) {
		t.Fatalf("the call after the demotion got %s", out)
	}
	door.WaitShadows()
	got := models.seen()
	want := map[string]int{"small-m jobs": 1, "big-m improver": 1, "big-m jobs": 1}
	for _, m := range got {
		want[m]--
	}
	for k, n := range want {
		if n != 0 {
			t.Fatalf("the servers saw %v (%s off by %d)", got, k, n)
		}
	}
}

func TestTheAnalysisLeavesAppliedCallsAndShadowsOut(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "calls")
	os.MkdirAll(dir, 0o700)
	var lines []string
	at := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		for _, c := range []struct{ caller, model string }{{"jobs", "small-m"}, {"improver", "big-m"}} {
			b, _ := json.Marshal(map[string]any{"time": at.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339Nano),
				"caller": c.caller, "route": "/v1/chat/completions", "model": c.model, "template": "aaaaaaaaaaaaaaaa",
				"applied": "0123456789abcdef", "status": 200, "request": json.RawMessage(applyReq), "output": "x"})
			lines = append(lines, string(b))
		}
	}
	os.WriteFile(filepath.Join(dir, "2026-11.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	rep, err := Analyse(t.Context(), Options{Dir: dir, Since: at.Add(-24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Calls != 50 || rep.Applied != 50 || len(rep.Candidates) != 0 || rep.Groups != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestEachFallbackIsAMissAndEnoughOfThemDemote(t *testing.T) {
	home, id := applyHome(t, true, Prose)
	Apply(home, id, smallTarget, applyAt)
	book := NewBook(home, nil, nil)
	rt, _ := book.Route("jobs", allotment.TemplateHash([]byte(applyReq)), "big-m")
	if res := book.Fallback(rt, "the small model answered 503"); res.Verdict != "miss" || res.Demoted != "" {
		t.Fatalf("first fallback: %+v", res)
	}
	res := book.Fallback(rt, "the small model could not be reached")
	if !strings.HasPrefix(res.Demoted, "2 miss(es) in the last 2 check(s)") {
		t.Fatalf("second fallback: %+v", res)
	}
	rs, _ := ReadRules(home)
	if r := rs.Rules[0]; r.State != StateDemoted || r.Fallbacks != 2 || r.Shadows != 0 {
		t.Fatalf("rule %+v", r)
	}
}

func TestASmallModelThatIsDownFallsBackThenTheRuleIsDemoted(t *testing.T) {
	home, id := applyHome(t, true, Prose)
	models := &fakeModels{}
	big := models.server(t, "Run 4f3a9b21 had 3 errors.")
	small := models.server(t, "never")
	small.Close()
	if _, err := Apply(home, id, Target{Profile: "small", Model: "small-m", BaseURL: small.URL + "/v1"}, applyAt); err != nil {
		t.Fatal(err)
	}
	door, err := allotment.NewRecordDoor("paid", big.URL)
	if err != nil {
		t.Fatal(err)
	}
	door.Rules = NewBook(home, nil, nil)
	srv := httptest.NewServer(door)
	defer srv.Close()
	for i := 0; i < 3; i++ {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(applyReq))
		req.Header.Set(allotment.DoorHolderHeader, "jobs")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), "had 3 errors") {
			t.Fatalf("call %d got %d %s", i, resp.StatusCode, b)
		}
		door.WaitShadows()
	}
	rs, _ := ReadRules(home)
	if r := rs.Rules[0]; r.State != StateDemoted || r.Fallbacks != 2 {
		t.Fatalf("rule %+v", r)
	}
}
