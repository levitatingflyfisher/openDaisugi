package capture

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"daisugi-verify/pando"
)

// A cut trace's task: a pointer to the prompt, never the prompt (security
// round 3; hook.pointer_task in Python). No prompt text is stored anywhere
// openDaisugi keeps; only a local tend resolves the pointer, in memory.

var (
	sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	// Python's \d is any decimal digit (Unicode Nd), and int() reads it.
	pointerRe = regexp.MustCompile(`^captured session ([A-Za-z0-9._-]{1,128}) prompt (\p{Nd}{1,6})$`)
)

// PointerTask is hook.pointer_task: the task of the n-th prompt (from 0)
// of a session.
func PointerTask(sessionID string, n int) string {
	return "captured session " + sessionID + " prompt " + strconv.Itoa(n)
}

// digitValue is a decimal digit's value: Unicode puts each script's ten
// digits in a run from its zero, and runs of digits lie side by side.
func digitValue(r rune) int {
	start := r
	for unicode.Is(unicode.Nd, start-1) {
		start--
	}
	return int(r-start) % 10
}

// ParsePointer is hook.parse_pointer: the session and the prompt's place a
// pointer names; ok is false for any other task.
func ParsePointer(task string) (sessionID string, n int, ok bool) {
	m := pointerRe.FindStringSubmatch(task)
	if m == nil || m[1] == "." || m[1] == ".." {
		return "", 0, false
	}
	for _, r := range m[2] {
		n = n*10 + digitValue(r)
	}
	return m[1], n, true
}

// TranscriptOK is hook.transcript_ok: the transcript at path with its
// links resolved, when it may be read for sessionID: a plain session id,
// and O42's check (pando.ClaudeTranscript: under <home>/.claude/projects,
// named <sessionID>.jsonl, a regular file within the size cap).
func TranscriptOK(home, path, sessionID string) (string, bool) {
	if !sessionIDRe.MatchString(sessionID) || sessionID == "." || sessionID == ".." {
		return "", false
	}
	return pando.ClaudeTranscript(home, pando.HookEvent{SessionID: sessionID, TranscriptPath: path})
}

// ResolvePointer is hook.resolve_pointer: the prompt a pointer names, read
// from its session's transcript under <home>/.claude/projects; ok is false
// when it does not resolve. Only a local tend calls it, and keeps the text
// in memory. The first transcript of the session that passes the check
// decides, in path order.
func ResolvePointer(home, task string) (string, bool) {
	text, _, ok := ResolvePointerProject(home, task)
	return text, ok
}

// ResolvePointerProject is hook.resolve_pointer_project: the prompt a
// pointer names, and its project, the name of the folder under
// <home>/.claude/projects the transcript was found in (the folder name,
// not its path). tend clusters each project's traces apart.
func ResolvePointerProject(home, task string) (text, project string, ok bool) {
	sid, n, ok := ParsePointer(task)
	if !ok || !filepath.IsAbs(home) {
		return "", "", false
	}
	root := filepath.Join(home, ".claude", "projects")
	candidates, err := filepath.Glob(filepath.Join(root, "*", sid+".jsonl"))
	if err != nil {
		return "", "", false
	}
	sortPaths(candidates)
	for _, c := range candidates {
		real, ok := TranscriptOK(home, c, sid)
		if !ok {
			continue
		}
		prompts := ClaudePrompts(real)
		if n < len(prompts) {
			return prompts[n].Text, filepath.Base(filepath.Dir(c)), true
		}
		return "", "", false
	}
	return "", "", false
}

// PromptIndex is prompt_scrub._prompt_index: every prompt the transcripts
// under <home>/.claude/projects give, to its pointer (the first, in path
// order). The one-time scrub finds an old trace's pointer by it.
func PromptIndex(home string) map[string]string {
	out := map[string]string{}
	if !filepath.IsAbs(home) {
		return out
	}
	files, err := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", "*.jsonl"))
	if err != nil {
		return out
	}
	sortPaths(files)
	for _, f := range files {
		sid := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		real, ok := TranscriptOK(home, f, sid)
		if !ok {
			continue
		}
		for n, p := range ClaudePrompts(real) {
			if _, seen := out[p.Text]; !seen {
				out[p.Text] = PointerTask(sid, n)
			}
		}
	}
	return out
}

// sortPaths is sorted() of pathlib paths: by their parts, so "a/x" comes
// before "a-b/x" (a plain string sort puts "-" before "/").
func sortPaths(ps []string) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := strings.Split(ps[i], "/"), strings.Split(ps[j], "/")
		for k := 0; k < len(a) && k < len(b); k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return len(a) < len(b)
	})
}
