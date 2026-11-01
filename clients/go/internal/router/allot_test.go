package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeAllot records the leases a server asks for.
type fakeAllot struct {
	holder, model string
	asked, done   atomic.Int32
	err           error
}

func (f *fakeAllot) Turn(_ context.Context, holder, model string) (func(), error) {
	f.asked.Add(1)
	f.holder, f.model = holder, model
	if f.err != nil {
		return nil, f.err
	}
	return func() { f.done.Add(1) }, nil
}

// allotServer is a router with a local model, in front of an upstream
// that logs the model of each request.
func allotServer(t *testing.T, allot Allot, local string) (string, *[]string) {
	t.Helper()
	var models []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		for _, m := range []string{"gemma", "claude-opus-4-8"} {
			if strings.Contains(string(b), `"`+m+`"`) {
				models = append(models, m)
			}
		}
		w.Header().Set("content-type", "application/json")
		io.WriteString(w, `{"usage": {"input_tokens": 1, "output_tokens": 1}}`)
	}))
	t.Cleanup(up.Close)
	gw, err := NewRouter(Router{LocalModel: local, JournalPath: t.TempDir() + "/turns.jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&Server{Anthropic: gw, UpstreamBase: up.URL, UpstreamKind: "anthropic", Client: NewClient(nil), Allot: allot})
	t.Cleanup(srv.Close)
	return srv.URL, &models
}

func easyTurn(t *testing.T, url, path string) *http.Response {
	t.Helper()
	body := `{"model": "claude-opus-4-8", "messages": [{"role": "user", "content": "hi there"}]}`
	resp, err := http.Post(url+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	io.ReadAll(resp.Body)
	return resp
}

func TestNilAllotChangesNothing(t *testing.T) {
	url, models := allotServer(t, nil, "gemma")
	if resp := easyTurn(t, url, "/v1/messages"); resp.StatusCode != 200 || len(*models) != 1 || (*models)[0] != "gemma" {
		t.Fatalf("status %d, models %v", resp.StatusCode, *models)
	}
}

func TestALocalTurnTakesALeaseAndGivesItBack(t *testing.T) {
	a := &fakeAllot{}
	url, models := allotServer(t, a, "gemma")
	if resp := easyTurn(t, url, "/v1/messages"); resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if a.asked.Load() != 1 || a.done.Load() != 1 || a.model != "gemma" || a.holder != "turn" || (*models)[0] != "gemma" {
		t.Fatalf("asked %d, done %d, model %q, holder %q, upstream %v", a.asked.Load(), a.done.Load(), a.model, a.holder, *models)
	}
}

func TestOnlyTier1LocalAsksForALease(t *testing.T) {
	a := &fakeAllot{}
	url, _ := allotServer(t, a, "") // no local model: the turn goes to the cheap rung
	easyTurn(t, url, "/v1/messages")
	if a.asked.Load() != 0 {
		t.Fatal("a turn that does not touch the card took a lease")
	}
}

func TestTheHolderLabelIsThePaneOfTheTurn(t *testing.T) {
	a := &fakeAllot{}
	url, _ := allotServer(t, a, "gemma")
	easyTurn(t, url, "/pane/0123456789abcdef/w1:p7/v1/messages")
	if a.holder != "w1:p7" {
		t.Fatalf("holder = %q", a.holder)
	}
}

func TestARefusedClaimFallsToTheRequestedModel(t *testing.T) {
	a := &fakeAllot{err: errors.New("busy")}
	url, models := allotServer(t, a, "gemma")
	resp := easyTurn(t, url, "/v1/messages")
	if resp.StatusCode != 200 || len(*models) != 1 || (*models)[0] != "claude-opus-4-8" {
		t.Fatalf("status %d, upstream %v", resp.StatusCode, *models)
	}
}

func TestARefusedClaimWithNoFallbackIs503WithRetryAfter(t *testing.T) {
	a := &fakeAllot{err: errors.New("busy")}
	url, models := allotServer(t, a, "claude-opus-4-8") // the local model is the requested one
	resp := easyTurn(t, url, "/v1/messages")
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" || len(*models) != 0 {
		t.Fatalf("status %d, retry %q, upstream %v", resp.StatusCode, resp.Header.Get("Retry-After"), *models)
	}
}
