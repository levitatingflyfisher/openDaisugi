package callimprove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/fence"
)

// Sandboxed execution for verified ADR-0036 2(a) and 2(c) Python scripts.
//
// Defense in depth (fail closed at every layer):
//  1. SHA-256 integrity verification before every load and run.
//  2. Go static check + Python AST validator: pure-stdlib allowlist only,
//     no network/filesystem/process/dynamic-code imports, no private or
//     dunder attribute access, no forbidden builtins, requires def solve.
//  3. Bubblewrap isolation (fence.BwrapPath --unshare-all --unshare-net
//     --disable-userns --cap-drop ALL --ro-bind /usr /usr --tmpfs /tmp)
//     wrapping python3 -I -S -E with empty environment (zero host secrets).
//     If RequireBwrap is true (the production default) and bwrap is
//     missing or fails, execution refuses closed.
//  4. Hard CPU, memory (RLIMIT_AS), file size (RLIMIT_FSIZE=0), wall
//     clock timeout, and stdout byte caps.

const (
	// MaxScriptBytes caps synthesized script source size.
	MaxScriptBytes = 32 << 10
	// DefaultScriptTimeout caps wall-clock execution of one script call.
	DefaultScriptTimeout = 2 * time.Second
	// DefaultScriptCPUSeconds caps CPU time inside the sandbox.
	DefaultScriptCPUSeconds = 2
	// DefaultScriptMemoryBytes caps virtual address space inside the sandbox.
	DefaultScriptMemoryBytes = 256 << 20
	// DefaultScriptOutputCap caps stdout bytes read from the sandbox.
	DefaultScriptOutputCap = 256 << 10
	// DefaultPythonPath is the system python3 binary used inside bwrap.
	DefaultPythonPath = "/usr/bin/python3"
)

// AllowedStdlib lists the pure-stdlib Python modules a verified script
// may import. Anything outside this allowlist is rejected at both the Go
// pre-check and the Python AST check.
var AllowedStdlib = map[string]bool{
	"base64":      true,
	"bisect":      true,
	"calendar":    true,
	"collections": true,
	"datetime":    true,
	"decimal":     true,
	"enum":        true,
	"fractions":   true,
	"functools":   true,
	"hashlib":     true,
	"heapq":       true,
	"itertools":   true,
	"json":        true,
	"math":        true,
	"operator":    true,
	"re":          true,
	"statistics":  true,
	"string":      true,
	"textwrap":    true,
	"typing":      true,
	"unicodedata": true,
}

var (
	defSolveRe  = regexp.MustCompile(`(?m)^def\s+solve\s*\(`)
	importRe    = regexp.MustCompile(`(?m)^\s*import\s+(.+)$`)
	fromImportR = regexp.MustCompile(`(?m)^\s*from\s+([A-Za-z0-9_.]+)\s+import\b`)
	forbiddenRe = regexp.MustCompile(`\b(__import__|eval|exec|compile|open|breakpoint|input|globals|locals|vars|getattr|setattr|delattr)\s*\(`)
	dunderRe    = regexp.MustCompile(`\.[_][A-Za-z0-9_]*`)
)

// ScriptSHA256 returns the lowercase hex SHA-256 digest of script bytes.
func ScriptSHA256(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

// VerifyScriptDigest checks that source matches wantSHA256 (fail closed).
func VerifyScriptDigest(source, wantSHA256 string) error {
	if wantSHA256 == "" {
		return errors.New("script digest is empty")
	}
	if got := ScriptSHA256(source); got != wantSHA256 {
		return fmt.Errorf("script SHA-256 mismatch: got %s, want %s", got, wantSHA256)
	}
	return nil
}

// CheckScriptPurity performs the fast Go-side fail-closed static check
// before any script is persisted or passed to the Python AST check.
func CheckScriptPurity(source string) error {
	if strings.TrimSpace(source) == "" {
		return errors.New("script source is empty")
	}
	if len(source) > MaxScriptBytes {
		return fmt.Errorf("script exceeds %d bytes", MaxScriptBytes)
	}
	if !defSolveRe.MatchString(source) {
		return errors.New("script must define a top-level solve(params) function")
	}
	if m := forbiddenRe.FindString(source); m != "" {
		return fmt.Errorf("script calls forbidden builtin %q", strings.TrimSpace(m))
	}
	if m := dunderRe.FindString(source); m != "" {
		return fmt.Errorf("script accesses private or dunder attribute %q", m)
	}
	for _, m := range importRe.FindAllStringSubmatch(source, -1) {
		for _, part := range strings.Split(m[1], ",") {
			mod := strings.Fields(strings.TrimSpace(part))
			if len(mod) == 0 {
				continue
			}
			root := strings.SplitN(mod[0], ".", 2)[0]
			if !AllowedStdlib[root] {
				return fmt.Errorf("script imports disallowed module %q", mod[0])
			}
		}
	}
	for _, m := range fromImportR.FindAllStringSubmatch(source, -1) {
		root := strings.SplitN(m[1], ".", 2)[0]
		if !AllowedStdlib[root] {
			return fmt.Errorf("script imports disallowed module %q", m[1])
		}
	}
	return nil
}

// Sandbox configures isolated execution of verified scripts.
type Sandbox struct {
	BwrapPath    string
	PythonPath   string
	Timeout      time.Duration
	CPUSeconds   int
	MemoryBytes  int64
	OutputCap    int
	RequireBwrap bool
}

// DefaultSandbox returns the production fail-closed sandbox configuration.
func DefaultSandbox() *Sandbox {
	return &Sandbox{
		BwrapPath:    fence.BwrapPath,
		PythonPath:   DefaultPythonPath,
		Timeout:      DefaultScriptTimeout,
		CPUSeconds:   DefaultScriptCPUSeconds,
		MemoryBytes:  DefaultScriptMemoryBytes,
		OutputCap:    DefaultScriptOutputCap,
		RequireBwrap: true,
	}
}

func (s *Sandbox) normalized() Sandbox {
	d := *DefaultSandbox()
	if s == nil {
		return d
	}
	out := *s
	if out.BwrapPath == "" {
		out.BwrapPath = d.BwrapPath
	}
	if out.PythonPath == "" {
		out.PythonPath = d.PythonPath
	}
	if out.Timeout <= 0 {
		out.Timeout = d.Timeout
	}
	if out.CPUSeconds <= 0 {
		out.CPUSeconds = d.CPUSeconds
	}
	if out.MemoryBytes <= 0 {
		out.MemoryBytes = d.MemoryBytes
	}
	if out.OutputCap <= 0 {
		out.OutputCap = d.OutputCap
	}
	return out
}

// BwrapArgs constructs the bubblewrap command arguments isolating the
// Python runner with no network, empty /tmp, read-only system libs, and
// dropped capabilities.
func (s *Sandbox) BwrapArgs() []string {
	cfg := s.normalized()
	return []string{
		"--unshare-all",
		// --unshare-all only tries a user namespace; --disable-userns
		// needs one asked for outright, or bwrap refuses every call.
		"--unshare-user",
		"--unshare-net",
		"--disable-userns",
		"--die-with-parent",
		"--cap-drop", "ALL",
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/bin", "/bin",
		"--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--tmpfs", "/tmp",
		"--chdir", "/tmp",
		"--",
		cfg.PythonPath, "-I", "-S", "-E", "-c", sandboxHarness,
	}
}

// sandboxHarness runs inside python3 -I -S -E. It parses the candidate
// script with ast.parse, enforces the pure-stdlib allowlist and forbids
// private/dunder attributes and unsafe builtins, applies OS rlimits
// (CPU, FSIZE=0, AS), executes solve(params) inside a stripped builtins
// namespace, and writes a single JSON object to stdout.
const sandboxHarness = `
import ast, json, resource, sys

ALLOWED = {
    "base64", "bisect", "calendar", "collections", "datetime", "decimal",
    "enum", "fractions", "functools", "hashlib", "heapq", "itertools",
    "json", "math", "operator", "re", "statistics", "string", "textwrap",
    "typing", "unicodedata",
}

FORBIDDEN_NAMES = {
    "__import__", "eval", "exec", "compile", "open", "breakpoint", "input",
    "globals", "locals", "vars", "getattr", "setattr", "delattr", "memoryview",
    "__builtins__", "__loader__", "__spec__", "__file__",
}

def check_ast(src):
    tree = ast.parse(src, mode="exec")
    has_solve = False
    for node in ast.walk(tree):
        if isinstance(node, ast.FunctionDef) and node.name == "solve":
            has_solve = True
        elif isinstance(node, ast.Import):
            for alias in node.names:
                root = alias.name.split(".", 1)[0]
                if root not in ALLOWED:
                    raise ValueError(f"disallowed import: {alias.name}")
        elif isinstance(node, ast.ImportFrom):
            if node.level != 0 or not node.module:
                raise ValueError("relative import disallowed")
            root = node.module.split(".", 1)[0]
            if root not in ALLOWED:
                raise ValueError(f"disallowed import: {node.module}")
        elif isinstance(node, ast.Attribute):
            if node.attr.startswith("_"):
                raise ValueError(f"disallowed attribute: {node.attr}")
        elif isinstance(node, ast.Name):
            if node.id in FORBIDDEN_NAMES:
                raise ValueError(f"disallowed name: {node.id}")
    if not has_solve:
        raise ValueError("missing solve(params) function")

def safe_import(name, globals=None, locals=None, fromlist=(), level=0):
    if level != 0:
        raise ImportError("relative imports disallowed")
    root = name.split(".", 1)[0]
    if root not in ALLOWED:
        raise ImportError(f"module disallowed: {name}")
    return __import__(name, globals, locals, fromlist, 0)

SAFE_BUILTINS = {
    "__import__": safe_import,
    "abs": abs, "all": all, "any": any, "bin": bin, "bool": bool,
    "chr": chr, "dict": dict, "divmod": divmod, "enumerate": enumerate,
    "filter": filter, "float": float, "format": format, "frozenset": frozenset,
    "hex": hex, "int": int, "isinstance": isinstance, "len": len, "list": list,
    "map": map, "max": max, "min": min, "oct": oct, "ord": ord, "pow": pow,
    "range": range, "repr": repr, "reversed": reversed, "round": round,
    "set": set, "slice": slice, "sorted": sorted, "str": str, "sum": sum,
    "tuple": tuple, "zip": zip,
    "Exception": Exception, "ValueError": ValueError, "TypeError": TypeError,
    "KeyError": KeyError, "IndexError": IndexError, "ZeroDivisionError": ZeroDivisionError,
}

def main():
    payload = json.loads(sys.stdin.read())
    src = payload["source"]
    params = payload.get("params") or {}
    cpu_s = int(payload.get("cpu_seconds") or 2)
    mem_b = int(payload.get("memory_bytes") or (256 << 20))
    check_ast(src)
    resource.setrlimit(resource.RLIMIT_CPU, (cpu_s, cpu_s))
    resource.setrlimit(resource.RLIMIT_FSIZE, (0, 0))
    resource.setrlimit(resource.RLIMIT_AS, (mem_b, mem_b))
    ns = {"__builtins__": SAFE_BUILTINS}
    exec(compile(src, "<script>", "exec"), ns, ns)
    fn = ns.get("solve")
    if not callable(fn):
        raise ValueError("solve is not callable")
    res = fn(params)
    if res is None:
        raise ValueError("solve returned None")
    out = {"ok": True, "output": "", "tool_calls": []}
    if isinstance(res, str):
        out["output"] = res
    elif isinstance(res, dict) and ("output" in res or "tool_calls" in res) and set(res.keys()) <= {"output", "tool_calls", "stop"}:
        if res.get("output") is not None:
            out["output"] = res["output"] if isinstance(res["output"], str) else json.dumps(res["output"], separators=(",", ":"))
        if isinstance(res.get("tool_calls"), list):
            for tc in res["tool_calls"]:
                args = tc.get("arguments", "")
                if not isinstance(args, str):
                    args = json.dumps(args, separators=(",", ":"))
                out["tool_calls"].append({"name": str(tc["name"]), "arguments": args})
        if isinstance(res.get("stop"), str):
            out["stop"] = res["stop"]
    else:
        out["output"] = json.dumps(res, separators=(",", ":"))
    sys.stdout.write(json.dumps(out))

try:
    main()
except Exception as e:
    sys.stdout.write(json.dumps({"ok": False, "error": str(e)}))
`

// HostCanSandbox reports whether bwrap can make an unprivileged user
// namespace on this host, with the smallest possible command. It asks the
// host alone, never whether a sandbox of ours ran: a test that falls back
// when HostCanSandbox is false still fails when our own arguments are
// wrong.
func HostCanSandbox() bool {
	if _, err := os.Stat(fence.BwrapPath); err != nil {
		return false
	}
	cmd := exec.Command(fence.BwrapPath, "--unshare-user", "--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64",
		"--", DefaultPythonPath, "-I", "-S", "-E", "-c", "pass")
	return cmd.Run() == nil
}

// RunScript verifies source's SHA-256 (when wantSHA256 != "") and static
// purity, then executes solve(params) inside the strict offline sandbox.
func (s *Sandbox) RunScript(ctx context.Context, source, wantSHA256 string, params map[string]any) (allotment.Answer, error) {
	cfg := s.normalized()
	if wantSHA256 != "" {
		if err := VerifyScriptDigest(source, wantSHA256); err != nil {
			return allotment.Answer{}, err
		}
	}
	if err := CheckScriptPurity(source); err != nil {
		return allotment.Answer{}, err
	}
	if params == nil {
		params = map[string]any{}
	}
	inBytes, err := json.Marshal(map[string]any{
		"source":       source,
		"params":       params,
		"cpu_seconds":  cfg.CPUSeconds,
		"memory_bytes": cfg.MemoryBytes,
	})
	if err != nil {
		return allotment.Answer{}, err
	}
	rctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	var cmd *exec.Cmd
	if cfg.RequireBwrap {
		if _, err := os.Stat(cfg.BwrapPath); err != nil {
			return allotment.Answer{}, fmt.Errorf("script sandbox requires bwrap at %s: %w", cfg.BwrapPath, err)
		}
		cmd = exec.CommandContext(rctx, cfg.BwrapPath, cfg.BwrapArgs()...)
	} else {
		// Isolated Python runner (no bwrap namespace, used only when an outer
		// test sandbox already blocks nested user namespaces). Still enforces
		// AST check, stripped builtins, empty env, -I -S -E, and OS rlimits.
		dir, derr := os.MkdirTemp("", "daisugi-script-*")
		if derr != nil {
			return allotment.Answer{}, derr
		}
		_ = os.Chmod(dir, 0o500)
		defer func() {
			_ = os.Chmod(dir, 0o700)
			_ = os.RemoveAll(dir)
		}()
		cmd = exec.CommandContext(rctx, cfg.PythonPath, "-I", "-S", "-E", "-c", sandboxHarness)
		cmd.Dir = dir
	}
	cmd.Env = []string{"LC_ALL=C", "PYTHONDONTWRITEBYTECODE=1"}
	cmd.Stdin = bytes.NewReader(inBytes)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stdout, stderr limitedBuffer
	stdout.limit = cfg.OutputCap
	stderr.limit = 4 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return allotment.Answer{}, fmt.Errorf("sandbox failed to start: %w", err)
	}
	waitErr := cmd.Wait()
	if rctx.Err() != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return allotment.Answer{}, fmt.Errorf("script timed out after %s", cfg.Timeout)
	}
	if stdout.overflow {
		return allotment.Answer{}, fmt.Errorf("script output exceeded %d bytes", cfg.OutputCap)
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return allotment.Answer{}, fmt.Errorf("sandbox exited with error: %s", msg)
	}
	var res struct {
		OK        bool                 `json:"ok"`
		Output    string               `json:"output"`
		ToolCalls []allotment.ToolCall `json:"tool_calls"`
		Stop      string               `json:"stop"`
		Error     string               `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return allotment.Answer{}, fmt.Errorf("sandbox returned invalid JSON: %v", err)
	}
	if !res.OK {
		if res.Error == "" {
			res.Error = "script failed"
		}
		return allotment.Answer{}, errors.New(res.Error)
	}
	zero := 0
	return allotment.Answer{
		Output:    res.Output,
		ToolCalls: res.ToolCalls,
		Stop:      res.Stop,
		TokensIn:  &zero,
		TokensOut: &zero,
	}, nil
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit > 0 && l.buf.Len()+len(p) > l.limit {
		l.overflow = true
		rem := l.limit - l.buf.Len()
		if rem > 0 {
			_, _ = l.buf.Write(p[:rem])
		}
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *limitedBuffer) Bytes() []byte  { return l.buf.Bytes() }
func (l *limitedBuffer) String() string { return l.buf.String() }

// Ensure io.Writer compliance.
var _ io.Writer = (*limitedBuffer)(nil)
