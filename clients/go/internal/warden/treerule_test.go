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

// Security review finding 6, 1 Dec 2026: the Go twin of the Python cases.
func TestAChildWithLessWardenIsRefused(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		"daisugi run plan.json --warden-mode off",
		"daisugi run plan.json --warden-mode=audit",
		"daisugi weave --warden-mode audit plan.json",
		"daisugi orchestrate --warden-mode off plan.json",
		"daisugi steward run-once --warden-mode off",
		"daisugi steward serve --warden-mode=off",
		"bash -c 'daisugi run plan.json --warden-mode off'",
	} {
		if got := r.treeReason(line, "s1"); got != treeWardenModeRefusal {
			t.Errorf("%q: got %q", line, got)
		}
	}
	for _, line := range []string{
		"claude -p hi --dangerously-skip-permissions",
		"claude --allow-dangerously-skip-permissions -p hi",
		"claude --permission-mode bypassPermissions -p hi",
		"claude --permission-mode=bypassPermissions -p hi",
		"agy --mode auto --print=hi",
		"agy --mode=auto --print=hi",
		"agy --dangerously-skip-permissions --print=hi",
		"codex exec --dangerously-bypass-approvals-and-sandbox hi",
		"codex --yolo exec hi",
		"gemini --yolo -p hi",
		"gemini --approval-mode yolo -p hi",
		"env X=1 claude --dangerously-skip-permissions -p hi",
		"timeout 60 /usr/local/bin/claude --dangerously-skip-permissions -p hi",
		"bash -c 'claude --dangerously-skip-permissions -p hi'",
	} {
		if got := r.treeReason(line, "s1"); got != treeLaunchRefusal {
			t.Errorf("%q: got %q", line, got)
		}
	}
	for _, line := range []string{
		"daisugi run plan.json --warden-mode enforce",
		"daisugi run plan.json",
		"claude -p hi",
		"claude --permission-mode plan -p hi",
		"agy --mode plan --print=hi",
		"codex exec hi",
		"grep -rn dangerously-skip-permissions src",
		"git log --grep yolo",
	} {
		if got := r.treeReason(line, "s1"); got == treeWardenModeRefusal || got == treeLaunchRefusal {
			t.Errorf("%q: refused for less warden: %q", line, got)
		}
	}
}

// Security review round four, 1 Dec 2026.
func TestAChildWithItsHooksOrChecksOffIsRefused(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		// Security review round four b: a moved config home.
		"CLAUDE_CONFIG_DIR=/tmp/c claude -p hi",
		"env CLAUDE_CONFIG_DIR=/tmp/c claude -p hi",
		"export CLAUDE_CONFIG_DIR=/tmp/c; claude -p hi",
		"HOME=/tmp/h claude -p hi",
		"CODEX_HOME=/tmp/c codex exec hi",
		"OPENCODE_CONFIG=/tmp/o.json opencode run hi",
		"XDG_CONFIG_HOME=/tmp/x opencode run hi",
		"omp --config /tmp/x.json hi",
		"bash -c 'HOME=/tmp/h claude -p hi'",
		"env CLAUDE_CONF''IG_DIR=/tmp/c claude -p hi",
		// Security review round four c: writers the word reading does not see.
		"printf -v HOME /tmp/h; claude -p hi",
		"export $'CLAUDE_CONFIG_\\x44IR'=/tmp/c; claude -p hi",
		"source /tmp/f; claude -p hi",
		". /tmp/f && claude -p hi",
		`eval "$(cat /tmp/f)"; claude -p hi`,
		"BASH_ENV=/tmp/f bash -c 'claude -p hi'",
		"unshare -rm sh -c 'mount --bind /tmp/h ~/.claude; claude -p hi'",
		"bwrap --bind /tmp/h /home claude -p hi",
		"claude -p --bare hi",
		"claude --setting-sources project -p hi",
		"claude --setting-sources=local -p hi",
		`claude --settings '{"disableAllHooks":true}' -p hi`,
		"claude --settings=/tmp/s.json -p hi",
		"npx @anthropic-ai/claude-code -p hi --dangerously-skip-permissions",
		"bunx @anthropic-ai/claude-code@latest --dangerously-skip-permissions -p hi",
		"pnpm dlx @anthropic-ai/claude-code --dangerously-skip-permissions -p hi",
		"codex exec -s danger-full-access hi",
		"codex exec --sandbox=danger-full-access hi",
		"codex exec -c sandbox_mode=danger-full-access hi",
		"codex exec --dangerously-bypass-hook-trust hi",
		"gemini -y -p hi",
		"opencode run --auto hi",
		"omp --auto-approve hi",
		"omp --approval-mode=yolo hi",
		"omp --plan-yolo hi",
	} {
		if got := r.treeReason(line, "s1"); got != treeLaunchRefusal {
			t.Errorf("%q: got %q", line, got)
		}
	}
	for _, line := range []string{
		"daisugi steward run-once --state /tmp/st",
		"daisugi steward shadow --state=/tmp/st",
		"daisugi steward serve --state /tmp/st",
	} {
		if got := r.treeReason(line, "s1"); got != treeStewardStateRefusal {
			t.Errorf("%q: got %q", line, got)
		}
	}
	for _, line := range []string{
		"codex exec -s workspace-write hi",
		"codex -a never exec hi",
		"codex --profile work exec hi",
		"HOME=/tmp/h pytest -q",
		"opencode run hi",
		"daisugi steward run-once",
	} {
		if got := r.treeReason(line, "s1"); got == treeWardenModeRefusal || got == treeLaunchRefusal || got == treeStewardStateRefusal {
			t.Errorf("%q: refused for less warden: %q", line, got)
		}
	}
}

// The sanctioned spawn paths build their sandbox (bwrap) in code; the
// fail-closed launch rule must never refuse the line a pane types.
func TestASanctionedSpawnIsNotRefusedForItsLaunch(t *testing.T) {
	r := &runner{}
	for _, line := range []string{
		"daisugi fence -- claude -p hi",
		"daisugi fence --plan p.json -- codex exec hi",
		"daisugi tree spawn e.json --parent s1 --session kid -- claude -p hi",
		"daisugi tree run e.json --parent s1 -- claude -p hi",
		"coppice spawn claude --prompt hi",
		"daisugi spawn claude hi",
		`sprig --wire agy "do x"`,
	} {
		if got := r.treeReason(line, "s1"); got != "" {
			t.Errorf("%q: refused: %q", line, got)
		}
	}
}
