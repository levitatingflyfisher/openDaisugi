package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

// pathways export writes the public copy: no prompt text
// (tests/test_pathway_public.py).

const exportPrompt = "move the Ledger budget rows for our family into the new sheet"

func storeWith(t *testing.T, dd, steps string) {
	t.Helper()
	v, err := pyjson.Loads(`{"id": "pathway_x", "task_description": "Move the ` + exportPrompt + `", "task_embedding": [0.5, 0.5],
		"envelope": {"id": "env_00000001", "generated_by": "distilled", "task": "` + exportPrompt + `", "permissions": {"shell": true, "shell_allowlist": ["ls"]}},
		"plan_template": {"id": "plan_00000001", "source": "hook-capture", "task": "` + exportPrompt + `", "steps": ` + steps + `},
		"source_trace_ids": ["t1"], "distilled_at": 1000.0}`)
	if err != nil {
		t.Fatal(err)
	}
	out, verr := pmodel.Validate("CompiledPathway", pmodel.CompiledPathway, v, pmodel.Python)
	if verr != nil {
		t.Fatal(verr)
	}
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutPathway(&pathways.Pathway{Obj: out.(*pyjson.Object)}); err != nil {
		t.Fatal(err)
	}
}

func TestPathwaysExportWritesNoPromptText(t *testing.T) {
	for _, format := range []string{"json", "skill", "md", "mermaid", "smtlib"} {
		home, dd := autoTendHome(t, "matcher_model: lexical\n")
		storeWith(t, dd, `[{"id": "s1", "type": "shell", "command": "ls /work"}]`)
		out := filepath.Join(home, "out."+format)
		code, stdout, errText := run(t, home, "", "pathways", "export", "pathway_x", out, "--format", format, "--data-dir", dd)
		if code != 0 {
			t.Fatalf("%s: exit %d %q %q", format, code, stdout, errText)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{"Ledger", "budget", "family", "sheet"} {
			if strings.Contains(string(b), w) {
				t.Fatalf("%s: %q in %s", format, w, b)
			}
		}
		if format == "json" && !strings.Contains(string(b), `"task_description": "A pathway of 1 step: shell 1."`) {
			t.Fatalf("%s", b)
		}
	}
}

func TestPathwaysExportRefusesFreeTextAndWritesNothing(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeWith(t, dd, `[{"id": "s1", "type": "task", "prompt": "`+exportPrompt+`"}]`)
	out := filepath.Join(home, "out.json")
	code, _, errText := run(t, home, "", "pathways", "export", "pathway_x", out, "--format", "json", "--data-dir", dd)
	if code != 1 || !strings.Contains(errText, "error: step s1 (task)") {
		t.Fatalf("exit %d %q", code, errText)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("wrote the export")
	}
}
