package fence

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type goldenCase struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Input   Input    `json:"input"`
	Expect  Output   `json:"expect"`
	Sandbox []string `json:"sandbox"`
	// SandboxRules are the rules the fence inside the sandbox applies
	// (fence.sandbox_rules).
	SandboxRules []Rule `json:"sandbox_rules"`
}

// TestGoldenRuleList is the oracle's rule list, case by case.
func TestGoldenRuleList(t *testing.T) {
	f, err := os.Open("../../../fixtures/fence/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	n := 0
	for sc.Scan() {
		var c goldenCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		n++
		got := Plan(c.Input)
		// The sandbox in front of the fence: bwrap's arguments from the
		// same plan (fence.sandbox).
		if sb := Sandbox(got, c.Input); !reflect.DeepEqual(sb, c.Sandbox) && !(len(sb) == 0 && len(c.Sandbox) == 0) {
			t.Errorf("%s (%s) sandbox:\n got %q\nwant %q", c.Name, c.ID, sb, c.Sandbox)
		}
		if sr := SandboxRules(got); !reflect.DeepEqual(sr, c.SandboxRules) && !(len(sr) == 0 && len(c.SandboxRules) == 0) {
			t.Errorf("%s (%s) sandbox rules:\n got %v\nwant %v", c.Name, c.ID, sr, c.SandboxRules)
		}
		if !reflect.DeepEqual(got, c.Expect) {
			gj, _ := json.Marshal(got)
			ej, _ := json.Marshal(c.Expect)
			t.Errorf("%s (%s):\n got %s\nwant %s", c.Name, c.ID, gj, ej)
		}
	}
	if n < 40 {
		t.Fatalf("only %d golden cases", n)
	}
}
