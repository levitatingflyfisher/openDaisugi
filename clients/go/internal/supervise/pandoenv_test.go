package supervise

import (
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/tree"
	"daisugi-verify/pando"
)

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func TestAChildOfARootRunGetsABranchOfTheParentsStore(t *testing.T) {
	env, c := PandoChildEnv([]string{"PATH=/bin", "SPRIG_PANDO_STORE=work"}, &agentprof.Builtin, "top.1", true)
	m := envMap(env)
	if m["DAISUGI_PANDO_BRANCH"] != "sprig.top.1" || m["SPRIG_PANDO_PARENT"] != "." || m["SPRIG_PANDO_STORE"] != "work" {
		t.Fatalf("env %v", m)
	}
	if _, skip := m["DAISUGI_PANDO_SKIP"]; skip || c.Made != "sprig.top.1" || c.Store != "work" {
		t.Fatalf("a tree child was made a worker: %v %+v", m, c)
	}
	// A parent in a branch: the child shares it (branches are one level).
	env, c = PandoChildEnv([]string{"SPRIG_PANDO_STORE=work", "SPRIG_PANDO_PARENT=payments"}, &agentprof.Builtin, "k", true)
	if m := envMap(env); m["DAISUGI_PANDO_BRANCH"] != "payments" || m["SPRIG_PANDO_PARENT"] != "payments" || c.Made != "" {
		t.Fatalf("env %v %+v", m, c)
	}
	// A lead's pane with the marker and no parent var: the lead's branch.
	env, _ = PandoChildEnv([]string{"SPRIG_PANDO_STORE=work", "DAISUGI_PANDO_BRANCH=payments"}, &agentprof.Builtin, "k", true)
	if m := envMap(env); m["DAISUGI_PANDO_BRANCH"] != "payments" {
		t.Fatalf("env %v", m)
	}
	if ChildBranch("a b/c:"+strings.Repeat("x", 80)) != ("sprig.a-b-c-" + strings.Repeat("x", 52)) {
		t.Fatalf("label %q", ChildBranch("a b/c:"+strings.Repeat("x", 80)))
	}
	if !pando.ValidLabel(ChildBranch("a b/c:" + strings.Repeat("x", 80))) {
		t.Fatal("a child label is no label")
	}
}

func TestAWorkerStaysAWorker(t *testing.T) {
	for name, tc := range map[string]struct {
		env    []string
		memory bool
	}{
		"no store":         {[]string{"PATH=/bin"}, true},
		"bad store":        {[]string{"SPRIG_PANDO_STORE=all"}, true},
		"a worker above":   {[]string{"SPRIG_PANDO_STORE=work", "DAISUGI_PANDO_SKIP=1"}, true},
		"daisugi's own":    {[]string{"SPRIG_PANDO_STORE=work"}, false},
		"bad parent label": {[]string{"SPRIG_PANDO_STORE=work", "SPRIG_PANDO_PARENT=../x"}, true},
	} {
		env, c := PandoChildEnv(tc.env, &agentprof.Builtin, "k", tc.memory)
		m := envMap(env)
		if m["DAISUGI_PANDO_SKIP"] != "1" || m["DAISUGI_PANDO_BRANCH"] != "" || m["SPRIG_PANDO_STORE"] != "" || c.Store != "" {
			t.Errorf("%s: %v %+v", name, m, c)
		}
	}
}

// A coworker's profile names its own store: the child logs at that
// store's root, never into the parent's store.
func TestACoworkersProfileKeepsItsOwnStore(t *testing.T) {
	ana := "ana"
	prof := &agentprof.Profile{Name: "ana", Wire: "openai", PandoStore: &ana}
	env, c := PandoChildEnv([]string{"SPRIG_PANDO_STORE=work", "SPRIG_PANDO_PARENT=.", "DAISUGI_PANDO_BRANCH=payments"}, prof, "k", true)
	m := envMap(env)
	if m["SPRIG_PANDO_STORE"] != "ana" || m["DAISUGI_PANDO_BRANCH"] != "" || m["SPRIG_PANDO_PARENT"] != "" || c.Made != "" {
		t.Fatalf("env %v %+v", m, c)
	}
	if _, skip := m["DAISUGI_PANDO_SKIP"]; skip {
		t.Fatal("a coworker's run was made a worker")
	}
}

// tree run starts the child with the memory's markers in place of the
// blanket worker mark, and closes the branch it made once the child ends.
func TestTreeRunGivesTheChildItsBranchAndClosesIt(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "d")
	wr := filepath.Join(data, "warden")
	if _, err := tree.MakeRoot(data, wr, helpEnvelope(t, "env_root"), "top", big.NewInt(1000), big.NewInt(10)); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "h")
	store, err := pando.StoreDir(home, "work")
	if err != nil {
		t.Fatal(err)
	}
	// The fake child writes into its branch as sprig would, then answers.
	body := `env > ` + filepath.Join(root, "env") + `
mkdir -p "` + store + `/branches/$DAISUGI_PANDO_BRANCH"
printf '{"path":"%s","created":"2026-11-22T00:00:00Z","state":"open"}\n' "$DAISUGI_PANDO_BRANCH" > "` + store + `/branches/$DAISUGI_PANDO_BRANCH/branch.json"
echo '{"answer":"done","model_turns":1}'`
	bin := fakeSprig(t, root, body)
	s := &Starter{Self: "/opt/daisugi", TempDir: "/t", Sprig: bin,
		Environ: []string{"PATH=/usr/bin:/bin", "OPENDAISUGI_HOME=" + home, "SPRIG_PANDO_STORE=work"}}
	sess := "top.c1"
	n, err := s.RunNode(data, wr, NodeOpts{Parent: "top", Session: &sess, Envelope: helpEnvelope(t, "env_kid"),
		Profiles: agentprof.Profiles{}, Tools: []string{"Read"}, Task: "t", Cwd: root, TimeoutS: 10,
		DefaultModel: "haiku", Tokens: big.NewInt(100), Turns: big.NewInt(4), Pando: true})
	if err != nil || n.Status != "started" {
		t.Fatalf("%v %+v", err, n)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "env"))
	m := envMap(strings.Split(strings.TrimSpace(string(raw)), "\n"))
	if m["DAISUGI_PANDO_BRANCH"] != "sprig.top.c1" || m["SPRIG_PANDO_PARENT"] != "." || m["DAISUGI_PANDO_SKIP"] != "" {
		t.Fatalf("the child's env: %v", m)
	}
	bi, err := pando.ReadBranch(filepath.Join(store, "branches", "sprig.top.c1"))
	if err != nil || bi.State != pando.BranchClosed {
		t.Fatalf("the child's branch is %+v %v, want closed", bi, err)
	}
}
