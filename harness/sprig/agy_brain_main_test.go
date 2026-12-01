package sprig

import (
	"fmt"
	"os"
	"testing"

	"daisugi-verify/pando"
)

// TestMain points the agy brain at a folder of the test run's own, so no
// test lists a request in the real agy skip file.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "sprig-agy-brain-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv(pando.AgyBrainEnv, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
