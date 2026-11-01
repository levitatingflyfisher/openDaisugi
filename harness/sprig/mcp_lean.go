package sprig

import (
	"os"
	"strings"
)

// MCPLeanEnv enables lean MCP tool schema stripping when set to a truthy value.
const MCPLeanEnv = "DAISUGI_MCP_LEAN"

// leanMaxDescRunes caps a tool description in lean mode so verbose multi-line
// essays do not inflate every prompt turn.
const leanMaxDescRunes = 120

// mcpLeanFromEnv reports whether DAISUGI_MCP_LEAN is set to a truthy value.
func mcpLeanFromEnv() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(MCPLeanEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// LeanMCPDescription collapses whitespace and keeps only the first sentence
// (capped at leanMaxDescRunes runes) for minimal token overhead.
func LeanMCPDescription(desc string) string {
	flat := strings.Join(strings.Fields(desc), " ")
	if flat == "" {
		return ""
	}
	// Keep the first sentence when one ends with ". " or ".".
	if idx := strings.Index(flat, ". "); idx > 0 {
		flat = flat[:idx+1]
	}
	if len([]rune(flat)) > leanMaxDescRunes {
		cut := truncateRunes(flat, leanMaxDescRunes-3)
		if sp := strings.LastIndexByte(cut, ' '); sp > len(cut)/2 {
			cut = cut[:sp]
		}
		flat = strings.TrimRight(cut, " ,;:") + "..."
	}
	return flat
}

// nonValidatingSchemaKeys are JSON Schema annotation keywords that carry no
// validation semantics and only burn prompt tokens.
var nonValidatingSchemaKeys = map[string]bool{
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

// LeanMCPSchema returns a stripped copy of schema with non-validating metadata
// removed while preserving 100% of validation constraints (type, properties,
// required, enum, const, items, anyOf, oneOf, allOf, not, default, pattern,
// format, bounds, and additionalProperties: false).
func LeanMCPSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return map[string]any{"type": "object"}
	}
	out, _ := leanSchemaValue(schema, false).(map[string]any)
	if out == nil {
		return map[string]any{"type": "object"}
	}
	return out
}

func leanSchemaValue(v any, inPropsMap bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if !inPropsMap {
				if nonValidatingSchemaKeys[k] {
					continue
				}
				// additionalProperties: true is the JSON Schema default.
				if k == "additionalProperties" {
					if b, ok := val.(bool); ok && b {
						continue
					}
				}
			}
			if !inPropsMap && (k == "properties" || k == "$defs" || k == "definitions") {
				out[k] = leanSchemaValue(val, true)
			} else {
				out[k] = leanSchemaValue(val, false)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = leanSchemaValue(elem, false)
		}
		return out
	default:
		return v
	}
}

// LeanMCPToolDef returns a token-efficient copy of def with verbose
// descriptions and non-validating schema metadata stripped while preserving
// tool name and full input schema validity.
func LeanMCPToolDef(def MCPToolDef) MCPToolDef {
	return MCPToolDef{
		Name:        def.Name,
		Description: LeanMCPDescription(def.Description),
		Schema:      LeanMCPSchema(def.Schema),
	}
}

// LeanMCPToolDefs applies LeanMCPToolDef to every tool in defs.
func LeanMCPToolDefs(defs []MCPToolDef) []MCPToolDef {
	if len(defs) == 0 {
		return defs
	}
	out := make([]MCPToolDef, len(defs))
	for i, d := range defs {
		out[i] = LeanMCPToolDef(d)
	}
	return out
}
