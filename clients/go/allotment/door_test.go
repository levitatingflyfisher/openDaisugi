package allotment

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDoorLedger is the ledger a door test sees: the models that live
// leases run, and a record of every claim the door made.
type fakeDoorLedger struct {
	mu       sync.Mutex
	runs     map[string]bool
	runsErr  error
	holdErr  error
	held     []string // holder + " " + model, in order
	released int
}

func (f *fakeDoorLedger) Runs(_ context.Context, model string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[model], f.runsErr
}

func (f *fakeDoorLedger) Hold(ctx context.Context, holder, model string) (context.Context, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.holdErr != nil {
		return nil, nil, f.holdErr
	}
	f.held = append(f.held, holder+" "+model)
	return context.Background(), func() { f.mu.Lock(); f.released++; f.mu.Unlock() }, nil
}

func (f *fakeDoorLedger) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.held), f.released
}

func (f *fakeDoorLedger) claims() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.held...)
}

// waitReleased waits up to 2 s for n leases to be given back. The door
// gives a lease back when its handler returns, which can come after the
// caller has read the whole answer: a check right after the call races it.
func (f *fakeDoorLedger) waitReleased(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, rel := f.counts()
		if rel == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d leases given back after the call, want %d", rel, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// doorRig is a door in front of a stand-in model server that records the
// calls that reached it.
type doorRig struct {
	ledger *fakeDoorLedger
	door   *httptest.Server
	mu     sync.Mutex
	got    []string // method + " " + path + " " + body
}

func newDoorRig(t *testing.T) *doorRig {
	t.Helper()
	r := &doorRig{ledger: &fakeDoorLedger{runs: map[string]bool{}}}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		r.got = append(r.got, q.Method+" "+q.URL.RequestURI()+" "+string(b))
		r.mu.Unlock()
		w.Header().Set("X-Upstream", "yes")
		io.WriteString(w, `{"done":true}`)
	}))
	t.Cleanup(up.Close)
	d, err := NewDoor(up.URL, r.ledger)
	if err != nil {
		t.Fatal(err)
	}
	d.Wait = 200 * time.Millisecond
	r.door = httptest.NewServer(d)
	t.Cleanup(r.door.Close)
	return r
}

func (r *doorRig) reached() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

func (r *doorRig) do(t *testing.T, method, path, body string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, r.door.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestDoorClaimsForACallerThatHasNoLease(t *testing.T) {
	r := newDoorRig(t)
	code, body, hdr := r.do(t, "POST", "/api/chat", `{"model":"phi4:14b","messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || body != `{"done":true}` || hdr.Get("X-Upstream") != "yes" {
		t.Fatalf("the answer was %d %q", code, body)
	}
	if got := r.ledger.claims(); len(got) != 1 || got[0] != "door phi4:14b" {
		t.Fatalf("the door claimed %v", got)
	}
	r.ledger.waitReleased(t, 1)
	if got := r.reached(); len(got) != 1 || !strings.HasPrefix(got[0], "POST /api/chat {\"model\":\"phi4:14b\"") {
		t.Fatalf("the model server got %v", got)
	}
}

func TestDoorLetsACallRideALeaseThatRunsItsModel(t *testing.T) {
	r := newDoorRig(t)
	r.ledger.runs["gemma3:4b"] = true
	// Even a ledger that would refuse a claim is not asked: the caller,
	// or somebody before it, holds the card for this model already.
	r.ledger.holdErr = errors.New("must not be asked")
	code, _, _ := r.do(t, "POST", "/v1/chat/completions", `{"model":"gemma3:4b","messages":[]}`)
	if code != 200 {
		t.Fatalf("exit %d", code)
	}
	if n, _ := r.ledger.counts(); n != 0 {
		t.Fatalf("the door claimed %d times beside a live lease", n)
	}
}

func TestDoorNamesTheCallerInItsClaim(t *testing.T) {
	r := newDoorRig(t)
	r.do(t, "POST", "/api/generate", `{"model":"m","prompt":"x"}`, "X-Allotment-Holder", "hermes chat")
	if got := r.ledger.claims(); len(got) != 1 || got[0] != "door:hermes-chat m" {
		t.Fatalf("the door claimed %v", got)
	}
}

func TestDoorAnswers503WhenTheCardIsNotGranted(t *testing.T) {
	r := newDoorRig(t)
	r.ledger.holdErr = context.DeadlineExceeded
	code, body, hdr := r.do(t, "POST", "/api/chat", `{"model":"phi4:14b","messages":[{"role":"user","content":"hi"}]}`)
	if code != 503 || hdr.Get("Retry-After") == "" || !strings.Contains(body, "daisugi allotment") {
		t.Fatalf("the answer was %d %q, Retry-After %q", code, body, hdr.Get("Retry-After"))
	}
	if got := r.reached(); len(got) != 0 {
		t.Fatalf("the model server was reached with no lease: %v", got)
	}
}

func TestDoorIsClosedWhenTheLedgerCannotBeRead(t *testing.T) {
	r := newDoorRig(t)
	r.ledger.runsErr = ErrNoArbiter
	code, _, _ := r.do(t, "POST", "/api/embed", `{"model":"m","input":"x"}`)
	if code != 503 {
		t.Fatalf("exit %d with no ledger", code)
	}
	if got := r.reached(); len(got) != 0 {
		t.Fatalf("the model server was reached with no ledger: %v", got)
	}
}

func TestDoorPassesCallsThatLoadNoModel(t *testing.T) {
	r := newDoorRig(t)
	r.ledger.holdErr = errors.New("must not be asked")
	r.ledger.runsErr = errors.New("must not be asked")
	for _, c := range [][3]string{
		{"GET", "/api/ps", ""},
		{"GET", "/api/tags", ""},
		{"GET", "/v1/models", ""},
		{"HEAD", "/", ""},
		{"POST", "/api/show", `{"model":"m"}`},
		{"POST", "/api/pull", `{"model":"m"}`},
		{"DELETE", "/api/delete", `{"model":"m"}`},
		// The form the allotment itself uses to unload a model.
		{"POST", "/api/generate", `{"model":"m","keep_alive":0}`},
		{"POST", "/api/chat", `{"model":"m","messages":[],"keep_alive":"0s"}`},
	} {
		if code, _, _ := r.do(t, c[0], c[1], c[2]); code != 200 {
			t.Errorf("%s %s %s: exit %d", c[0], c[1], c[2], code)
		}
	}
	if got := r.reached(); len(got) != 9 {
		t.Fatalf("the model server got %d of 9 calls: %v", len(got), got)
	}
}

func TestDoorRefusesWhatItCannotRead(t *testing.T) {
	r := newDoorRig(t)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/api/chat", `not json`, 400},
		{"POST", "/api/chat", `{"messages":[]}`, 400},
		{"POST", "/api/chat", `{"model":7}`, 400},
		// A call the door does not know could load a model unseen.
		{"POST", "/api/frobnicate", `{"model":"m"}`, 403},
		{"PUT", "/api/chat", `{"model":"m"}`, 403},
	} {
		if code, _, _ := r.do(t, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s: exit %d, want %d", c.method, c.path, c.body, code, c.want)
		}
	}
	if got := r.reached(); len(got) != 0 {
		t.Fatalf("the model server was reached: %v", got)
	}
	if n, _ := r.ledger.counts(); n != 0 {
		t.Fatalf("%d claims for calls that were refused", n)
	}
}

func TestDoorKeepsTheLeaseUntilAStreamHasEnded(t *testing.T) {
	ledger := &fakeDoorLedger{runs: map[string]bool{}}
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		io.WriteString(w, "one\n")
		w.(http.Flusher).Flush()
		<-release
		io.WriteString(w, "two\n")
	}))
	defer up.Close()
	d, err := NewDoor(up.URL, ledger)
	if err != nil {
		t.Fatal(err)
	}
	door := httptest.NewServer(d)
	defer door.Close()
	resp, err := http.Post(door.URL+"/api/chat", "application/json", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"x"}],"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 4)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "one\n" {
		t.Fatalf("the first part did not come before the end: %q %v", first, err)
	}
	if _, rel := ledger.counts(); rel != 0 {
		t.Fatal("the lease was given back while the stream ran")
	}
	close(release)
	io.ReadAll(resp.Body)
	ledger.waitReleased(t, 1)
}

func TestSameModelReadsAMissingTagAsLatest(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"phi4", "phi4:latest", true},
		{"phi4:14b", "phi4:14b", true},
		{"phi4:14b", "phi4", false},
		{"hf.co/org/model:Q4", "hf.co/org/model:Q4", true},
		{"", "", false},
	} {
		if got := SameModel(c.a, c.b); got != c.want {
			t.Errorf("SameModel(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
