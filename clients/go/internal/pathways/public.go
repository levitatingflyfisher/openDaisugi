package pathways

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/verify"
	"daisugi-verify/pando"
)

// The public view of a pathway: what a remote model or an export may see
// (opendaisugi/pathway_public.py; clients/fixtures/pathway_public holds the
// oracle's answers). Prompt text may stay in the local journal and be shown
// to the local model; it never reaches a remote model or leaves in an
// export (board ruling, 14 Nov 2026).
//
// The view is an allow-list (the security review): per step its id, type and
// dependencies, and a shell step's program name, a file step's folder
// (ending in "/", home written ~), a network step's scheme and host, an MCP
// step's server and tool, a robot step's numbers. Any other step type is
// refused, whatever the plan says its source was. The envelope keeps its
// permissions (home written ~, no argument rules) and nothing else of its
// text; the pathway's parameters are dropped; every id must be plain.

// NotPublicError is a pathway that cannot be made safe to show or to leave
// the box.
type NotPublicError struct{ Msg string }

func (e *NotPublicError) Error() string { return e.Msg }

func refuse(what string) *NotPublicError {
	return &NotPublicError{what + "; a pathway with it is not shown or exported"}
}

var (
	idRe        = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	nameRe      = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,128}$`)
	modelNameRe = regexp.MustCompile(`^[A-Za-z0-9._/:+-]{0,128}$`)
)

// stepFields are the fields kept beyond id, type and depends_on, per
// allowed step type.
var stepFields = map[string][]string{
	"shell":          {"command"},
	"file_read":      {"path"},
	"file_write":     {"path"},
	"network":        {"url", "method"},
	"mcp":            {"server", "tool"},
	"joint_move":     {"joint_targets", "duration_s", "velocity_scale"},
	"cartesian_move": {"target_position", "target_orientation", "duration_s", "velocity_scale"},
	"gripper":        {"action", "hold_s"},
	"sim_reset":      {"seed"},
}

// permissionFields are the permission fields kept.
var permissionFields = []string{"file_read", "file_write", "network", "network_hosts", "shell", "shell_allowlist",
	"shell_allow_decomposition", "mcp_allowlist", "custom_step_allowlist", "max_execution_time_s",
	"max_output_size_mb"}

func planSteps(plan *pyjson.Object) []*pyjson.Object {
	xs, _ := plan.Value("steps").([]any)
	out := make([]*pyjson.Object, 0, len(xs))
	for _, x := range xs {
		if o, ok := x.(*pyjson.Object); ok {
			out = append(out, o)
		}
	}
	return out
}

func str(o *pyjson.Object, k string) string { s, _ := o.Value(k).(string); return s }

// PublicDescription is public_description: how many steps, then each type
// and its count, in order of first use.
func PublicDescription(plan *pyjson.Object) string {
	var order []string
	counts := map[string]int{}
	steps := planSteps(plan)
	for _, s := range steps {
		k := str(s, "type")
		if counts[k] == 0 {
			order = append(order, k)
		}
		counts[k]++
	}
	noun := "steps"
	if len(steps) == 1 {
		noun = "step"
	}
	if len(order) == 0 {
		return fmt.Sprintf("A pathway of %d %s.", len(steps), noun)
	}
	parts := make([]string, len(order))
	for i, k := range order {
		parts[i] = fmt.Sprintf("%s %d", k, counts[k])
	}
	return fmt.Sprintf("A pathway of %d %s: %s.", len(steps), noun, strings.Join(parts, ", "))
}

// pyNormpath is posixpath.normpath.
func pyNormpath(p string) string {
	if p == "" {
		return "."
	}
	initial := 0
	if strings.HasPrefix(p, "/") {
		initial = 1
		if strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "///") {
			initial = 2
		}
	}
	var out []string
	for _, c := range strings.Split(p, "/") {
		if c == "" || c == "." {
			continue
		}
		if c != ".." || (initial == 0 && len(out) == 0) || (len(out) > 0 && out[len(out)-1] == "..") {
			out = append(out, c)
		} else if len(out) > 0 {
			out = out[:len(out)-1]
		}
	}
	s := strings.Repeat("/", initial) + strings.Join(out, "/")
	if s == "" {
		return "."
	}
	return s
}

// pyDirname is posixpath.dirname.
func pyDirname(p string) string {
	head := p[:strings.LastIndex(p, "/")+1]
	if head != "" && head != strings.Repeat("/", len(head)) {
		head = strings.TrimRight(head, "/")
	}
	return head
}

// pyBasename is posixpath.basename.
func pyBasename(p string) string { return p[strings.LastIndex(p, "/")+1:] }

// publicHome is _home: the home the view writes as ~, the password
// database's (pando.WardenHome), never $HOME, so a changed HOME cannot put
// the real home path into an export. "" when there is none.
func publicHome() string { return normHome(pando.WardenHome()) }

func normHome(h string) string {
	if !strings.HasPrefix(h, "/") {
		return ""
	}
	return pyNormpath(h)
}

func tilde(p, home string) string {
	if home != "" && home != "/" && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + p[len(home):]
	}
	return p
}

// folder is _folder: the folder of a file path, ending in "/"; a path
// that already ends in "/" is a folder and stays.
func folder(p, home string) string {
	var d string
	switch {
	case strings.HasSuffix(p, "/"):
		d = pyNormpath(p)
	case p != "":
		d = pyDirname(pyNormpath(p))
	}
	if d == "" {
		d = "."
	}
	d = tilde(d, home)
	if !strings.HasSuffix(d, "/") {
		d += "/"
	}
	return d
}

// origin is _origin: scheme://host[:port]/ of an http(s) URL, else "".
func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := ""
	if ps := u.Port(); ps != "" {
		n, err := strconv.Atoi(ps)
		if err != nil || n > 65535 {
			return ""
		}
		if n != 0 {
			port = ":" + strconv.Itoa(n)
		}
	}
	return u.Scheme + "://" + host + port + "/"
}

// program is _program: the base name of a shell line's head, or "".
func program(command string) string {
	head, ok := verify.ExtractShellHead(pystr.Strip(command))
	if !ok {
		return ""
	}
	name := pyBasename(head)
	if !nameRe.MatchString(name) {
		return ""
	}
	return name
}

func publicStep(s *pyjson.Object, home string) (*pyjson.Object, error) {
	kind, id := str(s, "type"), str(s, "id")
	fields, ok := stepFields[kind]
	if !ok {
		return nil, refuse(fmt.Sprintf("step %s (%s) is not a step the public view keeps", id, kind))
	}
	deps, _ := s.Value("depends_on").([]any)
	okIDs := idRe.MatchString(id)
	for _, d := range deps {
		ds, _ := d.(string)
		okIDs = okIDs && idRe.MatchString(ds)
	}
	if !okIDs {
		return nil, refuse(fmt.Sprintf("step %s has an id that is not a plain id", pystr.Repr(id)))
	}
	out := pyjson.NewObject().Set("id", id).Set("type", kind).Set("depends_on", append([]any{}, deps...))
	for _, f := range fields {
		out.Set(f, s.Value(f))
	}
	switch kind {
	case "shell":
		prog := program(str(s, "command"))
		if prog == "" {
			return nil, refuse(fmt.Sprintf("step %s (shell) names no program", id))
		}
		out.Set("command", prog)
	case "file_read", "file_write":
		out.Set("path", folder(str(s, "path"), home))
		if kind == "file_write" {
			out.Set("content", "")
		}
	case "network":
		out.Set("url", origin(str(s, "url")))
	case "mcp":
		if !nameRe.MatchString(str(s, "server")) || !nameRe.MatchString(str(s, "tool")) {
			return nil, refuse(fmt.Sprintf("step %s (mcp) has a server or tool that is not a plain name", id))
		}
	}
	return out, nil
}

func publicPermissions(perm *pyjson.Object, home string) *pyjson.Object {
	out := pyjson.NewObject()
	for _, f := range permissionFields {
		out.Set(f, perm.Value(f))
	}
	mapStrings := func(k string, f func(string) string) {
		xs, _ := perm.Value(k).([]any)
		ys := make([]any, 0, len(xs))
		for _, x := range xs {
			s, _ := x.(string)
			ys = append(ys, f(s))
		}
		out.Set(k, ys)
	}
	mapStrings("file_read", func(s string) string { return tilde(s, home) })
	mapStrings("file_write", func(s string) string { return tilde(s, home) })
	mapStrings("shell_allowlist", pyBasename)
	return out
}

func public(p *Pathway, vec []any, model string) (*Pathway, error) {
	return publicAt(p, vec, model, publicHome())
}

// publicAt is _public with an explicit home (a case script's synthetic
// one); public passes the password database's.
func publicAt(p *Pathway, vec []any, model, home string) (*Pathway, error) {
	plan := p.Obj.Value("plan_template").(*pyjson.Object)
	env := p.Obj.Value("envelope").(*pyjson.Object)
	for _, s := range planSteps(plan) {
		if _, ok := stepFields[str(s, "type")]; !ok {
			return nil, refuse(fmt.Sprintf("step %s (%s) is not a step the public view keeps", str(s, "id"), str(s, "type")))
		}
	}
	for _, c := range [][2]string{{"pathway", str(p.Obj, "id")}, {"plan", str(plan, "id")}, {"envelope", str(env, "id")}} {
		if !idRe.MatchString(c[1]) {
			return nil, refuse("the " + c[0] + " id is not a plain id")
		}
	}
	desc := PublicDescription(plan)
	steps := []any{}
	for _, s := range planSteps(plan) {
		ps, err := publicStep(s, home)
		if err != nil {
			return nil, err
		}
		steps = append(steps, ps)
	}
	envelope := pyjson.NewObject().Set("id", str(env, "id")).Set("generated_by", "public").Set("task", desc).
		Set("permissions", publicPermissions(env.Value("permissions").(*pyjson.Object), home)).
		Set("tightening_only", env.Value("tightening_only")).Set("stakes", env.Value("stakes")).
		Set("shell_interpreter_policy", env.Value("shell_interpreter_policy"))
	template := pyjson.NewObject().Set("id", str(plan, "id")).Set("source", "public").Set("task", desc).
		Set("steps", steps)
	traces := []any{}
	ts, _ := p.Obj.Value("source_trace_ids").([]any)
	for _, t := range ts {
		if s, ok := t.(string); ok && idRe.MatchString(s) {
			traces = append(traces, s)
		}
	}
	if !modelNameRe.MatchString(model) {
		model = ""
	}
	version := str(p.Obj, "embedding_model_version")
	if !modelNameRe.MatchString(version) {
		version = ""
	}
	body := pyjson.NewObject().Set("id", str(p.Obj, "id")).Set("task_description", desc).
		Set("task_embedding", vec).Set("embedding_model", model).Set("embedding_model_version", version).
		Set("envelope", envelope).Set("plan_template", template).Set("source_trace_ids", traces)
	for _, k := range []string{"version", "hit_count", "distilled_at", "last_activation_at", "failure_count",
		"activation_count"} {
		body.Set(k, p.Obj.Value(k))
	}
	body.Set("structure_signature", nil).Set("parameters", []any{})
	// A bool, not text: the view keeps the fenced-origin mark, so a marked
	// pathway stays marked wherever its view goes.
	if p.Obj.Value("fenced_only") == true {
		body.Set("fenced_only", true)
	}
	// Through JSON first: the values copied from a validated pathway are
	// Go's own, and validation reads JSON's, as Python's model_validate
	// reads a fresh dict.
	raw, lerr := pyjson.Loads(DumpJSON(body))
	if lerr != nil {
		return nil, refuse("the public view does not encode (" + lerr.Error() + ")")
	}
	out, verr := pmodel.Validate("CompiledPathway", pmodel.CompiledPathway, raw, pmodel.Python)
	if verr != nil {
		return nil, refuse("the public view does not validate (" + verr.Error() + ")")
	}
	return &Pathway{Obj: out.(*pyjson.Object)}, nil
}

func embeddingOf(p *Pathway) []any {
	xs, _ := p.Full().Obj.Value("task_embedding").([]any)
	return append([]any{}, xs...)
}

// PublicCopy is public_copy: the public view, with the description
// embedded by the active matcher (embed, named model). It refuses before
// any embedding when the view refuses.
func PublicCopy(p *Pathway, embed func(string) ([]float64, error), model string) (*Pathway, error) {
	if _, err := public(p, []any{}, model); err != nil {
		return nil, err
	}
	desc := PublicDescription(p.Obj.Value("plan_template").(*pyjson.Object))
	vec, err := embed(desc)
	if err != nil {
		return nil, &NotPublicError{"cannot embed the public description: " + err.Error()}
	}
	if len(vec) == 0 {
		return nil, &NotPublicError{"cannot embed the public description: the embedder returned nothing"}
	}
	xs := make([]any, len(vec))
	for i, f := range vec {
		xs[i] = f
	}
	return public(p, xs, model)
}

// PublicView is public_view: the pathway as a remote model may see it, the
// public texts and no embedding; nil when the view refuses it.
func PublicView(p *Pathway) *Pathway {
	v, err := public(p, []any{}, str(p.Obj, "embedding_model"))
	if err != nil {
		return nil
	}
	return v
}

// PublicViewAt is public_view(p, home=home): the view with an explicit
// home written as ~, as the public-view cases pass theirs.
func PublicViewAt(p *Pathway, home string) *Pathway {
	v, err := publicAt(p, []any{}, str(p.Obj, "embedding_model"), normHome(home))
	if err != nil {
		return nil
	}
	return v
}

// RequirePublic is require_public: an error unless p is its own public
// view, its embedding aside. Every publish calls it.
func RequirePublic(p *Pathway) error {
	v, err := public(p, embeddingOf(p), str(p.Obj, "embedding_model"))
	if err != nil {
		return err
	}
	if DumpJSON(v.Obj) != DumpJSON(p.Full().Obj) {
		return &NotPublicError{"pathway " + p.ID() + " is not its public copy: export it with " +
			"`daisugi registry publish` or `daisugi pathways export`, which write one"}
	}
	return nil
}

// PlainID is _ID.fullmatch: whether s is a plain id the view keeps.
func PlainID(s string) bool { return idRe.MatchString(s) }
