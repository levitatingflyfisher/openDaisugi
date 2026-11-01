package cli

import (
	"os"
	"path/filepath"
	"testing"

	"daisugi-verify/internal/config"
)

// The rows of the allotment stage follow the allotment section of the
// config and the coppice socket. The table is the oracle's, from
// tests/test_modules.py.
func TestAllotmentRowsFollowTheConfigAndTheCoppiceSocket(t *testing.T) {
	const a, v = modActive, modAvailable
	for _, tc := range []struct {
		yaml   string // the section's YAML, "" for no section
		socket bool
		want   [3]string
	}{
		{"", false, [3]string{v, v, v}},
		{"", true, [3]string{a, v, a}},
		{"mode: auto", true, [3]string{a, v, a}},
		// mode on expects a ledger, so the hooks act even with no socket.
		{"mode: 'on'", false, [3]string{v, v, a}},
		// YAML reads a bare on or off as a boolean.
		{"mode: on", false, [3]string{v, v, a}},
		{"mode: off", true, [3]string{v, v, v}},
		{"mode: 'off'\narbiter: https://box:8443", true, [3]string{v, a, v}},
		// An arbiter on another machine: the hooks have a ledger to ask.
		{"arbiter: https://box:8443", false, [3]string{v, a, a}},
		{"peers: ['https://laptop:8443']", false, [3]string{v, a, v}},
		// Values of the wrong type set nothing.
		{"arbiter: ''\npeers: []", false, [3]string{v, v, v}},
		{"arbiter: 7\npeers: https://x", false, [3]string{v, v, v}},
		{"not a mapping", true, [3]string{a, v, a}},
	} {
		var section *config.Value
		if tc.yaml != "" {
			val, err := config.ParseYAML(tc.yaml)
			if err != nil {
				t.Fatalf("%q: %v", tc.yaml, err)
			}
			section = &val
		}
		rows := allotmentModules(section, tc.socket)
		if len(rows) != 3 {
			t.Fatalf("%q: %d rows, want 3", tc.yaml, len(rows))
		}
		for i, r := range rows {
			if r.state != tc.want[i] {
				t.Errorf("%q socket=%v: row %q is %s, want %s", tc.yaml, tc.socket, r.name, r.state, tc.want[i])
			}
			// All three are built: no row is ever a designed slot.
			if r.state == modPossible || r.note == "" {
				t.Errorf("%q: row %q has state %q and note %q", tc.yaml, r.name, r.state, r.note)
			}
		}
	}
}

// The stage reads the section from the config file, and a missing file or
// a missing key is no section.
func TestRawConfigValueReadsOneTopLevelKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if got := rawConfigValue(path, "allotment"); got != nil {
		t.Fatalf("no file: got %+v", got)
	}
	if err := os.WriteFile(path, []byte("warden_mode: audit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := rawConfigValue(path, "allotment"); got != nil {
		t.Fatalf("no key: got %+v", got)
	}
	if err := os.WriteFile(path, []byte("allotment:\n  mode: on\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := rawConfigValue(path, "allotment")
	if got == nil || got.Kind != config.Map || !got.Map["mode"].B {
		t.Fatalf("section: got %+v", got)
	}
}
