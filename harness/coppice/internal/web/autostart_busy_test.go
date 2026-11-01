package web

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// At the restart of 11 November an old phone server still held
// the port, the coppice server's own phone server failed to bind once, and
// it never tried again. A port that is taken is tried again until it is
// free, and the log says so once.
func TestAutoStartWaitsForATakenPortAndServesOnceItIsFree(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "web.json")
	_, d := newFakeServer(t, echoOK)
	store := TokenStore{Path: filepath.Join(dir, "web-token")}
	if _, err := store.Mint(); err != nil {
		t.Fatal(err)
	}
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := blocker.Addr().String()
	if err := SaveConfig(configPath, Config{Enabled: true, Listen: addr, TLS: "off"}); err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuf{}
	served := make(chan []string, 1)
	stop, err := AutoStart(context.Background(), configPath, Options{
		Dial: d, Tokens: store, BusyRetry: 50 * time.Millisecond,
		Log:       slog.New(slog.NewTextHandler(logs, nil)),
		Listening: func(a []string) { served <- a },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	time.Sleep(300 * time.Millisecond)
	if n := strings.Count(logs.String(), "the phone port is taken"); n != 1 {
		t.Fatalf("%d log lines about the taken port, want 1:\n%s", n, logs.String())
	}
	if strings.Contains(logs.String(), "did not run") {
		t.Fatalf("the phone server gave up:\n%s", logs.String())
	}
	blocker.Close()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatalf("not serving 5 s after the port came free:\n%s", logs.String())
	}
	waitForPort(t, addr)
}
