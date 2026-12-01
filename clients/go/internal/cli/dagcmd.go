package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/config"
	"daisugi-verify/internal/dagcompile"
	"daisugi-verify/internal/job"
	"daisugi-verify/internal/wardenroot"
)

const dagUsage = `Usage: daisugi dag [OPTIONS] COMMAND [ARGS]...

  Unified self-compiling DAG engine (ADR-0039): inspect, compile, fuse,
  and export job, pathway, or dag.v1 graphs down the 5-tier JIT ladder.

Commands:
  inspect      Inspect a job folder or dag.v1 JSON graph (tiers, envelope, savings).
  compile      Compile eligible nodes down the 5-tier ladder and fuse adjacent scripts under Z3.
  export-json  Export canonical dag.v1 JSON for Interactive DAG Studio.
`

const dagInspectUsage = `Usage: daisugi dag inspect [OPTIONS] PATH

  Inspect a job folder (job.yaml) or dag.v1 JSON file: nodes, compile
  tiers, Z3 envelope ceiling, shadow health, fusion records, and savings.

Options:
  --json            Emit canonical dag.v1 JSON.
  --dot             Emit Graphviz DOT.
  --data-dir PATH   Data home directory.
  -h, --help        Show this message and exit.
`

const dagCompileUsage = `Usage: daisugi dag compile [OPTIONS] PATH

  Run the unified 5-tier DAG compiler (frontier -> local_llm -> cpu_arc ->
  plain_script -> fused_script) with Z3 envelope verification.

Options:
  --no-fuse             Disable Tier 4 adjacent script node fusion.
  --dry-run             Analyze and compile in memory without writing files.
  --apply               Write compiled dag.v1 output back to --out (requires self_improve: true).
  --out PATH            Write compiled dag.v1 JSON to PATH (with --apply).
  --min-runs N          Minimum stored runs per node (default 5).
  --builder PROFILE     HTTP-wire agent profile for CPU-ARC script synthesis.
  --extractor PROFILE   Small agent profile for fallback parameter extraction.
  --json                Print compilation report + dag.v1 graph as JSON.
  --data-dir PATH       Data home directory.
  -h, --help            Show this message and exit.
`

const dagExportJSONUsage = `Usage: daisugi dag export-json [OPTIONS] PATH

  Export a job folder or dag.v1 file as canonical dag.v1 JSON for
  Interactive DAG Studio.

Options:
  --fuse            Run Z3-verified Tier 4 fusion before exporting.
  --out PATH        Write JSON to PATH instead of stdout.
  --data-dir PATH   Data home directory.
  -h, --help        Show this message and exit.
`

func (e *Env) dagCmd(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		e.out("%s", dagUsage)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "inspect":
		return e.dagInspect(rest)
	case "compile":
		return e.dagCompile(rest)
	case "export-json":
		return e.dagExportJSON(rest)
	}
	e.errf("Usage: daisugi dag [OPTIONS] COMMAND [ARGS]...\nTry 'daisugi dag --help' for help.\n\nError: No such command '%s'.\n", sub)
	return exit(2)
}

func loadDAGFromPath(path string) (*dagcompile.DAG, map[string][]dagcompile.ExecutionRecord, error) {
	p := wardenroot.PathStr(path)
	fi, err := os.Stat(p)
	if err != nil {
		return nil, nil, err
	}
	if fi.IsDir() {
		d, err := job.ToDAG(p)
		if err != nil {
			return nil, nil, err
		}
		h, err := job.StepHistories(p)
		if err != nil {
			return nil, nil, err
		}
		return d, h, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, err
	}
	d, err := dagcompile.ParseDAGJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	return d, map[string][]dagcompile.ExecutionRecord{}, nil
}

func (e *Env) dagInspect(args []string) error {
	asJSON, asDOT := false, false
	var target string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help":
			e.out("%s", dagInspectUsage)
			return nil
		case "--json":
			asJSON = true
		case "--dot":
			asDOT = true
		case "--data-dir":
			if i+1 >= len(args) {
				e.errf("daisugi dag inspect: --data-dir requires a value\n")
				return exit(2)
			}
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				e.errf("daisugi dag inspect: unknown option %s\n", args[i])
				return exit(2)
			}
			if target != "" {
				e.errf("daisugi dag inspect: unexpected argument %s\n", args[i])
				return exit(2)
			}
			target = args[i]
		}
	}
	if target == "" {
		e.errf("daisugi dag inspect: missing PATH argument\n")
		return exit(2)
	}
	d, _, err := loadDAGFromPath(target)
	if err != nil {
		return e.fail("dag inspect", err)
	}
	if asJSON {
		b, err := d.ExportJSON()
		if err != nil {
			return e.fail("dag inspect", err)
		}
		e.out("%s\n", b)
		return nil
	}
	if asDOT {
		e.out("%s", d.ExportDOT())
		return nil
	}
	d.RebuildEdges()
	d.RefreshMetrics()
	e.out("DAG %s (%s)  envelope=%s  nodes=%d  edges=%d  compiled=%.0f%%  saved=$%.4f (%d tok)\n",
		d.Name, d.SchemaVersion, emptyDash(d.EnvelopeID), len(d.Nodes), len(d.Edges),
		d.Metrics.CompilationRatio*100, d.Metrics.TotalSavingsUSD, d.Metrics.TotalTokensSaved)
	for _, n := range d.Nodes {
		e.out("  %-20s  %-8s  %-12s  hits=%-4d misses=%-3d shadows=%-3d saved=$%.4f\n",
			n.ID, n.Kind, n.TierBadge, n.Stats.Hits, n.Stats.Misses, n.Stats.ShadowChecks, n.Stats.SavingsUSD)
	}
	if len(d.FusionRecords) > 0 {
		e.out("Fusions (%d):\n", len(d.FusionRecords))
		for _, f := range d.FusionRecords {
			e.out("  %s <- [%s]  (%s)\n", f.FusedNodeID, strings.Join(f.OriginalNodeIDs, " -> "), f.EnvelopeProof)
		}
	}
	return nil
}

func (e *Env) dagCompile(args []string) error {
	fuse := true
	dryRun, apply, asJSON := false, false, false
	minRuns := dagcompile.DefaultMinRuns
	builderName, extractorName, outPath, dataDir, target := "", "", "", "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help":
			e.out("%s", dagCompileUsage)
			return nil
		case "--no-fuse":
			fuse = false
		case "--fuse":
			fuse = true
		case "--dry-run":
			dryRun = true
		case "--apply":
			apply = true
		case "--json":
			asJSON = true
		case "--out":
			if i+1 >= len(args) {
				e.errf("daisugi dag compile: --out requires a value\n")
				return exit(2)
			}
			outPath = args[i+1]
			i++
		case "--data-dir":
			if i+1 >= len(args) {
				e.errf("daisugi dag compile: --data-dir requires a value\n")
				return exit(2)
			}
			dataDir = wardenroot.PathStr(args[i+1])
			i++
		case "--builder":
			if i+1 >= len(args) {
				e.errf("daisugi dag compile: --builder requires a profile\n")
				return exit(2)
			}
			builderName = args[i+1]
			i++
		case "--extractor":
			if i+1 >= len(args) {
				e.errf("daisugi dag compile: --extractor requires a profile\n")
				return exit(2)
			}
			extractorName = args[i+1]
			i++
		case "--min-runs":
			if i+1 >= len(args) {
				e.errf("daisugi dag compile: --min-runs requires an integer\n")
				return exit(2)
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 {
				e.errf("daisugi dag compile: --min-runs must be a positive integer\n")
				return exit(2)
			}
			minRuns = n
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				e.errf("daisugi dag compile: unknown option %s\n", args[i])
				return exit(2)
			}
			if target != "" {
				e.errf("daisugi dag compile: unexpected argument %s\n", args[i])
				return exit(2)
			}
			target = args[i]
		}
	}
	if target == "" {
		e.errf("daisugi dag compile: missing PATH argument\n")
		return exit(2)
	}
	home := e.dataHome()
	if dataDir != "" {
		home = dataDir
	}
	cfg, _ := config.Load(filepath.Join(home, "config.yaml"))

	d, histories, err := loadDAGFromPath(target)
	if err != nil {
		return e.fail("dag compile", err)
	}
	opts := dagcompile.CompileOptions{
		MinRuns: minRuns,
		Fuse:    fuse,
		Sandbox: improveSandbox,
	}
	if builderName != "" || extractorName != "" {
		profiles := agentprof.Resolve(agentprof.ConfiguredTable(home), e.lookup)
		var ladder []string
		if icfg, ierr := callimprove.ReadConfig(home); ierr == nil {
			ladder = icfg.Ladder
		}
		// A node's own model labels its held-out variants.
		opts.Oracle = func(model string) (callimprove.Replayer, error) {
			p := oracleProfile(profiles, ladder, model)
			if p == nil {
				return nil, fmt.Errorf("no openai-wire agent profile names the model %q", model)
			}
			return e.improveReplayer(p, model)
		}
		if builderName != "" {
			p, why := profiles.Lookup(&builderName)
			if p == nil {
				return e.fail("dag compile", fmt.Errorf("builder profile: %s", why))
			}
			mc, cerr := e.improveModelClient(p)
			if cerr != nil {
				return e.fail("dag compile", cerr)
			}
			opts.Builder = mc
			if p.Model != nil {
				opts.BuilderInfo = &callimprove.Rung{Profile: p.Name, Model: *p.Model}
			}
		}
		if extractorName != "" {
			if p, _ := profiles.Lookup(&extractorName); p != nil {
				if mc, cerr := e.improveModelClient(p); cerr == nil {
					opts.Extractor = mc
					if p.Model != nil {
						opts.ExtractorInfo = &callimprove.Rung{Profile: p.Name, Model: *p.Model}
					}
				}
			}
		}
	}

	rep, err := dagcompile.CompileDAG(context.Background(), d, histories, opts)
	if err != nil {
		return e.fail("dag compile", err)
	}

	wrote := ""
	if apply && !dryRun {
		if !cfg.SelfImprove {
			e.errf("daisugi dag compile: self_improve is off in config.yaml; refusing --apply\n")
			return exit(1)
		}
		if outPath == "" {
			return e.fail("dag compile", fmt.Errorf("--apply requires --out PATH"))
		}
		b, err := d.ExportJSON()
		if err != nil {
			return e.fail("dag compile", err)
		}
		if err := os.WriteFile(outPath, append(b, '\n'), 0o600); err != nil {
			return e.fail("dag compile", err)
		}
		wrote = outPath
	}

	if asJSON {
		b, err := json.MarshalIndent(map[string]any{
			"report": rep,
			"dag":    d,
			"wrote":  wrote,
		}, "", "  ")
		if err != nil {
			return e.fail("dag compile", err)
		}
		e.out("%s\n", b)
		return nil
	}

	e.out("DAG %s: promoted=%d fused=%d nodes=%d\n", d.Name, rep.PromotedCount, rep.FusedCount, len(d.Nodes))
	for _, nr := range rep.NodeResults {
		e.out("  %s: %s -> %s (%s)\n", nr.NodeID, nr.FromTier, nr.ToTier, nr.Reason)
	}
	if rep.Fusion != nil {
		for _, f := range rep.Fusion.Fused {
			e.out("  fused %s <- [%s] (%s)\n", f.FusedNodeID, strings.Join(f.OriginalNodeIDs, " -> "), f.EnvelopeProof)
		}
		for _, rej := range rep.Fusion.Rejected {
			e.out("  fusion rejected [%s]: %s\n", strings.Join(rej.NodeIDs, " -> "), rej.Reason)
		}
	}
	if wrote != "" {
		e.out("wrote %s\n", wrote)
	}
	return nil
}

func (e *Env) dagExportJSON(args []string) error {
	fuse := false
	outPath, target := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help":
			e.out("%s", dagExportJSONUsage)
			return nil
		case "--fuse":
			fuse = true
		case "--out":
			if i+1 >= len(args) {
				e.errf("daisugi dag export-json: --out requires a value\n")
				return exit(2)
			}
			outPath = args[i+1]
			i++
		case "--data-dir":
			if i+1 >= len(args) {
				e.errf("daisugi dag export-json: --data-dir requires a value\n")
				return exit(2)
			}
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				e.errf("daisugi dag export-json: unknown option %s\n", args[i])
				return exit(2)
			}
			if target != "" {
				e.errf("daisugi dag export-json: unexpected argument %s\n", args[i])
				return exit(2)
			}
			target = args[i]
		}
	}
	if target == "" {
		e.errf("daisugi dag export-json: missing PATH argument\n")
		return exit(2)
	}
	d, _, err := loadDAGFromPath(target)
	if err != nil {
		return e.fail("dag export-json", err)
	}
	if fuse {
		if _, err := dagcompile.FuseDAG(d, dagcompile.FuseOptions{Sandbox: improveSandbox}); err != nil {
			return e.fail("dag export-json", err)
		}
	}
	b, err := d.ExportJSON()
	if err != nil {
		return e.fail("dag export-json", err)
	}
	if outPath != "" {
		if err := os.WriteFile(outPath, append(b, '\n'), 0o600); err != nil {
			return e.fail("dag export-json", err)
		}
		return nil
	}
	e.out("%s\n", b)
	return nil
}

func emptyDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
