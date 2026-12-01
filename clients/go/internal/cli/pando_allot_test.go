package cli

import (
	"context"
	"errors"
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

// pandoAllotEnv is an Env whose config names an agent profile on the
// stub model server, and an allotment section.
func pandoAllotEnv(t *testing.T, base, endpoint, section, sock string) *Env {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".opendaisugi")
	os.MkdirAll(dir, 0o700)
	text := "agent_profiles:\n  local: {wire: openai, base_url: " + base + ", model: ollama/gemma}\nallotment:\n  endpoint: " + endpoint + "\n" + section
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if sock == "" {
		sock = filepath.Join(home, "none.sock")
	}
	return &Env{home: home, Stderr: io.Discard, env: map[string]string{"HOME": home, "COPPICE_SOCK": sock}}
}

func modelStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"a line"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func pandoSumm(t *testing.T, e *Env, profile string) *pando.ModelSummarizer {
	t.Helper()
	s, err := e.pandoSummarizer(profile)
	if err != nil {
		t.Fatal(err)
	}
	return s.(*pando.ModelSummarizer)
}

func scavengerLease() allotment.LeaseReply {
	l := allotment.LeaseReply{Lease: allotment.Lease{Token: 9, Band: allotment.Scavenger, State: allotment.Held, GPU: "0"}, RemainingS: 60, RenewInS: 1}
	return l
}

func TestTheDefaultProfileTakesNoLease(t *testing.T) {
	stub := modelStub(t)
	m := pandoSumm(t, pandoAllotEnv(t, stub.URL, stub.URL, "", ""), "")
	if m.Admit != nil {
		t.Fatal("the default profile runs claude -p and holds no GPU")
	}
}

func TestAProfileOnAnotherServerTakesNoLease(t *testing.T) {
	stub := modelStub(t)
	m := pandoSumm(t, pandoAllotEnv(t, stub.URL, "http://127.0.0.1:1", "", ""), "local")
	if m.Admit != nil {
		t.Fatal("a profile that is not on the card took a lease")
	}
}

func TestAProfileOnTheEndpointTakesOneScavengerLease(t *testing.T) {
	stub := modelStub(t)
	a := newAllotArbiter(t, func(cmd string, _ int) any {
		l := scavengerLease()
		switch cmd {
		case "allotment.claim":
			return allotment.ClaimReply{Granted: true, Lease: &l}
		case "allotment.renew":
			return allotment.RenewReply{Lease: &l}
		}
		return allotment.ReleaseReply{}
	})
	m := pandoSumm(t, pandoAllotEnv(t, stub.URL, stub.URL, "", a.path), "local")
	if m.Admit == nil || !m.Admit(context.Background()) {
		t.Fatal("the call is not admitted on a free card")
	}
	text, _, err := m.Call(context.Background(), "s", "p")
	if err != nil || text != "a line" {
		t.Fatalf("text %q, err %v", text, err)
	}
	got := a.last("allotment.claim")
	if got["band"] != "scavenger" || got["model"] != "gemma" || !strings.HasPrefix(got["holder"].(string), "pando-") {
		t.Fatalf("claim = %v", got)
	}
	if n := a.count("allotment.claim"); n != 1 {
		t.Fatalf("the admission and the call made %d claims, want 1: the call must not claim as a lead", n)
	}
	if h := a.last("hello"); h == nil || h["name"] != "pando" {
		t.Fatalf("hello = %v, want the name that makes the owner local:pando", h)
	}
}

func TestNoLedgerWithModeOnStopsTheSummarizer(t *testing.T) {
	stub := modelStub(t)
	m := pandoSumm(t, pandoAllotEnv(t, stub.URL, stub.URL, "  mode: on\n", ""), "local")
	if m.Admit(context.Background()) {
		t.Fatal("a scavenger went on with no ledger")
	}
}

func TestNoArbiterInAutoRunsAsToday(t *testing.T) {
	stub := modelStub(t)
	m := pandoSumm(t, pandoAllotEnv(t, stub.URL, stub.URL, "", ""), "local")
	if !m.Admit(context.Background()) {
		t.Fatal("with no arbiter the call must be admitted")
	}
	if text, _, err := m.Call(context.Background(), "s", "p"); err != nil || text != "a line" {
		t.Fatalf("text %q, err %v", text, err)
	}
}

// A cancelled call only delays its node. It must not read as a model
// that ran and failed, or it would count toward a clip.
func TestAYieldCancelsTheCallAndDoesNotCountTowardAClip(t *testing.T) {
	seen := make(chan struct{}, 1)
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) // a server notices a hang-up only once the body is read
		seen <- struct{}{}
		<-r.Context().Done()
	}))
	defer blocked.Close()
	a := newAllotArbiter(t, func(cmd string, _ int) any {
		l := scavengerLease()
		switch cmd {
		case "allotment.claim":
			return allotment.ClaimReply{Granted: true, Lease: &l}
		case "allotment.renew":
			l.State = allotment.Yielding
			return allotment.RenewReply{Lease: &l}
		}
		return allotment.ReleaseReply{}
	})
	m := pandoSumm(t, pandoAllotEnv(t, blocked.URL, blocked.URL, "", a.path), "local")
	m.Admit(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := m.Call(context.Background(), "s", "p")
		done <- err
	}()
	select {
	case err := <-done:
		var ce *pando.CallError
		if err == nil || (errors.As(err, &ce) && ce.Ran) {
			t.Fatalf("err = %#v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call went on after the yield")
	}
	if a.count("allotment.release") != 1 {
		t.Fatalf("%d releases", a.count("allotment.release"))
	}
	if m.Admit(context.Background()) && a.count("allotment.claim") < 2 {
		t.Fatal("a call was admitted on the lease that was asked to yield")
	}
}
