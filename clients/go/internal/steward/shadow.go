package steward

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ShadowMsg is one message the old steward received, from its transcript,
// with the reply that followed it (S32).
type ShadowMsg struct {
	RequestID   string
	Sender      string
	Body        string
	At          string
	Reply       string
	ReplyTokens int64
}

var (
	crossPat = regexp.MustCompile(`(?s)<cross-session-message\b([^>]*)>(.*?)</cross-session-message>`)
	attrPat  = regexp.MustCompile(`([a-z-]+)="([^"]*)"`)
	notName  = regexp.MustCompile(`[^a-z0-9]+`)
)

// senderName makes a from-name or from attribute a sender name (S6).
func senderName(s string) string {
	n := strings.Trim(notName.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		n = "x-" + n
	}
	return strings.TrimRight(clipBytes(n, 32), "-")
}

type tLine struct {
	Type        string `json:"type"`
	UUID        string `json:"uuid"`
	Timestamp   string `json:"timestamp"`
	IsSidechain bool   `json:"isSidechain"`
	Message     struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   map[string]any  `json:"usage"`
	} `json:"message"`
}

// texts is a message's text parts, and whether it has any (a turn of
// only tool results has none).
func texts(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return "", false
	}
	var out []string
	for _, p := range parts {
		if p.Type == "text" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n"), len(out) > 0
}

func usageSum(u map[string]any) int64 {
	var n int64
	for _, k := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if f, ok := u[k].(float64); ok && f > 0 {
			n += int64(f)
		}
	}
	return n
}

// ParseTranscript reads a Claude Code transcript (JSONL) and returns each
// <cross-session-message> block of a user turn as one message. Its reply
// is the assistant text up to the next user turn that has text (a turn of
// only tool results goes on); the reply's tokens are counted once per
// assistant message id, on the first message of the turn. A line that is
// not JSON, and a sidechain line, is passed over.
func ParseTranscript(r io.Reader) ([]ShadowMsg, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var out []ShadowMsg
	first := -1 // the first message of the turn whose reply is open
	seen := map[string]bool{}
	var reply []string
	closeTurn := func() {
		if first >= 0 {
			text := strings.Join(reply, "\n")
			for i := first; i < len(out); i++ {
				out[i].Reply = text
			}
		}
		first, reply, seen = -1, nil, map[string]bool{}
	}
	for sc.Scan() {
		var l tLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.IsSidechain {
			continue
		}
		switch l.Type {
		case "user":
			text, hasText := texts(l.Message.Content)
			if !hasText {
				continue
			}
			closeTurn()
			for i, m := range crossPat.FindAllStringSubmatch(text, -1) {
				attrs := map[string]string{}
				for _, a := range attrPat.FindAllStringSubmatch(m[1], -1) {
					attrs[a[1]] = a[2]
				}
				from := attrs["from-name"]
				if from == "" {
					from = attrs["from"]
				}
				if first < 0 {
					first = len(out)
				}
				out = append(out, ShadowMsg{RequestID: fmt.Sprintf("shadow:%s:%d", l.UUID, i), Sender: senderName(from),
					Body: strings.TrimSpace(m[2]), At: l.Timestamp})
			}
		case "assistant":
			if first < 0 {
				continue
			}
			if text, ok := texts(l.Message.Content); ok && strings.TrimSpace(text) != "" {
				reply = append(reply, text)
			}
			if id := l.Message.ID; !seen[id] {
				seen[id] = true
				out[first].ReplyTokens += usageSum(l.Message.Usage)
			}
		}
	}
	closeTurn()
	return out, sc.Err()
}

// ShadowOptions is one shadow run.
type ShadowOptions struct {
	Transcript string
	// Dir is the shadow folder: steward.db and drafts/.
	Dir string
	// Limit takes the first Limit messages and runs at most Limit events;
	// 0 is no limit.
	Limit int
	// Since, when set (RFC 3339), takes only the messages at or after it:
	// a live shadow never replays what came before it started.
	Since string
	// Dry builds each turn and makes no call.
	Dry    bool
	Model  Model
	Memory Memory
	Caps   Caps
	// ViewBytes is the frozen view's budget for this run; 0 is
	// DefaultViewBytes (S20c).
	ViewBytes int
	Rules     string
	RecallK   int
	ModelName string
	Out       io.Writer
	// MaxEventTokens marks a draft over budget as a live call would be
	// (S17a); 0 is no check.
	MaxEventTokens int64
	// Prices price the run's calls from their usage; MaxDollars, when
	// above 0, stops the run before the next event once they pass it.
	Prices     Prices
	MaxDollars float64
}

// ShadowReport counts what a shadow run did, and what its calls cost.
type ShadowReport struct {
	Stored, Duplicates, Skipped, Ran int
	// Dollars is this run's calls priced from their usage; Calls counts
	// them and Unpriced those that reported no usage.
	Dollars         float64
	Calls, Unpriced int
	// Stopped says the run stopped at MaxDollars.
	Stopped bool
	// Before counts the messages left out by Since.
	Before int
}

const shadowSchema = `CREATE TABLE IF NOT EXISTS shadow_ref (
  event_id INTEGER PRIMARY KEY,
  reply TEXT NOT NULL,
  reply_tokens INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS shadow_at (
  event_id INTEGER PRIMARY KEY,
  at TEXT NOT NULL
)`

// Shadow feeds the old steward's received messages into a shadow store
// and, unless Dry, drafts replies with one call each. It never delivers
// (its outbox has no coppice) and never writes to Pando (L13). Each
// draft reads the memory cut off at its message's own time (Bounded), so
// it never reads the old steward's answer; its ledger and notes come
// only from earlier shadow events, run in order.
func Shadow(ctx context.Context, o ShadowOptions) (ShadowReport, error) {
	var rep ShadowReport
	var bounded Bounded
	if o.Memory != nil {
		b, ok := o.Memory.(Bounded)
		if !ok {
			return rep, errors.New("the shadow run needs a memory it can cut off at each message's time")
		}
		bounded = b
	}
	f, err := os.Open(o.Transcript)
	if err != nil {
		return rep, err
	}
	msgs, err := ParseTranscript(f)
	f.Close()
	if err != nil {
		return rep, err
	}
	if o.Since != "" {
		since, err := time.Parse(time.RFC3339, o.Since)
		if err != nil {
			return rep, fmt.Errorf("--since %q is not an RFC 3339 time", o.Since)
		}
		kept := msgs[:0]
		for _, m := range msgs {
			if at, err := time.Parse(time.RFC3339, m.At); err == nil && at.Before(since) {
				rep.Before++
				continue
			}
			kept = append(kept, m)
		}
		msgs = kept
	}
	if o.Limit > 0 && len(msgs) > o.Limit {
		msgs = msgs[:o.Limit]
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return rep, err
	}
	s, err := OpenStore(filepath.Join(o.Dir, "steward.db"))
	if err != nil {
		return rep, err
	}
	defer s.Close()
	s.MaxBody = MaxBody(o.Caps)
	if _, err := s.db.Exec(shadowSchema); err != nil {
		return rep, err
	}
	// Each event is dated at its message, so the turn's "at:" line is the
	// message's time and not the run's clock.
	clock := s.Now
	for _, m := range msgs {
		s.Now = clock
		if t, err := time.Parse(time.RFC3339Nano, m.At); err == nil {
			s.Now = func() time.Time { return t }
		}
		id, dup, err := s.Send(SourceLead, m.Sender, m.RequestID, m.Body)
		switch {
		case errors.Is(err, ErrTooLong):
			rep.Skipped++
			fmt.Fprintf(o.Out, "skipped %s from %s: %d bytes, over the event cap (a lead would send a file)\n",
				m.RequestID, m.Sender, len(m.Body))
			continue
		case err != nil:
			return rep, fmt.Errorf("%s: %w", m.RequestID, err)
		case dup:
			rep.Duplicates++
		default:
			rep.Stored++
		}
		if _, err := s.db.Exec(`INSERT INTO shadow_ref (event_id, reply, reply_tokens) VALUES (?, ?, ?)
			ON CONFLICT(event_id) DO NOTHING`, id, m.Reply, m.ReplyTokens); err != nil {
			return rep, err
		}
		if _, err := s.db.Exec(`INSERT INTO shadow_at (event_id, at) VALUES (?, ?)
			ON CONFLICT(event_id) DO NOTHING`, id, m.At); err != nil {
			return rep, err
		}
	}
	s.Now = clock
	unlock, err := Lock(o.Dir)
	if err != nil {
		return rep, err
	}
	defer unlock()
	// No Memory: the runner adds no summary line. MemoryFor is the memory
	// as of the event's message, read only.
	r := &Runner{Store: s, Model: o.Model, Deliver: &Outbox{Dir: filepath.Join(o.Dir, "drafts")},
		Caps: o.Caps, ViewBytes: o.ViewBytes, Rules: o.Rules, RecallK: o.RecallK, ModelName: o.ModelName,
		MaxEventTokens: o.MaxEventTokens}
	if bounded != nil {
		r.MemoryFor = func(ev Event) (Memory, error) {
			var at string
			if err := s.db.QueryRow(`SELECT at FROM shadow_at WHERE event_id = ?`, ev.ID).Scan(&at); err != nil {
				return nil, fmt.Errorf("event %d has no message time: %w", ev.ID, err)
			}
			t, err := time.Parse(time.RFC3339Nano, at)
			if err != nil {
				return nil, fmt.Errorf("event %d: the message time %q does not read: %w", ev.ID, at, err)
			}
			return readOnly{bounded.AsOf(t)}, nil
		}
	}
	sessionTokens := func(id int64) int64 {
		var n int64
		_ = s.db.QueryRow(`SELECT reply_tokens FROM shadow_ref WHERE event_id = ?`, id).Scan(&n)
		return n
	}
	if o.Dry {
		evs, err := s.Events(false)
		if err != nil {
			return rep, err
		}
		for i, ev := range evs {
			if o.Limit > 0 && i >= o.Limit {
				break
			}
			turn, err := r.Build(ev)
			if err != nil {
				fmt.Fprintf(o.Out, "event %d from %s: no turn: %v\n", ev.ID, ev.Sender, err)
				continue
			}
			// The freeze is kept as a run would keep it, so the next
			// turn's system prompt is the one its call would get.
			if err := r.keep(ev, turn); err != nil {
				return rep, err
			}
			frozen := "kept"
			if turn.Refroze != "" {
				frozen = "frozen again (" + turn.Refroze + ")"
			}
			// Bytes only: the steward's turns run near 1.5 bytes a token
			// (18 Nov), far from the usual 4, so a live call measures them.
			fmt.Fprintf(o.Out, "event %d from %s: system %d bytes (%s), user turn %d bytes, %d held ids; session %d tokens\n",
				ev.ID, ev.Sender, len(turn.Shared), frozen, len(turn.User()), len(turn.Held), sessionTokens(ev.ID))
		}
		return rep, nil
	}
	var cost ShapeCost
	// dearest is the dearest event so far: the guard's estimate of the next
	// one, so the cap is never passed by a whole event (like shape's).
	dearest := 0.0
	for o.Limit == 0 || rep.Ran < o.Limit {
		if o.MaxDollars > 0 && cost.Dollars+dearest > o.MaxDollars {
			rep.Stopped = true
			fmt.Fprintf(o.Out, "stopped before the next event: $%.4f spent, and the next could pass --max-dollars $%.4f "+
				"(the dearest event so far cost $%.4f)\n", cost.Dollars, o.MaxDollars, dearest)
			break
		}
		out, err := r.RunOnce(ctx)
		if err != nil {
			return rep, err
		}
		if out.Event == nil {
			break
		}
		rep.Ran++
		calls, _ := s.Calls(out.Event.ID)
		var tokens int64
		before := cost.Dollars
		for _, c := range calls {
			if c.Tokens != nil {
				tokens += *c.Tokens
			}
			cost.add(c.Usage, o.Prices)
		}
		dearest = max(dearest, cost.Dollars-before)
		replies, _ := s.Replies(out.Event.ID)
		fmt.Fprintf(o.Out, "event %d from %s: %s, %d calls, %d tokens, %d drafts; session %d tokens\n",
			out.Event.ID, out.Event.Sender, out.Status, len(calls), tokens, len(replies), sessionTokens(out.Event.ID))
	}
	rep.Dollars, rep.Calls, rep.Unpriced = cost.Dollars, cost.Calls, cost.Unknown
	fmt.Fprintf(o.Out, "cost: $%.4f, %d calls, %d not priced\n", cost.Dollars, cost.Calls, cost.Unknown)
	return rep, nil
}
