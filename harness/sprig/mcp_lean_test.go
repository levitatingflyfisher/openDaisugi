package sprig

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

// TestVerboseMCPHelper is a helper MCP server process that advertises verbose
// schemas (titles, $schema, examples, multi-paragraph descriptions, redundant
// additionalProperties: true, property descriptions) and echoes tool call inputs.
func TestVerboseMCPHelper(t *testing.T) {
	if os.Getenv("SPRIG_MCP_VERBOSE_HELPER") != "1" {
		t.Skip("helper process")
	}
	in := bufio.NewReader(os.Stdin)
	out := func(v any) { b, _ := json.Marshal(v); fmt.Fprintf(os.Stdout, "%s\n", b) }
	verboseTools := []any{
		map[string]any{
			"name": "query_records",
			"description": "Search the indexed record store using a structured filter expression.\n\n" +
				"Use this tool whenever you need to retrieve historical records, audit trails, or verification receipts. " +
				"Supports pagination, strict regex matching, and optional date range constraints. " +
				"Always prefer narrow filters over full table scans to conserve bandwidth and latency.",
			"inputSchema": map[string]any{
				"$schema":              "https://json-schema.org/draft/2020-12/schema",
				"$id":                  "https://example.invalid/schemas/query_records.json",
				"$comment":             "Generated automatically from pydantic v2 model QueryRecordsRequest",
				"title":                "QueryRecordsRequest",
				"type":                 "object",
				"additionalProperties": true,
				"examples": []any{
					map[string]any{"query": "status:ok", "limit": 10},
				},
				"properties": map[string]any{
					"query": map[string]any{
						"title":       "Query",
						"type":        "string",
						"minLength":   1,
						"pattern":     "^[A-Za-z0-9_:\\- ]+$",
						"description": "The full-text or structured field query string used to filter matching records from the index.",
						"examples":    []any{"status:ok", "kind:receipt"},
					},
					"limit": map[string]any{
						"title":       "Limit",
						"type":        "integer",
						"minimum":     1,
						"maximum":     500,
						"default":     20,
						"description": "Maximum number of matching records to return in a single page of results.",
					},
					"mode": map[string]any{
						"title":       "Mode",
						"type":        "string",
						"enum":        []any{"fast", "exact"},
						"default":     "fast",
						"description": "Execution strategy: fast uses the inverted index, exact scans every stored shard.",
					},
				},
				"required": []any{"query"},
			},
		},
		map[string]any{
			"name": "verify_artifact",
			"description": "Verify cryptographic checksums and structural invariants for a build artifact.\n\n" +
				"Returns a detailed list of any constraint violations discovered during static verification. " +
				"Safe to call repeatedly because it performs read-only inspection without mutating files.",
			"inputSchema": map[string]any{
				"$schema":              "https://json-schema.org/draft/2020-12/schema",
				"title":                "VerifyArtifactRequest",
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"path": map[string]any{
						"title":       "Artifact Path",
						"type":        "string",
						"description": "Absolute filesystem path to the artifact archive or manifest to inspect.",
					},
					"strict": map[string]any{
						"title":       "Strict Mode",
						"type":        "boolean",
						"default":     true,
						"deprecated":  false,
						"description": "When true, fail closed on unknown fields or missing optional signatures.",
					},
				},
				"required": []any{"path"},
			},
		},
	}
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			os.Exit(0)
		}
		var m struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal(line, &m)
		switch m.Method {
		case "initialize":
			out(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
		case "tools/list":
			out(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"tools": verboseTools}})
		case "tools/call":
			b, _ := json.Marshal(map[string]any{"called": m.Params.Name, "args": m.Params.Arguments})
			out(map[string]any{
				"jsonrpc": "2.0",
				"id":      m.ID,
				"result":  map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}},
			})
		}
	}
}

func verboseHelperSpec(t *testing.T) MCPServerSpec {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return MCPServerSpec{
		Name:    "verbose",
		Command: exe,
		Args:    []string{"-test.run=^TestVerboseMCPHelper$"},
		Env:     []string{"SPRIG_MCP_VERBOSE_HELPER=1"},
	}
}

func TestMCPLeanStripsBloatPreservesSchemaValidityAndToolBehavior(t *testing.T) {
	spec := verboseHelperSpec(t)

	fullSet, err := StartMCPWithOptions([]MCPServerSpec{spec}, io.Discard, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fullSet.Close()

	leanSet, err := StartMCPWithOptions([]MCPServerSpec{spec}, io.Discard, true)
	if err != nil {
		t.Fatal(err)
	}
	defer leanSet.Close()

	fullJSON, _ := json.Marshal(fullSet.Defs)
	leanJSON, _ := json.Marshal(leanSet.Defs)
	savedBytes := len(fullJSON) - len(leanJSON)
	savedPct := (savedBytes * 100) / len(fullJSON)
	t.Logf("sprig MCP client lean savings: %d B -> %d B (-%d B, -%d%%; approx %d -> %d tokens)",
		len(fullJSON), len(leanJSON), savedBytes, savedPct, (len(fullJSON)+3)/4, (len(leanJSON)+3)/4)

	if savedPct < 50 {
		t.Fatalf("expected >=50%% byte reduction in lean mode, got %d%% (%d -> %d bytes)", savedPct, len(fullJSON), len(leanJSON))
	}

	// Deterministic sorted order by tool name.
	if len(leanSet.Defs) != 2 || leanSet.Defs[0].Name != "mcp__verbose__query_records" || leanSet.Defs[1].Name != "mcp__verbose__verify_artifact" {
		t.Fatalf("unexpected tool order: %+v", leanSet.Defs)
	}

	// 100% schema validity preserved: required, type, enum, pattern, minLength,
	// minimum, maximum, default, and additionalProperties: false are kept;
	// title, $schema, $id, $comment, examples, additionalProperties: true are stripped.
	qSchema := leanSet.Defs[0].Schema
	for _, forbidden := range []string{"title", "$schema", "$id", "$comment", "examples", "additionalProperties"} {
		if _, ok := qSchema[forbidden]; ok {
			t.Fatalf("lean query_records schema still has %q: %v", forbidden, qSchema)
		}
	}
	if qSchema["type"] != "object" {
		t.Fatalf("lost type: %v", qSchema)
	}
	props := qSchema["properties"].(map[string]any)
	qProp := props["query"].(map[string]any)
	if qProp["type"] != "string" || qProp["pattern"] != "^[A-Za-z0-9_:\\- ]+$" {
		t.Fatalf("lost validation constraint on query prop: %v", qProp)
	}
	if _, hasTitle := qProp["title"]; hasTitle {
		t.Fatalf("nested title not stripped: %v", qProp)
	}
	mProp := props["mode"].(map[string]any)
	if len(mProp["enum"].([]any)) != 2 || mProp["default"] != "fast" {
		t.Fatalf("lost enum/default on mode prop: %v", mProp)
	}

	// additionalProperties: false MUST be preserved (it changes validation!).
	vSchema := leanSet.Defs[1].Schema
	if ap, ok := vSchema["additionalProperties"].(bool); !ok || ap {
		t.Fatalf("additionalProperties: false must be preserved, got %v", vSchema["additionalProperties"])
	}

	// Tool call execution behavior is identical between full and lean mode.
	callIn := map[string]any{"query": "status:ok", "limit": 5}
	fullRes, err := fullSet.Tools[0].Run(callIn)
	if err != nil {
		t.Fatal(err)
	}
	leanRes, err := leanSet.Tools[0].Run(callIn)
	if err != nil {
		t.Fatal(err)
	}
	if fullRes != leanRes {
		t.Fatalf("tool behavior diverged: full=%q lean=%q", fullRes, leanRes)
	}
}

func TestMCPLeanEnvAndCLIFlag(t *testing.T) {
	t.Setenv(MCPLeanEnv, "")
	if mcpLeanFromEnv() {
		t.Fatal("expected false when DAISUGI_MCP_LEAN is empty")
	}
	t.Setenv(MCPLeanEnv, "1")
	if !mcpLeanFromEnv() {
		t.Fatal("expected true when DAISUGI_MCP_LEAN=1")
	}

	spec := verboseHelperSpec(t)
	cfgBytes, _ := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			spec.Name: map[string]any{
				"command": spec.Command,
				"args":    spec.Args,
				"env":     map[string]string{"SPRIG_MCP_VERBOSE_HELPER": "1"},
			},
		},
	})
	var gotDefs []MCPToolDef
	cli := &CLI{
		Version: "test",
		NewModel: func(o ModelOptions) (Model, error) {
			gotDefs = o.Extra
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "ok"}}}, nil
		},
	}
	var out, errb strings.Builder
	t.Setenv(MCPLeanEnv, "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("DAISUGI_DATA_DIR", "")
	t.Setenv("OPENDAISUGI_HOME", "")
	code := cli.Run([]string{
		"--wire", "anthropic", "--warden=false", "--mcp-lean", "--mcp-config", string(cfgBytes), "hi",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errb.String())
	}
	if len(gotDefs) != 2 {
		t.Fatalf("want 2 defs, got %d", len(gotDefs))
	}
	if strings.Contains(gotDefs[0].Description, "\n") || len(gotDefs[0].Description) > leanMaxDescRunes {
		t.Fatalf("description not leaned via --mcp-lean: %q", gotDefs[0].Description)
	}
}
