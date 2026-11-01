package allotment

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// The call record (ADR-0036, point 1). A door writes one JSON line for
// each model call it passes to its model server: who called, which
// model, the prompt's template, the body as sent, the answer as the
// caller got it (a stream joined), the stop reason, the seconds, the
// tokens and the status. It never writes a key: no header is recorded,
// the query is left out, and every secret the call carried in a header
// or the query is cut from the line before it is written.
//
// The lines go to <data home>/calls/<yyyy-mm>.jsonl, by the month of the
// call in UTC. The folder is 0700 and each file 0600: the record holds
// chat text. A door never waits on the record. A line that cannot be
// queued or written is dropped and counted.

// CallRecord is one line of the call record.
type CallRecord struct {
	// Time is when the call reached the door, RFC 3339 in UTC.
	Time string `json:"time"`
	// Door is "local" for the door in front of this machine's model
	// server, or the name of a record door.
	Door string `json:"door"`
	// Caller is the name in X-Allotment-Holder, or "door".
	Caller string `json:"caller"`
	// Peer is the command name of the calling process, when the door
	// could find it.
	Peer  string `json:"peer,omitempty"`
	Route string `json:"route"`
	Model string `json:"model"`
	// Template is TemplateHash of the request.
	Template string `json:"template"`
	// Request is the body as sent, or a JSON string of its first
	// RecordBodyCap bytes and a marker when it is larger.
	Request   json.RawMessage `json:"request"`
	Output    string          `json:"output"`
	ToolCalls []ToolCall      `json:"tool_calls,omitempty"`
	Stop      string          `json:"stop,omitempty"`
	Seconds   float64         `json:"seconds"`
	TokensIn  *int            `json:"tokens_in,omitempty"`
	TokensOut *int            `json:"tokens_out,omitempty"`
	// CacheReadTokens and CacheWriteTokens are the prompt cache's reads
	// and writes, on the Messages wire. Its tokens_in leaves both out.
	CacheReadTokens  *int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int `json:"cache_write_tokens,omitempty"`
	Status           int  `json:"status"`
	// Error is the body of an answer with a status of 400 or above, up
	// to 4 KiB.
	Error string `json:"error,omitempty"`
	// Truncated names the fields cut at the cap: "request", "output".
	Truncated []string `json:"truncated,omitempty"`
	// Applied is the group of the improver's rule that sent the call to
	// a smaller model, or "". Model is then the model that answered and
	// AskedModel the model the caller asked for. On a shadow (caller
	// "improver") it is the rule the shadow checks, and Model is the
	// original model.
	Applied    string `json:"applied,omitempty"`
	AskedModel string `json:"asked_model,omitempty"`
	// Shadow is a shadow's verdict: "pass", "miss", or "none: why".
	Shadow string `json:"shadow,omitempty"`
	// Demoted is the reason a shadow or a fallback turned its rule off,
	// or "".
	Demoted string `json:"demoted,omitempty"`
	// Fallback is why an applied call went to the original model after
	// all: the small model could not be reached, did not answer in time,
	// or answered 5xx. Model is then the original model.
	Fallback string `json:"fallback,omitempty"`
}

// ToolCall is one tool call of an answer, its arguments as one string.
type ToolCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// RecordBodyCap is the most bytes of a request, and of an output, that a
// record keeps. 256 KiB holds about 64,000 tokens of text, more than the
// context of the local models here; what passes it is in practice a
// picture as base64, which the improver has no use for. Two capped fields
// keep a line under about 600 KiB.
const RecordBodyCap = 256 << 10

// errorCap is the most bytes of an error answer a record keeps.
const errorCap = 4 << 10

// recordQueue is how many records may wait for the writer. A call that
// finds the queue full drops its record rather than wait.
const recordQueue = 256

// CallsFile is the month file of the record in dir for a call at t.
func CallsFile(dir string, t time.Time) string {
	return filepath.Join(dir, t.UTC().Format("2006-01")+".jsonl")
}

// capText cuts s to RecordBodyCap bytes on a rune boundary and marks the
// cut. It reports whether it cut.
func capText(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("…[truncated: %d of %d bytes]", cut, len(s)), true
}

// RecorderCounts is what a recorder has done since it started.
type RecorderCounts struct {
	Recorded  int64  `json:"recorded"`
	Dropped   int64  `json:"dropped"`
	LastError string `json:"last_error,omitempty"`
}

type queued struct {
	rec     CallRecord
	secrets []string
}

// Recorder appends call records to the month files of one folder, from a
// queue, so that no call waits on the disk. Make one with NewRecorder.
type Recorder struct {
	dir  string
	log  func(string)
	q    chan queued
	done chan struct{}
	// mu guards closed: Add after Close drops the record.
	mu       sync.RWMutex
	closed   bool
	pending  sync.WaitGroup
	recorded atomic.Int64
	dropped  atomic.Int64
	lastErr  atomic.Value
	// write appends one line to the month file for t.
	write func(line []byte, t time.Time) error
}

// NewRecorder starts a recorder that writes to dir. log gets a line at
// the first record dropped and at every hundredth after it.
func NewRecorder(dir string, log func(string)) *Recorder {
	r := newRecorder(dir, log, recordQueue)
	r.start()
	return r
}

func newRecorder(dir string, log func(string), size int) *Recorder {
	if log == nil {
		log = func(string) {}
	}
	r := &Recorder{dir: dir, log: log, q: make(chan queued, size), done: make(chan struct{})}
	r.write = r.appendLine
	return r
}

func (r *Recorder) start() { go r.run() }

// Add queues a record. secrets are the values the call carried in its
// headers or query that could be keys; each is cut from the line. Add
// never waits.
func (r *Recorder) Add(rec CallRecord, secrets []string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		r.drop(fmt.Errorf("the recorder is closed"))
		return
	}
	select {
	case r.q <- queued{rec, secrets}:
	default:
		r.drop(fmt.Errorf("the record queue is full"))
	}
}

// addWithPeer adds the record once the name of the calling process is
// known, or after 2 s without it. The call does not wait for either.
func (r *Recorder) addWithPeer(rec CallRecord, secrets []string, peer <-chan string) {
	r.pending.Add(1)
	go func() {
		defer r.pending.Done()
		select {
		case rec.Peer = <-peer:
		case <-time.After(2 * time.Second):
		}
		r.Add(rec, secrets)
	}()
}

// Close writes what is queued and stops the writer. A nil recorder has
// nothing to close.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.pending.Wait()
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.q)
	}
	r.mu.Unlock()
	<-r.done
}

// Counts reports the records written and dropped.
func (r *Recorder) Counts() RecorderCounts {
	c := RecorderCounts{Recorded: r.recorded.Load(), Dropped: r.dropped.Load()}
	if e, ok := r.lastErr.Load().(string); ok {
		c.LastError = e
	}
	return c
}

func (r *Recorder) drop(err error) {
	r.lastErr.Store(err.Error())
	if n := r.dropped.Add(1); n == 1 || n%100 == 0 {
		r.log(fmt.Sprintf("door: %d call record(s) dropped: %v", n, err))
	}
}

func (r *Recorder) run() {
	defer close(r.done)
	for x := range r.q {
		line, err := json.Marshal(x.rec)
		if err != nil {
			r.drop(err)
			continue
		}
		text := scrub(string(line), x.secrets)
		t, perr := time.Parse(time.RFC3339Nano, x.rec.Time)
		if perr != nil {
			t = time.Now()
		}
		if err := r.write([]byte(text+"\n"), t); err != nil {
			r.drop(err)
			continue
		}
		r.recorded.Add(1)
	}
}

// scrub cuts every secret from a line. A secret shorter than 8 bytes is
// not a key and would cut ordinary words.
func scrub(line string, secrets []string) string {
	for _, s := range secrets {
		if len(s) >= 8 {
			line = strings.ReplaceAll(line, s, "[redacted]")
		}
	}
	return line
}

// appendLine appends one line to its month file in a single write: two
// doors that append to the same file do not mix their lines.
func (r *Recorder) appendLine(line []byte, t time.Time) error {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(CallsFile(r.dir, t), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// RetireCallFiles moves the month files of dir older than the newest
// keep months (this month counts as one) into dir/aside-<yyyy-mm-dd>.
// It never deletes. It answers the files it moved.
func RetireCallFiles(dir string, keep int, now time.Time) ([]string, error) {
	if keep < 1 {
		return nil, fmt.Errorf("keep at least one month, not %d", keep)
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(names) == 0 {
		return nil, err
	}
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -(keep - 1), 0)
	aside := filepath.Join(dir, "aside-"+now.Format("2006-01-02"))
	var moved []string
	for _, n := range names {
		month, err := time.Parse("2006-01", strings.TrimSuffix(filepath.Base(n), ".jsonl"))
		if err != nil || !month.Before(first) {
			continue
		}
		if err := os.MkdirAll(aside, 0o700); err != nil {
			return moved, err
		}
		to := filepath.Join(aside, filepath.Base(n))
		if _, err := os.Lstat(to); err == nil {
			return moved, fmt.Errorf("%s is there already", to)
		}
		if err := os.Rename(n, to); err != nil {
			return moved, err
		}
		moved = append(moved, filepath.Base(n))
	}
	return moved, nil
}
