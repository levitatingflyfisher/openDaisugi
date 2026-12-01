package sprig

import (
	"regexp"
	"sort"
	"strings"
)

// HitRatePct returns the percentage of turns 2..N whose static prefix hash
// matched the turn-1 baseline prefix hash. Returns 100.0 when fewer than 2
// turns have been observed (no drift occurred).
func (t PrefixCacheTelemetry) HitRatePct() float64 {
	if t.Turns <= 1 {
		return 100.0
	}
	checks := t.Turns - 1
	return (float64(t.PrefixCacheHits) * 100.0) / float64(checks)
}

// generalVolatilePrefixPatterns detect dynamic per-turn/per-run tokens that
// bust KV prefix caching when placed inside a static system prompt.
var generalVolatilePrefixPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})?\b`),
	regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`),
	regexp.MustCompile(`\b(?:timestamp|at|pid|turn|session|request_id|trace_id|run_id|scratch_dir)=\S+`),
	regexp.MustCompile(`/tmp/(?:opendaisugi-claude|sprig-agy|daisugi-agentic)-[A-Za-z0-9._-]+`),
	regexp.MustCompile(`\bepoch=\d{10,13}\b`),
}

// multiSpaceRe collapses runs of spaces left after stripping volatile markers.
var multiSpaceRe = regexp.MustCompile(`[ \t]{2,}`)

// SanitizeStaticPrefix removes volatile per-turn or per-run tokens (RFC3339
// timestamps, UUIDs, PIDs, turn counters, session/request IDs, and ephemeral
// scratch paths) from prefix and returns both the cache-stable static prefix
// and the relocated volatile tokens in order.
func SanitizeStaticPrefix(prefix string) (clean string, relocated []string) {
	if strings.TrimSpace(prefix) == "" {
		return "", nil
	}
	seen := map[string]bool{}
	working := prefix
	for _, pat := range generalVolatilePrefixPatterns {
		matches := pat.FindAllString(working, -1)
		for _, m := range matches {
			if !seen[m] {
				seen[m] = true
				relocated = append(relocated, m)
			}
		}
		working = pat.ReplaceAllString(working, "")
	}
	// Clean up lines left empty or with stray spaces without altering static prose.
	rawLines := strings.Split(working, "\n")
	outLines := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		collapsed := strings.TrimSpace(multiSpaceRe.ReplaceAllString(ln, " "))
		if collapsed == "[session-meta]" || collapsed == "[run-context]" || collapsed == "[meta]" {
			continue
		}
		outLines = append(outLines, strings.TrimRight(multiSpaceRe.ReplaceAllString(ln, " "), " \t"))
	}
	clean = strings.TrimSpace(strings.Join(outLines, "\n"))
	return clean, relocated
}

// SplitStaticDynamicPrompt enforces strict static-before-dynamic prompt
// ordering: any volatile tokens accidentally present in system are extracted
// and combined with volatileTail into a deterministic tail context line,
// keeping staticPrefix byte-identical across turns 1..N.
func SplitStaticDynamicPrompt(system, volatileTail string) (staticPrefix, dynamicTail string) {
	clean, relocated := SanitizeStaticPrefix(system)
	if extra := strings.TrimSpace(volatileTail); extra != "" {
		relocated = append(relocated, extra)
	}
	if len(relocated) == 0 {
		return clean, ""
	}
	return clean, "[run-context] " + strings.Join(relocated, " ")
}

// CompactExtraToolDefs returns a lexicographically sorted, schema-compacted
// copy of defs so MCP/extra tool schemas stay both minimal and byte-exact for
// KV prefix caching across turns.
func CompactExtraToolDefs(defs []MCPToolDef) []MCPToolDef {
	if len(defs) == 0 {
		return nil
	}
	compacted := LeanMCPToolDefs(defs)
	sort.SliceStable(compacted, func(i, j int) bool {
		return compacted[i].Name < compacted[j].Name
	})
	return compacted
}
