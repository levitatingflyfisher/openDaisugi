package allotment

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The token meter (ADR-0033). Claude Code records each reply's model and
// token use in its transcripts, and a limit hit as a reply that says so.
// The meter keeps those numbers and nothing else: the parser has no
// field for text, so no text of any conversation leaves it.

// TokenUse is one reply's token use.
type TokenUse struct {
	ID         string
	Model      string
	At         time.Time
	Input      int64
	CacheWrite int64
	CacheRead  int64
	Output     int64
}

// TokenSum is the use of a model in a window.
type TokenSum struct {
	Input, CacheWrite, CacheRead, Output int64
	Replies                              int
}

// TokenHit is a limit message: the time and the word the message gives
// for the limit, such as "fable".
type TokenHit struct {
	At    time.Time
	Limit string
}

var hitRule = regexp.MustCompile(`^You've reached your (\S+) limit`)

// ParseTranscriptLine reads one line of a transcript. ok says it was a
// reply with usage or a limit hit. For a hit, u.Model is the limit's word
// in lower case and the counts are zero.
func ParseTranscriptLine(line []byte) (u TokenUse, hit, ok bool) {
	var e struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   *struct {
			ID      string          `json:"id"`
			Model   string          `json:"model"`
			Content json.RawMessage `json:"content"`
			Usage   *struct {
				Input      int64 `json:"input_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
				CacheRead  int64 `json:"cache_read_input_tokens"`
				Output     int64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Message == nil {
		return TokenUse{}, false, false
	}
	at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return TokenUse{}, false, false
	}
	m := e.Message
	if m.Model == "<synthetic>" {
		// A message the client wrote itself. Only a limit hit matters.
		var parts []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(m.Content, &parts) == nil && len(parts) > 0 {
			if g := hitRule.FindStringSubmatch(parts[0].Text); g != nil {
				return TokenUse{At: at.UTC(), Model: strings.ToLower(g[1])}, true, true
			}
		}
		return TokenUse{}, false, false
	}
	if m.Usage == nil || m.Model == "" {
		return TokenUse{}, false, false
	}
	return TokenUse{ID: m.ID, Model: m.Model, At: at.UTC(), Input: m.Usage.Input,
		CacheWrite: m.Usage.CacheWrite, CacheRead: m.Usage.CacheRead, Output: m.Usage.Output}, false, true
}

// TokenMeter holds the uses and hits read so far.
type TokenMeter struct {
	mu      sync.Mutex
	seen    map[string]bool // a reply can be logged on several lines
	uses    []TokenUse
	hits    []TokenHit
	offsets map[string]int64
	skipped int
}

// maxTranscriptLine is the longest line the meter reads. A reply with its
// usage is far shorter; a longer line is a tool result or a pasted file,
// and is skipped whole without being held. A var so a test can lower it.
var maxTranscriptLine = 4 << 20

// Skipped is how many lines were longer than the meter reads.
func (m *TokenMeter) Skipped() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.skipped
}

// NewTokenMeter is an empty meter.
func NewTokenMeter() *TokenMeter {
	return &TokenMeter{seen: map[string]bool{}, offsets: map[string]int64{}}
}

// AddLine adds one transcript line.
func (m *TokenMeter) AddLine(line []byte) {
	u, hit, ok := ParseTranscriptLine(line)
	if !ok {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if hit {
		m.hits = append(m.hits, TokenHit{At: u.At, Limit: u.Model})
		return
	}
	key := u.Model + "\x00" + u.ID
	if u.ID != "" && m.seen[key] {
		return
	}
	m.seen[key] = true
	m.uses = append(m.uses, u)
}

// ReadDir reads the new complete lines of every transcript under dir. A
// line still being written is read on a later call. A file that grew
// shorter is read again from its start.
func (m *TokenMeter) ReadDir(dir string) error { return m.ReadDirSince(dir, time.Time{}) }

// ReadDirSince is ReadDir for the files written since t. The transcripts
// of a busy floor are gigabytes; old files cannot hold new replies.
func (m *TokenMeter) ReadDirSince(dir string, t time.Time) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().Before(t) {
			return nil
		}
		m.mu.Lock()
		off := m.offsets[p]
		m.mu.Unlock()
		if info.Size() < off {
			off = 0
		}
		if info.Size() == off {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return nil
		}
		// One line at a time, never the whole file: a session record can
		// pass 400 MB, and a timer runs this with no memory cap.
		r := bufio.NewReaderSize(f, 64<<10)
		var line []byte
		var size int64 // the bytes of this line so far, kept or not
		long := false
		for {
			chunk, err := r.ReadSlice('\n')
			size += int64(len(chunk))
			if errors.Is(err, bufio.ErrBufferFull) {
				if !long && len(line)+len(chunk) <= maxTranscriptLine {
					line = append(line, chunk...)
				} else {
					long, line = true, nil
				}
				continue
			}
			if err != nil {
				// No newline yet: the line is still being written. It is read
				// again from its start next time.
				break
			}
			off += size
			if !long {
				line = append(line, chunk...)
				if len(line) > maxTranscriptLine {
					long = true
				}
			}
			if long {
				m.mu.Lock()
				m.skipped++
				m.mu.Unlock()
			} else if bytes.Contains(line, []byte(`"usage"`)) || bytes.Contains(line, []byte("reached your")) {
				// A cheap test first: most lines are not replies with usage.
				m.AddLine(bytes.TrimSuffix(line, []byte{'\n'}))
			}
			line, long, size = line[:0], false, 0
		}
		m.mu.Lock()
		m.offsets[p] = off
		m.mu.Unlock()
		return nil
	})
}

// Sum is a model's use from since up to, not including, until.
func (m *TokenMeter) Sum(model string, since, until time.Time) TokenSum {
	m.mu.Lock()
	defer m.mu.Unlock()
	var s TokenSum
	for _, u := range m.uses {
		if u.Model != model || u.At.Before(since) || !u.At.Before(until) {
			continue
		}
		s.Input += u.Input
		s.CacheWrite += u.CacheWrite
		s.CacheRead += u.CacheRead
		s.Output += u.Output
		s.Replies++
	}
	return s
}

// Models is every model seen, sorted.
func (m *TokenMeter) Models() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	set := map[string]bool{}
	for _, u := range m.uses {
		set[u.Model] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// hitGap is how close two limit messages of one limit are to be one hit.
// Every pane that runs into a limit logs its own message, within a minute
// or two of the others.
const hitGap = 10 * time.Minute

// Hits is every limit hit, oldest first. Messages of one limit within
// hitGap of the hit's first message are that one hit.
func (m *TokenMeter) Hits() []TokenHit {
	m.mu.Lock()
	all := append([]TokenHit(nil), m.hits...)
	m.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return all[i].At.Before(all[j].At) })
	var out []TokenHit
	first := map[string]time.Time{}
	for _, h := range all {
		if at, ok := first[h.Limit]; ok && h.At.Sub(at) < hitGap {
			continue
		}
		first[h.Limit] = h.At
		out = append(out, h)
	}
	return out
}

// PaceState is where a model's use stands against its limit's line.
type PaceState string

const (
	PaceUnknown PaceState = "unknown" // no limit known
	PaceBehind  PaceState = "behind"  // less used than the window's share
	PaceOnLine  PaceState = "on_line"
	PaceAhead   PaceState = "ahead" // more used than the window's share
	PaceOut     PaceState = "out"
	// PaceLoseIt: near the end of the window with a quarter of the limit
	// or more unused. It will be lost at the reset.
	PaceLoseIt PaceState = "lose_it"
)

// paceSlack is how far from the line still counts as on it, as a share
// of the limit.
const paceSlack = 0.05

// Pace compares a use with the line: the limit times the share of the
// window that has passed.
func Pace(used, limit float64, start time.Time, length time.Duration, now time.Time) PaceState {
	if limit <= 0 || length <= 0 {
		return PaceUnknown
	}
	frac := float64(now.Sub(start)) / float64(length)
	frac = min(max(frac, 0), 1)
	share := used / limit
	switch {
	case share >= 1:
		return PaceOut
	case frac >= 0.85 && 1-share > 0.25:
		return PaceLoseIt
	case share > frac+paceSlack:
		return PaceAhead
	case share < frac-paceSlack:
		return PaceBehind
	}
	return PaceOnLine
}
