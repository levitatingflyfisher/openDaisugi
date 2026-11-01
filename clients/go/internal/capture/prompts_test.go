package capture

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func at(hms string) float64 {
	t, err := time.Parse(time.RFC3339, "2026-11-14T"+hms+"Z")
	if err != nil {
		panic(err)
	}
	return float64(t.Unix())
}

func TestThePromptsOfAClaudeTranscript(t *testing.T) {
	// The transcript of tests/test_auto_tend_prompts.py: two prompts among
	// the rows Claude Code adds itself.
	p := filepath.Join("testdata", "claude-transcript.jsonl")
	want := []Prompt{{At: at("10:00:00"), Text: "fix the reader page count"}, {At: at("10:10:00"), Text: "write the tend page"}}
	if got := ClaudePrompts(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if got := ClaudePrompts(filepath.Join(t.TempDir(), "gone.jsonl")); len(got) != 0 {
		t.Fatalf("missing: %+v", got)
	}
}

func TestThePlaceholderTask(t *testing.T) {
	if !IsPlaceholderTask("captured session 3f2a-9c") || IsPlaceholderTask("captured session of the reader work") ||
		IsPlaceholderTask("fix the reader") || PlaceholderTask("s1") != "captured session s1" {
		t.Fatal("placeholder")
	}
}
