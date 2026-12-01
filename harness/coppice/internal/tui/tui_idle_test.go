package tui

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/tiles"
)

var rowPosRe = regexp.MustCompile(`\x1b\[(\d+);1H`)

// TestIdleTUIEmitsZeroBytesOver60SimulatedSeconds verifies the core Calm TUI
// invariant: an idle TUI with 3 conversations emits 0 bytes across 60 simulated
// seconds (no second-by-second age churn, no idle full-screen repaints).
func TestIdleTUIEmitsZeroBytesOver60SimulatedSeconds(t *testing.T) {
	var out bytes.Buffer
	fw := &frameWriter{out: &out}

	ts := tiles.New(tiles.One, 1)
	m := &Model{
		Default: "claude",
		Tiles:   ts,
		Screens: map[string]*attach.Screen{},
		Drafts:  map[string]string{},
		Rows: []Row{
			{ID: "c1", Label: "api-refactor", Harness: "claude", State: "working", Age: 0},
			{ID: "c2", Label: "docs-pass", Harness: "sprig", State: "idle", Age: 0},
			{ID: "c3", Label: "unit-tests", Harness: "opencode", State: "done", Age: 0},
		},
	}
	m.SelectConversation("c1")

	// Initial frame paint at t=0.
	cols, rows := 120, 30
	lines := Render(m, cols, rows)
	if err := fw.write(lines, cols, m.CursorX, m.CursorY, m.CursorHidden); err != nil {
		t.Fatalf("initial write: %v", err)
	}
	if out.Len() == 0 {
		t.Fatal("initial frame must emit bytes")
	}
	if !strings.Contains(lines[0], " · all clear") {
		t.Fatalf("idle bar must say ' · all clear', got %q", lines[0])
	}

	// Reset output buffer and simulate 60 seconds (every 1s tick, t=0..59s) with
	// zero state changes. Coarse age buckets ("now" for <60s) + double-buffered
	// diffing must produce strictly 0 bytes!
	out.Reset()
	for sec := 1; sec < 60; sec++ {
		for i := range m.Rows {
			m.Rows[i].Age = float64(sec)
		}
		next := Render(m, cols, rows)
		if err := fw.write(next, cols, m.CursorX, m.CursorY, m.CursorHidden); err != nil {
			t.Fatalf("sec %d write: %v", sec, err)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("idle TUI emitted %d bytes over 60 simulated seconds (want 0): %q", out.Len(), out.String())
	}
}

// TestSingleRowDiffUsesSyncOutputAndZeroLeadingClear verifies that modifying
// 1 conversation row emits cursor positioning for 1 row ONLY, wrapped in
// DEC Synchronized Output (\x1b[?2026h ... \x1b[?2026l), with zero leading
// \x1b[K and zero \x1b[2J.
func TestSingleRowDiffUsesSyncOutputAndZeroLeadingClear(t *testing.T) {
	var out bytes.Buffer
	fw := &frameWriter{out: &out}

	base := []string{
		"coppice · api · claude · working · all clear",
		"  row-1 unchanged content here",
		"  row-2 unchanged content here",
		"  row-3 conversation output: initial long line",
		"  row-4 unchanged footer line",
	}
	if err := fw.write(base, 80, 2, 3, false); err != nil {
		t.Fatal(err)
	}

	// Update ONLY row index 3 (1-based row 4) to a SHORTER string so trailing \x1b[K fires.
	out.Reset()
	next := append([]string(nil), base...)
	next[3] = "  row-3 short"
	if err := fw.write(next, 80, 2, 3, false); err != nil {
		t.Fatal(err)
	}
	diff := out.String()
	if diff == "" {
		t.Fatal("modifying 1 row must emit a diff")
	}
	if !strings.HasPrefix(diff, syncBegin) || !strings.HasSuffix(diff, syncEnd) {
		t.Fatalf("diff must be wrapped in DEC Synchronized Output (?2026h...?2026l), got %q", diff)
	}
	if strings.Contains(diff, "\x1b[2J") {
		t.Fatalf("incremental 1-row diff must NEVER emit \\x1b[2J: %q", diff)
	}
	if strings.Contains(diff, "\x1b[4;1H\x1b[K") {
		t.Fatalf("diff must NEVER emit leading \\x1b[K before painting a row: %q", diff)
	}
	if !strings.Contains(diff, "\x1b[4;1H  row-3 short\x1b[K") {
		t.Fatalf("shorter dirty row must paint content first then trailing \\x1b[K, got %q", diff)
	}
	matches := rowPosRe.FindAllStringSubmatch(diff, -1)
	if len(matches) != 1 || matches[0][1] != "4" {
		t.Fatalf("expected cursor positioning for 1 row only (row 4), got %v in %q", matches, diff)
	}

	// Update ONLY row 3 to a LONGER string -> zero \x1b[K anywhere!
	out.Reset()
	longer := append([]string(nil), next...)
	longer[3] = "  row-3 now much longer than before"
	if err := fw.write(longer, 80, 2, 3, false); err != nil {
		t.Fatal(err)
	}
	diffLong := out.String()
	if strings.Contains(diffLong, "\x1b[K") {
		t.Fatalf("longer dirty row must emit zero \\x1b[K, got %q", diffLong)
	}
	matchesLong := rowPosRe.FindAllStringSubmatch(diffLong, -1)
	if len(matchesLong) != 1 || matchesLong[0][1] != "4" {
		t.Fatalf("expected cursor positioning for row 4 only, got %v", matchesLong)
	}
}

func TestAgeTextCoarseBuckets(t *testing.T) {
	cases := []struct {
		age  float64
		want string
	}{
		{0, "now"},
		{12, "now"},
		{59.9, "now"},
		{60, "1m"},
		{299, "1m"},
		{300, "5m"},
		{899, "5m"},
		{900, "15m"},
		{3599, "15m"},
		{3600, "1h+"},
		{99999, "1h+"},
	}
	for _, tc := range cases {
		if got := ageText(tc.age); got != tc.want {
			t.Fatalf("ageText(%v) = %q, want %q", tc.age, got, tc.want)
		}
	}
}

func TestCalmTUI2StatePaletteApprovalRawAndExit(t *testing.T) {
	var errBuf bytes.Buffer
	m := &Model{
		Default: "claude",
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
		Drafts:  map[string]string{},
		Rows: []Row{
			{
				ID: "c1", Label: "backend", Harness: "claude", State: "blocked",
				Line: "bash: git push --force",
				Ask: map[string]any{
					"id": "ask-1", "tool": "bash", "summary": "git push --force",
					"scope": "repo", "reason": "destructive push", "tier": proto.TierUndoable,
				},
			},
			{ID: "c2", Label: "frontend", Harness: "sprig", State: "idle"},
		},
		NeedYou: 1,
	}
	m.SelectConversation("c1")

	// 1. Responsive 24-col sidebar: shown at 120 cols, hidden at 100 cols, toggleable with ctrl-b.
	Render(m, 120, 24)
	if m.RailW != sidebarCols {
		t.Fatalf("at 120 cols sidebar width = %d, want %d", m.RailW, sidebarCols)
	}
	Render(m, 100, 24)
	if m.RailW != 0 {
		t.Fatalf("at 100 cols sidebar must hide, got width %d", m.RailW)
	}

	var out bytes.Buffer
	f := &floor{
		o:  Options{Size: func() (int, int) { return 100, 24 }, Err: &errBuf},
		m:  m,
		fw: &frameWriter{out: &out},
	}

	// ctrl-b opens sidebar even at 100 cols.
	if _, err := f.handle(key{kind: keyByte, b: 0x02}); err != nil {
		t.Fatal(err)
	}
	Render(m, 100, 24)
	if m.RailW != sidebarCols {
		t.Fatalf("ctrl-b toggle should open 24-col sidebar, got %d", m.RailW)
	}

	// 2. Inline Approval card: plain Enter NEVER approves!
	lines := Render(m, 120, 24)
	joined := stripSGR(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "APPROVAL NEEDED") || !strings.Contains(joined, "^Y allow once") {
		t.Fatalf("inline approval card or footer missing:\n%s", joined)
	}
	if _, err := f.handle(key{kind: keyByte, b: '\r'}); err != nil {
		t.Fatal(err)
	}
	if m.InlineApproval == nil {
		t.Fatal("plain Enter must NEVER approve or dismiss an inline approval")
	}

	// 3. Per-conversation draft preserved across switches (alt-2 then alt-1).
	f.draftInsert("check tests")
	if _, err := f.handle(key{kind: keyAltNum, b: '2'}); err != nil {
		t.Fatal(err)
	}
	if m.activeConversation() != "c2" {
		t.Fatalf("alt-2 active = %q, want c2", m.activeConversation())
	}
	if d, _ := m.Draft("c2"); d != "" {
		t.Fatalf("c2 draft should start empty, got %q", d)
	}
	if _, err := f.handle(key{kind: keyAltNum, b: '1'}); err != nil {
		t.Fatal(err)
	}
	if d, _ := m.Draft("c1"); d != "check tests" {
		t.Fatalf("c1 draft lost across switch: %q", d)
	}

	// 4. ctrl-k opens Palette, fuzzy filters, Esc always closes.
	if _, err := f.handle(key{kind: keyByte, b: 0x0b}); err != nil {
		t.Fatal(err)
	}
	if m.Palette == nil {
		t.Fatal("ctrl-k must open Palette")
	}
	for _, ch := range "front" {
		if _, err := f.handle(key{kind: keyByte, b: byte(ch)}); err != nil {
			t.Fatal(err)
		}
	}
	if sel, ok := m.Palette.Selected(); !ok || sel.ID != "c2" {
		t.Fatalf("fuzzy filter 'front' expected c2, got %+v (ok=%v)", sel, ok)
	}
	if _, err := f.handle(key{kind: keyEsc}); err != nil {
		t.Fatal(err)
	}
	if m.Palette != nil {
		t.Fatal("Esc must always close Palette")
	}

	// 5. Opt-in Raw Terminal (ctrl-t) shows inverted amber footer badge; ctrl-] exits.
	if _, err := f.handle(key{kind: keyByte, b: 0x14}); err != nil {
		t.Fatal(err)
	}
	if !m.RawPTY {
		t.Fatal("ctrl-t must enter Raw Terminal")
	}
	rawLines := Render(m, 120, 24)
	lastLine := rawLines[len(rawLines)-1]
	if !strings.Contains(lastLine, sgrAmberBadge) || !strings.Contains(stripSGR(lastLine), "RAW TERMINAL   ctrl-] return to coppice") {
		t.Fatalf("raw terminal footer badge mismatch: %q", lastLine)
	}
	f.exitRawTerminal()
	if m.RawPTY {
		t.Fatal("exitRawTerminal must leave RawPTY")
	}

	// 6. Smart ctrl-c: first clears draft, second arms detach on idle, third detaches.
	m.SelectConversation("c2")
	f.draftInsert("unsent")
	quit, err := f.handle(key{kind: keyByte, b: 0x03})
	if err != nil || quit {
		t.Fatalf("first ctrl-c with draft must clear draft, not quit (quit=%v err=%v)", quit, err)
	}
	if d, _ := m.Draft("c2"); d != "" {
		t.Fatalf("draft should be cleared, got %q", d)
	}
	quit, err = f.handle(key{kind: keyByte, b: 0x03})
	if err != nil || quit || !m.DetachArmed {
		t.Fatalf("ctrl-c on empty idle must arm detach, got quit=%v armed=%v", quit, m.DetachArmed)
	}
	quit, err = f.handle(key{kind: keyByte, b: 0x03})
	if err != nil || !quit {
		t.Fatalf("second ctrl-c must detach, got quit=%v err=%v", quit, err)
	}
	if !strings.Contains(errBuf.String(), "2 conversations still running") {
		t.Fatalf("detach stderr missing running count: %q", errBuf.String())
	}
}
