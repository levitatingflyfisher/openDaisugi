//go:build linux

package web_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

// The case of 10 November 2026: a training job has the card, and a caller
// that claims nothing sends a chat straight to the model server's port.
// Then the server loaded a model beside the training job, and the job
// died. With the door on that port the call waits for the card, the
// model server is not reached while the job holds it, and the ledger
// shows the caller once it is served. The ledger is a real coppice
// server; the model server is a stand-in.
func TestTheDoorKeepsAnUnclaimedCallOffACardThatATrainingJobHolds(t *testing.T) {
	f := newAllotFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var loads atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loads.Add(1)
		io.WriteString(w, `{"done":true}`)
	}))
	defer model.Close()

	cfg := allotment.DefaultConfig()
	cfg.Mode = allotment.ModeOn
	client := allotment.New(cfg, allotment.Env{SocketPath: f.sock, Name: "door"})
	d, err := allotment.NewDoor(model.URL, allotment.NewDoorLedger(client, allotment.Lead, nil))
	if err != nil {
		t.Fatal(err)
	}
	d.Wait = 500 * time.Millisecond
	door := httptest.NewServer(d)
	defer door.Close()
	chat := func() int {
		resp, err := http.Post(door.URL+"/api/chat", "application/json",
			strings.NewReader(`{"model":"phi4:14b","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	leases := func() []allotment.LeaseStatus {
		var st allotment.StatusReply
		if err := f.local.Call(ctx, "allotment.status", struct{}{}, &st); err != nil {
			t.Fatal(err)
		}
		return st.Cards[0].Leases
	}

	// A training job claims the whole card. It names no model: it uses
	// the card with no model server.
	train := f.local.Session(allotment.JobAd{Holder: "train", Band: allotment.Lead})
	if err := train.Acquire(ctx); err != nil || !train.Proceed() {
		t.Fatalf("the training job's claim: %v", err)
	}

	if code := chat(); code != http.StatusServiceUnavailable {
		t.Fatalf("a chat with no claim got %d while a training job holds the card", code)
	}
	if n := loads.Load(); n != 0 {
		t.Fatalf("the model server was reached %d times beside the training job", n)
	}
	if l := leases(); len(l) != 1 || l[0].Holder != "train" {
		t.Fatalf("leases while the job runs = %+v", l)
	}

	// The job ends. The same call now gets the card through the door.
	if err := train.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if code := chat(); code != http.StatusOK || loads.Load() != 1 {
		t.Fatalf("after the job: exit %d, %d calls at the model server", code, loads.Load())
	}
	l := leases()
	if len(l) != 1 || l[0].Owner != "local:door" || l[0].Holder != "door/phi4:14b" || l[0].Model != "phi4:14b" || l[0].Band != allotment.Lead {
		t.Fatalf("the caller is not in the ledger: %+v", l)
	}

	// The next call of the chat rides that lease: no second claim.
	if code := chat(); code != http.StatusOK || loads.Load() != 2 {
		t.Fatalf("the second call: exit %d, %d calls at the model server", code, loads.Load())
	}
	if l := leases(); len(l) != 1 {
		t.Fatalf("leases after the second call = %+v", l)
	}

	// And a training job that claims now waits for the chat's lease: the
	// two are in one queue.
	next := f.local.Session(allotment.JobAd{Holder: "train2", Band: allotment.Lead})
	short, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	if err := next.Acquire(short); err == nil {
		t.Fatal("a second job got the card while the door's lease holds it")
	}
}

// The owner asked whether two small models can run at the same time.
// Through the door each claims its size, so two that fit share the card
// and a third that does not fit gets no lease. The ledger is real.
func TestTwoSmallModelsShareTheCardThroughTheDoor(t *testing.T) {
	f := newAllotFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			// Files of 3200 and 4000 MiB: claims of 4000 and 5000.
			io.WriteString(w, `{"models":[{"name":"a:1b","size":3355443200},{"name":"b:1b","size":4194304000},{"name":"c:1b","size":4194304000}]}`)
			return
		}
		io.WriteString(w, `{"done":true}`)
	}))
	defer model.Close()

	cfg := allotment.DefaultConfig()
	cfg.Mode = allotment.ModeOn
	client := allotment.New(cfg, allotment.Env{SocketPath: f.sock, Name: "door"})
	sizes := allotment.NewModelSizes(model.URL)
	if err := sizes.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	d, err := allotment.NewDoor(model.URL, allotment.NewDoorLedger(client, allotment.Lead, sizes))
	if err != nil {
		t.Fatal(err)
	}
	d.Wait = 500 * time.Millisecond
	door := httptest.NewServer(d)
	defer door.Close()
	chat := func(name string) int {
		resp, err := http.Post(door.URL+"/api/chat", "application/json",
			strings.NewReader(`{"model":"`+name+`","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := chat("a:1b"); code != http.StatusOK {
		t.Fatalf("the first model got %d", code)
	}
	if code := chat("b:1b"); code != http.StatusOK {
		t.Fatalf("the second model got %d beside the first", code)
	}
	var st allotment.StatusReply
	if err := f.local.Call(ctx, "allotment.status", struct{}{}, &st); err != nil {
		t.Fatal(err)
	}
	l := st.Cards[0].Leases
	if len(l) != 2 || l[0].VRAMMB+l[1].VRAMMB != 9000 {
		t.Fatalf("the leases = %+v", l)
	}
	if code := chat("c:1b"); code != http.StatusServiceUnavailable {
		t.Fatalf("a third model got %d on a full card", code)
	}
}
