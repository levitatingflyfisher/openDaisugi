package callimprove

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

// A held-out variant's expected answer is what the group's own model
// answers to it, as CPU-ARC labels its variants. The stored answer with
// the input's tokens swapped is a guess: it is wrong for any step that
// computes, and it can pass a script that copies by chance.

// writeCalls writes n stored calls of one group: user(i) is the user text
// and answer(i) the stored answer, the newest first.
func writeCalls(t *testing.T, dir string, now time.Time, n int, system string, user, answer func(i int) string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	var tmpl string
	for i := 0; i < n; i++ {
		req, _ := json.Marshal(map[string]any{
			"model": "big-m",
			"messages": []any{
				map[string]any{"role": "system", "content": system},
				map[string]any{"role": "user", "content": user(i)},
			},
		})
		tmpl = allotment.TemplateHash(req)
		rec, _ := json.Marshal(map[string]any{
			"time": now.Add(-time.Duration(i+1) * time.Hour).UTC().Format(time.RFC3339Nano),
			"door": "local", "caller": "jobs", "route": "/v1/chat/completions",
			"model": "big-m", "template": tmpl, "status": 200, "seconds": 9.0,
			"request": json.RawMessage(req), "output": answer(i), "stop": "stop",
			"tokens_in": 300, "tokens_out": 20,
		})
		lines = append(lines, string(rec))
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-11.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tmpl
}

// truthReplayer answers a request as a correct model would: solve reads
// the user text. It counts its calls and the models it was asked for.
type truthReplayer struct {
	solve  func(user string) string
	mu     sync.Mutex
	calls  int
	models []string
}

func (r *truthReplayer) Replay(_ context.Context, _ string, body []byte) (allotment.Answer, int, error) {
	m, ok := decode(body)
	if !ok {
		return allotment.Answer{}, 400, fmt.Errorf("bad body")
	}
	r.mu.Lock()
	r.calls++
	r.models = append(r.models, fmt.Sprint(m["model"]))
	r.mu.Unlock()
	_, usr := allotment.PromptParts(body)
	return allotment.Answer{Output: r.solve(usr)}, 200, nil
}

var numsRe = regexp.MustCompile(`\d+`)

func nums(s string) []int {
	var out []int
	for _, x := range numsRe.FindAllString(s, -1) {
		n, _ := strconv.Atoi(x)
		out = append(out, n)
	}
	return out
}

// The packing step computes: boxes = ceil(parts / 6). "6" is in every
// call, so it is part of the prompt and is never changed.
const packSystem = "Answer with JSON: how many boxes the parts need."

func packUser(i int) string { return fmt.Sprintf("Pack %d parts into boxes of 6.", 13+i*5) }
func packTruth(user string) string {
	n := nums(user)
	return fmt.Sprintf(`{"boxes":%d}`, (n[0]+n[1]-1)/n[1])
}

const packScript = `{
  "form": "parameterized-script",
  "params": [
    {"name": "parts", "type": "integer", "pattern": "Pack (\\d+) parts", "min": 0, "required": true},
    {"name": "size", "type": "integer", "pattern": "boxes of (\\d+)", "min": 1, "required": true}
  ],
  "script": "import json\n\ndef solve(params):\n    p, s = params['parts'], params['size']\n    return json.dumps({'boxes': (p + s - 1) // s}, separators=(',', ':'))\n"
}`

func builderOf(reply string) ModelClient {
	return funcModelClient(func(_ context.Context, _, _ string) (string, error) { return reply, nil })
}

func TestAScriptThatComputesPassesOnTheModelsOwnAnswers(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	writeCalls(t, filepath.Join(home, "calls"), now, 24, packSystem, packUser, func(i int) string { return packTruth(packUser(i)) })
	oracle := &truthReplayer{solve: packTruth}
	rep, err := Analyse(t.Context(), Options{
		Dir: filepath.Join(home, "calls"), Since: now.Add(-7 * 24 * time.Hour), Replay: true, Mode: "script",
		Builder: builderOf(packScript), Sandbox: testSandbox(t),
		Oracle: func(model string) (Replayer, error) { return oracle, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Candidates[0]
	if !c.Passed || c.Variants == nil || c.Variants.Passed != 10 {
		t.Fatalf("a correct computing script did not pass: %s sample=%+v variants=%+v", c.Why, c.Sample, c.Variants)
	}
	if oracle.calls != 10 {
		t.Fatalf("the oracle labelled %d variants, want 10", oracle.calls)
	}
	for _, m := range oracle.models {
		if m != "big-m" {
			t.Fatalf("a variant was labelled by %q, not the group's own model", m)
		}
	}
}

// The larger-number step: in every stored call B is the larger, so a
// script that returns B passes every stored call. Swapping the digits
// makes A the larger in some variants; only the model's own answer shows
// the script is wrong.
const largerSystem = "Answer with the larger number only."

// The numbers keep clear of a leading 3, which a swap turns into 0.
func largerUser(i int) string { return fmt.Sprintf("Which is larger: %d or %d?", 40+i, 44+i) }
func largerTruth(user string) string {
	n := nums(user)
	return strconv.Itoa(max(n[0], n[1]))
}

const copyBScript = `{
  "form": "parameterized-script",
  "params": [{"name": "b", "type": "integer", "pattern": "or (\\d+)\\?", "min": 0, "required": true}],
  "script": "def solve(params):\n    return str(params['b'])\n"
}`

func TestAScriptThatCopiesByChanceFailsOnTheModelsOwnAnswers(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	writeCalls(t, filepath.Join(home, "calls"), now, 24, largerSystem, largerUser, func(i int) string { return largerTruth(largerUser(i)) })
	rep, err := Analyse(t.Context(), Options{
		Dir: filepath.Join(home, "calls"), Since: now.Add(-7 * 24 * time.Hour), Replay: true, Mode: "script",
		Builder: builderOf(copyBScript), Sandbox: testSandbox(t),
		Oracle: func(string) (Replayer, error) { return &truthReplayer{solve: largerTruth}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Candidates[0]
	if c.Passed {
		t.Fatalf("a script that copies B passed: %s variants=%+v", c.Why, c.Variants)
	}
	if c.Sample == nil || c.Sample.Passed != 10 {
		t.Fatalf("the copy script should pass the stored calls and fail only the variants: sample=%+v", c.Sample)
	}
}

func TestASmallerModelThatComputesPassesOnTheModelsOwnAnswers(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	writeCalls(t, filepath.Join(home, "calls"), now, 24, packSystem, packUser, func(i int) string { return packTruth(packUser(i)) })
	big, small := &truthReplayer{solve: packTruth}, &truthReplayer{solve: packTruth}
	rep, err := Analyse(t.Context(), Options{
		Dir: filepath.Join(home, "calls"), Since: now.Add(-7 * 24 * time.Hour), Replay: true,
		Ladder: []Rung{{Profile: "big", Model: "big-m"}, {Profile: "small", Model: "small-m"}},
		Replayer: func(r Rung) (Replayer, error) {
			if r.Model == "big-m" {
				return big, nil
			}
			return small, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Candidates[0]
	if !c.Passed {
		t.Fatalf("a smaller model that computes correctly did not pass: %s variants=%+v", c.Why, c.Variants)
	}
	if big.calls != 10 || small.calls != 20 {
		t.Fatalf("calls: the group's own model %d (want 10 labels), the smaller %d (want 20)", big.calls, small.calls)
	}
}

func TestNoVariantIsLabelledWithoutTheGroupsOwnModel(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	writeCalls(t, filepath.Join(home, "calls"), now, 24, packSystem, packUser, func(i int) string { return packTruth(packUser(i)) })
	rep, err := Analyse(t.Context(), Options{
		Dir: filepath.Join(home, "calls"), Since: now.Add(-7 * 24 * time.Hour), Replay: true, Mode: "script",
		Builder: builderOf(packScript), Sandbox: testSandbox(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Candidates[0]
	if c.Passed || !strings.Contains(c.Skip, "cannot be labelled") {
		t.Fatalf("with no way to reach big-m, the script passed or did not say why: passed=%v skip=%q why=%q", c.Passed, c.Skip, c.Why)
	}
}
