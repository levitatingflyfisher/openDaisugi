package pathways

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"daisugi-verify/internal/ctxparams"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/sqlpath"
)

// The local half of a pathway (security round 3, answer c;
// opendaisugi/pathway_local.py). The store's rows hold each pathway's
// public view only, so every reader of pathways.db is safe by
// construction. A pathway's full body, its runnable template with the
// commands as captured, its real envelope and its parameters with their
// observed values, lives beside it in pathways_local.db. That file is
// never exported, bundled, published or shown, and is read only through
// LocalPathway, by what runs on this box: run_plan by id, orchestrate and
// envelope_for.
// Neither half holds a prompt: both carry the step-type description as
// their task text.

// LocalDBName is the local table's file, beside pathways.db.
const LocalDBName = "pathways_local.db"

// LocalPath is local_store_for's file: pathways_local.db in the store's
// folder (Path.with_name).
func LocalPath(storePath string) string {
	return filepath.Join(filepath.Dir(storePath), LocalDBName)
}

// Local is LocalPathways: one full pathway body per id.
type Local struct{ db *sql.DB }

// OpenLocal is LocalPathways(path): the folder made and the table created
// when absent.
func OpenLocal(path string) (*Local, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// The commands as captured: readable by this user only (security Low).
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	dsn, err := sqlpath.DSN(path, "")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS pathway_local (id TEXT PRIMARY KEY, body TEXT NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	return &Local{db}, nil
}

// Close releases the database.
func (l *Local) Close() error { return l.db.Close() }

// Put is LocalPathways.put: the body, model_dump_json(), by id.
func (l *Local) Put(p *Pathway) error {
	_, err := l.db.Exec("INSERT OR REPLACE INTO pathway_local (id, body) VALUES (?, ?)", p.ID(), DumpJSON(p.Obj))
	return err
}

// Get is LocalPathways.get: the body read back as a CompiledPathway, nil
// when there is none.
func (l *Local) Get(id string) (*Pathway, error) {
	var body string
	err := l.db.QueryRow("SELECT body FROM pathway_local WHERE id = ?", id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, verr := pmodel.ValidateJSON("CompiledPathway", pmodel.CompiledPathway, body)
	if verr != nil {
		return nil, &Invalid{"pydantic_core._pydantic_core.ValidationError: " + verr.String()}
	}
	return &Pathway{Obj: v.(*pyjson.Object)}, nil
}

// Delete is LocalPathways.delete.
func (l *Local) Delete(id string) error {
	_, err := l.db.Exec("DELETE FROM pathway_local WHERE id = ?", id)
	return err
}

// Vacuum is VACUUM: no deleted body's text stays in a free page.
func (l *Local) Vacuum() error {
	_, err := l.db.Exec("VACUUM")
	return err
}

// withoutTaskText is _without_task_text: every task text of p, the
// pathway's, its envelope's and its template's, is the step-type
// description, and the envelope's summary and cache key are gone. The
// result is validated as a fresh CompiledPathway, so it dumps as Python's
// model does.
func withoutTaskText(p *Pathway) (*Pathway, error) {
	src := p.Full().Obj
	plan := src.Value("plan_template").(*pyjson.Object)
	desc := PublicDescription(plan)
	env := copyObject(src.Value("envelope").(*pyjson.Object)).Set("task", desc).Set("summary", nil).Set("cache_key", nil)
	tmpl := copyObject(plan).Set("task", desc)
	out := copyObject(src).Set("task_description", desc).Set("envelope", env).Set("plan_template", tmpl)
	raw, err := pyjson.Loads(DumpJSON(out))
	if err != nil {
		return nil, err
	}
	v, verr := pmodel.Validate("CompiledPathway", pmodel.CompiledPathway, raw, pmodel.Python)
	if verr != nil {
		return nil, &Invalid{"pydantic_core._pydantic_core.ValidationError: " + verr.String()}
	}
	return &Pathway{Obj: v.(*pyjson.Object)}, nil
}

func copyObject(o *pyjson.Object) *pyjson.Object {
	c := pyjson.NewObject()
	for _, k := range o.Keys() {
		c.Set(k, o.Value(k))
	}
	return c
}

// Halves is store_pathway's split of p: the public view with p's own
// embedding, for the store's row, and the full body with no task text,
// for the local table. A *NotPublicError when the view refuses p.
func Halves(p *Pathway) (public, full *Pathway, err error) {
	full, err = withoutTaskText(p)
	if err != nil {
		return nil, nil, err
	}
	public, err = publicOf(full, embeddingOf(full), str(full.Obj, "embedding_model"))
	if err != nil {
		return nil, nil, err
	}
	return public, full, nil
}

// publicOf is _public; a variable so a test can plant a leak (the full
// body as the row) and see the canary check fail.
var publicOf = public

// StorePathway is store_pathway: p's public view in s's row, its full
// body in the local table beside s. why is the refusal's text when the
// public view refuses p, and then nothing is stored.
func StorePathway(s *Store, p *Pathway) (why string, err error) {
	public, full, err := Halves(p)
	var np *NotPublicError
	if errors.As(err, &np) {
		return np.Error(), nil
	}
	if err != nil {
		return "", err
	}
	local, err := OpenLocal(LocalPath(s.Path))
	if err != nil {
		return "", err
	}
	defer local.Close()
	if err := local.Put(full); err != nil {
		return "", err
	}
	row, err := public.PyRow()
	if err != nil {
		return "", err
	}
	return "", s.Put(row)
}

// LocalPathway is local_pathway, the one accessor of the local half: the
// full body of a stored pathway, for what runs on this box. nil when the
// store no longer holds the pathway, or it has no local body.
func LocalPathway(s *Store, id string) (*Pathway, error) {
	row, err := s.Get(id)
	if err != nil || row == nil {
		return nil, err
	}
	local, err := OpenLocal(LocalPath(s.Path))
	if err != nil {
		return nil, err
	}
	defer local.Close()
	body, err := local.Get(id)
	if err != nil || body == nil {
		return body, err
	}
	if NeedsBinding(body) {
		// A body with {workspace} and the like is not a runnable plan until
		// step 3 binds it from the caller's own context: nothing is reused,
		// the caller plans fresh (ctxparams.NeedsBindingText). The oracle
		// logs it on the opendaisugi logger, which prints nothing by default.
		return nil, nil
	}
	return body, nil
}

// NeedsBinding is context_params.needs_binding: whether a pathway's body
// holds a context parameter, which only step 3's binding can fill.
func NeedsBinding(p *Pathway) bool {
	for _, k := range []string{"plan_template", "envelope"} {
		if ctxparams.HasParameter(DumpJSON(p.Obj.Value(k))) {
			return true
		}
	}
	return false
}

// LocalPathwayBound is local_pathway(store, id, context=ctx): the local
// body, with a lifted body's context parameters bound from ctx, the
// caller's own (ctxparams.CallerContext). A parameter ctx has no value fit
// for means no reuse: nil, no error. A nil ctx is LocalPathway.
func LocalPathwayBound(s *Store, id string, ctx map[string]string) (*Pathway, error) {
	if ctx == nil {
		return LocalPathway(s, id)
	}
	row, err := s.Get(id)
	if err != nil || row == nil {
		return nil, err
	}
	local, err := OpenLocal(LocalPath(s.Path))
	if err != nil {
		return nil, err
	}
	defer local.Close()
	body, err := local.Get(id)
	if err != nil || body == nil || !NeedsBinding(body) {
		return body, err
	}
	return BindPathway(body, ctx), nil
}

// BindPathway is context_params.bind_pathway: a copy of a lifted pathway
// with every context parameter in its plan template, envelope and
// parameters bound from ctx, or nil when one cannot be bound. Every other
// field, fenced_only among them, is kept.
func BindPathway(p *Pathway, ctx map[string]string) *Pathway {
	out := pyjson.NewObject()
	for _, k := range p.Obj.Keys() {
		v := p.Obj.Value(k)
		if k == "plan_template" || k == "envelope" || k == "parameters" {
			b, ok := ctxparams.BindValue(v, ctx)
			if !ok {
				return nil
			}
			v = b
		}
		out.Set(k, v)
	}
	bound := &Pathway{Obj: out}
	if NeedsBinding(bound) {
		return nil
	}
	return bound
}
