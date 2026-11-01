package server

import (
	"os"
	"path/filepath"
	"testing"
)

func writeMeminfo(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRAMFreeReadsMemAvailable(t *testing.T) {
	p := writeMeminfo(t, "MemTotal:       40026384 kB\nMemFree:         1203548 kB\nMemAvailable:   21995520 kB\nBuffers:          530904 kB\n")
	mb, ok := ramFreeMB(p)
	if !ok || mb != 21480 {
		t.Fatalf("ramFreeMB = %d, %v; want 21480, true", mb, ok)
	}
}

// The guard on an offered card fails closed, so a file that does not say
// how much is free must read as not known, never as zero or as plenty.
func TestRAMFreeIsNotKnownWhenTheFileDoesNotSay(t *testing.T) {
	for name, body := range map[string]string{
		"no MemAvailable": "MemTotal:       40026384 kB\nMemFree:         1203548 kB\n",
		"not a number":    "MemAvailable:   lots kB\n",
		"another unit":    "MemAvailable:   21995520 MB\n",
		"negative":        "MemAvailable:   -5 kB\n",
		"empty":           "",
	} {
		if mb, ok := ramFreeMB(writeMeminfo(t, body)); ok {
			t.Errorf("%s: ramFreeMB = %d, true; want not known", name, mb)
		}
	}
	if mb, ok := ramFreeMB(filepath.Join(t.TempDir(), "missing")); ok {
		t.Errorf("a missing file: ramFreeMB = %d, true; want not known", mb)
	}
}
