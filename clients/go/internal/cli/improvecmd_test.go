package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

// The improver's test: a fake record and a fake OpenAI-compatible server
// for the smaller model. The server answers each request from its user
// text, as a model that does the step would. Its "extract" and
// "summarize" steps answer right; its "describe" step answers wrong.

var (
	fakeIDRe   = regexp.MustCompile(`[0-9a-f]{8}`)
	fakeNumRe  = regexp.MustCompile(`has (\d+) parts`)
	fakeDateRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	fakeErrRe  = regexp.MustCompile(`with (\d+) errors`)
)

// fakeAnswer is the right answer to a request of each step.
func fakeAnswer(system, user string) string {
	switch {
	case strings.HasPrefix(system, "Extract"):
		n := fakeNumRe.FindStringSubmatch(user)
		return fmt.Sprintf(`{"id":%q,"parts":%s}`, fakeIDRe.FindString(user), n[1])
	case strings.HasPrefix(system, "Summarize"), strings.HasPrefix(system, "Describe"):
		return fmt.Sprintf("Run %s had %s errors on %s.", fakeIDRe.FindString(user), fakeErrRe.FindStringSubmatch(user)[1], fakeDateRe.FindString(user))
	}
	return ""
}

type fakeSmall struct {
	mu    sync.Mutex
	users []string
	model []string
	who   []string
}

func (f *fakeSmall) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if r.URL.Path != "/v1/chat/completions" || json.Unmarshal(b, &req) != nil || len(req.Messages) != 2 {
		http.Error(w, "bad", 400)
		return
	}
	system, user := req.Messages[0].Content, req.Messages[1].Content
	f.mu.Lock()
	f.users = append(f.users, user)
	f.model = append(f.model, req.Model)
	f.who = append(f.who, r.Header.Get(allotment.DoorHolderHeader))
	f.mu.Unlock()
	out := fakeAnswer(system, user)
	if strings.HasPrefix(system, "Describe") {
		out = "Something happened to a run."
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": out}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 40, "completion_tokens": 10},
	})
}

// improveLine is one stored call of a step, answered right by the big
// model.
func improveLine(t *testing.T, at time.Time, caller, system, user string) string {
	t.Helper()
	req := map[string]any{"model": "big-m", "messages": []any{
		map[string]any{"role": "system", "content": system}, map[string]any{"role": "user", "content": user}}}
	body, _ := json.Marshal(req)
	in, out := 400, 60
	b, _ := json.Marshal(map[string]any{"time": at.UTC().Format(time.RFC3339Nano), "door": "local", "caller": caller,
		"route": "/v1/chat/completions", "model": "big-m", "template": allotment.TemplateHash(body), "status": 200,
		"seconds": 12.5, "request": json.RawMessage(body), "output": fakeAnswer(system, user), "stop": "stop",
		"tokens_in": in, "tokens_out": out})
	return string(b)
}

// fakeBig answers each step right, as big-m does: its answers label the
// held-out variants.
func fakeBig(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]any{"content": fakeAnswer(allotment.PromptParts(b))}, "finish_reason": "stop"}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func improveHome(t *testing.T, url string, selfImprove bool) string {
	t.Helper()
	home := t.TempDir()
	cfg := fmt.Sprintf(`self_improve: %v
agent_profiles:
  big:
    wire: openai
    base_url: %s/v1
    model: big-m
  small:
    wire: openai
    base_url: %s/v1
    model: small-m
improve:
  ladder: [big, small]
`, selfImprove, fakeBig(t).URL, url)
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var lines []string
	for i := 0; i < 24; i++ {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		id := fmt.Sprintf("%08x", 0x4f3a9b21+i*7919)
		lines = append(lines,
			improveLine(t, at, "jobs", "Extract the id and the parts as JSON.", fmt.Sprintf("Ticket %s has %d parts.", id, 10+i)),
			improveLine(t, at, "pando", "Summarize the run in one line.", fmt.Sprintf("Run %s ended at 2026-11-%02d with %d errors.", id, 1+i%19, 3+i)),
			improveLine(t, at, "router", "Describe the run in one line.", fmt.Sprintf("Run %s ended at 2026-11-%02d with %d errors.", id, 1+i%19, 3+i)))
		if i < 5 {
			lines = append(lines, improveLine(t, at, "rare", "Extract the id and the parts as JSON.", fmt.Sprintf("Ticket %s has %d parts!", id, i)))
		}
	}
	writeCallLines(t, filepath.Join(home, "calls"), "2026-11.jsonl", lines...)
	return home
}

func runImprove(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb strings.Builder
	code := Main(&Env{Args: append([]string{"improve", "calls"}, args...), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "OPENDAISUGI_HOME=" + home, "PATH=/usr/bin:/bin"}})
	return code, out.String(), errb.String()
}

type improveJSON struct {
	Calls      int `json:"calls"`
	Below      int `json:"groups_below_min_calls"`
	Candidates []struct {
		ID       string `json:"id"`
		Caller   string `json:"caller"`
		Kind     string `json:"kind"`
		Skip     string `json:"skip"`
		Passed   bool   `json:"passed"`
		Why      string `json:"why"`
		To       *struct{ Profile, Model string }
		Sample   *struct{ Calls, Passed int }
		Variants *struct {
			Calls, Passed int
			Recall        float64
		}
		Cost *struct {
			Stored float64 `json:"stored_seconds_mean"`
			Saved  float64 `json:"tokens_saved_in_window"`
		}
	} `json:"candidates"`
	Proposals []string `json:"proposals"`
	Note      string   `json:"note"`
}

func improveNowAt(t *testing.T) {
	t.Helper()
	old := improveNow
	improveNow = func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { improveNow = old })
}

func TestImproveProposesTheSmallerModelOnlyWhereItHolds(t *testing.T) {
	improveNowAt(t)
	fake := &fakeSmall{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	home := improveHome(t, srv.URL, true)

	code, out, errs := runImprove(t, home, "--propose", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var rep improveJSON
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// Four groups: three with 24 calls, one with 5 (below the bar of 20).
	if rep.Calls != 77 || rep.Below != 1 || len(rep.Candidates) != 3 {
		t.Fatalf("calls %d below %d candidates %d", rep.Calls, rep.Below, len(rep.Candidates))
	}
	by := map[string]int{}
	for i, c := range rep.Candidates {
		by[c.Caller] = i
		if c.To == nil || c.To.Profile != "small" || c.To.Model != "small-m" || c.Skip != "" {
			t.Fatalf("%s: rung %+v skip %q", c.Caller, c.To, c.Skip)
		}
		// A group that fails its stored calls costs big-m no labels.
		wantVariants := 10
		if c.Caller == "router" {
			wantVariants = 0
		}
		if c.Sample.Calls != 10 || c.Variants.Calls != wantVariants {
			t.Fatalf("%s: sample %+v variants %+v", c.Caller, c.Sample, c.Variants)
		}
	}
	jobs, pando, router := rep.Candidates[by["jobs"]], rep.Candidates[by["pando"]], rep.Candidates[by["router"]]
	if !jobs.Passed || jobs.Kind != "structured" || jobs.Variants.Passed != 10 {
		t.Fatalf("jobs: %+v", jobs)
	}
	if !pando.Passed || pando.Kind != "prose" || pando.Variants.Passed < 9 {
		t.Fatalf("pando: %+v %+v", pando, pando.Variants)
	}
	if router.Passed || router.Kind != "prose" || router.Sample.Passed != 0 || !strings.Contains(router.Why, "0 of 10") {
		t.Fatalf("router: %+v", router)
	}
	if jobs.Cost == nil || jobs.Cost.Stored != 12.5 || jobs.Cost.Saved != (460-50)*24 {
		t.Fatalf("cost: %+v", jobs.Cost)
	}
	// One proposal per group that passed, named by its id, with no text.
	if len(rep.Proposals) != 2 {
		t.Fatalf("proposals %v", rep.Proposals)
	}
	for _, c := range []string{jobs.ID, pando.ID} {
		b, err := os.ReadFile(filepath.Join(home, "improve", "proposals", c+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "Ticket") || strings.Contains(string(b), "Run ") || !strings.Contains(string(b), `"applied": false`) {
			t.Fatalf("the proposal holds text, or claims it is applied: %s", b)
		}
		if fi, _ := os.Stat(filepath.Join(home, "improve", "proposals", c+".json")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode())
		}
	}
	if _, err := os.Stat(filepath.Join(home, "improve", "proposals", router.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("the group the small model failed got a proposal")
	}
	// The replays went to the small model, named as the improver, and the
	// variants carried data no stored call holds.
	stored := map[string]bool{}
	raw, _ := os.ReadFile(filepath.Join(home, "calls", "2026-11.jsonl"))
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var c struct {
			Request struct {
				Messages []struct{ Content string } `json:"messages"`
			} `json:"request"`
		}
		json.Unmarshal([]byte(l), &c)
		stored[c.Request.Messages[1].Content] = true
	}
	fresh := 0
	for i, u := range fake.users {
		if fake.model[i] != "small-m" || fake.who[i] != "improver" {
			t.Fatalf("replay %d: model %q holder %q", i, fake.model[i], fake.who[i])
		}
		if !stored[u] {
			fresh++
		}
	}
	// Three groups of 10 stored replays; variants for jobs and pando only,
	// since router failed its stored calls.
	if len(fake.users) != 50 || fresh != 20 {
		t.Fatalf("replays %d, of them variants %d", len(fake.users), fresh)
	}
}

func TestImproveWritesNothingWithSelfImproveOffOrWithoutPropose(t *testing.T) {
	improveNowAt(t)
	srv := httptest.NewServer(&fakeSmall{})
	defer srv.Close()
	off := improveHome(t, srv.URL, false)
	code, out, errs := runImprove(t, off, "--propose")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if !strings.Contains(out, "self_improve is off in config.yaml: no proposal was written") || !strings.Contains(out, "passed: stored 10 of 10") {
		t.Fatalf("output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(off, "improve")); !os.IsNotExist(err) {
		t.Fatal("self_improve off wrote a proposal")
	}
	on := improveHome(t, srv.URL, true)
	code, out, _ = runImprove(t, on)
	if code != 0 || !strings.Contains(out, "dry: nothing was written") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(on, "improve")); !os.IsNotExist(err) {
		t.Fatal("a run without --propose wrote a proposal")
	}
	// Counts, hashes and scores only: no prompt and no answer.
	for _, secret := range []string{"Ticket", "Run ", "errors", "Extract", "parts"} {
		if strings.Contains(out, secret) {
			t.Fatalf("the output holds %q:\n%s", secret, out)
		}
	}
}

func TestImproveSkipsWhatItCannotTry(t *testing.T) {
	improveNowAt(t)
	fake := &fakeSmall{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	home := improveHome(t, srv.URL, true)

	// Too few calls: a bar above the groups' 24 calls leaves no candidate.
	code, out, _ := runImprove(t, home, "--min-calls", "25", "--json")
	var rep improveJSON
	json.Unmarshal([]byte(out), &rep)
	if code != 0 || len(rep.Candidates) != 0 || rep.Below != 4 {
		t.Fatalf("exit %d: %s", code, out)
	}
	// --no-replay lists the candidates and calls no model.
	code, out, _ = runImprove(t, home, "--no-replay", "--propose", "--json")
	json.Unmarshal([]byte(out), &rep)
	if code != 0 || len(rep.Candidates) != 3 || rep.Candidates[0].Skip != "not replayed (--no-replay)" || len(rep.Proposals) != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if len(fake.users) != 0 {
		t.Fatal("--no-replay called the model")
	}
	// The smallest rung has no rung below; no ladder tries nothing.
	cfg, _ := os.ReadFile(filepath.Join(home, "config.yaml"))
	os.WriteFile(filepath.Join(home, "config.yaml"), []byte(strings.Replace(string(cfg), "[big, small]", "[small]", 1)), 0o600)
	code, out, _ = runImprove(t, home)
	if code != 0 || !strings.Contains(out, "skipped: the model is not on the ladder") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	os.WriteFile(filepath.Join(home, "config.yaml"), []byte(strings.Replace(string(cfg), "improve:\n  ladder: [big, small]\n", "", 1)), 0o600)
	code, out, _ = runImprove(t, home)
	if code != 0 || !strings.Contains(out, "ladder: none set") || !strings.Contains(out, "skipped: no ladder is set") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// A ladder that names a missing profile says so and tries nothing.
	os.WriteFile(filepath.Join(home, "config.yaml"), []byte(strings.Replace(string(cfg), "[big, small]", "[big, tiny]", 1)), 0o600)
	code, out, _ = runImprove(t, home)
	if code != 0 || !strings.Contains(out, "rung tiny: no agent profile named 'tiny'") || len(fake.users) != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// A bad section is an error.
	os.WriteFile(filepath.Join(home, "config.yaml"), []byte("improve:\n  ladder: big\n"), 0o600)
	if code, _, errs := runImprove(t, home); code != 1 || !strings.Contains(errs, "improve.ladder must be a list") {
		t.Fatalf("exit %d: %s", code, errs)
	}
}
