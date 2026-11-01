package cli

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/callimprove"
)

func runImproveSub(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb strings.Builder
	code := Main(&Env{Args: append([]string{"improve"}, args...), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "OPENDAISUGI_HOME=" + home, "PATH=/usr/bin:/bin"}})
	return code, out.String(), errb.String()
}

// proposed is a data home with the improver's proposals written: jobs
// (structured) and pando (prose) passed.
func proposed(t *testing.T) (string, map[string]string) {
	t.Helper()
	improveNowAt(t)
	srv := httptest.NewServer(&fakeSmall{})
	t.Cleanup(srv.Close)
	home := improveHome(t, srv.URL, true)
	code, out, errs := runImprove(t, home, "--propose", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var rep improveJSON
	json.Unmarshal([]byte(out), &rep)
	ids := map[string]string{}
	for _, c := range rep.Candidates {
		ids[c.Caller] = c.ID
	}
	return home, ids
}

func turnSelfImprove(t *testing.T, home string, on bool) {
	t.Helper()
	cfg, _ := os.ReadFile(filepath.Join(home, "config.yaml"))
	from, to := "self_improve: false", "self_improve: true"
	if !on {
		from, to = to, from
	}
	os.WriteFile(filepath.Join(home, "config.yaml"), []byte(strings.Replace(string(cfg), from, to, 1)), 0o600)
}

func TestImproveApplyRefusesWithSelfImproveOff(t *testing.T) {
	home, ids := proposed(t)
	turnSelfImprove(t, home, false)
	code, _, errs := runImproveSub(t, home, "apply", ids["jobs"])
	if code != 1 || !strings.Contains(errs, "self_improve is off in config.yaml") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if _, err := os.Stat(callimprove.AppliedPath(home)); !os.IsNotExist(err) {
		t.Fatal("a rule was written with self_improve off")
	}
}

func TestImproveApplyListAndRevert(t *testing.T) {
	home, ids := proposed(t)
	jobs, pando, router := ids["jobs"], ids["pando"], ids["router"]

	code, out, errs := runImproveSub(t, home, "list")
	if code != 0 || !strings.Contains(out, jobs+"  proposed") || !strings.Contains(out, pando+"  proposed") || strings.Contains(out, router) {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	code, out, errs = runImproveSub(t, home, "apply", jobs)
	if code != 0 || !strings.Contains(out, "applied "+jobs) || !strings.Contains(out, "small-m") {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	// A group that did not pass has no proposal to apply.
	if code, _, errs := runImproveSub(t, home, "apply", router); code != 1 || !strings.Contains(errs, "no proposal") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	rs, err := callimprove.ReadRules(home)
	if err != nil || len(rs.Rules) != 1 || rs.Rules[0].BaseURL == "" || rs.Rules[0].ToModel != "small-m" || rs.Rules[0].Kind != "structured" {
		t.Fatalf("rules %+v %v", rs, err)
	}
	code, out, _ = runImproveSub(t, home, "list", "--json")
	var list struct {
		Rules     []callimprove.Rule `json:"rules"`
		Proposals []struct {
			Group string `json:"group"`
			State string `json:"state"`
		} `json:"proposals"`
	}
	if err := json.Unmarshal([]byte(out), &list); code != 0 || err != nil || len(list.Rules) != 1 || len(list.Proposals) != 2 {
		t.Fatalf("exit %d %v: %s", code, err, out)
	}
	states := map[string]string{}
	for _, p := range list.Proposals {
		states[p.Group] = p.State
	}
	if states[jobs] != "applied" || states[pando] != "proposed" {
		t.Fatalf("states %v", states)
	}
	// Revert works whatever self_improve says: turning a rule off is
	// always safe.
	turnSelfImprove(t, home, false)
	code, out, errs = runImproveSub(t, home, "revert", jobs)
	if code != 0 || !strings.Contains(out, "reverted "+jobs) {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	code, out, _ = runImproveSub(t, home, "list")
	if code != 0 || !strings.Contains(out, jobs+"  reverted") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if code, _, errs := runImproveSub(t, home, "revert", jobs); code != 1 || !strings.Contains(errs, "no rule") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	// Bad use is a usage error.
	for _, args := range [][]string{{"apply"}, {"apply", jobs, pando}, {"revert"}, {"list", "x"}} {
		if code, _, _ := runImproveSub(t, home, args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestImproveListShowsADemotion(t *testing.T) {
	home, ids := proposed(t)
	if code, _, errs := runImproveSub(t, home, "apply", ids["jobs"]); code != 0 {
		t.Fatal(errs)
	}
	book := callimprove.NewBook(home, nil, nil)
	rs, _ := callimprove.ReadRules(home)
	r := rs.Rules[0]
	rt, ok := book.Route(r.Caller, r.Template, r.Model)
	if !ok {
		t.Fatal("no route")
	}
	book.Judge(rt, allotment.Answer{Output: `{"a":1}`}, 200, allotment.Answer{Output: `{"a":2}`}, 200)
	code, out, _ := runImproveSub(t, home, "list")
	if code != 0 || !strings.Contains(out, ids["jobs"]+"  demoted: 1 miss(es) in the last 1 check(s)") || !strings.Contains(out, "shadows 0 of 1 passed") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// The door command reads the applied rules of the data home.
func TestTheDoorCommandFollowsTheAppliedRules(t *testing.T) {
	e := doorEnv(t, "")
	e.env["OPENDAISUGI_HOME"] = t.TempDir()
	cfg := allotment.DefaultConfig()
	cfg.RecordDoors = map[string]allotment.RecordDoorConfig{"bifrost": {Upstream: "https://bifrost.example", Listen: "127.0.0.1:11440"}}
	door, _, err := e.allotDoor(cfg, []string{"--record", "bifrost"})
	if err != nil {
		t.Fatal(err)
	}
	defer door.Recorder.Close()
	if door.Rules == nil || door.Self != "http://127.0.0.1:11440" {
		t.Fatalf("rules %v, self %q", door.Rules, door.Self)
	}
}
