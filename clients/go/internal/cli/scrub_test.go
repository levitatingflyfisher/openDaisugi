package cli

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pyyaml"
	"daisugi-verify/internal/tracejournal"
	"daisugi-verify/pando"
)

// `daisugi pathways scrub-prompts` (tests/test_prompt_scrub.py): an old
// captured trace whose task is a prompt gets its pointer when its
// transcript still gives it, else the placeholder; a pathway row that is
// not its own public view is deleted with its local body; both databases
// are vacuumed. A registry whose git history holds a non-public bundle
// stops the step before anything changes. --dry-run only counts.

const (
	scrubOld  = "file the zebra-quokka-7731 notes"
	scrubLost = "a prompt whose transcript is gone"
)

func logScrubTrace(t *testing.T, j *tracejournal.Journal, id, task, source string) {
	t.Helper()
	env := modelObj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%s","generated_by":"t","task":%q,`+
		`"permissions":{"shell":true,"shell_allowlist":["ls"]}}`, id, task))
	plan := modelObj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"plan_%s","source":%q,"task":%q,`+
		`"steps":[{"id":"s1","type":"shell","command":"ls"}]}`, id, source, task))
	res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", "env_"+id).Set("plan_id", "plan_"+id).Set("duration_ms", 0.1)
	if err := j.Log(task, env, plan, res, id, "2026-11-14T10:00:00Z"); err != nil {
		t.Fatal(err)
	}
}

func modelObj(t *testing.T, m *pmodel.Model, text string) *pyjson.Object {
	t.Helper()
	v, err := pmodel.ValidateJSON(m.Name, m, text)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*pyjson.Object)
}

func oldPathway(t *testing.T, id string) *pathways.Pathway {
	t.Helper()
	return &pathways.Pathway{Obj: modelObj(t, pmodel.CompiledPathway, fmt.Sprintf(`{"id":%q,"task_description":%q,`+
		`"task_embedding":[0.5],"distilled_at":1.0,"source_trace_ids":[],`+
		`"envelope":{"id":"env_1","generated_by":"t","task":%q,"permissions":{"shell":true,"shell_allowlist":["ls"]}},`+
		`"plan_template":{"id":"plan_1","source":"t","task":%q,"steps":[{"id":"s1","type":"shell","command":"ls"}]}}`,
		id, scrubOld, scrubOld, scrubOld))}
}

// scrubFloor is the oracle test's floor: a transcript whose second prompt
// is OLD; four traces (an old prompt, a lost one, an agent's own task, a
// pointer); an old raw pathway row and a two-half one.
func scrubFloor(t *testing.T) (home, dd string) {
	t.Helper()
	home = t.TempDir()
	tr := filepath.Join(home, ".claude", "projects", "-w", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
		t.Fatal(err)
	}
	rows := `{"type":"user","timestamp":"2026-11-14T10:00:00Z","message":{"content":"an earlier prompt"}}` + "\n" +
		`{"type":"user","timestamp":"2026-11-14T10:05:00Z","message":{"content":"` + scrubOld + `"}}` + "\n"
	if err := os.WriteFile(tr, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	dd = filepath.Join(home, "data")
	j, err := tracejournal.Open(dd)
	if err != nil {
		t.Fatal(err)
	}
	logScrubTrace(t, j, "t_old", scrubOld, "hook-capture")
	logScrubTrace(t, j, "t_lost", scrubLost, "hook-capture")
	logScrubTrace(t, j, "t_agent", "an agent's own task", "agent")
	logScrubTrace(t, j, "t_pointer", "captured session s1 prompt 0", "hook-capture")
	j.Close()
	t.Setenv("HOME", home)
	t.Cleanup(pando.SwapWardenHome(func() string { return home }))
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	row, err := oldPathway(t, "pw_old").PyRow()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(row); err != nil { // as an old tend stored it: raw, in the row
		t.Fatal(err)
	}
	if why, err := pathways.StorePathway(s, oldPathway(t, "pw_new")); why != "" || err != nil {
		t.Fatalf("%q %v", why, err)
	}
	return home, dd
}

// scrubTask is a trace's task, the same in its file (task, plan, envelope)
// and its index row.
func scrubTask(t *testing.T, dd, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dd, "journal", "traces", id+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	v, exc, why := pyyaml.Load(string(b))
	if exc != nil || why != nil {
		t.Fatal(exc, why)
	}
	y := v.(*pyjson.Object)
	db, err := sql.Open("sqlite3", filepath.Join(dd, "journal", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var row string
	if err := db.QueryRow("SELECT task FROM traces WHERE id = ?", id).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if y.Value("task") != row || y.Value("plan").(*pyjson.Object).Value("task") != row ||
		y.Value("envelope").(*pyjson.Object).Value("task") != row {
		t.Fatalf("%s: the file and the row differ: %q", id, row)
	}
	return row
}

func allBytes(t *testing.T, dir string) []byte {
	t.Helper()
	var out []byte
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatal(rerr)
		}
		out = append(append(out, []byte(p+"\x00")...), b...)
		return nil
	})
	return out
}

func TestTheScrubDryRunCountsAndChangesNothing(t *testing.T) {
	home, dd := scrubFloor(t)
	before := allBytes(t, dd)
	code, out, errs := run(t, home, "", "pathways", "scrub-prompts", "--dry-run", "--data-dir", dd)
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	if out != "would rewrite 1 trace(s) to a pointer, 1 to the placeholder; would delete 1 pathway(s)\n" {
		t.Fatalf("%q", out)
	}
	if !bytes.Equal(allBytes(t, dd), before) {
		t.Fatal("the dry run changed a byte")
	}
}

func TestTheScrubLeavesNoPromptText(t *testing.T) {
	home, dd := scrubFloor(t)
	code, out, errs := run(t, home, "", "pathways", "scrub-prompts", "--data-dir", dd)
	if code != 0 || out != "rewrote 1 trace(s) to a pointer, 1 to the placeholder; deleted 1 pathway(s)\n" {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	for id, want := range map[string]string{"t_old": "captured session s1 prompt 1", "t_lost": "captured session t_lost",
		"t_agent": "an agent's own task", "t_pointer": "captured session s1 prompt 0"} {
		if got := scrubTask(t, dd, id); got != want {
			t.Errorf("%s: %q want %q", id, got, want)
		}
	}
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.All()
	if err != nil || len(rows) != 1 || rows[0]["id"] != "pw_new" {
		t.Fatalf("%v %v", rows, err)
	}
	if body, err := pathways.LocalPathway(s, "pw_new"); body == nil || err != nil {
		t.Fatalf("the kept pathway lost its body: %v", err)
	}
	s.Close()
	all := allBytes(t, dd)
	if bytes.Contains(all, []byte("zebra-quokka-7731")) || bytes.Contains(all, []byte(scrubLost)) {
		t.Fatal("old prompt text is still in the data dir")
	}
	// The rewritten file is yaml.safe_dump's text of the new body.
	b, _ := os.ReadFile(filepath.Join(dd, "journal", "traces", "t_old.yaml"))
	v, _, _ := pyyaml.Load(string(b))
	if again, _ := pyyaml.SafeDump(v); again != string(b) {
		t.Fatalf("not safe_dump's text:\n%s", b)
	}
	// A second run finds nothing.
	_, out, _ = run(t, home, "", "pathways", "scrub-prompts", "--data-dir", dd)
	if out != "rewrote 0 trace(s) to a pointer, 0 to the placeholder; deleted 0 pathway(s)\n" {
		t.Fatalf("%q", out)
	}
}

// dirtyRegistry makes a registry clone at repo whose git history holds a
// bundle that is not its own public view.
func dirtyRegistry(t *testing.T, home, repo string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(repo, "pathways"), 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@test", "-c", "user.name=t"}, args...)...)
		c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	text, why := pyyaml.SafeDump(pyjson.NewObject().Set("pathway", oldPathway(t, "pw_old").Obj))
	if why != nil {
		t.Fatal(why)
	}
	if err := os.WriteFile(filepath.Join(repo, "pathways", "x.yaml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-qm", "old")
	if err := os.Remove(filepath.Join(repo, "pathways", "x.yaml")); err != nil { // gone from the tree, still in the history
		t.Fatal(err)
	}
	git("commit", "-qam", "rm")
}

func TestARegistryWithPromptTextInItsHistoryStopsTheScrub(t *testing.T) {
	home, dd := scrubFloor(t)
	repo := filepath.Join(home, "registry")
	dirtyRegistry(t, home, repo)
	before := allBytes(t, dd)
	code, out, _ := runPath(t, home, "pathways", "scrub-prompts", "--data-dir", dd, "--registry", repo)
	if code != 3 {
		t.Fatalf("exit %d %q", code, out)
	}
	if !strings.HasPrefix(out, "stopped, nothing changed: the registry's git history holds prompt text (commit ") ||
		!strings.HasSuffix(out, " holds pathways/x.yaml, which is not a public view). That history is the owner's to decide on.\n") {
		t.Fatalf("%q", out)
	}
	if !bytes.Equal(allBytes(t, dd), before) {
		t.Fatal("the stopped step changed a byte")
	}
	// A registry with a clean history, or no history, does not stop it.
	code, out, _ = runPath(t, home, "pathways", "scrub-prompts", "--dry-run", "--data-dir", dd,
		"--registry", filepath.Join(home, "no-repo"))
	if code != 0 || !strings.HasPrefix(out, "would rewrite 1 trace(s)") {
		t.Fatalf("exit %d %q", code, out)
	}
}

// runPath is run with this process's PATH, so git is found.
func runPath(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(&Env{Args: args, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}})
	return code, out.String(), errb.String()
}

// The local table is vacuumed too: a body deleted with its row must not
// stay in a free page of pathways_local.db (as the oracle's test).
func TestADeletedLocalBodyLeavesNoTextInAFreePage(t *testing.T) {
	home, dd := scrubFloor(t)
	cmd := "ls heron-ibex-4402-" + strings.Repeat("x", 4000)
	body := &pathways.Pathway{Obj: modelObj(t, pmodel.CompiledPathway, fmt.Sprintf(`{"id":"pw_old",`+
		`"task_description":"t","task_embedding":[0.5],"distilled_at":1.0,"source_trace_ids":[],`+
		`"envelope":{"id":"env_1","generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["ls"]}},`+
		`"plan_template":{"id":"plan_1","source":"t","task":"t","steps":[{"id":"s1","type":"shell","command":%q}]}}`, cmd))}
	localPath := filepath.Join(dd, "pathways_local.db")
	l, err := pathways.OpenLocal(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Put(body); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if b, _ := os.ReadFile(localPath); !bytes.Contains(b, []byte("heron-ibex-4402")) {
		t.Fatal("the planted body is not in the local table")
	}
	if code, out, errs := run(t, home, "", "pathways", "scrub-prompts", "--data-dir", dd); code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	if b, _ := os.ReadFile(localPath); bytes.Contains(b, []byte("heron-ibex-4402")) {
		t.Fatal("the deleted body's command stayed in pathways_local.db")
	}
}

// With no --registry, the clone the registry commands use by default
// (<data dir>/registry) is checked when it is there (security Low).
func TestTheDefaultRegistryCloneIsCheckedToo(t *testing.T) {
	home, dd := scrubFloor(t)
	before := allBytes(t, dd)
	dirtyRegistry(t, home, filepath.Join(dd, "registry"))
	code, out, _ := runPath(t, home, "pathways", "scrub-prompts", "--data-dir", dd)
	if code != 3 || !strings.Contains(out, "holds pathways/x.yaml, which is not a public view") {
		t.Fatalf("exit %d %q", code, out)
	}
	if err := os.RemoveAll(filepath.Join(dd, "registry")); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(allBytes(t, dd), before) {
		t.Fatal("the stopped step changed a byte")
	}
}
