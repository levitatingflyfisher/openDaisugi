package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/pando"
)

// cardData is a data home whose profile p is on the allotment's endpoint
// (the model server stub), with one node to build.
func cardData(t *testing.T, srvURL string) string {
	t.Helper()
	data := t.TempDir()
	cfg := "agent_profiles:\n  p: {wire: openai, base_url: '" + srvURL + "/v1', model: openai/gemma}\nallotment:\n  endpoint: " + srvURL + "\n"
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := pandoRun(t, data, strings.Repeat("word ", 300), nil, "pando", "append", "-"); code != 0 {
		t.Fatal(errs)
	}
	return data
}

func lineServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, `{"choices":[{"message":{"content":"a short summary line"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// arbiterHolding answers a claim with a queue place for the first held
// claims, then with a grant.
func arbiterHolding(t *testing.T, held int) *allotArbiter {
	return newAllotArbiter(t, func(cmd string, n int) any {
		l := scavengerLease()
		switch cmd {
		case "allotment.claim":
			if held < 0 || n < held {
				return allotment.ClaimReply{Queued: &allotment.QueueStatus{Entry: allotment.Entry{Band: allotment.Scavenger}, Position: 1}, RetryInS: 1}
			}
			return allotment.ClaimReply{Granted: true, Lease: &l}
		case "allotment.renew":
			return allotment.RenewReply{Lease: &l}
		}
		return allotment.ReleaseReply{}
	})
}

func readTrial(t *testing.T, path string) (stopped string, nodes int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Stopped string            `json:"stopped"`
		Nodes   []json.RawMessage `json:"nodes"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r.Stopped, len(r.Nodes)
}

// A trial started while another run holds the card waits in the queue and
// asks its nodes once the card is granted. Its lease is released when it
// ends, so the next run does not queue behind it.
func TestPandoTrialWaitsForAHeldCardAndReleasesItAfter(t *testing.T) {
	srv := lineServer(t, 200)
	a := arbiterHolding(t, 1)
	data := cardData(t, srv.URL)
	rep := filepath.Join(t.TempDir(), "r.json")
	code, out, errs := pandoRun(t, data, "", []string{"COPPICE_SOCK=" + a.path}, "pando", "tend", "--profile", "p", "--trial", "1", "--report", rep)
	stopped, nodes := readTrial(t, rep)
	if code != 0 || stopped != "" || nodes != 1 {
		t.Fatalf("%d %q %q stopped %q nodes %d", code, out, errs, stopped, nodes)
	}
	if n := a.count("allotment.claim"); n < 2 {
		t.Fatalf("%d claims: the trial did not wait in the queue", n)
	}
	if n := a.count("allotment.release"); n != 1 {
		t.Fatalf("%d releases when the trial ended, want 1", n)
	}
}

// A card held past the upper wait ends the trial with a plain line, and
// the claim leaves the queue.
func TestPandoTrialGivesUpOnACardHeldPastTheWait(t *testing.T) {
	old := pando.CardWait
	pando.CardWait = 1500 * time.Millisecond
	defer func() { pando.CardWait = old }()
	srv := lineServer(t, 200)
	a := arbiterHolding(t, -1)
	data := cardData(t, srv.URL)
	rep := filepath.Join(t.TempDir(), "r.json")
	code, out, errs := pandoRun(t, data, "", []string{"COPPICE_SOCK=" + a.path}, "pando", "tend", "--profile", "p", "--trial", "1", "--report", rep)
	stopped, nodes := readTrial(t, rep)
	want := "the card stayed busy for 1.5s; no node was asked. Run the trial again later."
	if code != 1 || nodes != 0 || stopped != "the card stayed busy for 1.5s" || !strings.Contains(errs, want) {
		t.Fatalf("%d %q %q stopped %q nodes %d", code, out, errs, stopped, nodes)
	}
}

// A tend that stops on an error still releases its lease when it exits.
func TestPandoTendReleasesItsLeaseOnAnError(t *testing.T) {
	srv := lineServer(t, 400)
	a := arbiterHolding(t, 0)
	data := cardData(t, srv.URL)
	code, out, errs := pandoRun(t, data, "", []string{"COPPICE_SOCK=" + a.path}, "pando", "tend", "--profile", "p")
	if code != 1 || a.count("allotment.claim") == 0 {
		t.Fatalf("%d %q %q claims %d", code, out, errs, a.count("allotment.claim"))
	}
	if n := a.count("allotment.release"); n != 1 {
		t.Fatalf("%d releases when the tend failed, want 1", n)
	}
}

// A lead lease an llm client took lingers after its call for the next
// call of the same process; when the command ends it is released.
func TestAClientLeaseIsReleasedWhenTheCommandEnds(t *testing.T) {
	srv := lineServer(t, 200)
	a := arbiterHolding(t, 0)
	e := pandoAllotEnv(t, srv.URL, srv.URL, "", a.path)
	c := e.llmClient()
	l, ok := c.Leaser.(*allotment.Leaser)
	if !ok {
		t.Fatalf("no leaser: %T", c.Leaser)
	}
	_, done, err := l.Before(srv.URL+"/v1/chat/completions", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if n := a.count("allotment.release"); n != 0 {
		t.Fatalf("%d releases before the end", n)
	}
	e.closeLeasers()
	if n := a.count("allotment.release"); n != 1 {
		t.Fatalf("%d releases at the end, want 1", n)
	}
}

// A long run by hand waits for a held card, builds, and releases its lease
// when it ends.
func TestPandoTendWaitWaitsForTheCardAndReleasesIt(t *testing.T) {
	srv := lineServer(t, 200)
	a := arbiterHolding(t, 1)
	data := cardData(t, srv.URL)
	code, out, errs := pandoRun(t, data, "", []string{"COPPICE_SOCK=" + a.path}, "pando", "tend", "--profile", "p", "--wait", "-q")
	if code != 0 || !strings.Contains(out, "pending: 0") || a.count("allotment.claim") < 2 {
		t.Fatalf("%d %q %q claims %d", code, out, errs, a.count("allotment.claim"))
	}
	if n := a.count("allotment.release"); n != 1 {
		t.Fatalf("%d releases, want 1", n)
	}
}

// arbiterServing is arbiterHolding whose status shows a model server
// that holds the card to serve the endpoint url.
func arbiterServing(t *testing.T, url string) *allotArbiter {
	return newAllotArbiter(t, func(cmd string, n int) any {
		l := scavengerLease()
		switch cmd {
		case "allotment.status":
			srv := allotment.Lease{Token: 3, Owner: "local", Holder: "llama-server", Band: allotment.Scavenger, State: allotment.Held,
				GPU: "0", Yield: allotment.YieldServe, Serves: url, VRAMMB: 9000}
			return allotment.StatusReply{Status: allotment.Status{Cards: []allotment.CardStatus{{GPU: "0",
				Leases: []allotment.LeaseStatus{{Lease: srv}}}}}}
		case "allotment.claim":
			return allotment.ClaimReply{Granted: true, Lease: &l}
		case "allotment.renew":
			return allotment.RenewReply{Lease: &l}
		}
		return allotment.ReleaseReply{}
	})
}

// A long run whose profile is on an endpoint a model server holds the
// card for makes no claim of its own: the server's lease stands for the
// card, and a claim of the drain's band would only wait behind it, or
// make it yield.
func TestPandoTendWaitMakesNoClaimOnAServedEndpoint(t *testing.T) {
	srv := lineServer(t, 200)
	a := arbiterServing(t, srv.URL)
	data := cardData(t, srv.URL)
	code, out, errs := pandoRun(t, data, "", []string{"COPPICE_SOCK=" + a.path}, "pando", "tend", "--profile", "p", "--wait", "-q")
	if code != 0 || !strings.Contains(out, "pending: 0") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	if n := a.count("allotment.claim"); n != 0 {
		t.Fatalf("%d claims on an endpoint a server holds the card for, want 0", n)
	}
}

// A server on another endpoint changes nothing: a profile on the
// allotment's endpoint still claims the card.
func TestPandoTendWaitStillClaimsTheDoorEndpoint(t *testing.T) {
	srv := lineServer(t, 200)
	a := arbiterServing(t, "http://127.0.0.1:8091")
	data := cardData(t, srv.URL)
	code, out, errs := pandoRun(t, data, "", []string{"COPPICE_SOCK=" + a.path}, "pando", "tend", "--profile", "p", "--wait", "-q")
	if code != 0 || !strings.Contains(out, "pending: 0") || a.count("allotment.claim") == 0 {
		t.Fatalf("%d %q %q claims %d", code, out, errs, a.count("allotment.claim"))
	}
}

// The lead lease of an llm client is skipped the same way.
func TestAClientMakesNoClaimOnAServedEndpoint(t *testing.T) {
	srv := lineServer(t, 200)
	a := arbiterServing(t, srv.URL)
	e := pandoAllotEnv(t, srv.URL, srv.URL, "", a.path)
	l, ok := e.llmClient().Leaser.(*allotment.Leaser)
	if !ok {
		t.Fatal("no leaser")
	}
	_, done, err := l.Before(srv.URL+"/v1/chat/completions", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	done()
	e.closeLeasers()
	if n := a.count("allotment.claim"); n != 0 {
		t.Fatalf("%d claims, want 0", n)
	}
}

// A long run whose model server answers 503 Loading model twice waits
// and asks the same node again: the node builds and no failure counts.
func TestPandoTendWaitWaitsForAServerThatIsLoading(t *testing.T) {
	old := pando.NotReadyStep
	pando.NotReadyStep = 5 * time.Millisecond
	defer func() { pando.NotReadyStep = old }()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		n++
		if n <= 2 {
			w.WriteHeader(503)
			io.WriteString(w, `{"error":{"message":"Loading model","type":"unavailable_error","code":503}}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"a short summary line"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	data := t.TempDir()
	cfg := "agent_profiles:\n  p: {wire: openai, base_url: '" + srv.URL + "/v1', model: openai/inkling}\n"
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := pandoRun(t, data, strings.Repeat("word ", 300), nil, "pando", "append", "-"); code != 0 {
		t.Fatal(errs)
	}
	code, out, errs := pandoRun(t, data, "", nil, "pando", "tend", "--profile", "p", "--wait", "-q")
	if code != 0 || !strings.Contains(out, "failed nodes: 0") || !strings.Contains(out, "pending: 0") || n != 3 {
		t.Fatalf("%d %q %q, %d requests", code, out, errs, n)
	}
}
