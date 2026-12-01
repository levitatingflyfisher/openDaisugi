package recall

// Recall by id (opendaisugi/pathway_run.py). What an MCP tool returns goes
// to the calling agent's model, which is remote. So recall and
// find_pathway answer with a handle: the pathway's id, the similarity, its
// tier and its step types. The agent passes the id to run_plan; the server
// loads the pathway's local body (the commands as captured), re-verifies it
// against the caller's envelope and runs it. The template never leaves
// this box.
//
// The answer of a run by id gives no output for any step but one kind
// (security review ruling, 15 Nov 2026): a file_read step that succeeded in a live
// run, whose file lies inside the caller's workspace, returns the file's
// text, clipped to OutputClipBytes. The workspace is the server's working
// folder; a working folder that is /, the home, or above the home is no
// workspace.

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"daisugi-verify/internal/datahome"
	"daisugi-verify/internal/envgen"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/verify"
)

// OutputClipBytes is OUTPUT_CLIP_BYTES: the most of a file_read's output a
// run by id returns, in UTF-8 bytes.
const OutputClipBytes = 4096

// The reasons a pathway id gives nothing to run.
const (
	NotAnID    = "not a pathway id"
	UnknownID  = "no pathway with this id in this data folder"
	NoBody     = "the pathway has no local body on this box"
	NotPublic  = "the pathway holds text written for its task"
	FencedOnly = "the pathway is fenced_only and requires a fenced caller"
)

// Handle is what find_handle and recall_handle give. A miss names nothing
// of the pathway: only Reason is set.
type Handle struct {
	Hit         bool
	Reason      string
	PathwayID   string
	Similarity  float64
	Tier        string
	Description string
	StepTypes   []string
	Body        *pathways.Pathway
	Provenance  *Provenance
}

// Tier is _tier: "typed" when the body has parameters.
func Tier(body *pathways.Pathway) string {
	if params, ok := body.Obj.Value("parameters").([]any); ok && len(params) > 0 {
		return "typed"
	}
	return "frozen"
}

func steps(body *pathways.Pathway) []any {
	xs, _ := body.Obj.Value("plan_template").(*pyjson.Object).Value("steps").([]any)
	return xs
}

func hit(body *pathways.Pathway, similarity float64) Handle {
	var types []string
	for _, x := range steps(body) {
		types = append(types, x.(*pyjson.Object).Value("type").(string))
	}
	return Handle{Hit: true, PathwayID: body.ID(), Similarity: similarity, Tier: Tier(body),
		Description: pathways.PublicDescription(body.Obj.Value("plan_template").(*pyjson.Object)),
		StepTypes:   types, Body: body}
}

// RunnableBody is runnable_body: the local body of the pathway id in
// store, or why there is none to run. An id is looked up only in this
// store, so an id from another data folder is unknown here.
func RunnableBody(store *pathways.Store, id string, fencedCaller bool) (*pathways.Pathway, string, error) {
	if !pathways.PlainID(id) {
		return nil, NotAnID, nil
	}
	row, err := store.Get(id)
	if err != nil {
		return nil, "", err
	}
	if row == nil {
		return nil, UnknownID, nil
	}
	body, err := pathways.LocalPathway(store, id)
	if err != nil {
		return nil, "", err
	}
	if body == nil || body.ID() != id {
		return nil, NoBody, nil
	}
	if body.Obj.Value("fenced_only") == true && !fencedCaller {
		return nil, FencedOnly, nil
	}
	if pathways.PublicView(body) == nil {
		return nil, NotPublic, nil
	}
	return body, "", nil
}

// FindHandle is find_handle: a hit only when the matched pathway has a
// runnable local body the public view keeps.
func FindHandle(store *pathways.Store, m *pathways.Match, fencedCaller bool) (Handle, error) {
	if m == nil {
		return Handle{Reason: "no matching pathway"}, nil
	}
	if pathways.PublicView(m.Pathway) == nil {
		return Handle{Reason: NotPublic}, nil
	}
	body, why, err := RunnableBody(store, m.Pathway.ID(), fencedCaller)
	if err != nil || body == nil {
		return Handle{Reason: why}, err
	}
	return hit(body, m.Similarity), nil
}

// RecallHandle is recall_handle: FindHandle, then the body as stored
// re-verified against the caller's envelope, failing closed on a Z3 check
// that did not finish.
func RecallHandle(store *pathways.Store, m *pathways.Match, env verify.Envelope, z3ms int, fencedCaller bool) (Handle, error) {
	h, err := FindHandle(store, m, fencedCaller)
	if err != nil || !h.Hit {
		return h, err
	}
	tmpl := h.Body.Obj.Value("plan_template").(*pyjson.Object)
	if ok, msgs := envgen.PlanVerdict(tmpl, env, z3ms); !ok {
		return Handle{Reason: failureReason(msgs)}, nil
	}
	srcs, _ := h.Body.Obj.Value("source_trace_ids").([]any)
	h.Provenance = &Provenance{PathwayID: h.PathwayID, Similarity: m.Similarity, Tier: h.Tier,
		SourceTraceCount: len(srcs), DistilledAt: h.Body.Obj.Value("distilled_at"),
		HitCount: m.Pathway.Obj.Value("hit_count")}
	return h, nil
}

// FailureReason is _failure_reason over a failed verify's messages.
func FailureReason(messages []string) string { return failureReason(messages) }

// Workspace is workspace(): the server's working folder, resolved, or ""
// when it is /, the home (home, the password database's), or above it, or
// when there is no home.
func Workspace(home string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil || cwd == "/" {
		return ""
	}
	if home == "" {
		return "" // no home to test against: no workspace (security review Low 1)
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if home == cwd || strings.HasPrefix(home, strings.TrimRight(cwd, "/")+"/") {
		return ""
	}
	// The warden guards its data folders against a Read (wardenReadHit), so
	// a working folder inside one, or above one, is no workspace either
	// (security review Low 2 on recall-by-id).
	for _, d := range datahome.Guarded(os.Getenv, home) {
		g := d
		if r, err := filepath.EvalSymlinks(d); err == nil {
			g = r
		}
		if g == cwd || strings.HasPrefix(g, strings.TrimRight(cwd, "/")+"/") || strings.HasPrefix(cwd, g+"/") {
			return ""
		}
	}
	return cwd
}

// Inside is _inside: whether path, resolved, is ws or under it.
func Inside(path, ws string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false
	}
	return real == ws || strings.HasPrefix(real, ws+"/")
}

// Clip is clip: text cut to OutputClipBytes of UTF-8, never inside a
// character, and whether it was cut. An invalid byte becomes U+FFFD, as
// Python's text holds it.
func Clip(text string) (string, bool) {
	text = strings.ToValidUTF8(text, "\uFFFD")
	if len(text) <= OutputClipBytes {
		return text, false
	}
	i := OutputClipBytes
	for i > 0 && !utf8.RuneStart(text[i]) {
		i--
	}
	return text[:i], true
}
