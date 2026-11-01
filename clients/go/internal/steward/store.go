// Package steward is the pure Pando R2 steward: one fresh model call per
// event, from a fixed small turn, with the results written back after each
// call (seed/SEED.md says why, seed/SPEC.md what, seed/LAWS.md the laws).
package steward

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"daisugi-verify/internal/sqlpath"
)

// Event sources (S3). A send names lead, timer or owner; steward is the
// runner's own notice for the owner.
const (
	SourceLead    = "lead"
	SourceTimer   = "timer"
	SourceOwner   = "owner"
	SourceSteward = "steward"
)

// Event statuses (S3).
const (
	StatusQueued  = "queued"
	StatusRunning = "running"
	StatusApplied = "applied"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// Thread states (S9).
const (
	StateOpen         = "open"
	StateWaitingOwner = "waiting-owner"
	StateWaitingLead  = "waiting-lead"
	StateClosed       = "closed"
)

// Call outcomes (S17).
const (
	OutcomeOK         = "ok"
	OutcomeCallFailed = "call-failed"
	OutcomeInvalid    = "invalid"
	// OutcomeOverBudget is a good call that took the event over its
	// token budget (S17a).
	OutcomeOverBudget = "over-budget"
)

// ErrTooLong refuses a body over the event cap (S6, L7).
var ErrTooLong = errors.New("the message is longer than the steward's event cap; write it to a file and send the file's path")

// namePat is a sender or reply target (S6).
var namePat = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidName says whether s is a sender or reply name.
func ValidName(s string) bool { return namePat.MatchString(s) }

const schema = `
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  request_id TEXT NOT NULL UNIQUE,
  source TEXT NOT NULL,
  sender TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'queued',
  attempts INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  writeback TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_status ON events(status, id);
CREATE TABLE IF NOT EXISTS threads (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  lead TEXT NOT NULL,
  state TEXT NOT NULL,
  next TEXT NOT NULL DEFAULT '',
  refs TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS thread_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  thread_id INTEGER NOT NULL,
  event_id INTEGER NOT NULL,
  op TEXT NOT NULL,
  before TEXT NOT NULL,
  after TEXT NOT NULL,
  at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS notes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id INTEGER NOT NULL,
  text TEXT NOT NULL,
  created_at TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS calls (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id INTEGER NOT NULL,
  attempt INTEGER NOT NULL,
  model TEXT NOT NULL,
  started_at TEXT NOT NULL,
  duration_ms INTEGER NOT NULL,
  turn_bytes INTEGER NOT NULL,
  answer_bytes INTEGER NOT NULL,
  tokens INTEGER,
  outcome TEXT NOT NULL,
  input_tokens INTEGER,
  cache_write_tokens INTEGER,
  cache_read_tokens INTEGER,
  output_tokens INTEGER,
  reason TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS freezes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id INTEGER NOT NULL,
  at TEXT NOT NULL,
  reason TEXT NOT NULL,
  budget INTEGER NOT NULL,
  lines TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS replies (
  event_id INTEGER NOT NULL,
  idx INTEGER NOT NULL,
  to_name TEXT NOT NULL,
  text TEXT NOT NULL,
  how TEXT NOT NULL DEFAULT '',
  sent_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (event_id, idx)
);
`

// Event is one row of the inbox (S3).
type Event struct {
	ID        int64  `json:"id"`
	RequestID string `json:"request_id"`
	Source    string `json:"source"`
	Sender    string `json:"sender"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	Status    string `json:"status"`
	Attempts  int    `json:"attempts"`
	Reason    string `json:"reason"`
	Writeback string `json:"-"`
	UpdatedAt string `json:"updated_at"`
}

// Thread is one row of the ledger (S9).
type Thread struct {
	ID        int64    `json:"-"`
	Title     string   `json:"title"`
	Lead      string   `json:"lead"`
	State     string   `json:"state"`
	Next      string   `json:"next"`
	Refs      []string `json:"refs"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// Name is the thread's name, th-N.
func (t Thread) Name() string { return "th-" + strconv.FormatInt(t.ID, 10) }

// MarshalJSON adds the name.
func (t Thread) MarshalJSON() ([]byte, error) {
	type plain Thread
	return json.Marshal(struct {
		ID string `json:"id"`
		plain
	}{t.Name(), plain(t)})
}

// Note is one memory note (S12).
type Note struct {
	ID        int64
	EventID   int64
	Text      string
	CreatedAt string
	// Source is the memory file an imported note came from (S12a), the
	// name note-open opens; "" for a note a call wrote.
	Source string
}

// Name is the note's name, n-N.
func (n Note) Name() string { return "n-" + strconv.FormatInt(n.ID, 10) }

// LogRow is one ledger change (S10).
type LogRow struct {
	ThreadID, EventID int64
	Op                string
	Before, After     string
	At                string
}

// CallRow is one model call (S17).
type CallRow struct {
	EventID     int64  `json:"event_id"`
	Attempt     int    `json:"attempt"`
	Model       string `json:"model"`
	StartedAt   string `json:"started_at"`
	DurationMs  int64  `json:"duration_ms"`
	TurnBytes   int    `json:"turn_bytes"`
	AnswerBytes int    `json:"answer_bytes"`
	// Tokens is what the event budget counts of the call (S17a).
	Tokens *int64 `json:"tokens"`
	// Usage is the call's four token counts; nil when it reported none.
	Usage   *Usage `json:"usage"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

// ReplyRow is one reply of an applied event (S16, S26).
type ReplyRow struct {
	EventID int64  `json:"event_id"`
	Idx     int    `json:"idx"`
	To      string `json:"to"`
	Text    string `json:"text"`
	How     string `json:"how"`
	SentAt  string `json:"sent_at"`
}

// Store is the steward's state: one SQLite file (S1).
type Store struct {
	db *sql.DB
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// MaxBody caps a sent body; 0 is MaxBody(DefaultCaps()).
	MaxBody int
}

// OpenStore opens (and makes) the store at path.
func OpenStore(path string) (*Store, error) {
	dsn, err := sqlpath.DSN(path, "_busy_timeout=10000&_journal_mode=WAL&_synchronous=FULL&_txlock=immediate&_foreign_keys=1")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("steward store %s: %w", path, err)
	}
	if err := addCallUsage(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("steward store %s: %w", path, err)
	}
	if err := addNoteSource(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("steward store %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// addNoteSource adds the notes' source column (S12a) to a store made
// before it; its notes keep their text, with no source.
func addNoteSource(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('notes') WHERE name = 'source'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec(`ALTER TABLE notes ADD COLUMN source TEXT NOT NULL DEFAULT ''`)
	return err
}

// FreezeRow is one freeze of the view (S20c).
type FreezeRow struct {
	EventID int64  `json:"event_id"`
	At      string `json:"at"`
	Reason  string `json:"reason"`
	Budget  int    `json:"budget"`
	Lines   int    `json:"lines"`
}

// Frozen is the view as last frozen, or nil when none was.
func (s *Store) Frozen() (*Frozen, error) {
	var budget int
	var lines string
	err := s.db.QueryRow(`SELECT budget, lines FROM freezes ORDER BY id DESC LIMIT 1`).Scan(&budget, &lines)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fr := &Frozen{Budget: budget}
	if err := json.Unmarshal([]byte(lines), &fr.Lines); err != nil {
		return nil, fmt.Errorf("the stored freeze does not read: %w", err)
	}
	return fr, nil
}

// saveFreeze stores a freeze made by event eventID's turn.
func (s *Store) saveFreeze(eventID int64, reason string, fr *Frozen) error {
	lines, err := json.Marshal(nonNil(fr.Lines))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO freezes (event_id, at, reason, budget, lines) VALUES (?, ?, ?, ?, ?)`,
		eventID, s.now(), reason, fr.Budget, string(lines))
	return err
}

// Freezes lists every freeze, oldest first.
func (s *Store) Freezes() ([]FreezeRow, error) {
	rows, err := s.db.Query(`SELECT event_id, at, reason, budget, lines FROM freezes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FreezeRow
	for rows.Next() {
		var f FreezeRow
		var lines string
		if err := rows.Scan(&f.EventID, &f.At, &f.Reason, &f.Budget, &lines); err != nil {
			return nil, err
		}
		var l []string
		if err := json.Unmarshal([]byte(lines), &l); err != nil {
			return nil, err
		}
		f.Lines = len(l)
		out = append(out, f)
	}
	return out, rows.Err()
}

// addCallUsage adds the calls' four token columns (S17b) to a store made
// before them; its old rows have none.
func addCallUsage(db *sql.DB) error {
	for _, col := range []string{"input_tokens", "cache_write_tokens", "cache_read_tokens", "output_tokens"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('calls') WHERE name = ?`, col).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE calls ADD COLUMN ` + col + ` INTEGER`); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close closes the store.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) now() string {
	n := time.Now
	if s.Now != nil {
		n = s.Now
	}
	return n().UTC().Format(time.RFC3339Nano)
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "r-" + hex.EncodeToString(b[:])
}

// Send stores one event and returns its id; dup is true when the request
// id was stored already, and id is then the stored event's (S4, S5). It
// returns only after the row is committed.
func (s *Store) Send(source, sender, requestID, body string) (id int64, dup bool, err error) {
	switch source {
	case SourceLead, SourceTimer, SourceOwner, SourceSteward:
	default:
		return 0, false, fmt.Errorf("the source %q is not lead, timer or owner", source)
	}
	if !ValidName(sender) {
		return 0, false, fmt.Errorf("the sender %q is not a name: 1 to 32 of a-z, 0-9 and -, starting with a letter", sender)
	}
	if strings.TrimSpace(body) == "" {
		return 0, false, errors.New("the message is empty")
	}
	limit := s.MaxBody
	if limit == 0 {
		limit = MaxBody(DefaultCaps())
	}
	if len(body) > limit {
		return 0, false, fmt.Errorf("%w (%d bytes, the cap is %d)", ErrTooLong, len(body), limit)
	}
	if requestID == "" {
		requestID = randomID()
	}
	if len(requestID) > 128 || strings.ContainsAny(requestID, "\n\r\t") {
		return 0, false, errors.New("the request id is longer than 128 bytes or holds a line break")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT id FROM events WHERE request_id = ?`, requestID).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	at := s.now()
	res, err := tx.Exec(`INSERT INTO events (request_id, source, sender, body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, requestID, source, sender, body, at, at)
	if err != nil {
		return 0, false, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, false, err
	}
	return id, false, tx.Commit()
}

const eventCols = `id, request_id, source, sender, body, created_at, status, attempts, reason, writeback, updated_at`

func scanEvent(row interface{ Scan(...any) error }) (Event, error) {
	var e Event
	err := row.Scan(&e.ID, &e.RequestID, &e.Source, &e.Sender, &e.Body, &e.CreatedAt, &e.Status, &e.Attempts,
		&e.Reason, &e.Writeback, &e.UpdatedAt)
	return e, err
}

// Event reads one event.
func (s *Store) Event(id int64) (Event, error) {
	return scanEvent(s.db.QueryRow(`SELECT `+eventCols+` FROM events WHERE id = ?`, id))
}

// Events lists the events still to run (queued, running, applied), or
// every event with all, oldest first (S28).
func (s *Store) Events(all bool) ([]Event, error) {
	q := `SELECT ` + eventCols + ` FROM events`
	if !all {
		q += ` WHERE status IN ('queued', 'running', 'applied')`
	}
	return s.events(q + ` ORDER BY id`)
}

func (s *Store) events(q string, args ...any) ([]Event, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Reclaim moves every running event back to the queue: its runner died
// (S8). Only the holder of the runner lock calls it.
func (s *Store) Reclaim() (int, error) {
	res, err := s.db.Exec(`UPDATE events SET status = 'queued', updated_at = ? WHERE status = 'running'`, s.now())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// Claim marks the oldest queued event running and returns it; nil when
// the queue is empty (S7).
func (s *Store) Claim() (*Event, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	e, err := scanEvent(tx.QueryRow(`SELECT ` + eventCols + ` FROM events WHERE status = 'queued' ORDER BY id LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.UpdatedAt = s.now()
	e.Status = StatusRunning
	if _, err := tx.Exec(`UPDATE events SET status = 'running', updated_at = ? WHERE id = ?`, e.UpdatedAt, e.ID); err != nil {
		return nil, err
	}
	return &e, tx.Commit()
}

// bumpAttempt counts one more call for the event before the call is made,
// so a crash never buys a third (S14).
func (s *Store) bumpAttempt(id int64) (int, error) {
	var n int
	err := s.db.QueryRow(`UPDATE events SET attempts = attempts + 1, updated_at = ? WHERE id = ? RETURNING attempts`,
		s.now(), id).Scan(&n)
	return n, err
}

// failEvent marks the event failed, and unless it is a notice itself
// queues one notice for the owner, in one transaction (S15).
func (s *Store) failEvent(ev Event, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := s.now()
	if _, err := tx.Exec(`UPDATE events SET status = 'failed', reason = ?, updated_at = ? WHERE id = ?`,
		reason, at, ev.ID); err != nil {
		return err
	}
	if ev.Source != SourceSteward {
		body := fmt.Sprintf("Event %d from %s (%s) failed twice and was not answered: %s\nTell the owner in one line, and tell %s it was not handled.",
			ev.ID, ev.Sender, ev.Source, clipBytes(reason, 2000), ev.Sender)
		if _, err := tx.Exec(`INSERT INTO events (request_id, source, sender, body, created_at, updated_at)
			VALUES (?, 'steward', 'steward', ?, ?, ?) ON CONFLICT(request_id) DO NOTHING`,
			"failed:"+ev.RequestID, body, at, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// overBudgetNotice queues one notice for the owner that event ev used
// tokens, over its budget; at most one per event, and none for a notice
// (S17a).
func (s *Store) overBudgetNotice(ev Event, tokens, budget int64) error {
	if ev.Source == SourceSteward {
		return nil
	}
	at := s.now()
	body := fmt.Sprintf("Event %d from %s (%s) used %d tokens, over the event budget of %d.\nTell the owner in one line.",
		ev.ID, ev.Sender, ev.Source, tokens, budget)
	_, err := s.db.Exec(`INSERT INTO events (request_id, source, sender, body, created_at, updated_at)
		VALUES (?, 'steward', 'steward', ?, ?, ?) ON CONFLICT(request_id) DO NOTHING`,
		"over-budget:"+ev.RequestID, body, at, at)
	return err
}

// logCall writes one call row (S17).
func (s *Store) logCall(c CallRow) error {
	var in, cw, cr, out any
	if u := c.Usage; u != nil {
		in, cw, cr, out = u.Input, u.CacheWrite, u.CacheRead, u.Output
	}
	_, err := s.db.Exec(`INSERT INTO calls (event_id, attempt, model, started_at, duration_ms, turn_bytes, answer_bytes,
		tokens, outcome, reason, input_tokens, cache_write_tokens, cache_read_tokens, output_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.EventID, c.Attempt, c.Model, c.StartedAt,
		c.DurationMs, c.TurnBytes, c.AnswerBytes, c.Tokens, c.Outcome, c.Reason, in, cw, cr, out)
	return err
}

// Calls lists an event's calls, in order.
func (s *Store) Calls(eventID int64) ([]CallRow, error) {
	return s.calls(`WHERE event_id = ?`, eventID)
}

// calls lists the call rows a where clause picks, in order.
func (s *Store) calls(where string, args ...any) ([]CallRow, error) {
	rows, err := s.db.Query(`SELECT event_id, attempt, model, started_at, duration_ms, turn_bytes, answer_bytes, tokens,
		outcome, reason, input_tokens, cache_write_tokens, cache_read_tokens, output_tokens FROM calls `+where+
		` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallRow
	for rows.Next() {
		var c CallRow
		var tok, in, cw, cr, op sql.NullInt64
		if err := rows.Scan(&c.EventID, &c.Attempt, &c.Model, &c.StartedAt, &c.DurationMs, &c.TurnBytes,
			&c.AnswerBytes, &tok, &c.Outcome, &c.Reason, &in, &cw, &cr, &op); err != nil {
			return nil, err
		}
		if tok.Valid {
			v := tok.Int64
			c.Tokens = &v
		}
		if in.Valid || cw.Valid || cr.Valid || op.Valid {
			c.Usage = &Usage{Input: in.Int64, CacheWrite: cw.Int64, CacheRead: cr.Int64, Output: op.Int64}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

const threadCols = `id, title, lead, state, next, refs, created_at, updated_at`

func scanThread(row interface{ Scan(...any) error }) (Thread, error) {
	var t Thread
	var refs string
	if err := row.Scan(&t.ID, &t.Title, &t.Lead, &t.State, &t.Next, &refs, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(refs), &t.Refs); err != nil {
		return t, fmt.Errorf("thread %d: refs: %w", t.ID, err)
	}
	return t, nil
}

// Threads lists the threads that are not closed, or every thread with
// all, newest first, then by id (S11).
func (s *Store) Threads(all bool) ([]Thread, error) {
	q := `SELECT ` + threadCols + ` FROM threads`
	if !all {
		q += ` WHERE state != 'closed'`
	}
	rows, err := s.db.Query(q + ` ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) threadExists(id int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM threads WHERE id = ?`, id).Scan(&n)
	return n == 1
}

// ThreadLog lists a thread's changes, in order (S10).
func (s *Store) ThreadLog(threadID int64) ([]LogRow, error) {
	rows, err := s.db.Query(`SELECT thread_id, event_id, op, before, after, at FROM thread_log WHERE thread_id = ? ORDER BY id`,
		threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogRow
	for rows.Next() {
		var r LogRow
		if err := rows.Scan(&r.ThreadID, &r.EventID, &r.Op, &r.Before, &r.After, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Notes lists the notes, newest first.
func (s *Store) Notes() ([]Note, error) {
	rows, err := s.db.Query(`SELECT id, event_id, text, created_at, source FROM notes ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Note
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.EventID, &n.Text, &n.CreatedAt, &n.Source); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Replies lists an event's replies, in order.
func (s *Store) Replies(eventID int64) ([]ReplyRow, error) {
	rows, err := s.db.Query(`SELECT event_id, idx, to_name, text, how, sent_at FROM replies WHERE event_id = ? ORDER BY idx`,
		eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReplyRow
	for rows.Next() {
		var r ReplyRow
		if err := rows.Scan(&r.EventID, &r.Idx, &r.To, &r.Text, &r.How, &r.SentAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// apply is the one way the ledger changes (S10, S16, L9): in one
// transaction it stores the block, applies its ledger ops and notes,
// writes its replies unsent, and marks the event applied.
func (s *Store) apply(eventID int64, wb *Writeback) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := s.now()
	for _, op := range wb.Ledger {
		var before Thread
		var id int64
		if op.Op == "open" {
			refs, _ := json.Marshal(nonNil(op.Refs))
			res, err := tx.Exec(`INSERT INTO threads (title, lead, state, next, refs, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, *op.Title, *op.Lead, orDefault(op.State, StateOpen), orDefault(op.Next, ""),
				string(refs), at, at)
			if err != nil {
				return err
			}
			id, _ = res.LastInsertId()
		} else {
			id = op.threadID()
			before, err = scanThread(tx.QueryRow(`SELECT `+threadCols+` FROM threads WHERE id = ?`, id))
			if err != nil {
				return fmt.Errorf("%s: %w", op.ID, err)
			}
			t := before
			if op.Title != nil {
				t.Title = *op.Title
			}
			if op.Lead != nil {
				t.Lead = *op.Lead
			}
			if op.State != nil {
				t.State = *op.State
			}
			if op.Next != nil {
				t.Next = *op.Next
			}
			t.Refs = mergeRefs(t.Refs, op.Refs)
			if op.Op == "close" {
				t.State = StateClosed
			}
			refs, _ := json.Marshal(nonNil(t.Refs))
			if _, err := tx.Exec(`UPDATE threads SET title = ?, lead = ?, state = ?, next = ?, refs = ?, updated_at = ?
				WHERE id = ?`, t.Title, t.Lead, t.State, t.Next, string(refs), at, id); err != nil {
				return err
			}
		}
		after, err := scanThread(tx.QueryRow(`SELECT `+threadCols+` FROM threads WHERE id = ?`, id))
		if err != nil {
			return err
		}
		b, _ := json.Marshal(before)
		if op.Op == "open" {
			b = []byte("null")
		}
		a, _ := json.Marshal(after)
		if _, err := tx.Exec(`INSERT INTO thread_log (thread_id, event_id, op, before, after, at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, eventID, op.Op, string(b), string(a), at); err != nil {
			return err
		}
	}
	for _, n := range wb.Notes {
		if _, err := tx.Exec(`INSERT INTO notes (event_id, text, created_at) VALUES (?, ?, ?)`, eventID, n, at); err != nil {
			return err
		}
	}
	for i, r := range wb.Replies {
		if _, err := tx.Exec(`INSERT INTO replies (event_id, idx, to_name, text) VALUES (?, ?, ?, ?)`,
			eventID, i, r.To, r.Text); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE events SET status = 'applied', writeback = ?, reason = '', updated_at = ? WHERE id = ?`,
		wb.Raw, at, eventID); err != nil {
		return err
	}
	return tx.Commit()
}

// markSent records how a reply went.
func (s *Store) markSent(eventID int64, idx int, how string) error {
	_, err := s.db.Exec(`UPDATE replies SET how = ?, sent_at = ? WHERE event_id = ? AND idx = ?`, how, s.now(), eventID, idx)
	return err
}

// endPlain ends a plain event (Runner.Plain): done with its answer kept
// as {"answer": ...} in place of a block, or failed with a reason. It
// queues no notice and writes no ledger, note or reply.
func (s *Store) endPlain(id int64, status, answer, reason string) error {
	wb := ""
	if status == StatusDone {
		b, err := json.Marshal(map[string]string{"answer": answer})
		if err != nil {
			return err
		}
		wb = string(b)
	}
	_, err := s.db.Exec(`UPDATE events SET status = ?, writeback = ?, reason = ?, updated_at = ? WHERE id = ?`,
		status, wb, reason, s.now(), id)
	return err
}

// finish marks an event done.
func (s *Store) finish(id int64) error {
	_, err := s.db.Exec(`UPDATE events SET status = 'done', updated_at = ? WHERE id = ?`, s.now(), id)
	return err
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func orDefault(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

// mergeRefs adds refs not held yet, in order, keeping the last 20.
func mergeRefs(have, add []string) []string {
	seen := map[string]bool{}
	out := append([]string(nil), have...)
	for _, r := range have {
		seen[r] = true
	}
	for _, r := range add {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	if len(out) > MaxRefs {
		out = out[len(out)-MaxRefs:]
	}
	return out
}

// clipBytes is s cut to at most n bytes on a rune boundary.
func clipBytes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}
