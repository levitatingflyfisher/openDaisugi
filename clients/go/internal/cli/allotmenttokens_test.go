package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAllotmentTokensReportsUseAndHits(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "proj", "s.jsonl")
	os.MkdirAll(filepath.Dir(p), 0o700)
	lines := []string{
		`{"type":"assistant","timestamp":"2026-11-11T03:30:00Z","message":{"id":"a","model":"claude-fable-5-2","content":[{"type":"text","text":"a secret sk-ant-123"}],"usage":{"input_tokens":5,"cache_creation_input_tokens":2000,"cache_read_input_tokens":3000000,"output_tokens":1500}}}`,
		`{"type":"assistant","timestamp":"2026-11-11T04:03:00Z","message":{"id":"h","model":"<synthetic>","content":[{"type":"text","text":"You've reached your Fable limit. Run /usage-credits to continue."}],"usage":{"input_tokens":0,"output_tokens":0}}}`,
	}
	os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	var out, errb strings.Builder
	e := &Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, env: map[string]string{"HOME": t.TempDir()}}
	now := time.Date(2026, 11, 11, 4, 30, 0, 0, time.UTC)
	if err := e.allotTokensCmd([]string{"--dir", dir}, now); err != nil {
		t.Fatalf("%v: %s", err, errb.String())
	}
	got := out.String()
	for _, want := range []string{"claude-fable-5-2", "last 1h  1.5k out, 2.0k write, 3.0M read, 1 replies", "fable limit", "claude-fable-5-2, 5h  before: 1.5k out"} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "sk-ant") || strings.Contains(got, "secret") {
		t.Fatalf("text of a conversation reached the report:\n%s", got)
	}
}

func TestAllotmentTokensWithNothingRecordedSaysSo(t *testing.T) {
	var out strings.Builder
	e := &Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &strings.Builder{}, env: map[string]string{"HOME": t.TempDir()}}
	if err := e.allotTokensCmd(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No token use recorded") {
		t.Fatalf("out = %q", out.String())
	}
}
