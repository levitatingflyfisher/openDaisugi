package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runCalls(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb strings.Builder
	code := Main(&Env{Args: append([]string{"calls"}, args...), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "OPENDAISUGI_HOME=" + home, "PATH=/usr/bin:/bin"}})
	return code, out.String(), errb.String()
}

func writeCallLines(t *testing.T, dir, name string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func callLine(at time.Time, caller, model, template string, status int, seconds float64) string {
	b, _ := json.Marshal(map[string]any{"time": at.UTC().Format(time.RFC3339Nano), "door": "local", "caller": caller,
		"route": "/api/chat", "model": model, "template": template, "status": status, "seconds": seconds,
		"request": map[string]any{"messages": []any{map[string]any{"role": "user", "content": "SECRET-PROMPT"}}},
		"output":  "SECRET-OUTPUT"})
	return string(b)
}

func TestCallsCountsByCallerModelAndTemplate(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "calls")
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	defer func(f func() time.Time) { callsNow = f }(callsNow)
	callsNow = func() time.Time { return now }
	writeCallLines(t, dir, "2026-11.jsonl",
		callLine(now.Add(-time.Hour), "pando", "gemma3:12b", "aaaaaaaaaaaaaaaa", 200, 80),
		callLine(now.Add(-2*time.Hour), "pando", "gemma3:12b", "aaaaaaaaaaaaaaaa", 200, 90.5),
		callLine(now.Add(-3*time.Hour), "pando", "gemma3:12b", "aaaaaaaaaaaaaaaa", 503, 1),
		callLine(now.Add(-time.Hour), "door", "qwen3:8b", "bbbbbbbbbbbbbbbb", 200, 3),
		`not json`)
	// Last month's file is read for the days of the window it holds.
	writeCallLines(t, dir, "2026-10.jsonl",
		callLine(now.Add(-6*24*time.Hour), "router", "qwen3:8b", "cccccccccccccccc", 200, 2),
		callLine(now.Add(-40*24*time.Hour), "router", "qwen3:8b", "cccccccccccccccc", 200, 2))
	// A folder moved aside is not the record any more.
	writeCallLines(t, filepath.Join(dir, "aside-2026-11-01"), "2026-07.jsonl",
		callLine(now.Add(-time.Hour), "ghost", "m", "dddddddddddddddd", 200, 1))

	code, out, errs := runCalls(t, home)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{
		"calls since 2026-10-27T12:00:00Z: 5, 1 failed, 1 line unreadable",
		"pando", "gemma3:12b", "aaaaaaaaaaaaaaaa", "171.5",
		"bbbbbbbbbbbbbbbb", "cccccccccccccccc",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.Contains(lines[2], "aaaaaaaaaaaaaaaa") {
		t.Fatalf("the rows are not by count, most first:\n%s", out)
	}
	if strings.Contains(out, "ghost") || strings.Contains(out, "SECRET") {
		t.Fatalf("the output holds what it must not:\n%s", out)
	}

	code, out, _ = runCalls(t, home, "--since", "24h", "--json")
	if code != 0 || strings.Contains(out, "SECRET") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	var got struct {
		Since      string `json:"since"`
		Calls      int    `json:"calls"`
		Failed     int    `json:"failed"`
		Unreadable int    `json:"unreadable"`
		Groups     []struct {
			Caller, Model, Template string
			Calls, Failed           int
			Seconds                 float64
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got.Since != "2026-11-02T12:00:00Z" || got.Calls != 4 || got.Failed != 1 || got.Unreadable != 1 || len(got.Groups) != 2 {
		t.Fatalf("got %+v", got)
	}
	g := got.Groups[0]
	if g.Caller != "pando" || g.Model != "gemma3:12b" || g.Template != "aaaaaaaaaaaaaaaa" || g.Calls != 3 || g.Failed != 1 || g.Seconds != 171.5 {
		t.Fatalf("the first group is %+v", g)
	}
}

func TestCallsWithNoRecordSaysSo(t *testing.T) {
	code, out, _ := runCalls(t, t.TempDir())
	if code != 0 || !strings.Contains(out, "no calls recorded") {
		t.Fatalf("exit %d: %q", code, out)
	}
}

func TestCallsRefusesABadFlag(t *testing.T) {
	for _, args := range [][]string{{"--since"}, {"--since", "soon"}, {"--since", "-3d"}, {"--frob"}} {
		if code, _, _ := runCalls(t, t.TempDir(), args...); code != 2 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}
