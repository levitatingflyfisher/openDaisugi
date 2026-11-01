package cockpit

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxAuditEntries   = 128
	maxPinnedTasks    = 32
	maxStewardNotes   = 40
	maxNoteRuneLength = 500
)

var allowedSkins = map[string]bool{
	"steward":   true,
	"triage":    true,
	"command":   true,
	"colony":    true,
	"session":   true,
	"factorio":  true,
	"vimdeck":   true,
	// Legacy aliases preserved for existing bookmarks and tests.
	"starcraft": true,
	"minecraft": true,
	"kitchen":   true,
}

// ActionStore owns allowlisted operator controls and a bounded audit ring buffer.
// No action in ActionStore ever executes shell commands or touches arbitrary paths.
type ActionStore struct {
	mu       sync.RWMutex
	pinned   []string
	paused   map[string]bool
	skin     string
	notes    []StewardNote
	audit    []AuditEntry
	auditCap int
	seq      int64
	now      func() time.Time
}

// NewActionStore creates an ActionStore with safe default state.
func NewActionStore() *ActionStore {
	return &ActionStore{
		paused:   make(map[string]bool),
		skin:     "steward",
		auditCap: maxAuditEntries,
		now:      time.Now,
	}
}

// Apply validates and executes an allowlisted operator action and appends an
// audit entry to the ring buffer.
func (s *ActionStore) Apply(req ActionRequest, source string) (AuditEntry, ControlState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var target, detail string
	var err error

	switch action {
	case "pin_task":
		target = sanitizeSingleLine(firstNonEmpty(req.Task, req.Target), 160)
		if target == "" {
			err = fmt.Errorf("pin_task requires a non-empty task or target")
		} else {
			if idx := indexOf(s.pinned, target); idx >= 0 {
				s.pinned = append(s.pinned[:idx], s.pinned[idx+1:]...)
				detail = "unpinned task"
			} else {
				if len(s.pinned) >= maxPinnedTasks {
					s.pinned = s.pinned[1:]
				}
				s.pinned = append(s.pinned, target)
				detail = "pinned task"
			}
		}

	case "pause_lane":
		target = sanitizeIdentifier(firstNonEmpty(req.Lane, req.Target), 80)
		if target == "" {
			err = fmt.Errorf("pause_lane requires a valid lane name")
		} else {
			s.paused[target] = true
			detail = "lane paused"
		}

	case "resume_lane":
		target = sanitizeIdentifier(firstNonEmpty(req.Lane, req.Target), 80)
		if target == "" {
			err = fmt.Errorf("resume_lane requires a valid lane name")
		} else {
			delete(s.paused, target)
			detail = "lane resumed"
		}

	case "note_steward":
		note := sanitizeSingleLine(firstNonEmpty(req.Note, req.Target), maxNoteRuneLength)
		if note == "" {
			err = fmt.Errorf("note_steward requires a non-empty note")
		} else {
			s.seq++
			n := StewardNote{
				ID:        fmt.Sprintf("note-%d", s.seq),
				Text:      note,
				CreatedAt: now,
			}
			s.notes = append(s.notes, n)
			if len(s.notes) > maxStewardNotes {
				s.notes = s.notes[len(s.notes)-maxStewardNotes:]
			}
			target = n.ID
			detail = note
			entry := s.appendAuditLocked(now, action, target, detail, true, source)
			return entry, s.controlsLocked(), nil
		}

	case "switch_skin":
		skin := strings.ToLower(strings.TrimSpace(firstNonEmpty(req.Skin, req.Target)))
		if !allowedSkins[skin] {
			err = fmt.Errorf("switch_skin requires one of: steward, triage, command, colony, session, factorio, vimdeck")
		} else {
			s.skin = skin
			target = skin
			detail = "active skin updated"
		}

	default:
		err = fmt.Errorf("unsupported action %q: allowed actions are pin_task, pause_lane, resume_lane, note_steward, switch_skin", action)
	}

	accepted := err == nil
	if err != nil {
		detail = err.Error()
	}
	entry := s.appendAuditLocked(now, action, target, detail, accepted, source)
	return entry, s.controlsLocked(), err
}

// Controls returns a snapshot copy of the current control state.
func (s *ActionStore) Controls() ControlState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.controlsLocked()
}

// Audit returns a copy of recent audit entries (oldest to newest).
func (s *ActionStore) Audit() []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEntry, len(s.audit))
	copy(out, s.audit)
	return out
}

func (s *ActionStore) appendAuditLocked(ts time.Time, action, target, detail string, accepted bool, source string) AuditEntry {
	s.seq++
	entry := AuditEntry{
		Seq:       s.seq,
		Timestamp: ts,
		Action:    action,
		Target:    target,
		Detail:    detail,
		Accepted:  accepted,
		Source:    source,
	}
	s.audit = append(s.audit, entry)
	if len(s.audit) > s.auditCap {
		s.audit = s.audit[len(s.audit)-s.auditCap:]
	}
	return entry
}

func (s *ActionStore) controlsLocked() ControlState {
	pinned := make([]string, len(s.pinned))
	copy(pinned, s.pinned)

	paused := make([]string, 0, len(s.paused))
	for lane := range s.paused {
		paused = append(paused, lane)
	}
	sort.Strings(paused)

	notes := make([]StewardNote, len(s.notes))
	copy(notes, s.notes)

	return ControlState{
		PinnedTasks:  pinned,
		PausedLanes:  paused,
		ActiveSkin:   s.skin,
		StewardNotes: notes,
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func indexOf(list []string, target string) int {
	for i, item := range list {
		if item == target {
			return i
		}
	}
	return -1
}

func sanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	runes := []rune(clean)
	if len(runes) > maxRunes {
		clean = string(runes[:maxRunes])
	}
	return clean
}

func sanitizeIdentifier(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxLen {
		return ""
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':'
		if !ok {
			return ""
		}
	}
	return s
}
