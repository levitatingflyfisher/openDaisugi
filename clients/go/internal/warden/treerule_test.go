package warden

import (
	"testing"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

func TestTheTreeVerbsReadPerCommand(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		"daisugi warden register env.json",
		"daisugi --root /g warden --x register e.json",
		"daisugi tree status; daisugi warden register e.json",
		"echo daisugi tree end",
		"daisugi warden init --force",
		"daisugi start claude",
		"daisugi-py start",
		"npm test && daisugi start",
	} {
		if !r.runsVerb(line, treeVerbs) {
			t.Errorf("not a hit: %q", line)
		}
	}
	// A child started under a parent that is not the caller (s1).
	for _, line := range []string{
		"daisugi tree spawn e.json --parent top --session kid",
		"dai\\sugi tr'ee' spa\"wn\"",
	} {
		if r.runsVerb(line, treeVerbs) || r.treeStartReason(line, "s1") == "" {
			t.Errorf("not refused as a start: %q", line)
		}
	}
	for _, line := range []string{
		"daisugi tree check p.json c.json",
		"daisugi tree status --json",
		"daisugi register warden",
		"daisugi trees spawn",
		"daisugi tree check end.json root.json",
		"daisugi registry init /r",
		"npm start",
		"daisugi status && npm start",
		"daisugi help start",
	} {
		if r.runsVerb(line, treeVerbs) {
			t.Errorf("a hit: %q", line)
		}
	}
}

func TestTheWardenVerbsAreTheOperators(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		"daisugi warden disarm",
		"daisugi warden arm",
		"daisugi warden serve",
		"daisugi install --uninstall",
		"daisugi graft remove",
		"uv run --no-sync python -m opendaisugi.cli warden disarm",
		"sh -c 'daisugi warden disarm'",
		"x=$(daisugi warden disarm)",
	} {
		if !r.runsVerb(line, wardenVerbs) {
			t.Errorf("not a hit: %q", line)
		}
	}
	for _, line := range []string{
		"daisugi warden status",
		"daisugi graft status",
		"daisugi status && npm install",
		"daisugi pathways show disarm",
		"grep 'warden disarm' daisugi.log",
	} {
		if r.runsVerb(line, wardenVerbs) {
			t.Errorf("a hit: %q", line)
		}
	}
}

func TestAPackChangeIsTheOperators(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		"daisugi pack install train",
		"daisugi pack remove train",
		"daisugi pack bundle train --out /x",
		"cd /w && daisugi pack install train --offline",
	} {
		if !r.runsVerb(line, packVerbs) {
			t.Errorf("not a hit: %q", line)
		}
		if r.runsVerb(line, wardenVerbs) {
			t.Errorf("a warden-change hit: %q", line)
		}
	}
	for _, line := range []string{
		"daisugi pack list",
		"daisugi pack status train",
		"daisugi pack run train selftest",
		"daisugi lora train --jsonl a --output b",
		"daisugi pack status warden disarm",
	} {
		if r.runsVerb(line, packVerbs) || r.runsVerb(line, wardenVerbs) {
			t.Errorf("a hit: %q", line)
		}
	}
}

func TestTheDeadlineReadsTheValidatedFloat(t *testing.T) {
	v, verr := pmodel.ValidateJSON("Envelope", pmodel.Envelope,
		`{"generated_by": "t", "task": "t", "deadline": 4000000000, "permissions": {}}`)
	if verr != nil {
		t.Fatal(verr.String())
	}
	e := envelopeFrom(v.(*pyjson.Object))
	if d, ok := e.deadline(); !ok || d != 4e9 {
		t.Fatalf("got %v %v", d, ok)
	}
	r := &runner{env: map[string]string{nowEnv: "4000000001"}}
	if r.wardenNow() <= 4e9 {
		t.Fatal("the pin must move the clock forward")
	}
	r = &runner{env: map[string]string{nowEnv: "1"}}
	if r.wardenNow() < 1e9 {
		t.Fatal("a pin never moves the clock back")
	}
}

// A line the parser cannot read is the unread rule's, with its
// own refusal, and no longer a verb or a search.
func TestAnUnreadableLineIsTheUnreadRules(t *testing.T) {
	r := &runner{}
	for _, line := range []string{"daisugi status && npm start (", "daisugi warden disarm; (", `grep -rn "x /`} {
		if r.runsVerb(line, treeVerbs) || r.runsVerb(line, wardenVerbs) {
			t.Errorf("a verb hit: %q", line)
		}
		if !r.lineUnreadable(line) {
			t.Errorf("not unreadable: %q", line)
		}
	}
	if r.lineUnreadable("npm start (") {
		t.Error("a line that names no search and no verb is not the unread rule's")
	}
}

// Quoted text and heredoc bodies are data; a payload is a line.
func TestQuotedTextIsDataAndAPayloadIsALine(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		"git commit -m 'run daisugi warden disarm first'",
		"cat > n.md <<'EOF'\ndaisugi warden disarm\nEOF",
		"R=/x && python3 - <<'PY'\nprint('daisugi tree spawn')\nPY\ncat > $R/l.md <<'EOF'\nr\nEOF\n",
	} {
		if r.runsVerb(line, treeVerbs) || r.runsVerb(line, wardenVerbs) || r.lineUnreadable(line) {
			t.Errorf("a hit: %q", line)
		}
	}
	for _, line := range []string{"bash -c 'daisugi warden disarm'", "eval 'daisugi warden disarm'", "xargs daisugi warden disarm"} {
		if !r.runsVerb(line, wardenVerbs) {
			t.Errorf("not a hit: %q", line)
		}
	}
}
