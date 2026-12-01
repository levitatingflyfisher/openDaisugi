// Package ctxparams is the oracle's context_params: a run's own context
// values in its paths, named, so one job across leads keeps its paths
// through tend's intersection ({workspace}/reports/{lead}-night-{date}.md).
//
// Only exact values the run recorded are lifted: a path value (workspace,
// lead_memory_dir, home) where it matches whole path segments, the longest
// first; a label (lead, venture) or the run's date only inside a path and
// only as a whole part of a name, bounded by / - _ . or the ends. Nothing
// is guessed from shape.
//
// The context is recorded once per captured session, at capture, beside
// the capture as <session>.context.json, and a converted trace carries it
// with the run's date in its local journal body only. Binding at run time
// is step 3, not built: a body holding a context parameter is not reused
// (NeedsBinding).
package ctxparams

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/internal/pyjson"
)

const (
	// LeadEnv is the pane label coppice gives a lead's pane.
	LeadEnv = "COPPICE_PANE_LABEL"
	// Suffix names the context file beside a capture.
	Suffix = ".context.json"
	// NeedsBindingText is the refusal of a body that holds a parameter.
	NeedsBindingText = "context parameters need binding (step 3)"
)

var (
	pathKeys    = []string{"workspace", "lead_memory_dir", "home"}
	labelKeys   = []string{"lead", "venture"}
	placeholder = regexp.MustCompile(`\{(?:workspace|lead_memory_dir|home|lead|venture|date)\}`)
	labelRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$`)
	dateRe      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func pathChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		strings.IndexByte("._-~+@%/", c) >= 0
}

func partSeparator(c byte) bool { return strings.IndexByte("/-_.", c) >= 0 }

func label(v string) (string, bool) {
	if labelRe.MatchString(v) {
		return v, true
	}
	return "", false
}

// SessionContext is session_context: workspace (the cwd, resolved), lead
// (the pane label), venture (the first folder under ~/code in the
// workspace), lead_memory_dir (the session's own ~/.claude/projects/<name>)
// and home (wardenhome, never $HOME). A value that cannot be had is left
// out. cwd and transcript are the payload's values, any type.
func SessionContext(cwd, transcript any, home, paneLabel string) map[string]string {
	out := map[string]string{}
	if home != "" {
		home = filepath.Clean(home)
		if home != "/" {
			out["home"] = home
		}
	}
	if c, ok := cwd.(string); ok && filepath.IsAbs(c) {
		out["workspace"] = realpath(c)
	}
	if l, ok := label(paneLabel); ok {
		out["lead"] = l
	}
	if ws, ok := out["workspace"]; ok && home != "" {
		code := strings.TrimRight(home, "/") + "/code/"
		if strings.HasPrefix(ws, code) {
			first, _, _ := strings.Cut(ws[len(code):], "/")
			if first != "" && first != "." && first != ".." {
				out["venture"] = first
			}
		}
	}
	if t, ok := transcript.(string); ok && home != "" && filepath.IsAbs(t) {
		projects := strings.TrimRight(home, "/") + "/.claude/projects/"
		folder := filepath.Dir(filepath.Clean(t))
		if strings.HasPrefix(folder, projects) {
			name := folder[len(projects):]
			if name != "" && !strings.Contains(name, "/") && name != "." && name != ".." {
				out["lead_memory_dir"] = folder
			}
		}
	}
	return out
}

// realpath is os.path.realpath: the links resolved; a path that does not
// exist is resolved as far as it does, the rest kept as written.
func realpath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir, base := filepath.Split(p)
	if dir == "" || dir == "/" || filepath.Clean(dir) == p {
		return p
	}
	return filepath.Join(realpath(filepath.Clean(dir)), base)
}

// RecordOnce is record_context_once: the context written beside the
// capture once, as json.dumps(ctx, sort_keys=True); a session that has
// one keeps it. It never fails a capture.
func RecordOnce(root, sessionID string, ctx map[string]string) {
	path := filepath.Join(root, sessionID+Suffix)
	if _, err := os.Lstat(path); err == nil {
		return
	}
	keys := make([]string, 0, len(ctx))
	for k := range ctx {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o := pyjson.NewObject()
	for _, k := range keys {
		o.Set(k, ctx[k])
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(pyjson.Dumps(o, true) + "\n")
	_ = f.Close()
}

// Read is read_context: the context recorded beside a capture, its string
// values only, or nil.
func Read(capturePath string) map[string]string {
	path := strings.TrimSuffix(capturePath, filepath.Ext(capturePath)) + Suffix
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for k, x := range m {
		if s, ok := x.(string); ok {
			out[k] = s
		}
	}
	return out
}

// RunDate is run_date: the local date of the run's first call.
func RunDate(records []*pyjson.Object) (string, bool) {
	for _, r := range records {
		var at float64
		switch x := r.Value("captured_at").(type) {
		case float64:
			at = x
		case pyjson.Float:
			at = float64(x)
		case pyjson.Int:
			f, err := strconv.ParseFloat(x.Text, 64)
			if err != nil {
				return "", false
			}
			at = f
		default:
			continue
		}
		// datetime.fromtimestamp raises past year 9999 or before year 1.
		if at != at || at > 253402300799 || at < -62135596800 {
			return "", false
		}
		sec := int64(at)
		nsec := int64((at - float64(sec)) * 1e9)
		return time.Unix(sec, nsec).Local().Format("2006-01-02"), true
	}
	return "", false
}

type kv struct{ name, value string }

func values(ctx map[string]string) (paths, parts []kv) {
	for _, k := range pathKeys {
		v := ctx[k]
		t := strings.TrimRight(v, "/")
		if strings.HasPrefix(v, "/") && t != "" && !strings.Contains(v, "{") {
			paths = append(paths, kv{k, t})
		}
	}
	for _, k := range labelKeys {
		if v, ok := label(ctx[k]); ok {
			parts = append(parts, kv{k, v})
		}
	}
	if d := ctx["date"]; dateRe.MatchString(d) {
		parts = append(parts, kv{"date", d})
	}
	less := func(s []kv) func(i, j int) bool {
		return func(i, j int) bool {
			if len(s[i].value) != len(s[j].value) {
				return len(s[i].value) > len(s[j].value)
			}
			return s[i].name < s[j].name
		}
	}
	sort.SliceStable(paths, less(paths))
	sort.SliceStable(parts, less(parts))
	return paths, parts
}

func liftPaths(text string, paths []kv) string {
	for _, p := range paths {
		var b strings.Builder
		i := 0
		for {
			j := strings.Index(text[i:], p.value)
			if j < 0 {
				b.WriteString(text[i:])
				break
			}
			j += i
			end := j + len(p.value)
			beforeOK := j == 0 || !pathChar(text[j-1])
			afterOK := end == len(text) || text[end] == '/' || !pathChar(text[end])
			if beforeOK && afterOK {
				b.WriteString(text[i:j] + "{" + p.name + "}")
			} else {
				b.WriteString(text[i:end])
			}
			i = end
		}
		text = b.String()
	}
	return text
}

func liftParts(text string, parts []kv) string {
	if len(parts) == 0 {
		return text
	}
	var out []string
	i, n := 0, len(text)
	for i < n {
		if loc := placeholder.FindStringIndex(text[i:]); loc != nil && loc[0] == 0 {
			out = append(out, text[i:i+loc[1]])
			i += loc[1]
			continue
		}
		if !pathChar(text[i]) {
			out = append(out, text[i:i+1])
			i++
			continue
		}
		j := i
		for j < n && pathChar(text[j]) {
			j++
		}
		token := text[i:j]
		afterPath := false
		if len(out) > 0 {
			for _, k := range pathKeys {
				if out[len(out)-1] == "{"+k+"}" {
					afterPath = true
				}
			}
		}
		if strings.Contains(token, "/") || afterPath {
			token = liftToken(token, parts)
		}
		out = append(out, token)
		i = j
	}
	return strings.Join(out, "")
}

func liftToken(token string, parts []kv) string {
	for _, p := range parts {
		var b strings.Builder
		i := 0
		for {
			j := strings.Index(token[i:], p.value)
			if j < 0 {
				b.WriteString(token[i:])
				break
			}
			j += i
			end := j + len(p.value)
			beforeOK := j == 0 || partSeparator(token[j-1])
			afterOK := end == len(token) || partSeparator(token[end])
			if beforeOK && afterOK {
				b.WriteString(token[i:j] + "\x00" + p.name + "\x01")
			} else {
				b.WriteString(token[i:end])
			}
			i = end
		}
		token = b.String()
	}
	return strings.NewReplacer("\x00", "{", "\x01", "}").Replace(token)
}

// LiftText is lift_text: text with the run's own context values named.
func LiftText(text string, ctx map[string]string) string {
	paths, parts := values(ctx)
	if len(paths) == 0 && len(parts) == 0 {
		return text
	}
	return liftParts(liftPaths(text, paths), parts)
}

// HasParameter is whether text holds a context parameter.
func HasParameter(text string) bool { return placeholder.MatchString(text) }

// Pane is a fenced caller as coppice names it (resident.PaneCaller): the
// workspace in its header and in its plan file, and its plan file's
// environ.
type Pane struct {
	Workspace, PlanWorkspace string
	Environ                  []string
}

// ClaudeProjectDir is claude_project_dir: the Claude Code memory folder of
// a workspace, ~/.claude/projects/ and the workspace path with every
// character but a letter, a digit or "-" made "-".
func ClaudeProjectDir(home, workspace string) string {
	b := []byte(workspace)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			b[i] = '-'
		}
	}
	return strings.TrimRight(home, "/") + "/.claude/projects/" + string(b)
}

// CallerContext is caller_context: the context a caller binds a lifted
// pathway with, never from its request. A fenced caller (pane): the
// workspace its header names, when its plan file names the same, and the
// pane label in the plan file's environ. An unfenced caller (nil): cwd,
// resolved, and COPPICE_PANE_LABEL from lookup. Both: home (wardenhome), the
// venture and memory folder of that workspace, and now's local date.
func CallerContext(pane *Pane, lookup func(string) (string, bool), cwd, home string, now time.Time) map[string]string {
	out := map[string]string{"date": now.Format("2006-01-02")}
	if home != "" {
		home = filepath.Clean(home)
		if home != "/" {
			out["home"] = home
		} else {
			home = ""
		}
	}
	workspace, lead := "", ""
	if pane != nil {
		ws := pane.Workspace
		if strings.HasPrefix(ws, "/") && filepath.Clean(ws) == ws && pane.PlanWorkspace == ws {
			workspace = ws
		}
		for _, e := range pane.Environ {
			if k, v, ok := strings.Cut(e, "="); ok && k == LeadEnv {
				lead = v
			}
		}
	} else {
		if filepath.IsAbs(cwd) {
			workspace = realpath(cwd)
		}
		if lookup != nil {
			lead, _ = lookup(LeadEnv)
		}
	}
	if workspace != "" {
		out["workspace"] = workspace
	}
	if l, ok := label(lead); ok {
		out["lead"] = l
	}
	if home != "" && workspace != "" {
		code := strings.TrimRight(home, "/") + "/code/"
		if strings.HasPrefix(workspace, code) {
			first, _, _ := strings.Cut(workspace[len(code):], "/")
			if first != "" && first != "." && first != ".." {
				out["venture"] = first
			}
		}
		out["lead_memory_dir"] = ClaudeProjectDir(home, workspace)
	}
	return out
}

func bindable(name, value string) bool {
	if value == "" || strings.ContainsAny(value, "{}") {
		return false
	}
	for _, k := range pathKeys {
		if name == k {
			return strings.HasPrefix(value, "/") && filepath.Clean(value) == value
		}
	}
	if name == "date" {
		return dateRe.MatchString(value)
	}
	_, ok := label(value)
	return ok
}

// BindValue is _bind_value: every context parameter in v's strings
// replaced from ctx; ok is false when one has no value fit to bind.
func BindValue(v any, ctx map[string]string) (any, bool) {
	switch x := v.(type) {
	case string:
		ok := true
		out := placeholder.ReplaceAllStringFunc(x, func(m string) string {
			name := m[1 : len(m)-1]
			value, has := ctx[name]
			if !has || !bindable(name, value) {
				ok = false
				return m
			}
			return value
		})
		return out, ok
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			b, ok := BindValue(e, ctx)
			if !ok {
				return nil, false
			}
			out[i] = b
		}
		return out, true
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, k := range x.Keys() {
			b, ok := BindValue(x.Value(k), ctx)
			if !ok {
				return nil, false
			}
			out.Set(k, b)
		}
		return out, true
	}
	return v, true
}
