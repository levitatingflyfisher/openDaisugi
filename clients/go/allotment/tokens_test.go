package allotment

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const secretText = "my token is sk-ant-0000"

func reply(id, ts, model string, in, cw, cr, out int) string {
	return `{"type":"assistant","timestamp":"` + ts + `","message":{"id":"` + id + `","model":"` + model +
		`","content":[{"type":"text","text":"` + secretText + `"}],"usage":{"input_tokens":` + itoa(in) +
		`,"cache_creation_input_tokens":` + itoa(cw) + `,"cache_read_input_tokens":` + itoa(cr) +
		`,"output_tokens":` + itoa(out) + `}}}`
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestAReplyLineGivesItsUsageAndNoText(t *testing.T) {
	u, hit, ok := ParseTranscriptLine([]byte(reply("m1", "2026-11-11T04:00:00.000Z", "claude-x", 1, 2, 3, 4)))
	if !ok || hit {
		t.Fatalf("ok %v hit %v", ok, hit)
	}
	want := TokenUse{ID: "m1", Model: "claude-x", At: time.Date(2026, 11, 11, 4, 0, 0, 0, time.UTC),
		Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4}
	if u != want {
		t.Fatalf("use = %+v", u)
	}
	// The type has no field for text; this checks nothing slipped into one.
	if strings.Contains(u.ID+u.Model, "sk-ant") {
		t.Fatal("text leaked into the use")
	}
}

func TestALimitMessageIsAHit(t *testing.T) {
	line := `{"type":"assistant","timestamp":"2026-11-11T04:03:10Z","message":{"id":"x","model":"<synthetic>","content":[{"type":"text","text":"You've reached your Fable limit. Run /usage-credits to continue."}],"usage":{"input_tokens":0,"output_tokens":0}}}`
	u, hit, ok := ParseTranscriptLine([]byte(line))
	if !ok || !hit || u.Model != "fable" {
		t.Fatalf("u %+v hit %v ok %v", u, hit, ok)
	}
	for _, other := range []string{`{"type":"user","message":{"content":"You've reached your Fable limit."}}`, `not json`, `{"type":"assistant"}`} {
		if _, hit, _ := ParseTranscriptLine([]byte(other)); hit {
			t.Errorf("%s read as a hit", other)
		}
	}
}

func TestTheMeterCountsAReplyOnceAndSumsByWindow(t *testing.T) {
	m := NewTokenMeter()
	now := time.Date(2026, 11, 11, 6, 0, 0, 0, time.UTC)
	for _, l := range []string{
		reply("a", "2026-11-11T05:30:00Z", "claude-fable-5-2", 10, 100, 1000, 1),
		reply("a", "2026-11-11T05:30:00Z", "claude-fable-5-2", 10, 100, 1000, 1), // the same reply logged twice
		reply("b", "2026-11-11T02:00:00Z", "claude-fable-5-2", 20, 0, 0, 2),
		reply("c", "2026-11-10T02:00:00Z", "claude-opus-5-5", 5, 0, 0, 5),
	} {
		m.AddLine([]byte(l))
	}
	h1 := m.Sum("claude-fable-5-2", now.Add(-time.Hour), now)
	if h1.Input != 10 || h1.CacheWrite != 100 || h1.CacheRead != 1000 || h1.Output != 1 || h1.Replies != 1 {
		t.Fatalf("last hour = %+v", h1)
	}
	if d := m.Sum("claude-fable-5-2", now.Add(-24*time.Hour), now); d.Replies != 2 || d.Output != 3 {
		t.Fatalf("last day = %+v", d)
	}
	if got := m.Models(); len(got) != 2 || got[0] != "claude-fable-5-2" || got[1] != "claude-opus-5-5" {
		t.Fatalf("models = %v", got)
	}
}

func TestPaceSaysAheadBehindAndOut(t *testing.T) {
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	length := 10 * time.Hour
	at := func(h int) time.Time { return start.Add(time.Duration(h) * time.Hour) }
	for _, c := range []struct {
		used, limit float64
		now         time.Time
		want        PaceState
	}{
		{30, 100, at(5), PaceBehind}, // half the window gone, 30 % used
		{60, 100, at(5), PaceAhead},  // half gone, 60 % used
		{50, 100, at(5), PaceOnLine}, // on the line
		{100, 100, at(5), PaceOut},   // nothing left
		{10, 100, at(9), PaceLoseIt}, // near the end with most left: credit will be lost
		{10, 0, at(5), PaceUnknown},  // no limit known
	} {
		if got := Pace(c.used, c.limit, start, length, c.now); got != c.want {
			t.Errorf("used %v of %v at %v: %v, want %v", c.used, c.limit, c.now.Sub(start), got, c.want)
		}
	}
}

func TestTheMeterReadsOnlyNewLinesOfATranscriptFolder(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "proj", "s.jsonl")
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(reply("a", "2026-11-11T05:00:00Z", "m", 1, 0, 0, 1)+"\n"), 0o600)
	m := NewTokenMeter()
	if err := m.ReadDir(dir); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(reply("b", "2026-11-11T05:10:00Z", "m", 1, 0, 0, 1) + "\n" + `{"type":"assist`) // a line still being written
	f.Close()
	m.ReadDir(dir)
	m.ReadDir(dir)
	all := m.Sum("m", time.Time{}, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	if all.Replies != 2 {
		t.Fatalf("replies = %d", all.Replies)
	}
}

// The meter reads a transcript a line at a time and never holds a whole
// file: a session record can pass 400 MB, and a timer runs the meter
// with no memory cap. A line longer than the cap is skipped and counted.
func TestTheMeterReadsLineByLineAndSkipsALineOverTheCap(t *testing.T) {
	old := maxTranscriptLine
	maxTranscriptLine = 1024
	defer func() { maxTranscriptLine = old }()
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	big := `{"type":"user","message":{"content":"` + strings.Repeat("x", 5000) + `"}}`
	body := reply("a", "2026-11-11T05:00:00Z", "m", 1, 0, 0, 1) + "\n" + big + "\n" +
		reply("b", "2026-11-11T05:01:00Z", "m", 1, 0, 0, 1) + "\n" + `{"type":"assist`
	os.WriteFile(p, []byte(body), 0o600)
	m := NewTokenMeter()
	if err := m.ReadDir(dir); err != nil {
		t.Fatal(err)
	}
	if got := m.Sum("m", time.Time{}, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)); got.Replies != 2 {
		t.Fatalf("replies = %d", got.Replies)
	}
	if m.Skipped() != 1 {
		t.Fatalf("skipped = %d", m.Skipped())
	}
	// The unfinished last line is read once it is finished, and only once.
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`ant","timestamp":"2026-11-11T05:02:00Z","message":{"id":"c","model":"m","usage":{"input_tokens":1,"output_tokens":1}}}` + "\n")
	f.Close()
	m.ReadDir(dir)
	m.ReadDir(dir)
	if got := m.Sum("m", time.Time{}, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)); got.Replies != 3 {
		t.Fatalf("replies after the line was finished = %d", got.Replies)
	}
}

// Every pane that runs into a limit logs its own "limit reached" line, so
// one hit of the floor is many lines within a minute or two. Hits counts
// them as one.
func TestHitsWithinTenMinutesOfTheSameLimitAreOne(t *testing.T) {
	m := NewTokenMeter()
	hit := func(ts, word string) string {
		return `{"type":"assistant","timestamp":"` + ts + `","message":{"id":"x","model":"<synthetic>","content":[{"type":"text","text":"You've reached your ` + word + ` limit."}],"usage":{"input_tokens":0,"output_tokens":0}}}`
	}
	for _, l := range []string{
		hit("2026-11-11T04:03:10Z", "Fable"), hit("2026-11-11T04:03:40Z", "Fable"),
		hit("2026-11-11T04:07:00Z", "Fable"), hit("2026-11-11T04:31:00Z", "Fable"),
		hit("2026-11-11T04:05:00Z", "Opus"),
	} {
		m.AddLine([]byte(l))
	}
	got := m.Hits()
	if len(got) != 3 || got[0].Limit != "fable" || got[1].Limit != "opus" || got[2].At.Minute() != 31 {
		t.Fatalf("hits = %+v", got)
	}
}
