package hermes

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opendaisugi/coppice/internal/adapters"
)

func TestHermesObserverRegistersReadOnlyAndNeverOwnsHeadlessSlot(t *testing.T) {
	obs, ok := adapters.GetObserver("hermes")
	if !ok {
		t.Fatal(`GetObserver("hermes") returned false`)
	}
	if obs.Name() != "hermes" {
		t.Fatalf("Name() = %q, want hermes", obs.Name())
	}
	if !obs.ReadOnly() {
		t.Fatal("hermes observer must report ReadOnly() == true")
	}
	if _, isHeadless := adapters.Get("hermes"); isHeadless {
		t.Fatal("hermes must NOT register as a headless daemon-owning pane.Adapter")
	}
}

func TestHermesObserverReadsSessionSnapshotWithoutMutatingDB(t *testing.T) {
	userHome := t.TempDir()
	profileDir := filepath.Join(userHome, ".hermes", "profiles", "steward")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := fixture(t, profileDir)
	exec(t, dbPath, `ALTER TABLE sessions ADD COLUMN cwd TEXT`)
	exec(t, dbPath, `INSERT INTO sessions (id, source, cwd, started_at) VALUES ('s1', 'cli', '/work/repo', 100.0)`)
	exec(t, dbPath, `INSERT INTO messages (session_id, role, content, timestamp) VALUES ('s1', 'user', 'status?', 101.0)`)
	exec(t, dbPath, `INSERT INTO messages (session_id, role, content, timestamp) VALUES ('s1', 'assistant', 'all green', 102.5)`)

	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	obs := NewObserver()
	snap, err := obs.Observe([]string{"hermes", "-p", "steward", "-c"}, nil, userHome, "/work/repo")
	if err != nil {
		t.Fatalf("Observe() error = %v", err)
	}
	if !snap.Available {
		t.Fatalf("want Available=true, got %+v", snap)
	}
	if snap.Observer != "hermes" || snap.SessionID != "s1" || snap.MessageCount != 2 || snap.LastRole != "assistant" || snap.LastAt != 102.5 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.StatePath != dbPath {
		t.Fatalf("StatePath = %q, want %q", snap.StatePath, dbPath)
	}

	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("state.db was modified by read-only observer")
	}
}

func TestHermesObserverHandlesMissingStateDBCleanly(t *testing.T) {
	obs := NewObserver()
	snap, err := obs.Observe([]string{"hermes", "-p", "absent"}, nil, t.TempDir(), "")
	if err != nil {
		t.Fatalf("Observe() error on missing state.db = %v", err)
	}
	if snap.Available || snap.SessionID != "" || snap.MessageCount != 0 {
		t.Fatalf("expected unavailable empty snapshot, got %+v", snap)
	}
}
