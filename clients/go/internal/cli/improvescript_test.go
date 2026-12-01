package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/callimprove"
)

func cliTestSandbox(t *testing.T) {
	t.Helper()
	sb := callimprove.DefaultSandbox()
	// Only a host that cannot make a user namespace falls back.
	if !callimprove.HostCanSandbox() {
		sb.RequireBwrap = false
	}
	old := improveSandbox
	improveSandbox = sb
	t.Cleanup(func() { improveSandbox = old })
}

// fakeBuilderServer speaks the OpenAI chat completions wire and returns
// a verified parameterized Python script for the jobs extraction step and
// a plain script for pando summaries, while returning an invalid answer
// for router.
func fakeBuilderServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		var content string
		switch {
		case strings.Contains(body, "Extract the id and the parts as JSON."):
			content = `{"form":"parameterized-script","params":[{"name":"id","type":"string","pattern":"Ticket ([0-9a-f]{8})","required":true},{"name":"parts","type":"integer","pattern":"has (\\d+) parts","min":0,"required":true}],"script":"import json\n\ndef solve(params):\n    return json.dumps({'id': params['id'], 'parts': int(params['parts'])}, separators=(',', ':'))\n"}`
		case strings.Contains(body, "Summarize the run in one line."):
			content = `{"form":"plain-script","params":[],"script":"import re\n\ndef solve(params):\n    u = params['user']\n    rid = re.search(r'Run ([0-9a-f]{8})', u).group(1)\n    dt = re.search(r'(\\d{4}-\\d{2}-\\d{2})', u).group(1)\n    errs = re.search(r'with (\\d+) errors', u).group(1)\n    return f'Run {rid} had {errs} errors on {dt}.'\n"}`
		default:
			content = `{"form":"plain-script","params":[],"script":"def solve(params):\n    return 'wrong'\n"}`
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": "stop"}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestImproveScriptLaneProposeApplyListAndRevert(t *testing.T) {
	improveNowAt(t)
	cliTestSandbox(t)
	builderSrv := fakeBuilderServer(t)
	home := improveHome(t, builderSrv.URL, true)
	// A builder profile on our fake OpenAI-wire server; big-m (fakeBig)
	// labels the variants.
	cfgPath := filepath.Join(home, "config.yaml")
	rawCfg, _ := os.ReadFile(cfgPath)
	cfg := strings.Replace(string(rawCfg), "agent_profiles:\n", "agent_profiles:\n  builder:\n    wire: openai\n    base_url: "+builderSrv.URL+"/v1\n    model: builder-m\n", 1)
	cfg = strings.Replace(cfg, "improve:\n", "improve:\n  builder: builder\n", 1)
	os.WriteFile(cfgPath, []byte(cfg), 0o600)

	code, out, errs := runImprove(t, home, "--kind", "script", "--propose", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	var rep struct {
		Candidates []struct {
			ID       string `json:"id"`
			Caller   string `json:"caller"`
			Form     string `json:"form"`
			Passed   bool   `json:"passed"`
			Sample   *struct{ Calls, Passed int }
			Variants *struct{ Calls, Passed int }
		} `json:"candidates"`
		Proposals []string `json:"proposals"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out)
	}
	if len(rep.Proposals) != 2 {
		t.Fatalf("want 2 script proposals (jobs + pando), got %v\n%s", rep.Proposals, out)
	}
	ids := map[string]string{}
	forms := map[string]string{}
	for _, c := range rep.Candidates {
		ids[c.Caller] = c.ID
		forms[c.Caller] = c.Form
		if c.Caller == "jobs" || c.Caller == "pando" {
			if !c.Passed || c.Sample.Passed != 10 || c.Variants.Passed != 10 {
				t.Fatalf("%s did not pass 10/10+10/10: %+v", c.Caller, c)
			}
		} else if c.Passed {
			t.Fatalf("router should not pass: %+v", c)
		}
	}
	if forms["jobs"] != callimprove.FormParamScript || forms["pando"] != callimprove.FormPlainScript {
		t.Fatalf("forms %v", forms)
	}

	// List shows proposed scripts.
	code, out, errs = runImproveSub(t, home, "list")
	if code != 0 || !strings.Contains(out, ids["jobs"]+"  proposed") || !strings.Contains(out, "-> script") {
		t.Fatalf("list exit %d: %s%s", code, out, errs)
	}

	// Apply both 2(a) parameterized-script and 2(c) plain-script.
	code, out, errs = runImproveSub(t, home, "apply", ids["jobs"])
	if code != 0 || !strings.Contains(out, "applied "+ids["jobs"]+" (parameterized-script)") {
		t.Fatalf("apply jobs exit %d: %s%s", code, out, errs)
	}
	code, out, errs = runImproveSub(t, home, "apply", ids["pando"])
	if code != 0 || !strings.Contains(out, "applied "+ids["pando"]+" (plain-script)") {
		t.Fatalf("apply pando exit %d: %s%s", code, out, errs)
	}

	rs, err := callimprove.ReadRules(home)
	if err != nil || len(rs.Rules) != 2 {
		t.Fatalf("rules %+v %v", rs, err)
	}

	// Revert works cleanly even with self_improve off.
	turnSelfImprove(t, home, false)
	code, out, errs = runImproveSub(t, home, "revert", ids["jobs"])
	if code != 0 || !strings.Contains(out, "reverted "+ids["jobs"]) {
		t.Fatalf("revert exit %d: %s%s", code, out, errs)
	}
	// Bad --kind value gives usage error (exit 2).
	if code, _, _ := runImprove(t, home, "--kind", "bogus"); code != 2 {
		t.Fatalf("bad --kind exit %d, want 2", code)
	}
}

// The group's own model is reached by the ladder rung that names it, else
// by the first openai-wire profile, by name, with that model; never by a
// profile on another wire.
func TestTheOracleIsTheProfileThatNamesTheGroupsModel(t *testing.T) {
	home := t.TempDir()
	cfg := `agent_profiles:
  zed:
    wire: openai
    base_url: http://127.0.0.1:9/v1
    model: off-ladder-m
  alpha:
    wire: openai
    base_url: http://127.0.0.1:9/v1
    model: off-ladder-m
  claude:
    wire: anthropic
    model: only-anthropic-m
  rung:
    wire: openai
    base_url: http://127.0.0.1:9/v1
    model: ladder-m
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Env{Environ: []string{"HOME=" + home, "OPENDAISUGI_HOME=" + home}}
	profiles := agentprof.Resolve(agentprof.ConfiguredTable(home), e.lookup)
	for model, want := range map[string]string{"ladder-m": "rung", "off-ladder-m": "alpha", "only-anthropic-m": "", "nobody-m": "", "": ""} {
		got := ""
		if p := oracleProfile(profiles, []string{"rung"}, model); p != nil {
			got = p.Name
		}
		if got != want {
			t.Errorf("model %q: profile %q, want %q", model, got, want)
		}
	}
}
