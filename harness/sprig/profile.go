package sprig

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ProfileConfig is one entry from config.yaml's agent_profiles table, loaded
// when `sprig --profile NAME` is passed directly by an operator.
type ProfileConfig struct {
	Wire         string
	BaseURL      string
	Model        string
	KeyEnv       string
	PandoStore   string
	Tools        string
	SystemPrompt string
	FreeHand     bool
}

// loadProfileConfig reads agent_profiles.<name> from config.yaml under the
// openDaisugi data home. It supports both block YAML mappings and single-line
// inline flow mappings ({wire: ..., model: ...}) with zero external deps.
func loadProfileConfig(name string, getenv func(string) string) (*ProfileConfig, error) {
	if name == "" {
		return nil, fmt.Errorf("profile name is empty")
	}
	if name == "default" {
		return &ProfileConfig{Wire: "claude-code"}, nil
	}
	if strings.EqualFold(name, FreeHandProfileName) {
		return &ProfileConfig{
			Tools:        "bash",
			SystemPrompt: FreeHandSystemPrompt,
			FreeHand:     true,
		}, nil
	}
	dataHome := sprigDataHome(getenv, getenv("HOME"))
	path := filepath.Join(dataHome, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	profiles := parseAgentProfilesYAML(string(raw))
	fields, ok := profiles[name]
	if !ok {
		return nil, fmt.Errorf("no agent profile named %q in %s", name, path)
	}
	p := &ProfileConfig{
		Wire:       fields["wire"],
		BaseURL:    fields["base_url"],
		Model:      fields["model"],
		KeyEnv:     fields["key_env"],
		PandoStore: fields["pando_store"],
	}
	if !slices.Contains(Wires, p.Wire) {
		return nil, fmt.Errorf("agent profile %q has invalid wire %q; the wires are %s", name, p.Wire, strings.Join(Wires, ", "))
	}
	if usesTextTools(p.Wire) {
		if p.BaseURL != "" {
			return nil, fmt.Errorf("agent profile %q: the %s wire takes no base_url", name, p.Wire)
		}
		if p.KeyEnv != "" {
			return nil, fmt.Errorf("agent profile %q: the %s wire takes no key_env", name, p.Wire)
		}
	}
	return p, nil
}

// parseAgentProfilesYAML extracts top-level agent_profiles entries from a
// config.yaml file. Only string scalar fields (wire, base_url, model,
// key_env, pando_store) are kept.
func parseAgentProfilesYAML(text string) map[string]map[string]string {
	out := map[string]map[string]string{}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	inTable := false
	tableIndent := -1
	curName := ""
	entryIndent := -1

	for _, raw := range lines {
		line := stripYAMLComment(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "---" {
			continue
		}
		indent := leadingSpaces(line)
		if !inTable {
			if indent == 0 {
				k, rest, ok := splitYAMLKV(trimmed)
				if ok && unquoteYAML(k) == "agent_profiles" {
					inTable = true
					tableIndent = indent
					if strings.HasPrefix(rest, "{") && strings.HasSuffix(rest, "}") {
						// Nested inline table is uncommon; leave to block parser.
						inTable = false
					}
				}
			}
			continue
		}
		if indent <= tableIndent {
			break
		}
		if entryIndent < 0 {
			entryIndent = indent
		}
		if indent == entryIndent {
			k, rest, ok := splitYAMLKV(trimmed)
			if !ok {
				curName = ""
				continue
			}
			curName = unquoteYAML(k)
			if curName == "" {
				continue
			}
			if _, exists := out[curName]; !exists {
				out[curName] = map[string]string{}
			}
			if strings.HasPrefix(rest, "{") && strings.HasSuffix(rest, "}") {
				for fk, fv := range parseFlowMap(rest[1 : len(rest)-1]) {
					out[curName][fk] = fv
				}
				curName = ""
			}
			continue
		}
		if indent > entryIndent && curName != "" {
			k, rest, ok := splitYAMLKV(trimmed)
			if !ok {
				continue
			}
			key := unquoteYAML(k)
			val := unquoteYAML(rest)
			if val != "" && val != "null" && val != "~" {
				out[curName][key] = val
			}
		}
	}
	return out
}

func leadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

func stripYAMLComment(s string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			if i == 0 || s[i-1] != '\\' {
				inDouble = !inDouble
			}
		} else if c == '#' && !inSingle && !inDouble {
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return s[:i]
			}
		}
	}
	return s
}

func splitYAMLKV(s string) (string, string, bool) {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			if i == 0 || s[i-1] != '\\' {
				inDouble = !inDouble
			}
		} else if c == ':' && !inSingle && !inDouble {
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", "", false
}

func parseFlowMap(inner string) map[string]string {
	out := map[string]string{}
	var parts []string
	start := 0
	inSingle, inDouble := false, false
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			if i == 0 || inner[i-1] != '\\' {
				inDouble = !inDouble
			}
		} else if c == ',' && !inSingle && !inDouble {
			parts = append(parts, inner[start:i])
			start = i + 1
		}
	}
	parts = append(parts, inner[start:])
	for _, p := range parts {
		k, v, ok := splitYAMLKV(strings.TrimSpace(p))
		if !ok {
			continue
		}
		key := unquoteYAML(k)
		val := unquoteYAML(v)
		if key != "" && val != "" && val != "null" && val != "~" {
			out[key] = val
		}
	}
	return out
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if s[0] == '\'' && s[len(s)-1] == '\'' {
			return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
		}
		if s[0] == '"' && s[len(s)-1] == '"' {
			return s[1 : len(s)-1]
		}
	}
	return s
}
