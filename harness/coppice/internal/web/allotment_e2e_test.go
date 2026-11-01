//go:build linux

package web_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"daisugi-verify/allotment"

	"github.com/opendaisugi/coppice/internal/server"
	"github.com/opendaisugi/coppice/internal/web"
)

// allotFixture is a real coppice server, the web server in front of it,
// and two clients of the Go allotment package: one on the socket, as a
// process of this machine, and one over HTTP with a token, as a peer.
// The ledger's policy comes from a fake daisugi script; no real daisugi
// runs and no model server is read (the card has no endpoint).
type allotFixture struct {
	local, peer *allotment.Client
	// sock is the server's socket, for a test that needs a client of
	// another name.
	sock string
}

func newAllotFixture(t *testing.T) allotFixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "al")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	// min_ram_free_mb is 0 so the test does not depend on this box's RAM.
	cfg := `{"mode":"on","policy":{"min_ram_free_mb":0},"cards":[{"host":"box","gpu":"0","endpoint":"","backend":"ollama","vram_total_mb":10000,"models":[]}]}`
	out := filepath.Join(dir, "config.json")
	if err := os.WriteFile(out, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "daisugi")
	script := "#!/bin/sh\nif [ \"$*\" = 'allotment config --json' ]; then cat '" + out + "'; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_DAISUGI_BIN", bin)

	sock := filepath.Join(dir, "s.sock")
	s, err := server.New(server.Config{SocketPath: sock, DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AcquireStartLock(); err != nil {
		t.Fatal(err)
	}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(func() { _ = s.Close() })

	store := web.TokenStore{Path: web.TokenPath(dir)}
	tok, err := store.Mint()
	if err != nil {
		t.Fatal(err)
	}
	ws, err := web.New(web.Options{Dial: web.UnixDialer{Path: sock}, Tokens: store})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(ws.Handler())
	t.Cleanup(ts.Close)

	onSocket := allotment.DefaultConfig()
	onSocket.Mode = allotment.ModeOn
	overHTTP := allotment.DefaultConfig()
	overHTTP.Arbiter, overHTTP.ArbiterTokenEnv = ts.URL, "PEER_TOKEN"
	return allotFixture{
		sock:  sock,
		local: allotment.New(onSocket, allotment.Env{SocketPath: sock, Name: "bench"}),
		peer: allotment.New(overHTTP, allotment.Env{Getenv: func(k string) string {
			if k == "PEER_TOKEN" {
				return tok
			}
			return ""
		}}),
	}
}

// A peer reaches the ledger over HTTP. Its claim is a token owner under
// the remote ceiling, whatever it asked for, and the machine's own lead
// keeps the card until it releases it.
func TestAPeerClaimsOverHTTPAgainstARealLedger(t *testing.T) {
	f := newAllotFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	own := f.local.Session(allotment.JobAd{Holder: "run", Band: allotment.Lead, Model: "granite"})
	if err := own.Acquire(ctx); err != nil || !own.Proceed() {
		t.Fatalf("the local claim: %v", err)
	}

	var queued allotment.ClaimReply
	req := allotment.ClaimRequest{Holder: "far", Band: "interactive", Model: "gemma", Operator: true}
	if err := f.peer.Call(ctx, "allotment.claim", req, &queued); err != nil {
		t.Fatal(err)
	}
	q := queued.Queued
	if queued.Granted || q == nil || q.Owner != "token:operator" || q.Band != allotment.Scavenger || q.Position != 1 {
		t.Fatalf("the peer's claim = %+v", queued)
	}
	if len(queued.Notes) != 1 || queued.Notes[0] != "band lowered to scavenger" {
		t.Fatalf("notes = %q", queued.Notes)
	}

	var st allotment.StatusReply
	if err := f.peer.Call(ctx, "allotment.status", struct{}{}, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Cards) != 1 || len(st.Cards[0].Leases) != 1 || st.Cards[0].Leases[0].Owner != "local:bench" || len(st.Cards[0].Queue) != 1 {
		t.Fatalf("status over HTTP = %+v", st.Cards)
	}
	var ads allotment.AdsReply
	if err := f.peer.Call(ctx, "allotment.ads", struct{}{}, &ads); err != nil || len(ads.Ads) != 1 || ads.Ads[0].QueueDepth != 1 {
		t.Fatalf("ads over HTTP = %+v, %v", ads, err)
	}

	// The machine's own holder lets go, and the peer's session gets the card.
	if err := own.Release(ctx); err != nil {
		t.Fatal(err)
	}
	far := f.peer.Session(allotment.JobAd{Holder: "far", Band: allotment.Lead, Model: "gemma"})
	if err := far.Acquire(ctx); err != nil || !far.Proceed() {
		t.Fatalf("the peer's session: %v", err)
	}
	if err := f.peer.Call(ctx, "allotment.status", struct{}{}, &st); err != nil {
		t.Fatal(err)
	}
	if l := st.Cards[0].Leases; len(l) != 1 || l[0].Owner != "token:operator" || l[0].Band != allotment.Scavenger {
		t.Fatalf("leases after the handoff = %+v", l)
	}
	if err := far.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.local.Call(ctx, "allotment.status", struct{}{}, &st); err != nil || len(st.Cards[0].Leases) != 0 {
		t.Fatalf("leases after the peer's release = %+v, %v", st.Cards[0].Leases, err)
	}
}

// A request the ledger cannot read comes back to a peer as the same
// error a local caller gets, not as an outage.
func TestABadClaimOverHTTPIsACallErrorNotAnOutage(t *testing.T) {
	f := newAllotFixture(t)
	var reply allotment.ClaimReply
	err := f.peer.Call(context.Background(), "allotment.claim", allotment.ClaimRequest{GPU: "7"}, &reply)
	var ce *allotment.CallError
	if !errors.As(err, &ce) || ce.Code != "bad_request" || errors.Is(err, allotment.ErrUnreachable) {
		t.Fatalf("err = %#v", err)
	}
	// A wrong token is an outage for the caller: it cannot reach the ledger.
	bad := allotment.DefaultConfig()
	bad.Arbiter = f.peer.Config().Arbiter
	c := allotment.New(bad, allotment.Env{})
	if err := c.Call(context.Background(), "allotment.status", struct{}{}, &allotment.StatusReply{}); !errors.Is(err, allotment.ErrUnreachable) {
		t.Fatalf("with no token: err = %v", err)
	}
}
