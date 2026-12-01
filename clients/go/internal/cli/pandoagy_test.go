package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The agy stream reader allows only the event kinds known to carry no
// action and fails closed on any other. The cases are shared with the
// oracle's port (tests/test_job_profiles.py), so the twins read each
// stream alike.
func TestAgyStreamReaderAllowsOnlyKnownEvents(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "fixtures", "agy_stream", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, Stream, Text, Error string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		text, _, err := readPandoAgyStream(strings.NewReader(c.Stream))
		got := ""
		if err != nil {
			got = err.Error()
		}
		if text != c.Text || got != c.Error {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.Name, text, got, c.Text, c.Error)
		}
	}
}
