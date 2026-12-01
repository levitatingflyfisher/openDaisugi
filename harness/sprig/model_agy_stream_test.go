package sprig

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"
)

// sprig's agy reader gives each stream in the shared table the same
// outcome as pando's reader and the oracle's port: the same answer, or a
// failed turn. Its words differ (it says more, for the model to read), so
// only the outcome is compared.
func TestAgyLineVerdictAllowsOnlyKnownEvents(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "clients", "fixtures", "agy_stream", "cases.json"))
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
	stderr := func() string { return "" }
	for _, c := range cases {
		text, failed := "", true // a stream with no result fails
		var policy pando.AgyStream
		sc := bufio.NewScanner(strings.NewReader(c.Stream))
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			res, err := agyLineVerdict(&policy, line, stderr)
			if err != nil {
				break
			}
			if res != nil {
				text, failed = strings.TrimSpace(res.Response), false
				break
			}
		}
		if wantFailed := c.Error != ""; failed != wantFailed || text != c.Text {
			t.Errorf("%s: got text %q failed %v, want text %q failed %v", c.Name, text, failed, c.Text, wantFailed)
		}
	}
}

func TestAgyLineVerdictNamesAnUnknownEvent(t *testing.T) {
	_, err := agyLineVerdict(&pando.AgyStream{}, []byte(`{"event":"file_write","path":"/x"}`), func() string { return "" })
	if err == nil || err.Error() != `agy emitted unknown event "file_write"` {
		t.Fatalf("%v", err)
	}
}
