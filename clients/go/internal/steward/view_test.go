package steward

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// S20c: a Pando view is its head paragraph, the lines inside <chat>, and
// what follows (messages not in the view yet, branches). A text with no
// chat block is all lines.
func TestSplitPandoViewFindsTheChatLines(t *testing.T) {
	text := "Pando memory: the view. Fine detail is near now.\n\n<chat>\n0+4|old work\n4+2|newer work\n6|now\n</chat>\nNot in the view yet:\n7: a raw message\n\nAsk line.\n"
	head, lines, rest := splitPandoView(text)
	if head != "Pando memory: the view. Fine detail is near now.\n" {
		t.Fatalf("head %q", head)
	}
	if strings.Join(lines, "") != "0+4|old work\n4+2|newer work\n6|now\n" || len(lines) != 3 {
		t.Fatalf("lines %q", lines)
	}
	if rest != "Not in the view yet:\n7: a raw message\n\nAsk line.\n" {
		t.Fatalf("rest %q", rest)
	}
	head, lines, rest = splitPandoView("v1\nv2")
	if head != "" || rest != "" || strings.Join(lines, "") != "v1\nv2\n" {
		t.Fatalf("plain: %q %q %q", head, lines, rest)
	}
}

// S20c: the frozen view fits its byte budget by clipping the longest
// lines first (each line keeps its id and the start of its text), so the
// whole chat stays in sight, coarse lines and fine.
func TestFitViewKeepsEveryLineInTheBudget(t *testing.T) {
	var lines []string
	for i := range 300 {
		n := 40
		if i%3 == 0 {
			n = 500
		}
		lines = append(lines, fmt.Sprintf("%d+1|%s\n", i, strings.Repeat("w", n)))
	}
	whole := strings.Join(lines, "")
	for _, budget := range []int{whole2(len(whole)), 32 << 10, 16 << 10} {
		got := fitView(lines, budget)
		if len(got) > budget {
			t.Fatalf("budget %d: %d bytes", budget, len(got))
		}
		for i := range 300 {
			if !strings.Contains(got, fmt.Sprintf("\n%d+1|", i)) && !strings.HasPrefix(got, fmt.Sprintf("%d+1|", i)) {
				t.Fatalf("budget %d: line %d is gone", budget, i)
			}
		}
		// A short line is never clipped while a long one can give.
		if !strings.Contains(got, "1+1|"+strings.Repeat("w", 40)+"\n") {
			t.Fatalf("budget %d: a short line was clipped", budget)
		}
	}
	if got := fitView(lines, len(whole)); got != whole {
		t.Fatal("a view that fits was changed")
	}
	// Too many lines for even a short form of each: the oldest go, counted.
	got := fitView(lines, 4<<10)
	if len(got) > 4<<10 || !strings.HasPrefix(got, "(") || !strings.Contains(got, "oldest lines cut") ||
		!strings.Contains(got, "299+1|") {
		t.Fatalf("tiny budget:\n%s", got)
	}
}

func whole2(n int) int { return n / 2 }

// S2: view_bytes is a config key, 64 KiB by default, from 4 KiB to 1 MiB;
// the prices of the cost report are per million tokens.
func TestViewBytesAndPricesAreConfigKeys(t *testing.T) {
	c := DefaultConfig()
	if c.ViewBytes != 64<<10 || c.Prices != (Prices{Input: 3, CacheWrite: 3.75, CacheRead: 0.30, Output: 15}) {
		t.Fatalf("%+v", c)
	}
	dir := t.TempDir()
	write := func(body string) error {
		if err := os.WriteFile(filepath.Join(dir, ConfigName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadConfig(dir)
		return err
	}
	if err := write(`{"view_bytes": 98304, "prices": {"input": 1, "cache_write": 1.25, "cache_read": 0.1, "output": 5}}`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"view_bytes": 100}`, `{"view_bytes": 2000000}`, `{"prices": {"input": -1}}`} {
		if err := write(bad); err == nil {
			t.Fatalf("%s was taken", bad)
		}
	}
}

func TestFitViewTinyBudgetsNeverExceedBudget(t *testing.T) {
	var lines []string
	for i := range 200 {
		lines = append(lines, fmt.Sprintf("%d+1|%s\n", i, strings.Repeat("x", 120)))
	}
	for _, budget := range []int{0, 10, 50, 73, 74, 4096} {
		got := fitView(lines, budget)
		if len(got) > budget {
			t.Fatalf("budget %d: len(fitView) = %d > %d (%q)", budget, len(got), budget, got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("budget %d: invalid UTF-8 output", budget)
		}
	}
	if got := fitView(lines, -10); got != "" {
		t.Fatalf("negative budget returned %q", got)
	}
}
