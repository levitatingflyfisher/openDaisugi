package cli

import (
	"strings"
	"testing"

	"daisugi-verify/internal/verify"
)

const mcpInit = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
	`"capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n"

// A Z3 check that does not finish makes verify_plan answer not ok, with
// the z3 violation (fail closed), where the oracle's lenient verify keeps
// it as a warning.
func TestMCPVerifyPlanZ3UnknownFailsClosed(t *testing.T) {
	old := verifyPlan
	defer func() { verifyPlan = old }()
	verifyPlan = func(verify.ActionPlan, verify.Envelope, verify.VerifyOptions) verify.VerifyResultGo {
		return verify.VerifyResultGo{OK: true, Timeouts: []string{"Z3 returned unknown"}}
	}
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"verify_plan","arguments":` +
		`{"plan":{"source":"s","task":"t","steps":[{"id":"a","type":"shell","command":"ls"}]},` +
		`"envelope":{"generated_by":"g","task":"t","permissions":{"shell":true,"shell_allowlist":["ls"]}}}}}` + "\n"
	code, out, errs := run(t, t.TempDir(), mcpInit+call, "mcp", "serve")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, `"ok":false`) || !strings.Contains(last, `"stage":"z3"`) ||
		!strings.Contains(last, "Z3 returned unknown") {
		t.Fatal(last)
	}
}

// The server reports the binary's own version, the one --version prints,
// and not the MCP SDK's.
func TestMCPServerInfoVersionIsTheBinarys(t *testing.T) {
	old := Version
	defer func() { Version = old }()
	Version = "9.8.7-test"
	code, out, errs := run(t, t.TempDir(), mcpInit, "mcp", "serve")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if !strings.Contains(out, `"serverInfo":{"name":"opendaisugi","version":"9.8.7-test"}`) {
		t.Fatal(out)
	}
}

// A request this binary does not answer the oracle's way gets a JSON-RPC
// error that says so, and the server goes on.
func TestMCPUnportedMethodIsRefused(t *testing.T) {
	req := `{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"http://a/%41"}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"ping"}` + "\n"
	code, out, _ := run(t, t.TempDir(), mcpInit+req, "mcp", "serve")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 3 || !strings.Contains(lines[1], `"code":-32000`) ||
		!strings.Contains(lines[1], "is not in this binary yet.") || lines[2] != `{"jsonrpc":"2.0","id":3,"result":{}}` {
		t.Fatalf("exit %d: %q", code, out)
	}
}

func TestMCPServeLeanFlagAndEnvShrinkToolsListAndKeepCallBehavior(t *testing.T) {
	listReq := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	callReq := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"pathway_stats","arguments":{}}}` + "\n"

	home1 := t.TempDir()
	code1, stdOut, errs1 := run(t, home1, mcpInit+listReq+callReq, "mcp", "serve")
	if code1 != 0 {
		t.Fatalf("std exit %d: %s", code1, errs1)
	}
	home2 := t.TempDir()
	code2, leanOut, errs2 := run(t, home2, mcpInit+listReq+callReq, "mcp", "serve", "--mcp-lean")
	if code2 != 0 {
		t.Fatalf("lean exit %d: %s", code2, errs2)
	}
	stdLines := strings.Split(strings.TrimSpace(stdOut), "\n")
	leanLines := strings.Split(strings.TrimSpace(leanOut), "\n")
	if len(stdLines) != 3 || len(leanLines) != 3 {
		t.Fatalf("want 3 lines each, got %d and %d", len(stdLines), len(leanLines))
	}
	if len(leanLines[1]) >= len(stdLines[1]) {
		t.Fatalf("--mcp-lean tools/list (%d B) must be smaller than standard (%d B)", len(leanLines[1]), len(stdLines[1]))
	}
	t.Logf("daisugi mcp serve tools/list: %d B -> %d B (-%d B)", len(stdLines[1]), len(leanLines[1]), len(stdLines[1])-len(leanLines[1]))
	if stdLines[2] != leanLines[2] {
		t.Fatalf("pathway_stats call diverged: std=%s lean=%s", stdLines[2], leanLines[2])
	}

	// DAISUGI_MCP_LEAN=1 activates the same lean output without the CLI flag.
	home3 := t.TempDir()
	var envOutBuf, envErrBuf strings.Builder
	code3 := Main(&Env{
		Args:    []string{"mcp", "serve"},
		Stdin:   strings.NewReader(mcpInit + listReq),
		Stdout:  &envOutBuf,
		Stderr:  &envErrBuf,
		Environ: []string{"HOME=" + home3, "PATH=/nonexistent", "DAISUGI_MCP_LEAN=1"},
	})
	if code3 != 0 {
		t.Fatalf("env exit %d: %s", code3, envErrBuf.String())
	}
	envLines := strings.Split(strings.TrimSpace(envOutBuf.String()), "\n")
	if len(envLines) != 2 || envLines[1] != leanLines[1] {
		t.Fatalf("DAISUGI_MCP_LEAN=1 mismatch:\nenv=%s\nflag=%s", envLines[1], leanLines[1])
	}
}
