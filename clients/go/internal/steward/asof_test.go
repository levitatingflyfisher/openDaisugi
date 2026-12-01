package steward

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daisugi-verify/pando"
)

// A shadow pass runs minutes after the old steward acted, and Pando holds
// the old steward's own reply by then. Each draft's memory is cut off at
// its message's own time, so the draft cannot read the decision it is
// meant to make. All stores here are synthetic.

var at10 = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)

// asOfPando is a synthetic Pando store: a fact at 09:00, the lead's
// message at 10:00, the old steward's reply at 10:05 naming a decision.
func asOfPando(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pando", "work")
	c, err := pando.Open(context.Background(), pando.Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, m := range []struct {
		d          time.Duration
		kind, text string
	}{
		{-time.Hour, pando.KindUser, "the backup disk is the blue one in the hall closet"},
		{0, pando.KindWork, "keeper asks: may I claim the card at 03:00?"},
		{5 * time.Minute, pando.KindSteward, "decision zanzibar: no card claim from 02:00 to 06:00, told keeper"},
	} {
		if _, err := c.AppendAt(context.Background(), m.kind, m.text, at10.Add(m.d)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPandoMemoryAsOfHidesTheLaterReply(t *testing.T) {
	dir := asOfPando(t)
	full := PandoMemory{Dir: dir}
	if r, err := full.Recall("zanzibar card claim decision", 8); err != nil || !strings.Contains(r, "zanzibar") {
		t.Fatalf("the live memory has no bound: %q %v", r, err)
	}
	m := full.AsOf(at10)
	v, err := m.View()
	if err != nil || strings.Contains(v, "zanzibar") || strings.Contains(v, "may I claim") {
		t.Fatalf("the as-of view reaches past 10:00: %q %v", v, err)
	}
	r, err := m.Recall("zanzibar card claim decision", 8)
	if err != nil || strings.Contains(r, "zanzibar") {
		t.Fatalf("the as-of recall reaches past 10:00: %q %v", r, err)
	}
	r, err = m.Recall("backup disk blue closet", 8)
	if err != nil || !strings.Contains(r, "the backup disk is the blue one") {
		t.Fatalf("the 09:00 fact is lost: %q %v", r, err)
	}
	if v, _ := full.View(); !strings.Contains(v, "zanzibar") {
		t.Fatalf("AsOf changed the memory it came from: %q", v)
	}
}

// asOfTranscript is a synthetic transcript: a lead's message at 10:00, the
// old steward's answer, and a second message at 10:10.
func asOfTranscript(t *testing.T) string {
	t.Helper()
	line := func(v map[string]any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	user := func(uuid, ts, from, body string) string {
		return line(map[string]any{"type": "user", "uuid": uuid, "timestamp": ts, "message": map[string]any{"role": "user",
			"content": "<cross-session-message from-name=\"" + from + "\">\n" + body + "\n</cross-session-message>"}})
	}
	asst := func(uuid, ts, id, text string) string {
		return line(map[string]any{"type": "assistant", "uuid": uuid, "timestamp": ts, "message": map[string]any{"id": id,
			"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
	}
	lines := []string{
		user("u1", "2026-11-18T10:00:00.250Z", "keeper", "may I claim the card at 03:00? body-one"),
		asst("a1", "2026-11-18T10:05:00Z", "m1", "No."),
		user("u2", "2026-11-18T10:10:00Z", "aio", "SynthBox build is green. body-two"),
		asst("a2", "2026-11-18T10:11:00Z", "m2", "Thanks."),
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Each draft's memory is cut off at its own message's time: the 10:00
// draft sees neither the 10:05 reply in the view nor in recall, and still
// recalls the 09:00 fact; the 10:10 draft sees the reply. The ledger and
// notes of a draft come only from earlier shadow events.
func TestShadowCutsEachDraftsMemoryAtItsMessage(t *testing.T) {
	m := &fakeModel{answers: []fakeAnswer{
		{text: block(`{"replies": [{"to": "keeper", "text": "No."}], "ledger": [{"op": "open", "title": "card rule", "lead": "aio", "next": "wait"}], "notes": ["note-one: the SynthBox build is green when aio says so"], "summary": "card"}`)},
		{text: block(`{"replies": [{"to": "aio", "text": "Thanks."}], "ledger": [], "notes": ["note-two"], "summary": "green"}`)},
	}}
	var out bytes.Buffer
	o := ShadowOptions{Transcript: asOfTranscript(t), Dir: t.TempDir(), Model: m, Memory: PandoMemory{Dir: asOfPando(t)},
		Caps: DefaultCaps(), Rules: DefaultRules, RecallK: 8, Out: &out}
	rep, err := Shadow(context.Background(), o)
	if err != nil || rep.Ran != 2 || m.calls() != 2 {
		t.Fatalf("%+v %v\n%s", rep, err, out.String())
	}
	first := m.systems[0] + m.prompts[0]
	second := m.systems[1] + m.prompts[1]
	for _, bad := range []string{"zanzibar", "body-two", "note-two", "SynthBox"} {
		if strings.Contains(first, bad) {
			t.Fatalf("the 10:00 draft's turn holds %q:\n%s", bad, first)
		}
	}
	if !strings.Contains(first, "the backup disk is the blue one") {
		t.Fatalf("the 10:00 draft lost the 09:00 fact:\n%s", first)
	}
	for _, want := range []string{"zanzibar", "note-one", "card rule"} {
		if !strings.Contains(second, want) {
			t.Fatalf("the 10:10 draft lacks %q:\n%s", want, second)
		}
	}
}

// A dry pass builds each turn with the same bound.
func TestShadowDryCutsMemoryToo(t *testing.T) {
	mem := &fakeMemory{view: "v", recall: "r"}
	o := ShadowOptions{Transcript: asOfTranscript(t), Dir: t.TempDir(), Dry: true, Model: &fakeModel{}, Memory: mem,
		Caps: DefaultCaps(), Rules: DefaultRules, RecallK: 8, Out: &bytes.Buffer{}}
	if _, err := Shadow(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	want := []time.Time{at10.Add(250 * time.Millisecond), at10.Add(10 * time.Minute)}
	if len(mem.asOf) != 2 || !mem.asOf[0].Equal(want[0]) || !mem.asOf[1].Equal(want[1]) {
		t.Fatalf("the bounds: %v, want %v", mem.asOf, want)
	}
}

// A memory that cannot be cut off at a time is refused: a draft that may
// read the old steward's answer is no test.
func TestShadowRefusesAMemoryWithNoBound(t *testing.T) {
	o := ShadowOptions{Transcript: asOfTranscript(t), Dir: t.TempDir(), Dry: true, Model: &fakeModel{},
		Memory: unbounded{}, Caps: DefaultCaps(), Rules: DefaultRules, RecallK: 8, Out: &bytes.Buffer{}}
	if _, err := Shadow(context.Background(), o); err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("err %v", err)
	}
}

type unbounded struct{}

func (unbounded) View() (string, error)              { return "", nil }
func (unbounded) Recall(string, int) (string, error) { return "", nil }
func (unbounded) Add(string, string) error           { return nil }

// A shadow turn's "at:" line is the message's own time, not the run's
// clock: the draft must not learn that time has passed since.
func TestShadowTurnIsDatedAtTheMessage(t *testing.T) {
	m := &fakeModel{answers: []fakeAnswer{
		{text: block(`{"replies": [], "ledger": [], "notes": [], "summary": "a"}`)},
		{text: block(`{"replies": [], "ledger": [], "notes": [], "summary": "b"}`)},
	}}
	o := ShadowOptions{Transcript: asOfTranscript(t), Dir: t.TempDir(), Model: m, Caps: DefaultCaps(),
		Rules: DefaultRules, RecallK: 8, Out: &bytes.Buffer{}}
	if rep, err := Shadow(context.Background(), o); err != nil || rep.Ran != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
	for i, want := range []string{"\nat: 2026-11-18T10:00:00.25Z\n", "\nat: 2026-11-18T10:10:00Z\n"} {
		if !strings.Contains(m.prompts[i], want) {
			t.Fatalf("turn %d lacks %q:\n%s", i, want, m.prompts[i])
		}
	}
}
