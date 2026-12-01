package warden

import (
	"fmt"
	"os"
	"strings"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/shell"
	"daisugi-verify/internal/verify"
)

// violation is models.Violation.
type violation struct {
	Stage       string
	Message     string
	Detail      *pyjson.Object
	Remediation any // string or nil
}

func (v violation) obj() *pyjson.Object {
	return pyjson.NewObject().
		Set("stage", v.Stage).
		Set("message", v.Message).
		Set("detail", v.Detail).
		Set("suggested_remediation", v.Remediation)
}

func kv(pairs ...any) *pyjson.Object {
	o := pyjson.NewObject()
	for i := 0; i+1 < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

const maxInterpreterDepth = 4

var (
	sanctionedWriteSinks  = map[string]bool{"/dev/null": true, "/dev/stdout": true, "/dev/stderr": true}
	sanctionedReadSources = map[string]bool{"/dev/null": true, "/dev/stdin": true}
)

func depthSuffix(depth int) string {
	if depth == 0 {
		return ""
	}
	return fmt.Sprintf(" (inside interpreter at depth %d)", depth)
}

// verifyRecord is verify.verify(plan, envelope, strict=None) for the
// one-step plan the warden builds from a record, for envelopes with no
// invariants, postconditions or robotics bounds. The two Z3 stages it
// runs are ground constraints, decided here by inspection.
func (r *runner) verifyRecord(rec *record, env *envelope) []violation {
	const step = "s0"
	var vs []violation
	switch rec.StepType {
	case "shell":
		if !env.Shell {
			return []violation{{Stage: "permissions",
				Message: fmt.Sprintf("Step '%s' requires shell but envelope forbids it", step),
				Detail:  kv("step", step)}}
		}
		vs = r.checkShellCommand(rec.Command, step, env, 0)
		// A head the allowlist refused already denies the step; naming its
		// files too would only repeat it.
		if !hasHeadViolation(vs) {
			accesses := r.checkShellAccesses(rec.Command, step, env)
			if r.fenced() {
				// The kernel fence is the file boundary (ADR-0028).
				for _, a := range accesses {
					// The fence does not limit the network, so /dev/tcp and
					// /dev/udp still decide (ADR-0028).
					if verify.NamesNetDevice(a.Message) {
						vs = append(vs, a)
					} else {
						r.fenceEnforced = append(r.fenceEnforced, a.Message)
					}
				}
			} else {
				vs = append(vs, accesses...)
			}
		}
	case "network":
		vs = checkNetwork(rec, step, env)
	case "file_read":
		if !r.pathMatches(rec.Path, env.FileRead) {
			vs = append(vs, violation{Stage: "permissions",
				Message: fmt.Sprintf("Step '%s' file_read path '%s' not permitted by file_read %s",
					step, rec.Path, pyjson.ReprList(env.FileRead)),
				Detail: kv("step", step, "path", rec.Path)})
		}
	case "file_write":
		if !r.pathMatches(rec.Path, env.FileWrite) {
			vs = append(vs, violation{Stage: "permissions",
				Message: fmt.Sprintf("Step '%s' file_write path '%s' not permitted by file_write %s",
					step, rec.Path, pyjson.ReprList(env.FileWrite)),
				Detail: kv("step", step, "path", rec.Path)})
		}
	case "mcp":
		vs = r.checkMCPStep(rec, env, step)
	}
	if len(vs) > 0 {
		return vs
	}
	// The two Z3 stages are ground: every term is a pinned constant, so
	// Z3 answers sat or unsat at once and never unknown. They are decided
	// here directly; z3stages_test.go asks Z3 the oracle's own formulas
	// over every combination and checks the two agree.
	if !selfConsistent(env) {
		return []violation{{Stage: "z3", Message: "Envelope is internally inconsistent",
			Detail: kv("unsat_core", "[]")}}
	}
	if !planReachable(rec.StepType, env) {
		return []violation{{Stage: "z3", Message: "Plan requirements contradict envelope permissions",
			Detail: kv("unsat_core", "[]")}}
	}
	// Stage 2b: predicate invariants and postconditions.
	if vs := r.checkPredicates(rec, env); len(vs) > 0 {
		return vs
	}
	// Stage 2c, z3_checks.check_plan_invariants: each robotics handler
	// reads only CartesianMoveStep, JointMoveStep and VLAStep targets, and
	// a warden plan holds none, so it finds nothing. Stage 3, the DAG: one
	// step with no dependencies passes.
	return nil
}

// selfConsistent is z3_checks.check_envelope_self_consistency decided
// directly: shell == perms.shell, can_write == bool(file_write), a
// non-empty allowlist asserts shell, a file_exists postcondition asserts
// can_write, and 0 < max_execution_time_s <= 3600.
func selfConsistent(env *envelope) bool {
	if len(env.ShellAllowlist) > 0 && !env.Shell {
		return false
	}
	for _, pc := range env.Postconditions {
		if pc.Type == "file_exists" && len(env.FileWrite) == 0 {
			return false
		}
	}
	return env.maxTimeIn()
}

// planReachable is z3_checks.check_plan_against_envelope decided
// directly for the warden's one step.
func planReachable(stepType string, env *envelope) bool {
	if stepType == "shell" && !env.Shell {
		return false
	}
	return !(stepType == "file_write" && len(env.FileWrite) == 0)
}

func checkNetwork(rec *record, step string, env *envelope) []violation {
	rawURL := rec.URL
	if !env.Network {
		return []violation{{Stage: "permissions",
			Message: fmt.Sprintf("Step '%s' requires network but envelope forbids it", step),
			Detail:  kv("step", step)}}
	}
	scheme, netloc := urlSplit(rawURL)
	scheme = pystr.Lower(scheme)
	if scheme != "http" && scheme != "https" {
		return []violation{{Stage: "permissions",
			Message: fmt.Sprintf("Step '%s' network URL scheme '%s' not allowed (only http/https); got %s",
				step, scheme, pyjson.Repr(rawURL)),
			Detail: kv("step", step, "scheme", scheme, "url", rawURL)}}
	}
	if len(env.NetworkHosts) > 0 {
		allowedHosts := make(map[string]bool, len(env.NetworkHosts))
		for _, h := range env.NetworkHosts {
			allowedHosts[pystr.Lower(h)] = true
		}
		_, netloc = urlSplit(rawURL)
		host := pystr.Lower(urlHostname(netloc))
		if rec.IsWebSearch && host == "web-search.invalid" {
			if rec.HasAllowedDomains && rec.AllowedDomains != nil {
				list, ok := rec.AllowedDomains.([]any)
				valid := ok
				if valid {
					for _, item := range list {
						s, isStr := item.(string)
						if !isStr || pyStrip(s) == "" {
							valid = false
							break
						}
					}
				}
				if !valid {
					return []violation{{Stage: "permissions",
						Message: fmt.Sprintf("Step '%s' WebSearch allowed_domains must be a list of non-empty hostnames", step),
						Detail:  kv("step", step, "url", rawURL)}}
				}
				for _, item := range list {
					dhost := pystr.Lower(pyStrip(item.(string)))
					if !allowedHosts[dhost] {
						return []violation{{Stage: "permissions",
							Message: fmt.Sprintf("Step '%s' network host '%s' not in network_hosts allowlist %s",
								step, dhost, pyjson.ReprList(env.NetworkHosts)),
							Detail: kv("step", step, "host", dhost, "url", rawURL)}}
					}
				}
			}
			return nil
		}
		if !allowedHosts[host] {
			return []violation{{Stage: "permissions",
				Message: fmt.Sprintf("Step '%s' network host '%s' not in network_hosts allowlist %s",
					step, host, pyjson.ReprList(env.NetworkHosts)),
				Detail: kv("step", step, "host", host, "url", rawURL)}}
		}
	}
	return nil
}

func isAlphaByte(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// shellHead is verify._extract_shell_head.
func shellHead(stripped string) (string, bool) {
	if stripped == "" || strings.HasPrefix(stripped, "#") {
		return "", false
	}
	// Split by shell rules, as ParseInterpreter does (O13); unbalanced
	// quotes fall back to whitespace words, as the oracle's
	// stripped.split() does.
	tokens, err := verify.ShlexSplit(stripped)
	if err != nil {
		tokens = pySplit(stripped)
	}
	i := 0
	for i < len(tokens) && isEnvAssign(tokens[i]) {
		i++
	}
	if i < len(tokens) {
		return tokens[i], true
	}
	return "", false
}

// isEnvAssign is verify._ENV_ASSIGN_RE.match.
func isEnvAssign(tok string) bool {
	if tok == "" {
		return false
	}
	c := tok[0]
	if !(isAlphaByte(c) || c == '_') {
		return false
	}
	for i := 1; i < len(tok); i++ {
		c := tok[i]
		if c == '=' {
			return true
		}
		if !(isAlphaByte(c) || c == '_' || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return false
}

// checkShellCommand is verify._check_shell_command.
func (r *runner) checkShellCommand(command, step string, env *envelope, depth int) []violation {
	if depth > maxInterpreterDepth {
		return []violation{{Stage: "permissions",
			Message: fmt.Sprintf("Step '%s' interpreter recursion exceeded max depth %d", step, maxInterpreterDepth),
			Detail:  kv("step", step, "command", command, "depth", depth)}}
	}
	stripped := pyStrip(command)
	if stripped == "" {
		return nil
	}
	if badEnvs := findDangerousEnvAssignments(stripped); len(badEnvs) > 0 {
		names := strings.Join(badEnvs, ", ")
		return []violation{{
			Stage: "permissions",
			Message: fmt.Sprintf("Step '%s' shell command assigns disallowed environment variable(s): %s", step, names) +
				depthSuffix(depth),
			Detail:      kv("step", step, "dangerous_env", badEnvs, "depth", depth),
			Remediation: fmt.Sprintf("Remove the %s environment assignment and invoke the command directly.", names),
		}}
	}
	if !verify.HasShellMetachar(command) {
		return r.verifySimpleCommand(stripped, step, env, depth)
	}
	refused := ""
	if env.ShellAllowDecomposition {
		// _check_shell_command runs at frame 9 in the verifier's worker
		// thread, two frames deeper per interpreter level.
		d, exc := r.decomposeAt(command, 10+2*depth)
		if exc != nil {
			panic(exc)
		}
		if d.OK {
			var vs []violation
			for _, simple := range d.Commands {
				vs = append(vs, r.verifySimpleCommand(simple, step, env, depth)...)
			}
			return vs
		}
		refused = d.Reason
	}
	detail := kv("step", step, "command", command, "depth", depth)
	if refused != "" {
		detail.Set("decomposition_refused", refused)
	}
	return []violation{{Stage: "permissions",
		Message: fmt.Sprintf("Step '%s' shell command contains dangerous metacharacters (;, |, &, `, <, >, $(, newline)", step) +
			depthSuffix(depth),
		Detail:      detail,
		Remediation: decompositionRemediation(step, command)}}
}

func hasHeadViolation(vs []violation) bool {
	for _, v := range vs {
		if v.Detail != nil {
			if _, ok := v.Detail.Get("command_head"); ok {
				return true
			}
		}
	}
	return false
}

// decomposer is the runner's decompose_command for the shared access walk:
// at the Python frame it is given, raising the oracle's exception.
func (r *runner) decomposer() verify.Decomposer {
	return func(command string, frame int) shell.Decomposition {
		d, exc := r.decomposeAt(command, frame)
		if exc != nil {
			panic(exc)
		}
		return d
	}
}

// checkShellAccesses is verify._check_shell_accesses. shell_accesses runs
// at frame 10 in the verifier's worker thread (check_permissions is 8).
func (r *runner) checkShellAccesses(command, step string, env *envelope) []violation {
	acc := verify.ShellAccessesAt(command, r.dialectBase, r.decomposer(), 10)
	var vs []violation
	for _, side := range []struct {
		verb, scopeName, noun string
		accesses              []verify.Access
		scope                 []string
	}{
		{"writes", "file_write", "write", acc.Writes, env.FileWrite},
		{"reads", "file_read", "read", acc.Reads, env.FileRead},
	} {
		for _, a := range side.accesses {
			var msg, remediation string
			var detail *pyjson.Object
			if a.Tree {
				if verify.CoversTree(a.Path, side.scope) {
					continue
				}
				msg = fmt.Sprintf("Step '%s' shell %s under '%s' (recursive) outside %s scope %s",
					step, side.verb, a.Path, side.scopeName, pyjson.ReprList(side.scope))
				detail = kv("step", step, "shell_"+side.noun+"_tree", a.Path)
				remediation = fmt.Sprintf("Add '%s/**' to permissions.%s", a.Path, side.scopeName)
			} else {
				if r.pathMatches(a.Path, side.scope) {
					continue
				}
				if a.Via == "redirect" {
					msg = fmt.Sprintf("Step '%s' shell redirect %s '%s' outside %s scope %s",
						step, side.verb, a.Path, side.scopeName, pyjson.ReprList(side.scope))
					detail = kv("step", step, "redirect_"+side.noun, a.Path)
				} else {
					msg = fmt.Sprintf("Step '%s' shell %s '%s' outside %s scope %s",
						step, side.verb, a.Path, side.scopeName, pyjson.ReprList(side.scope))
					detail = kv("step", step, "shell_"+side.noun, a.Path)
				}
				remediation = fmt.Sprintf("Add '%s' (or a covering glob) to permissions.%s", a.Path, side.scopeName)
			}
			vs = append(vs, violation{Stage: "permissions", Message: msg, Detail: detail, Remediation: remediation})
		}
	}
	for _, side := range []struct {
		noun, scopeName, unknown string
		scope                    []string
	}{
		{"write", "file_write", acc.WritesUnknown, env.FileWrite},
		{"read", "file_read", acc.ReadsUnknown, env.FileRead},
	} {
		if side.unknown == "" || verify.CoversEverything(side.scope) {
			continue
		}
		vs = append(vs, violation{Stage: "permissions",
			Message: fmt.Sprintf("Step '%s' shell %s targets cannot be placed (%s) and %s scope %s is not everything",
				step, side.noun, side.unknown, side.scopeName, pyjson.ReprList(side.scope)),
			Detail:      kv("step", step, "shell_"+side.noun+"s_unknown", side.unknown),
			Remediation: fmt.Sprintf("Name each file the command %ss, without xargs, globs or variables", side.noun)})
	}
	return vs
}

// verifySimpleCommand is verify._verify_simple_command.
func (r *runner) verifySimpleCommand(command, step string, env *envelope, depth int) []violation {
	stripped := pyStrip(command)
	head, ok := shellHead(stripped)
	if !ok {
		return nil
	}
	if !verify.HeadAllowed(head, env.ShellAllowlist) {
		return []violation{{Stage: "permissions",
			Message: fmt.Sprintf("Step '%s' shell command '%s' not in allowlist %s", step, head,
				pyjson.ReprList(env.ShellAllowlist)) + depthSuffix(depth),
			Detail:      kv("step", step, "command_head", head, "depth", depth),
			Remediation: fmt.Sprintf("Add '%s' to permissions.shell_allowlist", head)}}
	}
	if awkHeads[basename(head)] {
		if awkVs := r.checkAwkCommand(stripped, step, env); len(awkVs) > 0 {
			return awkVs
		}
	}
	payload, ok := verify.ParseInterpreter(command)
	if !ok {
		return nil
	}
	if payload.Opaque {
		if env.Policy == "strict" {
			return []violation{{Stage: "permissions",
				Message: fmt.Sprintf("Step '%s' invokes opaque interpreter '%s' whose payload cannot be recursively verified (strict shell_interpreter_policy rejects)",
					step, payload.Head),
				Detail: kv("step", step, "interpreter", payload.Head)}}
		}
		return nil
	}
	var vs []violation
	for _, inner := range payload.InnerCommands {
		vs = append(vs, r.checkShellCommand(inner, step, env, depth+1)...)
	}
	return vs
}

// decompositionRemediation is verify._build_decomposition_remediation.
func decompositionRemediation(step, command string) any {
	parts := splitCompoundShell(command)
	if len(parts) <= 1 {
		return nil
	}
	for _, p := range parts {
		if strings.Contains(p, "$(") || strings.Contains(p, "`") {
			return nil
		}
	}
	lines := make([]string, len(parts))
	for i, p := range parts {
		depends := ""
		if i > 0 {
			depends = fmt.Sprintf(", depends_on=['%s_d%d']", step, i-1)
		}
		lines[i] = fmt.Sprintf("  ShellStep(id='%s_d%d', command=%s%s)", step, i, pyjson.Repr(p), depends)
	}
	return "Decompose into sequential ShellSteps:\n" + strings.Join(lines, "\n")
}

// splitCompoundShell is parsers.claude_code._split_compound_shell.
func splitCompoundShell(command string) []string {
	if command == "" {
		return nil
	}
	var parts []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	flush := func() {
		parts = append(parts, pyStrip(cur.String()))
		cur.Reset()
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(c)
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(c)
			continue
		}
		if !inSingle && !inDouble {
			if c == ';' {
				flush()
				continue
			}
			if (c == '&' || c == '|') && i+1 < len(command) && command[i+1] == c {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(c)
	}
	if tail := pyStrip(cur.String()); tail != "" {
		parts = append(parts, tail)
	}
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// decomposeAt is shell_decompose.decompose_command, its frame at Python
// depth depth. A Python exception the oracle would raise comes back as err.
func (r *runner) decomposeAt(command string, depth int) (shell.Decomposition, *pystr.Exception) {
	r.depthLog("decompose", depth, pystr.Slice(command, 0, 40))
	d, exc := r.shellCache.Decompose(command, depth)
	if exc == nil {
		r.recordDecompose(command, d)
	}
	return d, exc
}

// decompose is decompose_command called from the main thread's current
// frame.
func (r *runner) decompose(command string) (shell.Decomposition, *pystr.Exception) {
	return r.decomposeAt(command, r.depth+1)
}

// readLine is shell.ReadLine, cached for this call.
func (r *runner) readLine(command string) shell.Line {
	return r.shellCache.ReadLine(command)
}

// feeds is shell_decompose.shell_feeds, kept per line: several rules ask.
func (r *runner) feeds(command string) []string {
	if got, ok := r.fed[command]; ok {
		return got
	}
	got := shell.Feeds(command)
	if r.fed == nil {
		r.fed = map[string][]string{}
	}
	r.fed[command] = got
	return got
}

// depthLog writes one line per decompose_command and realpath call to
// DAISUGI_WARDEN_DEPTH_LOG, the frame depth the oracle would call it at,
// for comparison with the oracle's own log of the same calls.
func (r *runner) depthLog(kind string, depth int, arg string) {
	path := r.env["DAISUGI_WARDEN_DEPTH_LOG"]
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	key := "cmd"
	if kind == "realpath" {
		key = "path"
	}
	f.WriteString(pyjson.Dumps(kv("kind", kind, "depth", depth, key, arg), true) + "\n")
}
