package mcpwire

import (
	"encoding/json"
	"strings"
)

// MCPLeanEnv enables ultra-lean MCP tools/list responses when set to a truthy
// value ("1", "true", "yes", "on").
const MCPLeanEnv = "DAISUGI_MCP_LEAN"

// LeanFromEnv reports whether DAISUGI_MCP_LEAN is enabled in getenv.
func LeanFromEnv(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(getenv(MCPLeanEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// LeanToolsListJSON is the precomputed ultra-lean tools/list JSON payload for
// `daisugi mcp serve --mcp-lean` (or DAISUGI_MCP_LEAN=1). It keeps all 12
// tools in order, every parameter name/type/default/required field, and valid
// JSON input/output schemas while trimming multi-sentence descriptions to a
// concise single-sentence summary and stripping non-validating metadata.
var LeanToolsListJSON = LeanToolsList(ToolsList)

var nonValidatingKeys = map[string]bool{
	"title":       true,
	"$schema":     true,
	"$id":         true,
	"$comment":    true,
	"examples":    true,
	"readOnly":    true,
	"writeOnly":   true,
	"deprecated":  true,
	"description": true,
}

// LeanDescription collapses whitespace and keeps only the first sentence
// (capped to 96 bytes on a word boundary) for minimal token cost.
func LeanDescription(desc string) string {
	flat := strings.Join(strings.Fields(desc), " ")
	if flat == "" {
		return ""
	}
	if idx := strings.Index(flat, ". "); idx > 0 {
		flat = flat[:idx+1]
	}
	const maxLen = 96
	if len(flat) > maxLen {
		cut := flat[:maxLen-3]
		if sp := strings.LastIndexByte(cut, ' '); sp > len(cut)/2 {
			cut = cut[:sp]
		}
		flat = strings.TrimRight(cut, " ,;:") + "..."
	}
	return flat
}

func leanSchemaVal(v any, inProps bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if !inProps {
				if nonValidatingKeys[k] {
					continue
				}
				if k == "additionalProperties" {
					if b, ok := val.(bool); ok && b {
						continue
					}
				}
			}
			if !inProps && (k == "properties" || k == "$defs" || k == "definitions") {
				out[k] = leanSchemaVal(val, true)
			} else {
				out[k] = leanSchemaVal(val, false)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = leanSchemaVal(elem, false)
		}
		return out
	default:
		return v
	}
}

// LeanToolsList transforms a tools/list result JSON string into a minimal,
// schema-valid, deterministic JSON payload.
func LeanToolsList(raw string) string {
	var doc struct {
		Tools []struct {
			Name         string         `json:"name"`
			Description  string         `json:"description"`
			InputSchema  map[string]any `json:"inputSchema"`
			OutputSchema map[string]any `json:"outputSchema,omitempty"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return raw
	}
	outTools := make([]map[string]any, 0, len(doc.Tools))
	for _, t := range doc.Tools {
		inSchema, _ := leanSchemaVal(t.InputSchema, false).(map[string]any)
		if inSchema == nil {
			inSchema = map[string]any{"type": "object"}
		}
		entry := map[string]any{
			"name":        t.Name,
			"description": LeanDescription(t.Description),
			"inputSchema": inSchema,
		}
		if t.OutputSchema != nil {
			if outSchema, ok := leanSchemaVal(t.OutputSchema, false).(map[string]any); ok {
				entry["outputSchema"] = outSchema
			}
		}
		outTools = append(outTools, entry)
	}
	b, err := json.Marshal(map[string]any{"tools": outTools})
	if err != nil {
		return raw
	}
	return string(b)
}
