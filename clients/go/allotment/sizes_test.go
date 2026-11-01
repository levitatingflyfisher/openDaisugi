package allotment

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const mib = 1 << 20

func tagsServer(t *testing.T, models map[string]int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" || r.Method != http.MethodGet {
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		}
		hits.Add(1)
		var rows []string
		for name, m := range models {
			rows = append(rows, fmt.Sprintf(`{"name":%q,"size":%d}`, name, m*mib))
		}
		io.WriteString(w, `{"models":[`+strings.Join(rows, ",")+`]}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestModelSizesGiveTheFileSizeWithRoomForTheRunner(t *testing.T) {
	srv, _ := tagsServer(t, map[string]int{"gemma3:4b": 3200, "phi4:latest": 8000})
	s := NewModelSizes(srv.URL)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.MB("gemma3:4b"); got != 4000 {
		t.Errorf("gemma3:4b = %d MiB, want 4000", got)
	}
	// A name with no tag means the tag "latest".
	if got := s.MB("phi4"); got != 10000 {
		t.Errorf("phi4 = %d MiB, want 10000", got)
	}
}

func TestAModelTheSizesDoNotKnowHasNoSize(t *testing.T) {
	srv, _ := tagsServer(t, map[string]int{"gemma3:4b": 3200})
	s := NewModelSizes(srv.URL)
	if got := s.MB("gemma3:4b"); got != 0 {
		t.Errorf("before any read: %d MiB", got)
	}
	s.Refresh(context.Background())
	if got := s.MB("other:1b"); got != 0 {
		t.Errorf("an unknown model: %d MiB", got)
	}
}

func TestAFailedReadKeepsTheSizesItHad(t *testing.T) {
	fail := atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "no", 500)
			return
		}
		fmt.Fprintf(w, `{"models":[{"name":"m:1b","size":%d}]}`, 800*mib)
	}))
	defer srv.Close()
	s := NewModelSizes(srv.URL)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("a 500 was read as a good answer")
	}
	if got := s.MB("m:1b"); got != 1000 {
		t.Fatalf("after a failed read: %d MiB", got)
	}
}

// A claim with a size leaves room for a second model. With no size the
// ledger takes the whole card, which is the safe reading of "not known".
func TestTheDoorLedgerClaimsTheModelsSize(t *testing.T) {
	srv, _ := tagsServer(t, map[string]int{"small:1b": 3200, "huge:1b": 17000})
	sizes := NewModelSizes(srv.URL)
	sizes.Refresh(context.Background())
	clock := newFakeClock()
	var log []string
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		switch verb {
		case "allotment.status":
			return StatusReply{Status: Status{Cards: []CardStatus{
				{GPU: RAMCard, VRAMTotalMB: 20000},
				{GPU: "0", VRAMTotalMB: 10000},
			}}}, nil
		case "allotment.claim":
			return grantedAs(Lead, 1000), nil
		}
		return ReleaseReply{}, nil
	}}
	led := NewDoorLedger(testClient(tr, clock, &log), Lead, sizes)
	if _, err := led.Runs(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		model string
		want  int
	}{
		{"small:1b", 4000},
		{"huge:1b", 0},    // larger than the card: the whole card
		{"unknown:1b", 0}, // not known: the whole card
	} {
		if _, done, err := led.Hold(context.Background(), "door", c.model); err != nil {
			t.Fatal(err)
		} else {
			done()
		}
		got, _ := tr.last("allotment.claim").(ClaimRequest)
		if got.Model != c.model || got.VRAMMB != c.want {
			t.Errorf("the claim for %s = %d MiB of %q, want %d", c.model, got.VRAMMB, got.Model, c.want)
		}
	}
}

func TestADoorLedgerWithNoSizesClaimsTheWholeCard(t *testing.T) {
	clock := newFakeClock()
	var log []string
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) { return grantedAs(Lead, 1000), nil }}
	led := NewDoorLedger(testClient(tr, clock, &log), Lead, nil)
	_, done, err := led.Hold(context.Background(), "door", "m")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if got, _ := tr.last("allotment.claim").(ClaimRequest); got.VRAMMB != 0 {
		t.Fatalf("the claim = %d MiB", got.VRAMMB)
	}
}

// psServer answers /api/ps with the given models, each as {size, size_vram} in MiB.
func psServer(t *testing.T, models map[string][2]int, tags map[string]int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rows []string
		switch r.URL.Path {
		case "/api/ps":
			for name, s := range models {
				rows = append(rows, fmt.Sprintf(`{"name":%q,"size":%d,"size_vram":%d}`, name, s[0]*mib, s[1]*mib))
			}
		case "/api/tags":
			for name, m := range tags {
				rows = append(rows, fmt.Sprintf(`{"name":%q,"size":%d}`, name, m*mib))
			}
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		io.WriteString(w, `{"models":[`+strings.Join(rows, ",")+`]}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// What a model really takes on the card, read while it is loaded, beats
// the estimate from its file: it includes the context the callers used.
func TestAMeasuredSizeOnTheCardBeatsTheEstimate(t *testing.T) {
	ps := map[string][2]int{"gemma3:4b": {4600, 4600}}
	srv := psServer(t, ps, map[string]int{"gemma3:4b": 3200})
	s := NewModelSizes(srv.URL)
	s.Refresh(context.Background())
	if err := s.Observe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.MB("gemma3:4b"); got != 4600 {
		t.Fatalf("after a reading of 4600 MiB on the card: %d", got)
	}
	// A later, smaller reading (a shorter context) does not lower it.
	ps["gemma3:4b"] = [2]int{4200, 4200}
	s.Observe(context.Background())
	if got := s.MB("gemma3:4b"); got != 4600 {
		t.Fatalf("after a smaller reading: %d", got)
	}
	// A new list of models keeps what was measured.
	s.Refresh(context.Background())
	if got := s.MB("gemma3:4b"); got != 4600 {
		t.Fatalf("after a new list of models: %d", got)
	}
}

// A model that spilled to the CPU had all the card it could get. Its
// size on the card says nothing about what it needs, so its whole size
// counts, and the door then claims the whole card.
func TestAModelThatSpilledCountsItsWholeSize(t *testing.T) {
	srv := psServer(t, map[string][2]int{"big:30b": {17000, 9000}}, nil)
	s := NewModelSizes(srv.URL)
	if err := s.Observe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.MB("big:30b"); got != 17000 {
		t.Fatalf("a spilled model: %d", got)
	}
}
