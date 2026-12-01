package pathways

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/pando"
)

// The public view, case by case, as the oracle answers it
// (clients/pathway_public_cases.py writes clients/fixtures/pathway_public).

const canary = "zebra-quokka-7731"

type publicCase struct {
	Name  string          `json:"name"`
	Home  string          `json:"home"`
	Input json.RawMessage `json:"input"`
	View  json.RawMessage `json:"view"`
}

func validated(t *testing.T, raw []byte) *Pathway {
	t.Helper()
	v, err := pyjson.Loads(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	out, verr := pmodel.Validate("CompiledPathway", pmodel.CompiledPathway, v, pmodel.Python)
	if verr != nil {
		t.Fatal(verr)
	}
	return &Pathway{Obj: out.(*pyjson.Object)}
}

func publicCases(t *testing.T) []publicCase {
	t.Helper()
	f, err := os.Open("../../../fixtures/pathway_public/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var out []publicCase
	for sc.Scan() {
		var c publicCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if len(out) < 8 {
		t.Fatalf("only %d cases", len(out))
	}
	return out
}

func TestThePublicViewIsTheOracles(t *testing.T) {
	for _, c := range publicCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			// The case's home is passed, never read from the machine.
			t.Cleanup(pando.SwapWardenHome(func() string { return c.Home }))
			got := PublicViewAt(validated(t, c.Input), c.Home)
			if string(c.View) == "null" {
				if got != nil {
					t.Fatalf("shown: %s", DumpJSON(got.Obj))
				}
				return
			}
			if got == nil {
				t.Fatal("refused")
			}
			want := validated(t, c.View)
			if DumpJSON(got.Obj) != DumpJSON(want.Obj) {
				t.Fatalf("\n got %s\nwant %s", DumpJSON(got.Obj), DumpJSON(want.Obj))
			}
			if strings.Contains(DumpJSON(got.Obj), canary) {
				t.Fatal("the canary is in the view")
			}
			// The view of a view is the view, and it passes the check.
			if again := PublicView(got); again == nil || DumpJSON(again.Obj) != DumpJSON(got.Obj) {
				t.Fatal("the view of the view differs")
			}
			if err := RequirePublic(got); err != nil {
				t.Fatal(err)
			}
			if err := RequirePublic(validated(t, c.Input)); err == nil {
				t.Fatal("the raw pathway passed the check")
			}
		})
	}
}

func embedLen(text string) ([]float64, error) { return []float64{float64(len(text)), 1, 0, 0}, nil }

func TestThePublicCopyIsTheViewWithItsEmbedding(t *testing.T) {
	var c publicCase
	for _, x := range publicCases(t) {
		if x.Name == "every kind of step" {
			c = x
		}
	}
	t.Cleanup(pando.SwapWardenHome(func() string { return c.Home }))
	pub, err := PublicCopy(validated(t, c.Input), embedLen, "lexical-hash-v1")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := embedLen(pub.Task())
	got := pub.Obj.Value("task_embedding").([]any)
	if len(got) != 4 || pmodel.FloatRepr(toF(got[0])) != pmodel.FloatRepr(want[0]) || pub.Obj.Value("embedding_model") != "lexical-hash-v1" {
		t.Fatal(DumpJSON(pub.Obj))
	}
	if err := RequirePublic(pub); err != nil {
		t.Fatal(err)
	}
	broken := func(string) ([]float64, error) { return nil, errors.New("no model") }
	_, err = PublicCopy(validated(t, c.Input), broken, "m")
	var np *NotPublicError
	if !errors.As(err, &np) || !strings.Contains(err.Error(), "embed") {
		t.Fatal(err)
	}
}

func toF(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case pyjson.Float:
		return float64(x)
	}
	return -1
}
