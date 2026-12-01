package cli

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"daisugi-verify/internal/capture"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pyyaml"
	"daisugi-verify/internal/registry"
	"daisugi-verify/internal/sqlpath"
	"daisugi-verify/internal/wardenroot"
	"daisugi-verify/pando"
)

// `daisugi pathways scrub-prompts` is opendaisugi/prompt_scrub.py, the
// one-time step the steward runs at the install (security round 3; the steward's ruling:
// no copies kept aside, git history is the archive):
//
//   - A captured trace (plan source hook-capture) whose task is neither a
//     pointer nor the placeholder holds a prompt: it gets its pointer when
//     a transcript under ~/.claude/projects still gives that prompt, else
//     the placeholder "captured session <trace id>". The task is rewritten
//     in the trace's file (its task, plan task and envelope task) and its
//     index row. Other traces, an agent's own task, are left as they are.
//   - A pathway row that is not its own public view is deleted, with its
//     local body.
//   - Both databases (the journal index and pathways.db) are vacuumed, so
//     no old text stays in a free page.
//   - A registry whose git history holds a bundle that is not its own
//     public view stops the step before anything changes (exit 3).
//
// --dry-run counts and changes nothing. Before its first write the step
// reads every trace file it would rewrite; one this binary does not read
// the Python way refuses the run with nothing changed.

var scrubOpts = []opt{
	{names: []string{"--dry-run"}, help: "Count what would change; change nothing."},
	{names: []string{"--registry"}, value: true, metavar: "PATH", help: "A pathway registry clone to check first."},
	dataDirOpt,
}

const scrubSummary = "Take prompt text out of an old journal and pathway store, once.\n\n" +
	"  A captured trace whose task is a prompt gets its pointer (or the\n" +
	"  placeholder); a pathway row that is not its own public view is deleted;\n" +
	"  both databases are vacuumed. A registry whose git history holds prompt\n" +
	"  text stops the step before anything changes."

// scrubTrace is one trace the step rewrites: its file's body as read, and
// its new task.
type scrubTrace struct {
	id, path, task string
	body           *pyjson.Object
}

func (e *Env) pathwaysScrubPrompts(args []string) error {
	const cmd = "pathways scrub-prompts"
	p, err := parseArgs(args, scrubOpts, 0)
	if err != nil {
		return e.usage(cmd, err)
	}
	if p.help {
		return e.cmdHelp(cmd, "", scrubSummary, scrubOpts)
	}
	dryRun := p.flag("--dry-run")
	dataDir := p.str("--data-dir", e.dataHome())
	registryPath := p.str("--registry", "")
	if !p.has("--registry") {
		// With no --registry, the clone the registry commands use by
		// default is checked when it is there (security Low).
		if _, err := os.Stat(filepath.Join(dataDir, "registry")); err == nil {
			registryPath = filepath.Join(dataDir, "registry")
		}
	}
	if registryPath != "" {
		why, err := e.registryHoldsPrompts(registryPath)
		if err != nil {
			return e.failPy(cmd, err)
		}
		if why != "" {
			e.out("stopped, nothing changed: the registry's git history holds prompt text (%s). "+
				"That history is the owner's to decide on.\n", why)
			return exit(3)
		}
	}
	pointers, placeholders := 0, 0
	indexDB := filepath.Join(dataDir, "journal", "index.db")
	tracesDir := filepath.Join(dataDir, "journal", "traces")
	var todo []scrubTrace
	var index *sql.DB
	if _, err := os.Stat(indexDB); err == nil {
		prompts := capture.PromptIndex(pando.WardenHome()) // the password database's home, never $HOME
		dsn, err := sqlpath.DSN(indexDB, "")
		if err != nil {
			return e.failPy(cmd, err)
		}
		if index, err = sql.Open("sqlite3", dsn); err != nil {
			return e.failPy(cmd, err)
		}
		defer index.Close()
		index.SetMaxOpenConns(1)
		rows, err := scrubRows(index)
		if err != nil {
			return e.failPy(cmd, err)
		}
		for _, r := range rows {
			tid, task := r[0], r[1]
			if _, _, ok := capture.ParsePointer(task); ok || capture.IsPlaceholderTask(task) {
				continue
			}
			path := filepath.Join(tracesDir, tid+".yaml")
			raw, err := os.ReadFile(path)
			if err != nil {
				continue // read_text raised OSError: the trace is skipped
			}
			body, err := scrubBody(string(raw))
			if err != nil {
				return e.refuse(cmd, fmt.Errorf("the trace %s: %w", tid, err))
			}
			if body == nil {
				continue // not a captured trace
			}
			next, found := prompts[task]
			if found {
				pointers++
			} else {
				next = capture.PlaceholderTask(tid)
				placeholders++
			}
			todo = append(todo, scrubTrace{tid, path, next, body})
		}
	}
	pathwaysDB := filepath.Join(dataDir, "pathways.db")
	var store *pathways.Store
	var local *pathways.Local
	var drop []string
	if _, err := os.Stat(pathwaysDB); err == nil {
		if store, err = pathways.Open(pathwaysDB); err != nil {
			return e.failPy(cmd, err)
		}
		defer store.Close()
		if local, err = pathways.OpenLocal(pathways.LocalPath(pathwaysDB)); err != nil {
			return e.failPy(cmd, err)
		}
		defer local.Close()
		all, err := store.ReadAll(func(string) bool { return true })
		if err != nil {
			return e.failPy(cmd, err)
		}
		for _, pw := range all {
			if pathways.RequirePublic(pw) != nil {
				drop = append(drop, pw.ID())
			}
		}
	}
	if !dryRun {
		if err := scrubWrite(index, todo, store, local, drop); err != nil {
			return e.afterWrites(cmd, err)
		}
		e.out("rewrote %d trace(s) to a pointer, %d to the placeholder; deleted %d pathway(s)\n",
			pointers, placeholders, len(drop))
		return nil
	}
	e.out("would rewrite %d trace(s) to a pointer, %d to the placeholder; would delete %d pathway(s)\n",
		pointers, placeholders, len(drop))
	return nil
}

func scrubRows(db *sql.DB) ([][2]string, error) {
	rows, err := db.Query("SELECT id, task FROM traces")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var id, task any
		if err := rows.Scan(&id, &task); err != nil {
			return nil, err
		}
		ids, ok1 := id.(string)
		ts, ok2 := task.(string)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("%w: a trace row holds a value that is not text", pathways.ErrUnreadable)
		}
		out = append(out, [2]string{ids, ts})
	}
	return out, rows.Err()
}

// errScrubUnread is a trace file this binary does not read the Python way.
var errScrubUnread = errors.New("its file is not one this binary reads")

// scrubBody is yaml.safe_load of a trace file, when its plan's source is
// hook-capture; nil for any other trace.
func scrubBody(text string) (*pyjson.Object, error) {
	v, exc, why := pyyaml.Load(text)
	if why != nil || exc != nil || !pyyaml.Plain(v) {
		return nil, errScrubUnread
	}
	body, ok := v.(*pyjson.Object)
	if !ok {
		return nil, errScrubUnread
	}
	var plan *pyjson.Object
	switch x := body.Value("plan").(type) {
	case *pyjson.Object:
		plan = x
	case nil:
		return nil, nil
	default:
		if pyjson.Truthy(x) {
			return nil, errScrubUnread // (body.get("plan") or {}).get raises
		}
		return nil, nil
	}
	if plan.Value("source") != "hook-capture" {
		return nil, nil
	}
	// body.setdefault("envelope", {})["task"] = ... raises on any other
	// value under the key.
	if x, present := body.Get("envelope"); present {
		if _, isObj := x.(*pyjson.Object); !isObj {
			return nil, errScrubUnread
		}
	}
	// Every write below is one this binary makes the Python way.
	if _, why := pyyaml.SafeDump(body); why != nil {
		return nil, errScrubUnread
	}
	return body, nil
}

// scrubWrite makes the step's changes: each trace's file then its row,
// the journal index vacuumed, each pathway deleted with its local body,
// and pathways.db vacuumed.
func scrubWrite(index *sql.DB, todo []scrubTrace, store *pathways.Store, local *pathways.Local, drop []string) error {
	if index != nil {
		for _, t := range todo {
			t.body.Set("task", t.task)
			setTask(t.body, "plan", t.task)
			setTask(t.body, "envelope", t.task)
			text, why := pyyaml.SafeDump(t.body)
			if why != nil {
				return fmt.Errorf("%w: %s", pathways.ErrUnreadable, why.Why)
			}
			if err := os.WriteFile(t.path, []byte(text), 0o666); err != nil {
				return err
			}
			if _, err := index.Exec("UPDATE traces SET task = ? WHERE id = ?", t.task, t.id); err != nil {
				return err
			}
		}
		if _, err := index.Exec("VACUUM"); err != nil {
			return err
		}
	}
	if store != nil {
		for _, id := range drop {
			if _, err := store.Delete(id); err != nil {
				return err
			}
			if err := local.Delete(id); err != nil {
				return err
			}
		}
		if err := store.Vacuum(); err != nil {
			return err
		}
		// The local table too: a deleted body must not stay in a free page.
		if err := local.Vacuum(); err != nil {
			return err
		}
	}
	return nil
}

// setTask is body.setdefault(key, {})["task"] = task.
func setTask(body *pyjson.Object, key, task string) {
	o, ok := body.Value(key).(*pyjson.Object)
	if !ok {
		o = pyjson.NewObject()
		body.Set(key, o)
	}
	o.Set("task", task)
}

// registryHoldsPrompts is _registry_holds_prompts: why the registry's git
// history is not clean, or "". A folder with no .git has no history. A
// bundle this binary cannot read is not clean either (the step stops,
// fail closed), with this binary's reason.
func (e *Env) registryHoldsPrompts(repo string) (string, error) {
	if _, err := os.Stat(wardenroot.Join(wardenroot.PathStr(repo), ".git")); err != nil {
		return "", nil
	}
	g := registry.Git{Environ: e.Environ}
	git := func(args ...string) (string, error) {
		r, err := g.Run(repo, args...)
		if err != nil {
			return "", err
		}
		if r.Code != 0 {
			return "", registry.CalledProcessError(append([]string{"git", "-C", repo}, args...), r.Code)
		}
		return r.Stdout, nil
	}
	commits, err := git("rev-list", "--all")
	if err != nil {
		return "", err
	}
	for _, commit := range strings.Fields(commits) {
		names, err := git("ls-tree", "-r", "--name-only", commit)
		if err != nil {
			return "", err
		}
		for _, name := range strings.Split(names, "\n") {
			if !strings.HasPrefix(name, "pathways/") || !strings.HasSuffix(name, ".yaml") {
				continue
			}
			text, err := git("show", commit+":"+name)
			if err != nil {
				return "", err
			}
			if why := bundleNotPublic(text); why != "" {
				return fmt.Sprintf("commit %s holds %s, which %s", commit[:min(12, len(commit))], name, why), nil
			}
		}
	}
	return "", nil
}

// bundleNotPublic says why a registry bundle's pathway is not its own
// public view ("is not a public view", or "cannot be read (...)"), or "".
func bundleNotPublic(text string) string {
	v, exc, why := pyyaml.Load(text)
	switch {
	case why != nil:
		return "cannot be read (" + why.Why + ")"
	case exc != nil:
		return "cannot be read (" + exc.Error() + ")"
	}
	o, ok := v.(*pyjson.Object)
	if !ok {
		return "cannot be read (the bundle is not a mapping)"
	}
	raw, present := o.Get("pathway")
	if !present {
		return "cannot be read ('pathway')"
	}
	out, verr := pmodel.Validate("CompiledPathway", pmodel.CompiledPathway, raw, pmodel.Python)
	if verr != nil {
		return "cannot be read (" + verr.String() + ")"
	}
	err := pathways.RequirePublic(&pathways.Pathway{Obj: out.(*pyjson.Object)})
	var np *pathways.NotPublicError
	if errors.As(err, &np) {
		return "is not a public view"
	}
	if err != nil {
		return "cannot be read (" + err.Error() + ")"
	}
	return ""
}
