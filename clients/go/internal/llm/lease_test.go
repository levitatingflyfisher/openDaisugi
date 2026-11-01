package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func stubModel(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func okReply(w http.ResponseWriter, _ *http.Request) {
	io.WriteString(w, `{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`)
}

func leaseClient() *Client {
	return New(Env{Getenv: func(string) (string, bool) { return "", false }})
}

var hiMsgs = []Message{{"user", "hello"}}

func TestPostCtxEndsWhenTheContextEnds(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	base := stubModel(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	wire := &Wire{URL: base}
	_, _, err := PostCtx(ctx, wire, []byte(`{}`), 30, leaseClient().proxies)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v, want ErrCanceled", err)
	}
	if strings.Contains(err.Error(), "timed out") {
		t.Fatalf("a cancel reads as a timeout: %v", err)
	}
}

type fakeLeaser struct {
	url, model string
	ctx        context.Context
	err        error
	done       int
}

func (f *fakeLeaser) Before(url, model string) (context.Context, func(), error) {
	f.url, f.model = url, model
	if f.err != nil {
		return nil, nil, f.err
	}
	ctx := f.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return ctx, func() { f.done++ }, nil
}

func TestNoLeaserChangesNothing(t *testing.T) {
	base := stubModel(t, okReply)
	r, err := leaseClient().CompleteWith("ollama/m", base, "", hiMsgs, BodyOpts{MaxTokens: -1}, 5)
	if err != nil || r.Text != "hi" {
		t.Fatalf("reply %+v, err %v", r, err)
	}
}

func TestTheLeaserSeesTheResolvedURLAndModelAndDoneRuns(t *testing.T) {
	base := stubModel(t, okReply)
	c := leaseClient()
	f := &fakeLeaser{}
	c.Leaser = f
	if _, err := c.CompleteWith("ollama/m", base, "", hiMsgs, BodyOpts{MaxTokens: -1}, 5); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.url, base) || f.model != "m" || f.done != 1 {
		t.Fatalf("url %q, model %q, done %d", f.url, f.model, f.done)
	}
}

func TestALeaserErrorStopsTheCall(t *testing.T) {
	called := false
	base := stubModel(t, func(w http.ResponseWriter, r *http.Request) { called = true; okReply(w, r) })
	c := leaseClient()
	boom := errors.New("no lease")
	c.Leaser = &fakeLeaser{err: boom}
	if _, err := c.CompleteWith("ollama/m", base, "", hiMsgs, BodyOpts{MaxTokens: -1}, 5); !errors.Is(err, boom) || called {
		t.Fatalf("err %v, called %v", err, called)
	}
}

func TestDoneRunsAfterTheCallEvenOnError(t *testing.T) {
	base := stubModel(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	c := leaseClient()
	f := &fakeLeaser{}
	c.Leaser = f
	if _, err := c.CompleteWith("ollama/m", base, "", hiMsgs, BodyOpts{MaxTokens: -1}, 5); err == nil || f.done != 1 {
		t.Fatalf("err %v, done %d", err, f.done)
	}
}

func TestACancelledContextEndsTheCall(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	base := stubModel(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	c := leaseClient()
	f := &fakeLeaser{ctx: ctx}
	c.Leaser = f
	if _, err := c.CompleteWith("ollama/m", base, "", hiMsgs, BodyOpts{MaxTokens: -1}, 30); !errors.Is(err, ErrCanceled) || f.done != 1 {
		t.Fatalf("err %v, done %d", err, f.done)
	}
}
