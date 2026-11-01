package shell

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestReadLineMatchesTheOracle reads every shared vector the Python oracle
// wrote (clients/read_line_cases.py) and wants the same reading.
func TestReadLineMatchesTheOracle(t *testing.T) {
	f, err := os.Open("../../../fixtures/shell/read_line.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	type cmd struct {
		Head  *string          `json:"head"`
		Words [][2]interface{} `json:"words"`
		Text  string           `json:"text"`
	}
	type row struct {
		Command  string `json:"command"`
		OK       bool   `json:"ok"`
		Reason   string `json:"reason"`
		AndChain bool   `json:"and_chain"`
		Commands []cmd  `json:"commands"`
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<24)
	n := 0
	for sc.Scan() {
		var r row
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		n++
		got := ReadLine(r.Command)
		if got.OK != r.OK || got.Reason != r.Reason {
			t.Errorf("%q: ok %v reason %q, want ok %v reason %q", r.Command, got.OK, got.Reason, r.OK, r.Reason)
			continue
		}
		if got.AndChain != r.AndChain {
			t.Errorf("%q: and_chain %v, want %v", r.Command, got.AndChain, r.AndChain)
		}
		var want []cmd
		want = append(want, r.Commands...)
		var have []cmd
		for _, c := range got.Commands {
			ws := [][2]interface{}{}
			for _, w := range c.Words {
				ws = append(ws, [2]interface{}{w.Text, w.Literal})
			}
			have = append(have, cmd{Head: c.Head, Words: ws, Text: c.Text})
		}
		if len(have) != len(want) {
			t.Errorf("%q: %d commands, want %d", r.Command, len(have), len(want))
			continue
		}
		for k := range want {
			hj, _ := json.Marshal(have[k])
			wj, _ := json.Marshal(want[k])
			var a, b interface{}
			json.Unmarshal(hj, &a)
			json.Unmarshal(wj, &b)
			if !reflect.DeepEqual(a, b) {
				t.Errorf("%q: command %d\n got  %s\n want %s", r.Command, k, hj, wj)
			}
		}
	}
	if n < 40 {
		t.Fatalf("read %d vectors, want the whole file", n)
	}
}
