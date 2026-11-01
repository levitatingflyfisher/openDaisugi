package callimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/llm"
)

// ModelClient is the provider-agnostic completion interface used by
// script synthesis (the builder model) and fallback parameter extraction
// (a small model). Any configured provider (OpenAI-compatible, Anthropic
// Messages, Ollama) plugs in through openDaisugi's llm.Client.
type ModelClient interface {
	Complete(ctx context.Context, system, user string) (string, error)
}

// LLMModelClient adapts openDaisugi's provider-agnostic llm.Client to
// ModelClient for any HTTP-wire agent profile (openai, anthropic, or
// ollama prefixes). It never spawns a vendor CLI binary.
type LLMModelClient struct {
	Client   *llm.Client
	Model    string
	BaseURL  string
	APIKey   string
	TimeoutS float64
	JSONMode bool
}

// NewProfileModelClient builds a provider-agnostic ModelClient from an
// agent profile, routed through llm.Client.CompleteCtx.
func NewProfileModelClient(client *llm.Client, prof *agentprof.Profile, timeoutS float64, jsonMode bool) (*LLMModelClient, error) {
	if client == nil {
		return nil, errors.New("no llm client configured")
	}
	if prof == nil {
		return nil, errors.New("no agent profile configured")
	}
	if prof.Model == nil || strings.TrimSpace(*prof.Model) == "" {
		return nil, fmt.Errorf("agent profile %s names no model", prof.Name)
	}
	model := strings.TrimSpace(*prof.Model)
	switch prof.Wire {
	case "openai":
		if !hasWirePrefix(model) {
			model = "openai/" + model
		}
	case "anthropic":
		if !hasWirePrefix(model) {
			model = "anthropic/" + model
		}
	default:
		return nil, fmt.Errorf("agent profile %s uses wire %q; script synthesis and extraction require an HTTP wire (openai or anthropic)", prof.Name, prof.Wire)
	}
	baseURL := ""
	if prof.BaseURL != nil {
		baseURL = *prof.BaseURL
	}
	apiKey := ""
	if prof.Key != nil {
		apiKey = *prof.Key
	}
	if timeoutS <= 0 {
		timeoutS = 120
	}
	return &LLMModelClient{
		Client:   client,
		Model:    model,
		BaseURL:  baseURL,
		APIKey:   apiKey,
		TimeoutS: timeoutS,
		JSONMode: jsonMode,
	}, nil
}

func hasWirePrefix(model string) bool {
	for _, p := range []string{"openai/", "anthropic/", "ollama/", "ollama_chat/"} {
		if strings.HasPrefix(model, p) {
			return true
		}
	}
	return false
}

// Complete sends one system+user prompt via openDaisugi's llm.Client.
func (c *LLMModelClient) Complete(ctx context.Context, system, user string) (string, error) {
	msgs := []llm.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}
	opts := llm.BodyOpts{MaxTokens: -1, JSONObject: c.JSONMode}
	reply, err := c.Client.CompleteCtx(ctx, c.Model, c.BaseURL, c.APIKey, msgs, opts, c.TimeoutS)
	if err != nil {
		return "", err
	}
	if reply.Cut {
		return "", errors.New("model reply was cut at max_tokens")
	}
	return reply.Text, nil
}

// ParamSpec describes one parameter of a CPU-ARC parameterized script
// (ADR-0036 2(a)), combining extraction hints (regex or JSONPath) with
// type and range constraints.
type ParamSpec struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`               // "string", "integer", "number", "boolean" (also accepts "int", "float", "bool")
	Pattern  string   `json:"pattern,omitempty"`  // Go RE2 regex against user text (group 1 if present, else group 0)
	JSONPath string   `json:"jsonpath,omitempty"` // dot/index path into JSON user text, e.g. "$.ticket.id"
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Enum     []any    `json:"enum,omitempty"`
	Required bool     `json:"required"`
}

// BuildParamSchema derives a JSON Schema Draft-07 object schema from
// params when an explicit schema is not provided.
func BuildParamSchema(params []ParamSpec) map[string]any {
	props := map[string]any{}
	var req []string
	for _, p := range params {
		if p.Name == "" {
			continue
		}
		prop := map[string]any{"type": canonicalJSONType(p.Type)}
		if p.Min != nil {
			prop["minimum"] = *p.Min
		}
		if p.Max != nil {
			prop["maximum"] = *p.Max
		}
		if len(p.Enum) > 0 {
			prop["enum"] = p.Enum
		}
		props[p.Name] = prop
		if p.Required {
			req = append(req, p.Name)
		}
	}
	schema := map[string]any{
		"$schema":              "http://json-schema.org/draft-07/schema#",
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(req) > 0 {
		schema["required"] = req
	}
	return schema
}

func canonicalJSONType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "int", "integer":
		return "integer"
	case "float", "double", "number":
		return "number"
	case "bool", "boolean":
		return "boolean"
	case "array":
		return "array"
	case "object":
		return "object"
	default:
		return "string"
	}
}

// ValidateSchema validates a decoded JSON value against a JSON Schema
// Draft-07 subset (type, required, properties, additionalProperties,
// minimum, maximum, exclusiveMinimum, exclusiveMaximum, minLength,
// maxLength, pattern, enum, items). Fail-closed on unsupported or invalid
// schema rules.
func ValidateSchema(schema map[string]any, val any) error {
	if len(schema) == 0 {
		return nil
	}
	return validateNode(schema, val, "$")
}

func validateNode(schema map[string]any, val any, path string) error {
	if t, ok := schema["type"].(string); ok && t != "" {
		if err := checkType(t, val, path); err != nil {
			return err
		}
	}
	if enumVals, ok := schema["enum"].([]any); ok && len(enumVals) > 0 {
		matched := false
		for _, ev := range enumVals {
			if jsonEqual(val, ev) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s: value not in enum", path)
		}
	}
	switch x := val.(type) {
	case string:
		if n, ok := asFloat(schema["minLength"]); ok && float64(len([]rune(x))) < n {
			return fmt.Errorf("%s: length below minLength %.0f", path, n)
		}
		if n, ok := asFloat(schema["maxLength"]); ok && float64(len([]rune(x))) > n {
			return fmt.Errorf("%s: length above maxLength %.0f", path, n)
		}
		if pat, ok := schema["pattern"].(string); ok && pat != "" {
			re, err := regexp.Compile(pat)
			if err != nil {
				return fmt.Errorf("%s: invalid schema pattern: %v", path, err)
			}
			if !re.MatchString(x) {
				return fmt.Errorf("%s: does not match pattern", path)
			}
		}
	case float64, int, int64, json.Number:
		f, _ := asFloat(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("%s: non-finite number", path)
		}
		if n, ok := asFloat(schema["minimum"]); ok && f < n {
			return fmt.Errorf("%s: %v below minimum %v", path, f, n)
		}
		if n, ok := asFloat(schema["maximum"]); ok && f > n {
			return fmt.Errorf("%s: %v above maximum %v", path, f, n)
		}
		if n, ok := asFloat(schema["exclusiveMinimum"]); ok && f <= n {
			return fmt.Errorf("%s: %v not above exclusiveMinimum %v", path, f, n)
		}
		if n, ok := asFloat(schema["exclusiveMaximum"]); ok && f >= n {
			return fmt.Errorf("%s: %v not below exclusiveMaximum %v", path, f, n)
		}
	case map[string]any:
		if reqRaw, ok := schema["required"]; ok {
			for _, name := range stringSlice(reqRaw) {
				if _, has := x[name]; !has {
					return fmt.Errorf("%s: missing required property %q", path, name)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		allowExtra := true
		if ap, ok := schema["additionalProperties"].(bool); ok {
			allowExtra = ap
		}
		for k, v := range x {
			if pschema, ok := props[k].(map[string]any); ok {
				if err := validateNode(pschema, v, path+"."+k); err != nil {
					return err
				}
			} else if !allowExtra {
				return fmt.Errorf("%s: unexpected property %q", path, k)
			}
		}
	case []any:
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, it := range x {
				if err := validateNode(itemSchema, it, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkType(want string, val any, path string) error {
	switch want {
	case "null":
		if val != nil {
			return fmt.Errorf("%s: want null", path)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("%s: want boolean", path)
		}
	case "string":
		if _, ok := val.(string); !ok {
			return fmt.Errorf("%s: want string", path)
		}
	case "integer":
		f, ok := asFloat(val)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
			return fmt.Errorf("%s: want integer", path)
		}
	case "number":
		f, ok := asFloat(val)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("%s: want number", path)
		}
	case "object":
		if _, ok := val.(map[string]any); !ok {
			return fmt.Errorf("%s: want object", path)
		}
	case "array":
		if _, ok := val.([]any); !ok {
			return fmt.Errorf("%s: want array", path)
		}
	default:
		return fmt.Errorf("%s: unsupported schema type %q", path, want)
	}
	return nil
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func stringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// ExtractParams extracts parameter values from userText using deterministic
// JSONPath/regex rules first (zero tokens, sub-millisecond), falling back
// to extractor (any provider-agnostic ModelClient) only if deterministic
// extraction misses a required parameter. The resulting object is validated
// against schema (or BuildParamSchema(params)).
func ExtractParams(ctx context.Context, userText string, params []ParamSpec, schema map[string]any, extractor ModelClient) (vals map[string]any, usedModel bool, err error) {
	if len(schema) == 0 && len(params) > 0 {
		schema = BuildParamSchema(params)
	}
	vals = map[string]any{}
	var jsonRoot any
	jsonLoaded := false
	loadJSON := func() any {
		if !jsonLoaded {
			jsonLoaded = true
			if v, ok := jsonValue(userText); ok {
				jsonRoot = v
			}
		}
		return jsonRoot
	}
	missing := false
	for _, p := range params {
		var raw any
		var found bool
		if p.JSONPath != "" {
			if root := loadJSON(); root != nil {
				raw, found = lookupJSONPath(root, p.JSONPath)
			}
		}
		if !found && p.Pattern != "" {
			re, cerr := regexp.Compile(p.Pattern)
			if cerr != nil {
				return nil, false, fmt.Errorf("parameter %s has invalid regex: %v", p.Name, cerr)
			}
			if sub := re.FindStringSubmatch(userText); len(sub) > 0 {
				if len(sub) > 1 {
					raw = sub[1]
				} else {
					raw = sub[0]
				}
				found = true
			}
		}
		if found {
			coerced, cerr := coerceParam(p.Type, raw)
			if cerr != nil {
				if p.Required {
					missing = true
				}
				continue
			}
			vals[p.Name] = coerced
		} else if p.Required {
			missing = true
		}
	}
	if !missing {
		if verr := ValidateSchema(schema, vals); verr == nil {
			return vals, false, nil
		}
		missing = true
	}
	if extractor == nil {
		if verr := ValidateSchema(schema, vals); verr != nil {
			return nil, false, fmt.Errorf("parameter extraction failed: %w", verr)
		}
		return nil, false, errors.New("parameter extraction failed: required parameter missing")
	}
	// Small-model fallback extraction via provider-agnostic ModelClient.
	schemaJSON, _ := json.Marshal(schema)
	sys := "Extract the parameters from the user text and reply with ONLY one JSON object matching this JSON Schema. No prose or code fences.\nSchema: " + string(schemaJSON)
	reply, cerr := extractor.Complete(ctx, sys, userText)
	if cerr != nil {
		return nil, true, fmt.Errorf("extractor model failed: %w", cerr)
	}
	parsed, ok := jsonValue(reply)
	if !ok {
		return nil, true, errors.New("extractor model did not return a JSON object")
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, true, errors.New("extractor model did not return a JSON object")
	}
	// Unwrap {"params": {...}} if the model wrapped it.
	if inner, ok := obj["params"].(map[string]any); ok && len(obj) == 1 {
		obj = inner
	}
	// Coerce typed fields cleanly and validate against Draft-07 schema.
	byName := map[string]ParamSpec{}
	for _, p := range params {
		byName[p.Name] = p
	}
	out := map[string]any{}
	for k, v := range obj {
		if spec, ok := byName[k]; ok {
			coerced, err := coerceParam(spec.Type, v)
			if err != nil {
				return nil, true, fmt.Errorf("extracted parameter %s: %w", k, err)
			}
			out[k] = coerced
		} else {
			out[k] = v
		}
	}
	if verr := ValidateSchema(schema, out); verr != nil {
		return nil, true, fmt.Errorf("extracted parameters failed schema validation: %w", verr)
	}
	return out, true, nil
}

func coerceParam(typ string, raw any) (any, error) {
	switch canonicalJSONType(typ) {
	case "string":
		switch x := raw.(type) {
		case string:
			return x, nil
		case json.Number:
			return x.String(), nil
		default:
			return fmt.Sprint(x), nil
		}
	case "integer":
		switch x := raw.(type) {
		case int:
			return x, nil
		case int64:
			return x, nil
		case float64:
			if math.Trunc(x) != x {
				return nil, fmt.Errorf("expected integer, got %v", x)
			}
			return int64(x), nil
		case json.Number:
			if i, err := x.Int64(); err == nil {
				return i, nil
			}
			f, err := x.Float64()
			if err != nil || math.Trunc(f) != f {
				return nil, fmt.Errorf("expected integer, got %q", x.String())
			}
			return int64(f), nil
		case string:
			s := strings.ReplaceAll(strings.TrimSpace(x), ",", "")
			i, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("expected integer, got %q", x)
			}
			return i, nil
		default:
			return nil, fmt.Errorf("expected integer, got %T", raw)
		}
	case "number":
		switch x := raw.(type) {
		case float64:
			return x, nil
		case int:
			return float64(x), nil
		case int64:
			return float64(x), nil
		case json.Number:
			return x.Float64()
		case string:
			s := strings.ReplaceAll(strings.TrimSpace(x), ",", "")
			return strconv.ParseFloat(s, 64)
		default:
			return nil, fmt.Errorf("expected number, got %T", raw)
		}
	case "boolean":
		switch x := raw.(type) {
		case bool:
			return x, nil
		case string:
			return strconv.ParseBool(strings.TrimSpace(strings.ToLower(x)))
		default:
			return nil, fmt.Errorf("expected boolean, got %T", raw)
		}
	default:
		return raw, nil
	}
}

// lookupJSONPath resolves a simple JSONPath like "$.ticket.id" or
// "items[0].name" against a decoded JSON value.
func lookupJSONPath(root any, path string) (any, bool) {
	p := strings.TrimSpace(path)
	p = strings.TrimPrefix(p, "$")
	p = strings.TrimPrefix(p, ".")
	if p == "" {
		return root, true
	}
	cur := root
	for _, seg := range strings.Split(p, ".") {
		if seg == "" {
			continue
		}
		for seg != "" {
			if i := strings.IndexByte(seg, '['); i >= 0 {
				if i > 0 {
					m, ok := cur.(map[string]any)
					if !ok {
						return nil, false
					}
					cur, ok = m[seg[:i]]
					if !ok {
						return nil, false
					}
				}
				j := strings.IndexByte(seg[i:], ']')
				if j < 0 {
					return nil, false
				}
				idx, err := strconv.Atoi(seg[i+1 : i+j])
				if err != nil || idx < 0 {
					return nil, false
				}
				arr, ok := cur.([]any)
				if !ok || idx >= len(arr) {
					return nil, false
				}
				cur = arr[idx]
				seg = seg[i+j+1:]
				continue
			}
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			cur, ok = m[seg]
			if !ok {
				return nil, false
			}
			seg = ""
		}
	}
	return cur, true
}
