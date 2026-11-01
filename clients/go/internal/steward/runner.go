package steward

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Call is one model call: the turn's shared part as its system text and
// the rest as its prompt (S13a).
type Call struct {
	EventID int64
	Attempt int
	System  string
	Prompt  string
}

// Answer is a call's answer text, and its usage when the call reports
// it (S17b).
type Answer struct {
	Text  string
	Usage *Usage
	Model string
}

// Model makes one call. Live runs use AgenticModel or HarnessModel through the
// configured HarnessAdapter and warden_mode; tests use a fake.
type Model interface {
	Call(ctx context.Context, c Call) (Answer, error)
}

// Deliverer sends reply n of an event and says how it went (S26). It
// never fails: a reply it cannot send stays in the outbox, and how says so.
type Deliverer interface {
	Deliver(eventID int64, n int, to, text string) (how string)
}

// Runner runs the inbox: one event, one fresh call (S13-S17).
type Runner struct {
	Store   *Store
	Model   Model
	Deliver Deliverer
	Memory  Memory // nil: no Pando
	// MemoryFor, when set, is the memory one event's turn reads, in place
	// of Memory (the shadow run cuts it off at the event's time). It never
	// takes a summary line: that goes to Memory alone.
	MemoryFor func(Event) (Memory, error)
	// NoteOpen is the command the call runs to open a memory file, NAME
	// left to fill (S35); "" is none, as in the shadow, whose draft has no
	// tools.
	NoteOpen string
	// ViewBytes is the frozen view's budget (config view_bytes); 0 is
	// DefaultViewBytes (S20c).
	ViewBytes int
	// NoRecall leaves recall out of the turn: the shape run reads the
	// view only (S36).
	NoRecall bool
	// Lookup says the call has Pando's zoom and date, so the turn says how
	// to open a view line.
	Lookup bool
	// Plain asks each call for a short plain answer, scored as text (the
	// shape run): one call an event, no write-back block, so no ledger,
	// notes or replies, no retry, no summary line and no failure notice.
	Plain     bool
	Caps      Caps
	Rules     string
	RecallK   int
	ModelName string
	// MaxEventTokens is the most tokens an event's calls may report
	// before the event is marked over budget; 0 is no check (S17a).
	MaxEventTokens int64
	// Known is every name a reply may go to besides the event's sender
	// and the owner: the leads with a pane (L16).
	Known []string
	// Log gets one line per event; nil is none.
	Log io.Writer
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Outcome is what RunOnce did. Event is nil when the inbox was empty.
type Outcome struct {
	Event  *Event
	Status string
	Reason string
	// Answer is a plain call's answer (Plain).
	Answer string
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) logf(format string, a ...any) {
	if r.Log != nil {
		fmt.Fprintf(r.Log, format+"\n", a...)
	}
}

// Build is the turn for ev from the store and the memory.
func (r *Runner) Build(ev Event) (Turn, error) {
	threads, err := r.Store.Threads(true)
	if err != nil {
		return Turn{}, err
	}
	notes, err := r.Store.Notes()
	if err != nil {
		return Turn{}, err
	}
	mem := r.Memory
	if r.MemoryFor != nil {
		if mem, err = r.MemoryFor(ev); err != nil {
			return Turn{}, err
		}
	}
	fr, err := r.Store.Frozen()
	if err != nil {
		return Turn{}, err
	}
	return buildTurn(turnIn{ev: ev, rules: r.Rules, noteOpen: r.NoteOpen, threads: threads, notes: notes, mem: mem,
		k: r.RecallK, caps: r.Caps, viewBytes: r.ViewBytes, frozen: fr, noRecall: r.NoRecall, lookup: r.Lookup,
		plain: r.Plain, known: r.Known})
}

// keep stores the turn's freeze when the turn made one (S20c).
func (r *Runner) keep(ev Event, turn Turn) error {
	if turn.Refroze == "" {
		return nil
	}
	return r.Store.saveFreeze(ev.ID, turn.Refroze, turn.Frozen)
}

// RunOnce runs at most one event. First it takes back the events a dead
// runner left running and finishes the applied ones (S8). The caller holds
// the runner lock.
func (r *Runner) RunOnce(ctx context.Context) (Outcome, error) {
	if _, err := r.Store.Reclaim(); err != nil {
		return Outcome{}, err
	}
	if err := r.finishApplied(ctx); err != nil {
		return Outcome{}, err
	}
	ev, err := r.Store.Claim()
	if err != nil || ev == nil {
		return Outcome{}, err
	}
	return r.run(ctx, *ev)
}

func (r *Runner) run(ctx context.Context, ev Event) (Outcome, error) {
	turn, err := r.Build(ev)
	if err != nil {
		return r.fail(ev, "the turn could not be built: "+err.Error())
	}
	if err := r.keep(ev, turn); err != nil {
		return Outcome{}, err
	}
	if r.Plain {
		return r.runPlain(ctx, ev, turn)
	}
	reason, retryNote := "", ""
	var used int64
	defer func() {
		if r.MaxEventTokens > 0 && used > r.MaxEventTokens {
			if err := r.Store.overBudgetNotice(ev, used, r.MaxEventTokens); err != nil {
				r.logf("event %d: the over-budget notice was not queued: %v", ev.ID, err)
			}
		}
	}()
	for ev.Attempts < 2 {
		n, err := r.Store.bumpAttempt(ev.ID)
		if err != nil {
			return Outcome{}, err
		}
		ev.Attempts = n
		prompt := turn.Text
		if retryNote != "" {
			prompt = turn.WithRetry(retryNote)
		}
		start := r.now()
		ans, cerr := r.Model.Call(ctx, Call{EventID: ev.ID, Attempt: n, System: turn.Shared,
			Prompt: strings.TrimPrefix(prompt, turn.Shared)})
		row := CallRow{EventID: ev.ID, Attempt: n, Model: r.ModelName, StartedAt: start.UTC().Format(time.RFC3339Nano),
			DurationMs: r.now().Sub(start).Milliseconds(), TurnBytes: len(prompt), AnswerBytes: len(ans.Text),
			Usage: ans.Usage, Outcome: OutcomeOK}
		if ans.Usage != nil {
			n := counted(*ans.Usage, len(turn.Shared))
			row.Tokens = &n
		}
		if ans.Model != "" {
			row.Model = ans.Model
		}
		var wb *Writeback
		if cerr != nil {
			reason, retryNote = "the call failed: "+clipBytes(cerr.Error(), 1000), ""
			row.Outcome, row.Reason = OutcomeCallFailed, reason
		} else if wb, reason = ParseWriteback(ans.Text, r.Store.threadExists); reason == "" {
			reason = r.addressees(wb, ev.Sender)
		}
		if cerr == nil && reason != "" {
			wb, retryNote = nil, reason
			row.Outcome, row.Reason = OutcomeInvalid, reason
		}
		if row.Tokens != nil {
			used += *row.Tokens
		}
		if r.MaxEventTokens > 0 && used > r.MaxEventTokens {
			over := fmt.Sprintf("the event used %d tokens, over the event budget of %d", used, r.MaxEventTokens)
			if row.Outcome == OutcomeOK {
				row.Outcome, row.Reason = OutcomeOverBudget, over
			} else {
				row.Reason += "; " + over
			}
		}
		if err := r.Store.logCall(row); err != nil {
			return Outcome{}, err
		}
		if wb == nil {
			continue
		}
		if err := r.Store.apply(ev.ID, wb); err != nil {
			return Outcome{}, err
		}
		return r.finishEvent(ctx, ev.ID)
	}
	if reason == "" {
		reason = "no calls were left"
	}
	return r.fail(ev, reason)
}

// maxPlainAnswer is the most of a plain answer that is kept.
const maxPlainAnswer = 16 << 10

// runPlain makes the one call of a plain event and keeps its answer as
// text (Plain). A failed call fails the event with no notice: a notice
// would be the next event of the run's store.
func (r *Runner) runPlain(ctx context.Context, ev Event, turn Turn) (Outcome, error) {
	n, err := r.Store.bumpAttempt(ev.ID)
	if err != nil {
		return Outcome{}, err
	}
	start := r.now()
	ans, cerr := r.Model.Call(ctx, Call{EventID: ev.ID, Attempt: n, System: turn.Shared, Prompt: turn.User()})
	row := CallRow{EventID: ev.ID, Attempt: n, Model: r.ModelName, StartedAt: start.UTC().Format(time.RFC3339Nano),
		DurationMs: r.now().Sub(start).Milliseconds(), TurnBytes: len(turn.Text), AnswerBytes: len(ans.Text),
		Usage: ans.Usage, Outcome: OutcomeOK}
	if ans.Usage != nil {
		t := counted(*ans.Usage, len(turn.Shared))
		row.Tokens = &t
		if r.MaxEventTokens > 0 && t > r.MaxEventTokens {
			row.Outcome = OutcomeOverBudget
			row.Reason = fmt.Sprintf("the event used %d tokens, over the event budget of %d", t, r.MaxEventTokens)
		}
	}
	if ans.Model != "" {
		row.Model = ans.Model
	}
	reason := ""
	if cerr != nil {
		reason = "the call failed: " + clipBytes(cerr.Error(), 1000)
		row.Outcome, row.Reason = OutcomeCallFailed, reason
	}
	if err := r.Store.logCall(row); err != nil {
		return Outcome{}, err
	}
	if cerr != nil {
		if err := r.Store.endPlain(ev.ID, StatusFailed, "", reason); err != nil {
			return Outcome{}, err
		}
		r.logf("event %d from %s: failed: %s", ev.ID, ev.Sender, reason)
		got, err := r.Store.Event(ev.ID)
		return Outcome{Event: &got, Status: StatusFailed, Reason: reason}, err
	}
	text := clipBytes(strings.TrimSpace(ans.Text), maxPlainAnswer)
	if err := r.Store.endPlain(ev.ID, StatusDone, text, ""); err != nil {
		return Outcome{}, err
	}
	got, err := r.Store.Event(ev.ID)
	if err != nil {
		return Outcome{}, err
	}
	r.logf("event %d from %s: answered", ev.ID, ev.Sender)
	return Outcome{Event: &got, Status: StatusDone, Answer: text}, nil
}

// counted is the tokens of u the event budget counts (S17a): uncached
// input, cache writes and output, less the system prompt's own cache
// write, up to a token for each of its system bytes (a token is at least a
// byte). The frozen view is written to the cache on each freeze and each
// cache expiry; its size is view_bytes, a config choice, not the event's.
func counted(u Usage, systemBytes int) int64 {
	return u.Counted() - min(u.CacheWrite, int64(systemBytes))
}

func (r *Runner) fail(ev Event, reason string) (Outcome, error) {
	if err := r.Store.failEvent(ev, reason); err != nil {
		return Outcome{}, err
	}
	got, err := r.Store.Event(ev.ID)
	if err != nil {
		return Outcome{}, err
	}
	r.logf("event %d from %s: failed: %s", ev.ID, ev.Sender, reason)
	return Outcome{Event: &got, Status: StatusFailed, Reason: reason}, nil
}

// finishApplied finishes every applied event: a runner died between the
// block and done (S8, S16).
func (r *Runner) finishApplied(ctx context.Context) error {
	evs, err := r.Store.events(`SELECT ` + eventCols + ` FROM events WHERE status = 'applied' ORDER BY id`)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		if _, err := r.finishEvent(ctx, ev.ID); err != nil {
			return err
		}
	}
	return nil
}

// finishEvent sends the replies not sent yet, adds the summary line to
// Pando and marks the event done (S16).
func (r *Runner) finishEvent(ctx context.Context, id int64) (Outcome, error) {
	ev, err := r.Store.Event(id)
	if err != nil {
		return Outcome{}, err
	}
	replies, err := r.Store.Replies(id)
	if err != nil {
		return Outcome{}, err
	}
	for _, rep := range replies {
		if rep.SentAt != "" {
			continue
		}
		how := r.Deliver.Deliver(id, rep.Idx, rep.To, rep.Text)
		if err := r.Store.markSent(id, rep.Idx, how); err != nil {
			return Outcome{}, err
		}
	}
	var wb Writeback
	if err := json.Unmarshal([]byte(ev.Writeback), &wb); err != nil {
		return Outcome{}, fmt.Errorf("event %d: the stored block does not read: %w", id, err)
	}
	note := ""
	if r.Memory != nil {
		if err := r.Memory.Add("steward:"+ev.RequestID, wb.Summary); err != nil {
			note = "the summary did not reach Pando: " + clipBytes(err.Error(), 500)
			if _, e := r.Store.db.Exec(`UPDATE events SET reason = ? WHERE id = ?`, note, id); e != nil {
				return Outcome{}, e
			}
		}
	}
	if err := r.Store.finish(id); err != nil {
		return Outcome{}, err
	}
	got, err := r.Store.Event(id)
	if err != nil {
		return Outcome{}, err
	}
	r.logf("event %d from %s: done, %d replies: %s", id, ev.Sender, len(replies), wb.Summary)
	return Outcome{Event: &got, Status: StatusDone, Reason: note}, nil
}

// Serve runs events as they come, looking every poll, until ctx ends. An
// event in hand is run to its end first (S31).
func (r *Runner) Serve(ctx context.Context, poll time.Duration) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		out, err := r.RunOnce(context.WithoutCancel(ctx))
		if err != nil {
			return err
		}
		if out.Event != nil {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(poll):
		}
	}
}

// ErrRunnerBusy is a second runner on one state folder (S7, L3).
var ErrRunnerBusy = errors.New("another steward runner holds this state folder")

// Lock takes the runner lock of a state folder; the returned func lets go.
func Lock(stateDir string) (func(), error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(stateDir, "runner.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrRunnerBusy
		}
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// addressees is L16: every reply goes to the event's sender, the owner, or
// a known pane. It returns why not, or "".
func (r *Runner) addressees(wb *Writeback, sender string) string {
	ok := map[string]bool{sender: true, Owner: true}
	for _, k := range r.Known {
		ok[k] = true
	}
	var out []string
	for i, rep := range wb.Replies {
		if !ok[rep.To] {
			out = append(out, fmt.Sprintf("$.replies[%d].to: %q is not the sender (%s), the owner, or a known pane", i, rep.To, sender))
		}
	}
	return strings.Join(out, "; ")
}
