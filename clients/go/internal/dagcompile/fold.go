package dagcompile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/verify"
)

// FuseOptions configures Tier 4 DAG fusion (adjacent script node folding).
type FuseOptions struct {
	// Envelope is the parent Z3 authorization ceiling. If nil, FuseDAG uses
	// dag.Envelope; if both are nil, fusion fails closed.
	Envelope *verify.Envelope
	// Strict controls Z3 subsumption strictness; nil uses ResolveStrict.
	Strict *bool
	// Z3TimeoutMs bounds each Z3 subsumption and verification check.
	Z3TimeoutMs int
	// Sandbox optionally verifies the synthesized compound script AST/runtime.
	Sandbox *callimprove.Sandbox
	// Clock overrides time.Now in tests.
	Clock func() time.Time
}

// FusionRejection records why a candidate chain was refused (fail-closed).
type FusionRejection struct {
	NodeIDs []string `json:"node_ids"`
	Reason  string   `json:"reason"`
}

// FusionReport summarizes one FuseDAG optimization pass.
type FusionReport struct {
	Fused    []FusionRecord    `json:"fused,omitempty"`
	Rejected []FusionRejection `json:"rejected,omitempty"`
}

// FuseDAG detects maximal single-producer/single-consumer chains of
// adjacent compiled script nodes (plain_script or pure-stdlib cpu_arc),
// proves the fused node remains strictly inside the parent Z3 envelope
// ceiling (fail closed if unprovable), folds each proven chain into one
// zero-overhead compound script node, and records the original subgraph
// for reversible deoptimization via UnfoldNode.
func FuseDAG(dag *DAG, opts FuseOptions) (*FusionReport, error) {
	if err := dag.Validate(); err != nil {
		return nil, err
	}
	dag.RebuildEdges()
	rep := &FusionReport{}

	parentEnv := opts.Envelope
	if parentEnv == nil {
		parentEnv = dag.Envelope
	}
	timeoutMs := opts.Z3TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = DefaultZ3TimeoutMs
	}

	chains := findFusibleChains(dag)
	if len(chains) == 0 {
		return rep, nil
	}

	// Fail closed if no parent Z3 envelope ceiling is attached.
	if parentEnv == nil {
		for _, chain := range chains {
			rep.Rejected = append(rep.Rejected, FusionRejection{
				NodeIDs: nodeIDsOf(chain),
				Reason:  "fail closed: missing parent Z3 envelope ceiling",
			})
		}
		return rep, nil
	}

	strict := verify.ResolveStrict(opts.Strict, *parentEnv)

	for _, chain := range chains {
		ids := nodeIDsOf(chain)
		proof, reason := proveChainEnvelopeSubsumption(*parentEnv, chain, timeoutMs, strict)
		if reason != "" {
			rep.Rejected = append(rep.Rejected, FusionRejection{
				NodeIDs: ids,
				Reason:  reason,
			})
			continue
		}

		fusedSource, err := buildFusedPythonScript(chain)
		if err != nil {
			rep.Rejected = append(rep.Rejected, FusionRejection{
				NodeIDs: ids,
				Reason:  "compound script generation failed: " + err.Error(),
			})
			continue
		}
		if err := callimprove.CheckScriptPurity(fusedSource); err != nil {
			rep.Rejected = append(rep.Rejected, FusionRejection{
				NodeIDs: ids,
				Reason:  "fused script rejected by purity check: " + err.Error(),
			})
			continue
		}
		if opts.Sandbox != nil {
			// Dry-validate the fused script inside the Python AST check using
			// a syntax-only parse via RunScript? Avoid calling solve on empty
			// params if stage 0 expects required params; instead verify AST
			// compilation only when stage 0 has no required params, otherwise
			// Go CheckScriptPurity + runtime sandbox check handles it.
			if len(chain[0].Script.Params) == 0 {
				if _, rerr := opts.Sandbox.RunScript(context.Background(), fusedSource, callimprove.ScriptSHA256(fusedSource), map[string]any{"user": ""}); rerr != nil {
					// A runtime KeyError/ValueError on empty input is acceptable;
					// only reject AST/syntax/import/sandbox violations.
					if isStaticSandboxFailure(rerr.Error()) {
						rep.Rejected = append(rep.Rejected, FusionRejection{
							NodeIDs: ids,
							Reason:  "fused script failed sandbox AST check: " + rerr.Error(),
						})
						continue
					}
				}
			}
		}

		rec, err := applyChainFusion(dag, chain, fusedSource, proof, opts.Clock)
		if err != nil {
			rep.Rejected = append(rep.Rejected, FusionRejection{
				NodeIDs: ids,
				Reason:  err.Error(),
			})
			continue
		}
		rep.Fused = append(rep.Fused, *rec)
	}

	dag.RebuildEdges()
	dag.RefreshMetrics()
	return rep, nil
}

func isStaticSandboxFailure(msg string) bool {
	for _, tok := range []string{"disallowed import", "disallowed attribute", "disallowed name", "SyntaxError", "missing solve", "bwrap", "sandbox failed"} {
		if strings.Contains(msg, tok) {
			return true
		}
	}
	return false
}

// findFusibleChains finds maximal linear chains N_1 -> N_2 -> ... -> N_k
// (k >= 2) where every node is a compiled pure script and every internal
// edge is strictly single-producer / single-consumer (outDeg(A) == 1 and
// inDeg(B) == 1).
func findFusibleChains(dag *DAG) [][]*Node {
	order, err := dag.TopologicalOrder()
	if err != nil {
		return nil
	}
	redoInvolved := map[string]bool{}
	for _, n := range dag.Nodes {
		if n.RedoTarget != "" {
			redoInvolved[n.ID] = true
			redoInvolved[n.RedoTarget] = true
		}
	}

	children := map[string][]string{}
	parents := map[string][]string{}
	for _, e := range dag.Edges {
		children[e.From] = append(children[e.From], e.To)
		parents[e.To] = append(parents[e.To], e.From)
	}

	eligible := func(n *Node) bool {
		if n == nil || redoInvolved[n.ID] || n.Kind == KindHuman || len(n.Tools) > 0 {
			return false
		}
		if n.Tier != TierPlainScript && n.Tier != TierCPUARC {
			return false
		}
		if n.Script == nil || strings.TrimSpace(n.Script.Source) == "" {
			return false
		}
		if err := callimprove.CheckScriptPurity(n.Script.Source); err != nil {
			return false
		}
		return true
	}

	visited := map[string]bool{}
	var chains [][]*Node
	for _, n := range order {
		if visited[n.ID] || !eligible(n) {
			continue
		}
		// Only start a chain at a node whose parent cannot fuse into it.
		if len(parents[n.ID]) == 1 {
			p := dag.Node(parents[n.ID][0])
			if eligible(p) && len(children[p.ID]) == 1 {
				continue
			}
		}
		chain := []*Node{n}
		visited[n.ID] = true
		cur := n
		for {
			ch := children[cur.ID]
			if len(ch) != 1 {
				break
			}
			nxt := dag.Node(ch[0])
			if nxt == nil || visited[nxt.ID] || !eligible(nxt) || len(parents[nxt.ID]) != 1 {
				break
			}
			chain = append(chain, nxt)
			visited[nxt.ID] = true
			cur = nxt
		}
		if len(chain) >= 2 {
			chains = append(chains, chain)
		}
	}
	return chains
}

// proveChainEnvelopeSubsumption uses the real in-process Z3 solver to
// prove that every node's contract envelope AND the fused effective
// envelope are subsumed by parentEnv, and that any declared shell/script
// commands pass verify.Verify. Returns ("z3:subsumed", "") on proof, or
// ("", reason) fail-closed.
func proveChainEnvelopeSubsumption(parentEnv verify.Envelope, chain []*Node, timeoutMs int, strict bool) (string, string) {
	fused := verify.DefaultEnvelope()
	fused.ID = "fused-candidate"
	fused.Stakes = parentEnv.Stakes
	fused.ShellInterpreterPolicy = parentEnv.ShellInterpreterPolicy
	if parentEnv.Permissions.MaxExecutionTimeS != nil {
		fused.Permissions.MaxExecutionTimeS = new(big.Int).Set(parentEnv.Permissions.MaxExecutionTimeS)
	}
	if parentEnv.Permissions.MaxOutputSizeMB != "" {
		fused.Permissions.MaxOutputSizeMB = parentEnv.Permissions.MaxOutputSizeMB
	}
	// Preserve parent robotics bounds unless a constituent tightens/exceeds them.
	if parentEnv.Permissions.WorkspaceBounds != nil {
		wb := *parentEnv.Permissions.WorkspaceBounds
		fused.Permissions.WorkspaceBounds = &wb
	}
	if parentEnv.Permissions.VelocityLimit != nil {
		vl := *parentEnv.Permissions.VelocityLimit
		fused.Permissions.VelocityLimit = &vl
	}
	if parentEnv.Permissions.TorqueLimit != nil {
		tl := *parentEnv.Permissions.TorqueLimit
		fused.Permissions.TorqueLimit = &tl
	}
	for k, v := range parentEnv.Permissions.JointLimits {
		fused.Permissions.JointLimits[k] = v
	}
	fused.Permissions.Obstacles = append(fused.Permissions.Obstacles, parentEnv.Permissions.Obstacles...)

	readSet := map[string]bool{}
	writeSet := map[string]bool{}
	shellSet := map[string]bool{}
	hostSet := map[string]bool{}
	mcpSet := map[string]bool{}
	customSet := map[string]bool{}
	var shellSteps []verify.Step

	for _, n := range chain {
		// 1. If the node carries its own contract envelope, prove parent >= node.
		if n.Envelope != nil {
			holds, err := verify.CheckEnvelopeSubsumes(parentEnv, *n.Envelope, timeoutMs, strict)
			if err != nil {
				return "", fmt.Sprintf("fail closed: z3 subsumption error on node %q: %v", n.ID, err)
			}
			if !holds {
				return "", fmt.Sprintf("fail closed: node %q envelope exceeds parent Z3 ceiling %q", n.ID, parentEnv.ID)
			}
			if n.Envelope.Permissions.Network {
				fused.Permissions.Network = true
			}
			if n.Envelope.Permissions.Shell {
				fused.Permissions.Shell = true
			}
			if n.Envelope.Permissions.ShellAllowDecomposition {
				fused.Permissions.ShellAllowDecomposition = true
			}
			for _, p := range n.Envelope.Permissions.FileRead {
				readSet[p] = true
			}
			for _, p := range n.Envelope.Permissions.FileWrite {
				writeSet[p] = true
			}
			for _, s := range n.Envelope.Permissions.ShellAllowlist {
				shellSet[s] = true
			}
			for _, h := range n.Envelope.Permissions.NetworkHosts {
				hostSet[h] = true
			}
			for _, m := range n.Envelope.Permissions.McpAllowlist {
				mcpSet[m] = true
			}
			for _, c := range n.Envelope.Permissions.CustomStepAllowlist {
				customSet[c] = true
			}
			fused.Invariants = append(fused.Invariants, n.Envelope.Invariants...)
		}

		// 2. Also fold declared file I/O paths from ports into the Z3 check
		// whenever the parent envelope constrains file scopes.
		for _, in := range n.Inputs {
			if in.Path != "" && len(parentEnv.Permissions.FileRead) > 0 {
				readSet[stripPlaceholders(in.Path)] = true
			}
		}
		for _, out := range n.Outputs {
			if out.Path != "" && len(parentEnv.Permissions.FileWrite) > 0 {
				writeSet[stripPlaceholders(out.Path)] = true
			}
		}

		// 3. Collect any declared shell command for whole-plan verify.Verify.
		if n.Script != nil && strings.TrimSpace(n.Script.RunCommand) != "" {
			stepJSON, _ := json.Marshal(map[string]any{
				"id":      n.ID,
				"type":    "shell",
				"command": n.Script.RunCommand,
			})
			var vs verify.Step
			if err := json.Unmarshal(stepJSON, &vs); err == nil {
				shellSteps = append(shellSteps, vs)
			}
		}
	}

	fused.Permissions.FileRead = sortedKeys(readSet)
	fused.Permissions.FileWrite = sortedKeys(writeSet)
	fused.Permissions.ShellAllowlist = sortedKeys(shellSet)
	fused.Permissions.NetworkHosts = sortedKeys(hostSet)
	fused.Permissions.McpAllowlist = sortedKeys(mcpSet)
	fused.Permissions.CustomStepAllowlist = sortedKeys(customSet)

	// 4. Prove parentEnv >= fused via Z3 subsumption.
	holds, err := verify.CheckEnvelopeSubsumes(parentEnv, fused, timeoutMs, strict)
	if err != nil {
		return "", fmt.Sprintf("fail closed: z3 fused subsumption error: %v", err)
	}
	if !holds {
		return "", fmt.Sprintf("fail closed: fused chain %v not subsumed by parent Z3 envelope %q", nodeIDsOf(chain), parentEnv.ID)
	}

	// 5. If any node declared shell commands, verify the combined ActionPlan
	// against parentEnv via verify.Verify (fail closed on violation or timeout).
	if len(shellSteps) > 0 {
		plan := verify.ActionPlan{
			ID:     "fused-" + chain[0].ID + "-" + chain[len(chain)-1].ID,
			Source: "dagcompile-fusion",
			Task:   "fused chain " + strings.Join(nodeIDsOf(chain), " -> "),
			Steps:  shellSteps,
		}
		res := verify.Verify(plan, parentEnv, verify.VerifyOptions{
			Strict:      &strict,
			Z3TimeoutMs: timeoutMs,
		})
		if len(res.Timeouts) > 0 {
			return "", fmt.Sprintf("fail closed: z3 plan verify timeout (%s)", res.Timeouts[0])
		}
		if !res.OK {
			msg := "plan rejected by envelope"
			if len(res.Violations) > 0 {
				msg = res.Violations[0].Message
			}
			return "", "fail closed: " + msg
		}
	}

	return "z3:subsumed(" + parentEnv.ID + ")", ""
}

func stripPlaceholders(path string) string {
	r := strings.NewReplacer("{date}", "2026-01-01", "{stem}", "item", "{file}", "file")
	return r.Replace(path)
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// buildFusedPythonScript folds a chain of pure-stdlib solve(params)
// scripts into a single pure-stdlib Python script with zero intermediate
// process spawns and zero private/dunder attribute accesses.
func buildFusedPythonScript(chain []*Node) (string, error) {
	imports := map[string]bool{"json": true, "re": true}
	var stageBlocks []string

	type stageParamSpec struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Pattern  string `json:"pattern,omitempty"`
		JSONPath string `json:"jsonpath,omitempty"`
		Required bool   `json:"required"`
	}
	stageParamMeta := make([][]stageParamSpec, len(chain))

	for i, n := range chain {
		if n.Script == nil || strings.TrimSpace(n.Script.Source) == "" {
			return "", fmt.Errorf("node %q has empty script source", n.ID)
		}
		bodyLines := []string{}
		for _, rawLine := range strings.Split(strings.ReplaceAll(n.Script.Source, "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(rawLine)
			if strings.HasPrefix(trimmed, "import ") || strings.HasPrefix(trimmed, "from ") {
				imports[trimmed] = true
				continue
			}
			if rawLine == "" {
				bodyLines = append(bodyLines, "")
			} else {
				bodyLines = append(bodyLines, "    "+rawLine)
			}
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "def stage_%d(params):\n", i)
		sb.WriteString(strings.Join(bodyLines, "\n"))
		sb.WriteString("\n    return solve(params)\n")
		stageBlocks = append(stageBlocks, sb.String())

		if len(n.Script.Params) > 0 {
			specs := make([]stageParamSpec, 0, len(n.Script.Params))
			for _, p := range n.Script.Params {
				specs = append(specs, stageParamSpec{
					Name:     p.Name,
					Type:     p.Type,
					Pattern:  p.Pattern,
					JSONPath: p.JSONPath,
					Required: p.Required,
				})
			}
			stageParamMeta[i] = specs
		}
	}

	importLines := make([]string, 0, len(imports))
	for imp := range imports {
		if imp == "json" || imp == "re" {
			importLines = append(importLines, "import "+imp)
		} else {
			importLines = append(importLines, imp)
		}
	}
	sort.Strings(importLines)
	// Deduplicate exact lines
	uniqImports := importLines[:0]
	for i, l := range importLines {
		if i == 0 || l != importLines[i-1] {
			uniqImports = append(uniqImports, l)
		}
	}

	metaJSON, err := json.Marshal(stageParamMeta)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(strings.Join(uniqImports, "\n"))
	b.WriteString("\n\n")
	for _, blk := range stageBlocks {
		b.WriteString(blk)
		b.WriteString("\n")
	}

	b.WriteString(`STAGE_PARAM_SPECS = json.loads(` + fmt.Sprintf("%q", string(metaJSON)) + `)

def lookup_jpath(root, path):
    p = path.strip()
    if p.startswith("$"):
        p = p[1:]
    if p.startswith("."):
        p = p[1:]
    if not p:
        return True, root
    cur = root
    for seg in p.split("."):
        if not seg:
            continue
        if isinstance(cur, dict) and seg in cur:
            cur = cur[seg]
        else:
            return False, None
    return True, cur

def coerce_val(typ, raw):
    t = (typ or "string").lower()
    if t in ("int", "integer"):
        return int(str(raw).replace(",", "").strip())
    if t in ("float", "double", "number"):
        return float(str(raw).replace(",", "").strip())
    if t in ("bool", "boolean"):
        if isinstance(raw, bool):
            return raw
        return str(raw).strip().lower() in ("true", "1", "yes")
    return str(raw)

def stage_params(val, specs):
    if isinstance(val, str):
        text = val
        try:
            parsed = json.loads(val)
        except Exception:
            parsed = None
    else:
        parsed = val
        text = json.dumps(val, separators=(",", ":"))
    if not specs:
        out = {"user": text}
        if isinstance(parsed, dict):
            for k, v in parsed.items():
                out[k] = v
        return out
    out = {}
    for sp in specs:
        found = False
        raw = None
        jp = sp.get("jsonpath") or ""
        if jp and parsed is not None:
            found, raw = lookup_jpath(parsed, jp)
        pat = sp.get("pattern") or ""
        if not found and pat:
            m = re.search(pat, text)
            if m:
                raw = m.group(1) if m.groups() else m.group(0)
                found = True
        if found:
            out[sp["name"]] = coerce_val(sp.get("type"), raw)
        elif sp.get("required"):
            raise ValueError("missing required fused stage param: " + sp["name"])
    return out

def solve(params):
    val = stage_0(params)
`)
	for i := 1; i < len(chain); i++ {
		fmt.Fprintf(&b, "    val = stage_%d(stage_params(val, STAGE_PARAM_SPECS[%d]))\n", i, i)
	}
	b.WriteString("    return val\n")
	return b.String(), nil
}

func applyChainFusion(dag *DAG, chain []*Node, fusedSource, proof string, clock func() time.Time) (*FusionRecord, error) {
	first := chain[0]
	last := chain[len(chain)-1]
	fusedID := fmt.Sprintf("fused_%s_%s", first.ID, last.ID)
	for dag.Node(fusedID) != nil {
		fusedID += "_x"
	}

	chainSet := map[string]bool{}
	origNodes := make([]Node, 0, len(chain))
	origIDs := make([]string, 0, len(chain))
	for _, n := range chain {
		chainSet[n.ID] = true
		origIDs = append(origIDs, n.ID)
		cp := *n
		if n.Script != nil {
			sc := *n.Script
			cp.Script = &sc
		}
		if n.Envelope != nil {
			ec := *n.Envelope
			cp.Envelope = &ec
		}
		origNodes = append(origNodes, cp)
	}

	var origEdges []Edge
	for _, e := range dag.Edges {
		if chainSet[e.From] || chainSet[e.To] {
			origEdges = append(origEdges, e)
		}
	}

	rec := FusionRecord{
		FusedNodeID:     fusedID,
		OriginalNodeIDs: origIDs,
		OriginalNodes:   origNodes,
		OriginalEdges:   origEdges,
		EnvelopeProof:   proof,
		FusedAt:         nowRFC3339(clock),
	}

	form := callimprove.FormPlainScript
	var params []callimprove.ParamSpec
	var schema map[string]any
	var lookup callimprove.LookupKey
	if first.Script != nil && first.Script.Form == callimprove.FormParamScript {
		form = callimprove.FormParamScript
		params = first.Script.Params
		schema = first.Script.Schema
		lookup = first.Script.Lookup
	}

	recCopy := rec
	fusedNode := &Node{
		ID:            fusedID,
		Label:         fmt.Sprintf("Fused(%s)", strings.Join(origIDs, " -> ")),
		Kind:          KindScript,
		Tier:          TierFusedScript,
		OriginalTier:  first.OriginalTier,
		OriginalModel: first.OriginalModel,
		OutputKind:    last.OutputKind,
		OutputSchema:  last.OutputSchema,
		Inputs:        append([]Port(nil), first.Inputs...),
		Outputs:       append([]Port(nil), last.Outputs...),
		DependsOn:     append([]string(nil), first.DependsOn...),
		EnvelopeID:    dag.EnvelopeID,
		Fused:         true,
		Fusion:        &recCopy,
		Script: &CompiledScript{
			Form:   form,
			SHA256: callimprove.ScriptSHA256(fusedSource),
			Source: fusedSource,
			Params: params,
			Schema: schema,
			Lookup: lookup,
		},
		TierHistory: []TierTransition{{
			At:        rec.FusedAt,
			Direction: "fuse",
			FromTier:  first.Tier,
			ToTier:    TierFusedScript,
			Reason:    fmt.Sprintf("fused %s under %s", strings.Join(origIDs, " -> "), proof),
		}},
	}
	// Aggregate historical savings from folded nodes so metrics stay monotonic.
	for _, n := range chain {
		fusedNode.Stats.TokensSaved += n.Stats.TokensSaved
		fusedNode.Stats.SavingsUSD += n.Stats.SavingsUSD
	}
	fusedNode.SyncDerived()

	// Replace chain nodes in place (at first's position) and rewire dependents of last.
	newNodes := make([]*Node, 0, len(dag.Nodes)-len(chain)+1)
	inserted := false
	for _, n := range dag.Nodes {
		if chainSet[n.ID] {
			if !inserted {
				newNodes = append(newNodes, fusedNode)
				inserted = true
			}
			continue
		}
		for i, dep := range n.DependsOn {
			if dep == last.ID {
				n.DependsOn[i] = fusedID
			}
		}
		newNodes = append(newNodes, n)
	}
	dag.Nodes = newNodes

	// Rewire edge list cleanly.
	var newEdges []Edge
	for _, e := range dag.Edges {
		if chainSet[e.From] && chainSet[e.To] {
			continue
		}
		if e.To == first.ID {
			e.To = fusedID
			e.ID = e.From + "->" + fusedID
		} else if e.From == last.ID {
			e.From = fusedID
			e.ID = fusedID + "->" + e.To
		}
		newEdges = append(newEdges, e)
	}
	dag.Edges = newEdges
	dag.FusionRecords = append(dag.FusionRecords, rec)
	return &rec, nil
}

// UnfoldNode reverses Tier 4 fusion for fusedNodeID, restoring the exact
// original nodes and edges recorded in FusionRecord so Simplex can
// execute or demote individual stages independently.
func UnfoldNode(dag *DAG, fusedNodeID string) ([]*Node, error) {
	if dag == nil {
		return nil, errors.New("dag is nil")
	}
	target := dag.Node(fusedNodeID)
	if target == nil {
		return nil, fmt.Errorf("fused node %q not found", fusedNodeID)
	}
	if target.Fusion == nil || len(target.Fusion.OriginalNodes) == 0 {
		return nil, fmt.Errorf("node %q has no reversible fusion record", fusedNodeID)
	}
	rec := target.Fusion
	firstID := rec.OriginalNodes[0].ID
	lastID := rec.OriginalNodes[len(rec.OriginalNodes)-1].ID

	restored := make([]*Node, 0, len(rec.OriginalNodes))
	for i := range rec.OriginalNodes {
		cp := rec.OriginalNodes[i]
		if rec.OriginalNodes[i].Script != nil {
			sc := *rec.OriginalNodes[i].Script
			cp.Script = &sc
		}
		if rec.OriginalNodes[i].Envelope != nil {
			ec := *rec.OriginalNodes[i].Envelope
			cp.Envelope = &ec
		}
		cp.SyncDerived()
		restored = append(restored, &cp)
	}

	newNodes := make([]*Node, 0, len(dag.Nodes)+len(restored)-1)
	for _, n := range dag.Nodes {
		if n.ID == fusedNodeID {
			newNodes = append(newNodes, restored...)
			continue
		}
		for i, dep := range n.DependsOn {
			if dep == fusedNodeID {
				n.DependsOn[i] = lastID
			}
		}
		newNodes = append(newNodes, n)
	}
	dag.Nodes = newNodes

	// Restore edges cleanly: keep unrelated edges, rewire external edges,
	// and re-insert original internal edges.
	var newEdges []Edge
	for _, e := range dag.Edges {
		if e.From == fusedNodeID {
			e.From = lastID
			e.ID = lastID + "->" + e.To
			newEdges = append(newEdges, e)
			continue
		}
		if e.To == fusedNodeID {
			e.To = firstID
			e.ID = e.From + "->" + firstID
			newEdges = append(newEdges, e)
			continue
		}
		newEdges = append(newEdges, e)
	}
	origSet := map[string]bool{}
	for _, id := range rec.OriginalNodeIDs {
		origSet[id] = true
	}
	for _, e := range rec.OriginalEdges {
		if origSet[e.From] && origSet[e.To] {
			newEdges = append(newEdges, e)
		}
	}
	dag.Edges = newEdges

	// Remove record from dag.FusionRecords.
	kept := dag.FusionRecords[:0]
	for _, r := range dag.FusionRecords {
		if r.FusedNodeID != fusedNodeID {
			kept = append(kept, r)
		}
	}
	dag.FusionRecords = kept
	dag.RebuildEdges()
	dag.RefreshMetrics()
	return restored, nil
}

func nodeIDsOf(nodes []*Node) []string {
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	return ids
}
