package callimprove

import (
	"context"
	"errors"
	"strings"
	"testing"

	"daisugi-verify/allotment"
)

func TestAVariantChangesTheDataAndKeepsTheTemplate(t *testing.T) {
	body := []byte(`{"model":"m","temperature":0.2,"messages":[` +
		`{"role":"system","content":"Answer in 3 lines about id 9f8e7d6c."},` +
		`{"role":"user","content":"Ticket 4f3a9b21 of \"Rose Garden\" has 17 parts, uuid 123e4567-e89b-12d3-a456-426614174000, in 3 lines"}]}`)
	keep := map[string]bool{"3": true}
	vb, ok := variantOf(body, keep)
	if !ok {
		t.Fatal("no variant")
	}
	if allotment.TemplateHash(vb) != allotment.TemplateHash(body) {
		t.Fatal("the variant's template hash differs")
	}
	v := string(vb)
	for _, gone := range []string{"4f3a9b21", "Rose Garden", "17 parts", "123e4567"} {
		if strings.Contains(v, gone) {
			t.Errorf("the variant still holds %q: %s", gone, v)
		}
	}
	// The system text and a token every call holds stay.
	for _, kept := range []string{"Answer in 3 lines about id 9f8e7d6c.", "in 3 lines", `"temperature":0.2`} {
		if !strings.Contains(v, kept) {
			t.Errorf("the variant lost %q: %s", kept, v)
		}
	}
	// 4f3a9b21 -> 1c0d6e98 (digits +7, a-f +3), 17 -> 84, "Rose Garden" -> rot13.
	if !strings.Contains(v, "Ticket 1c0d6e98") || !strings.Contains(v, "84 parts") || !strings.Contains(v, `\"Ebfr Tneqra\"`) {
		t.Fatalf("the variant is not the turned request: %s", v)
	}
}

// A variant's expected answer is the group's own model's answer, sent
// with the model unchanged. A model that gives no answer labels nothing.
func TestAVariantIsLabelledByTheGroupsOwnModel(t *testing.T) {
	body := []byte(`{"model":"big-m","messages":[{"role":"user","content":"Pack 14 parts into boxes of 6."}]}`)
	oracle := &truthReplayer{solve: packTruth}
	vb, want, ok, err := LabelVariant(t.Context(), oracle, "/v1/chat/completions", body, map[string]bool{"6": true})
	if !ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	// 14 -> 81 parts: 14 boxes of 6. The stored answer's 3 would be wrong.
	if !strings.Contains(string(vb), "Pack 81 parts") || want.Output != `{"boxes":14}` {
		t.Fatalf("variant %s labelled %q", vb, want.Output)
	}
	if len(oracle.models) != 1 || oracle.models[0] != "big-m" {
		t.Fatalf("labelled by %v", oracle.models)
	}
	down := replayerFunc(func(context.Context, string, []byte) (allotment.Answer, int, error) {
		return allotment.Answer{}, 503, nil
	})
	if _, _, ok, err := LabelVariant(t.Context(), down, "/v1/chat/completions", body, nil); !ok || !errors.Is(err, ErrNoLabel) {
		t.Fatalf("a model that is down labelled a variant: ok=%v err=%v", ok, err)
	}
	empty := replayerFunc(func(context.Context, string, []byte) (allotment.Answer, int, error) {
		return allotment.Answer{Output: "  "}, 200, nil
	})
	if _, _, _, err := LabelVariant(t.Context(), empty, "/v1/chat/completions", body, nil); !errors.Is(err, ErrNoLabel) {
		t.Fatalf("an empty answer labelled a variant: %v", err)
	}
}

type replayerFunc func(ctx context.Context, route string, body []byte) (allotment.Answer, int, error)

func (f replayerFunc) Replay(ctx context.Context, route string, body []byte) (allotment.Answer, int, error) {
	return f(ctx, route, body)
}

func TestNoVariantWithoutDataToChange(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"Say hello in 3 words"}]}`)
	if _, ok := variantOf(body, map[string]bool{"3": true}); ok {
		t.Fatal("a request whose only token every call holds gave a variant")
	}
	if _, ok := variantOf([]byte(`"not an object"`), nil); ok {
		t.Fatal("a request that is not an object gave a variant")
	}
}

func TestSharedTokensAreThoseOfEveryCall(t *testing.T) {
	a := []byte(`{"messages":[{"role":"user","content":"in 3 lines: 42 and ab12cd"}]}`)
	b := []byte(`{"messages":[{"role":"user","content":"in 3 lines: 7 and ab12cd"}]}`)
	got := sharedTokens([][]byte{a, b})
	if len(got) != 2 || !got["3"] || !got["ab12cd"] {
		t.Fatalf("got %v", got)
	}
}

func TestTheCheckIsTheStepsOwn(t *testing.T) {
	js := allotment.Answer{Output: "```json\n{\"a\":1,\"b\":[2,3]}\n```"}
	if kindOf(js) != Structured || kindOf(allotment.Answer{Output: "a line"}) != Prose ||
		kindOf(allotment.Answer{ToolCalls: []allotment.ToolCall{{Name: "x"}}}) != Structured {
		t.Fatal("kinds")
	}
	if m := compare(Structured, js, allotment.Answer{Output: `{"b":[2,3],"a":1}`}); !m.Pass || m.Want != 3 || m.Kept != 3 {
		t.Fatalf("same value: %+v", m)
	}
	if m := compare(Structured, js, allotment.Answer{Output: `{"a":1,"b":[2,4]}`}); m.Pass || m.Kept != 2 {
		t.Fatalf("one field off: %+v", m)
	}
	want := allotment.Answer{Output: "Run 7c1e0a99 had 12 errors on 2026-11-03."}
	if m := compare(Prose, want, allotment.Answer{Output: "On 2026-11-03, run 7c1e0a99 logged 12 errors."}); !m.Pass {
		t.Fatalf("kept every fact: %+v", m)
	}
	if m := compare(Prose, want, allotment.Answer{Output: "Run 7c1e0a99 had 13 errors on 2026-11-03."}); m.Pass {
		t.Fatalf("a wrong number passed: %+v", m)
	}
	if m := compare(Prose, want, allotment.Answer{Output: "Run 7c1e0a99 had 12 errors on 2026-11-03. " + strings.Repeat("More words. ", 20)}); m.Pass {
		t.Fatalf("a too long answer passed: %+v", m)
	}
}
