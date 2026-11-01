package install

import (
	_ "embed"
	"os"

	"daisugi-verify/internal/wardenroot"
)

// codexRules is codex_rules.render(): the warden's prefix-shaped cases in
// Codex's own rule form. Python is the source; regenerate the asset with
// `uv run python -m opendaisugi.codex_rules > <this asset>`, and
// tests/test_codex_rules.py holds the two equal.
//
//go:embed assets/codex/opendaisugi.rules
var codexRules string

// codexRulesStep is the plan step of codex_rules (CodexRuntime.plan).
const codexRulesStep = "Write Codex rules: the verbs that change how the warden enforces are forbidden rules"

// CodexRulesPath is codex_rules.rules_path.
func CodexRulesPath(home string) string {
	return wardenroot.Join(home, ".codex/rules/opendaisugi.rules")
}

// PlanCodexRules is codex_rules.write: the file when it is missing or
// differs, else nothing. No backup: the file is daisugi's own.
func PlanCodexRules(p string) (*Edit, error) {
	if b, err := os.ReadFile(p); err == nil && string(b) == codexRules {
		return nil, nil
	}
	return &Edit{Path: p, Kind: "md", Content: codexRules}, nil
}
