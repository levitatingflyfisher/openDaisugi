package callimprove

import (
	"strings"
	"testing"

	"daisugi-verify/allotment"
)

func TestAVariantChangesTheDataAndKeepsTheTemplate(t *testing.T) {
	body := []byte(`{"model":"m","temperature":0.2,"messages":[` +
		`{"role":"system","content":"Answer in 3 lines about id 9f8e7d6c."},` +
		`{"role":"user","content":"Ticket 4f3a9b21 of \"Rose Garden\" has 17 parts, uuid 123e4567-e89b-12d3-a456-426614174000, in 3 lines"}]}`)
	want := allotment.Answer{Output: `{"id":"4f3a9b21","parts":17,"name":"Rose Garden","lines":3}`,
		ToolCalls: []allotment.ToolCall{{Name: "put", Arguments: `{"n":17}`}}}
	keep := map[string]bool{"3": true}
	vb, exp, ok := makeVariant(body, want, keep)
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
	// The expected answer names the changed tokens: 4f3a9b21 -> 1c0d6e98
	// (digits +7, a-f +3), 17 -> 84, "Rose Garden" -> rot13.
	if exp.Output != `{"id":"1c0d6e98","parts":84,"name":"Ebfr Tneqra","lines":3}` {
		t.Fatalf("expected output %s", exp.Output)
	}
	if exp.ToolCalls[0].Arguments != `{"n":84}` || want.ToolCalls[0].Arguments != `{"n":17}` {
		t.Fatalf("tool call arguments %+v / %+v", exp.ToolCalls, want.ToolCalls)
	}
	if !strings.Contains(v, "Ticket 1c0d6e98") || !strings.Contains(v, `\"Ebfr Tneqra\"`) {
		t.Fatalf("the variant is not the turned request: %s", v)
	}
}

func TestNoVariantWithoutDataToChange(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"Say hello in 3 words"}]}`)
	if _, _, ok := makeVariant(body, allotment.Answer{Output: "hi"}, map[string]bool{"3": true}); ok {
		t.Fatal("a request whose only token every call holds gave a variant")
	}
	if _, _, ok := makeVariant([]byte(`"not an object"`), allotment.Answer{}, nil); ok {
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
