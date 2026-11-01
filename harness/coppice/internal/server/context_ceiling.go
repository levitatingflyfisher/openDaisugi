package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opendaisugi/coppice/internal/config"
)

// contextWarnPercent is the percentage of ContextCeiling at which coppice
// emits a structured warning event and floor note.
const contextWarnPercent = 80

// contextCeilingEvent is broadcast on the "context_ceiling" channel when a
// pane crosses 80% (warning) or 100% (ceiling) of its context ceiling.
type contextCeilingEvent struct {
	Event       string  `json:"event"`
	Kind        string  `json:"kind"` // "warning" or "ceiling"
	Pane        string  `json:"pane"`
	Label       string  `json:"label"`
	Tokens      int64   `json:"tokens"`
	Ceiling     int64   `json:"ceiling"`
	Percent     int64   `json:"percent"`
	Action      string  `json:"action"` // "warn" or "handoff_required"
	HandoffFile string  `json:"handoff_file,omitempty"`
	TS          float64 `json:"ts"`
}

// contextCeiling returns the active single-turn context ceiling in tokens,
// or 0 when enforcement is disabled (cfg.ContextCeiling < 0).
func (s *Server) contextCeiling() int64 {
	if s.cfg.ContextCeiling < 0 {
		return 0
	}
	if s.cfg.ContextCeiling == 0 {
		return config.DefaultContextCeiling
	}
	return int64(s.cfg.ContextCeiling)
}

func contextWarnAt(ceiling int64) int64 {
	if ceiling <= 0 {
		return 0
	}
	w := (ceiling * contextWarnPercent) / 100
	if w < 1 {
		return 1
	}
	return w
}

func contextStatusOf(tokens, ceiling int64) string {
	if ceiling <= 0 || tokens <= 0 {
		return "ok"
	}
	if tokens >= ceiling {
		return "exceeded"
	}
	if tokens >= contextWarnAt(ceiling) {
		return "warn"
	}
	return "ok"
}

// checkContextCeiling evaluates the latest single-turn context size for pane
// id. It emits a structured warning once at 80% and triggers a handoff file
// plus hard prompt refusal once at 100% for the current transcript path.
func (s *Server) checkContextCeiling(id string, pf *paneFacts, path string, kind transcriptKind, ctx int64) {
	ceiling := s.contextCeiling()
	if ceiling <= 0 || ctx <= 0 {
		return
	}
	warnAt := contextWarnAt(ceiling)
	if ctx < warnAt {
		return
	}
	pct := (ctx * 100) / ceiling

	if ctx >= ceiling {
		pf.mu.Lock()
		already := pf.exceededPath == path
		if !already {
			pf.exceededPath = path
			pf.warnedPath = path
		}
		pf.mu.Unlock()
		if already {
			return
		}
		handoffFile := s.writeContextHandoff(id, path, kind, ctx, ceiling)
		if handoffFile != "" {
			pf.mu.Lock()
			if pf.exceededPath == path {
				pf.handoffPath = handoffFile
			}
			pf.mu.Unlock()
		}
		label := s.labelOf(id)
		s.Broadcast("context_ceiling", id, contextCeilingEvent{
			Event:       "context_ceiling",
			Kind:        "ceiling",
			Pane:        id,
			Label:       label,
			Tokens:      ctx,
			Ceiling:     ceiling,
			Percent:     pct,
			Action:      "handoff_required",
			HandoffFile: handoffFile,
			TS:          nowSeconds(),
		})
		note := fmt.Sprintf("Context ceiling reached: %s is at %d / %d tokens (%d%%). Prompts are paused until /clear or session rotation.", label, ctx, ceiling, pct)
		if handoffFile != "" {
			note = fmt.Sprintf("Context ceiling reached: %s is at %d / %d tokens (%d%%). Handoff saved to %s; prompts are paused until /clear or rotation.", label, ctx, ceiling, pct, handoffFile)
		}
		s.Note(note, id)
		return
	}

	pf.mu.Lock()
	alreadyWarned := pf.warnedPath == path
	if !alreadyWarned {
		pf.warnedPath = path
	}
	pf.mu.Unlock()
	if alreadyWarned {
		return
	}
	label := s.labelOf(id)
	s.Broadcast("context_ceiling", id, contextCeilingEvent{
		Event:   "context_ceiling",
		Kind:    "warning",
		Pane:    id,
		Label:   label,
		Tokens:  ctx,
		Ceiling: ceiling,
		Percent: pct,
		Action:  "warn",
		TS:      nowSeconds(),
	})
	s.Note(fmt.Sprintf("Context warning: %s is at %d / %d tokens (%d%%). Prepare a handoff and /clear before %d.", label, ctx, ceiling, pct, ceiling), id)
}

// writeContextHandoff writes a compact handoff brief under <DataDir>/handoffs/
// when a pane reaches its context ceiling. Returns "" if writing fails.
func (s *Server) writeContextHandoff(id, path string, kind transcriptKind, ctx, ceiling int64) string {
	rec, ok := s.tree.Pane(id)
	if !ok {
		return ""
	}
	var body string
	if msgs, _, err := readMessages(path, kind); err == nil {
		if brief, used, _ := buildBrief(rec.Harness, rec.Cwd, msgs); used > 0 {
			body = brief
		}
	}
	if body == "" {
		body = fmt.Sprintf("Context ceiling handoff for %s (%s) in %s.\nContext reached %d / %d tokens. Resume from your notes and git status.\n",
			s.labelOf(id), id, rec.Cwd, ctx, ceiling)
	}
	dir := filepath.Join(s.cfg.DataDir, "handoffs")
	safeID := strings.NewReplacer(":", "_", "/", "_", "\\", "_").Replace(id)
	name := fmt.Sprintf("%s-%s.md", safeID, s.clock().UTC().Format("20060102T150405Z"))
	target := filepath.Join(dir, name)
	var wrote bool
	s.writeData(func() {
		if os.MkdirAll(dir, 0o700) == nil && os.WriteFile(target, []byte(body), 0o600) == nil {
			wrote = true
		}
	})
	if !wrote {
		return ""
	}
	return target
}

func isContextResetPrompt(text string) bool {
	t := strings.TrimSpace(text)
	return t == "/clear" || strings.HasPrefix(t, "/clear ") ||
		t == "/compact" || strings.HasPrefix(t, "/compact ") ||
		t == "/reset" || strings.HasPrefix(t, "/reset ")
}

// contextCeilingRefusal checks whether pane id has exceeded its context ceiling
// and refuses ordinary prompts until the pane runs /clear, /compact, /reset,
// or rotates to a fresh transcript.
func (s *Server) contextCeilingRefusal(id, text string) string {
	ceiling := s.contextCeiling()
	if ceiling <= 0 {
		return ""
	}
	rec, ok := s.tree.Pane(id)
	if !ok {
		return ""
	}
	// Refresh facts when due so a recently grown transcript is caught promptly.
	_ = s.viewFacts(rec)
	pf := s.factsFor(id, false)
	if pf == nil {
		return ""
	}
	pf.mu.Lock()
	defer pf.mu.Unlock()
	t := pf.files[pf.path]
	if t == nil {
		return ""
	}
	ctx := t.snap.lastContext
	exceeded := pf.exceededPath == pf.path || ctx >= ceiling
	if !exceeded {
		return ""
	}
	if isContextResetPrompt(text) {
		// Allow /clear, /compact, /reset through and clear the latch.
		pf.exceededPath = ""
		pf.warnedPath = ""
		return ""
	}
	label := s.labelOf(id)
	if pf.handoffPath != "" {
		return fmt.Sprintf(
			"context ceiling reached for %s (%d/%d tokens). Handoff saved to %s. Send /clear or rotate the pane before prompting again.",
			label, ctx, ceiling, pf.handoffPath,
		)
	}
	return fmt.Sprintf(
		"context ceiling reached for %s (%d/%d tokens). Send /clear or rotate the pane before prompting again.",
		label, ctx, ceiling,
	)
}
