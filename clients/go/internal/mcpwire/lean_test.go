package mcpwire

import (
	"encoding/json"
	"testing"
)

func TestLeanToolsListShrinksPayloadAndPreservesAllToolsAndSchemas(t *testing.T) {
	stdBytes := len(ToolsList)
	leanBytes := len(LeanToolsListJSON)
	if leanBytes >= stdBytes {
		t.Fatalf("lean tools/list (%d B) must be smaller than standard (%d B)", leanBytes, stdBytes)
	}
	const originalVerboseBaseline = 13622
	t.Logf("daisugi mcp tools/list: verbose baseline %d B -> standard %d B -> --mcp-lean %d B (-%d B vs std, -%d B / -%d%% vs baseline; approx %d tokens)",
		originalVerboseBaseline, stdBytes, leanBytes, stdBytes-leanBytes,
		originalVerboseBaseline-leanBytes, ((originalVerboseBaseline-leanBytes)*100)/originalVerboseBaseline,
		(leanBytes+3)/4)

	var stdDoc, leanDoc struct {
		Tools []struct {
			Name         string         `json:"name"`
			Description  string         `json:"description"`
			InputSchema  map[string]any `json:"inputSchema"`
			OutputSchema map[string]any `json:"outputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(ToolsList), &stdDoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(LeanToolsListJSON), &leanDoc); err != nil {
		t.Fatal(err)
	}
	if len(leanDoc.Tools) != len(ToolNames) {
		t.Fatalf("want %d tools, got %d", len(ToolNames), len(leanDoc.Tools))
	}
	for i, lt := range leanDoc.Tools {
		st := stdDoc.Tools[i]
		if lt.Name != st.Name {
			t.Fatalf("tool[%d] name = %q, want %q", i, lt.Name, st.Name)
		}
		if lt.Description == "" {
			t.Fatalf("tool %q has empty lean description", lt.Name)
		}
		if lt.InputSchema["type"] != "object" {
			t.Fatalf("tool %q lost inputSchema.type=object", lt.Name)
		}
		if lt.OutputSchema["type"] != "object" {
			t.Fatalf("tool %q lost outputSchema.type=object", lt.Name)
		}
		// Every property key in standard inputSchema must stay in lean inputSchema.
		sProps, _ := st.InputSchema["properties"].(map[string]any)
		lProps, _ := lt.InputSchema["properties"].(map[string]any)
		if len(lProps) != len(sProps) {
			t.Fatalf("tool %q properties count = %d, want %d", lt.Name, len(lProps), len(sProps))
		}
		for k := range sProps {
			if _, ok := lProps[k]; !ok {
				t.Fatalf("tool %q lost input property %q", lt.Name, k)
			}
		}
	}
}

func TestLeanToolsListStripsVerboseBloat(t *testing.T) {
	verbose := `{"tools":[{"name":"demo","description":"First sentence here. Second verbose sentence that burns tokens.\nThird paragraph.","inputSchema":{"$schema":"https://json-schema.org/draft/2020-12/schema","title":"DemoIn","type":"object","additionalProperties":true,"properties":{"x":{"title":"X","type":"string","pattern":"^[a-z]+$","description":"Long prop explanation"}},"required":["x"]}}]}`
	lean := LeanToolsList(verbose)
	if len(lean) >= len(verbose)/2+40 {
		t.Fatalf("expected major trim, got %d -> %d bytes: %s", len(verbose), len(lean), lean)
	}
	var doc struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(lean), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Tools[0].Description != "First sentence here." {
		t.Fatalf("description = %q", doc.Tools[0].Description)
	}
	xProp := doc.Tools[0].InputSchema["properties"].(map[string]any)["x"].(map[string]any)
	if xProp["pattern"] != "^[a-z]+$" || xProp["type"] != "string" {
		t.Fatalf("lost validation constraints: %v", xProp)
	}
	if _, ok := xProp["title"]; ok {
		t.Fatalf("title not stripped: %v", xProp)
	}
}
