package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadWorkersNormalizesStaleAndMissingProvenanceStates(t *testing.T) {
	w := newWorkServer(t)
	dir := w.workDir(w.fc)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{
  "workers": [
    {"label":"trefoil-1","project":"trefoil","dir":"/tmp","profile":"default","started":"2026-11-23T00:00:00Z","state":"running"},
    {"label":"trefoil-2","project":"trefoil","dir":"/tmp","profile":"default","started":"2026-11-23T00:00:01Z","state":""},
    {"label":"trefoil-3","project":"trefoil","dir":"/tmp","profile":"default","started":"2026-11-23T00:00:02Z","state":"bogus"}
  ],
  "next": {"trefoil": 3}
}`
	if err := os.WriteFile(filepath.Join(dir, "workers.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	w.loadWorkers(w.fc)
	st := w.toolStatus()
	if strings.Contains(st, "| running |") {
		t.Fatalf("stale running worker leaked after restart: %q", st)
	}
	if !strings.Contains(st, "trefoil-1") || !strings.Contains(st, "| stopped |") {
		t.Fatalf("running worker not marked stopped: %q", st)
	}
	if strings.Count(st, "| unknown |") != 2 {
		t.Fatalf("missing/invalid worker states must normalize to unknown, got:\n%s", st)
	}
}
