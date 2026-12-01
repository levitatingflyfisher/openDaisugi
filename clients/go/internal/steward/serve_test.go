package steward

import (
	"context"
	"testing"
	"time"
)

// S31: serve runs events as they come and stops when told, after the
// event at hand.
func TestServeRunsEventsAsTheyComeAndStops(t *testing.T) {
	s, _ := newStore(t)
	m := &fakeModel{answers: []fakeAnswer{{text: block(okBlock)}, {text: block(okBlock)}}}
	r, d, _ := newRunner(s, m)
	c, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Serve(c, 5*time.Millisecond) }()
	send(t, s, "worker", "first")
	time.Sleep(30 * time.Millisecond)
	send(t, s, "worker", "second")
	deadline := time.Now().Add(5 * time.Second)
	for {
		evs, _ := s.Events(false)
		if len(evs) == 0 && m.calls() == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not run both: %d calls", m.calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sent) != 2 {
		t.Fatalf("sent %v", d.sent)
	}
}
