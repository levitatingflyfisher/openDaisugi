package sprig

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// usesTextTools reports whether wire carries tool calls as text blocks
// (```sprig-tool) rather than native API tool schemas.
func usesTextTools(wire string) bool {
	return wire == "claude-code" || wire == "agy" || wire == "opencode"
}

const _toolFence = "```sprig-tool"

// knownTools is sprig's fixed protocol vocabulary. It guards the forgiving
// parser: an UNfenced JSON object counts as a call only if it names one of
// these, so a final answer that merely contains some JSON is never misread.
var knownTools = map[string]bool{"read": true, "write": true, "edit": true, "bash": true, "spawn": true, "help": true}

// promptToolLines is each tool's line in the prompt's tool list, and
// promptExamples a call of it for the prompt's example.
var promptToolLines = map[string]string{
	"read":  "  read  {\"path\"}          — return a file's contents\n",
	"write": "  write {\"path\",\"content\"} — write a file\n",
	"edit":  "  edit  {\"path\",\"old\",\"new\"} — replace a unique string\n",
	"bash":  "  bash  {\"cmd\"}           — run a shell command\n",
	"help":  "  help {\"kind\",\"text\"}: " + HelpDescription + "\n",
	"spawn": "  spawn {\"task\",\"envelope\",\"profile\",\"model\",\"tools\",\"tokens\",\"turns\",\"attempts\",\"why\"}: start a child agent and wait for its answer; attempts 2 to 8 with why starts that many in parallel and keeps the best\n",
}

var promptExamples = map[string]string{
	"read":  `{"tool":"read","input":{"path":"main.go"}}`,
	"write": `{"tool":"write","input":{"path":"notes.txt","content":"hi"}}`,
	"edit":  `{"tool":"edit","input":{"path":"main.go","old":"Run","new":"Start"}}`,
	"bash":  `{"tool":"bash","input":{"cmd":"ls"}}`,
	"help":  `{"tool":"help","input":{"kind":"need_info","text":"Which database should the test use?"}}`,
	"spawn": `{"tool":"spawn","input":{"task":"list the TODOs","envelope":{"permissions":{"file_read":["/w/**"]}}}}`,
}

var countWords = []string{"no tools", "one tool", "two tools", "three tools", "four tools", "five tools", "six tools"}

// writeHistoryLines appends sprig history messages in the text-tool format.
func writeHistoryLines(b *strings.Builder, msgs []Message) {
	for _, msg := range msgs {
		role := msg.Role
		if role == "tool" {
			role = "tool-result"
		}
		text := msg.Text
		if text == "" && len(msg.Calls) > 0 {
			text = fmt.Sprintf("(called %s)", msg.Calls[0].Name)
		}
		fmt.Fprintf(b, "[%s] %s\n", role, text)
	}
}

// formatTextToolPrompt builds a text-tool prompt structurally without string
// splicing over system or memory text. When guard is non-empty it is always
// included, even when noTools is true.
func formatTextToolPrompt(history []Message, wall []string, noTools bool, system string, systemSet bool, extra []MCPToolDef, guard string) string {
	var b strings.Builder
	if noTools && len(extra) == 0 {
		open := noToolsPrompt
		if systemSet {
			open = system
		}
		b.WriteString(open)
		if guard != "" {
			b.WriteString("\n\n")
			b.WriteString(guard)
		}
		b.WriteString("\n\nConversation so far:\n")
		writeHistoryLines(&b, history)
		b.WriteString("\nYour reply:")
		return b.String()
	}

	if noTools {
		if systemSet {
			b.WriteString(system)
			b.WriteString("\n")
		} else {
			b.WriteString("You are sprig, a minimal coding agent. You have MCP tools:\n")
		}
		for _, d := range extra {
			b.WriteString("  " + d.Name + " " + schemaFields(d.Schema) + "\n")
		}
		b.WriteString("\nTo CALL a tool, reply with ONLY this and nothing else:\n")
		b.WriteString(_toolFence + "\n{\"tool\":\"<name>\",\"input\":{...}}\n```\n")
		b.WriteString("To FINISH, reply with your final answer as plain text (no block).\n")
		if guard != "" {
			b.WriteString(guard + "\n")
		}
		b.WriteString("\nConversation so far:\n")
		writeHistoryLines(&b, history)
		b.WriteString("\nYour reply:")
		return b.String()
	}

	if systemSet {
		b.WriteString(system)
		b.WriteString("\n")
	} else {
		fmt.Fprintf(&b, "You are sprig, a minimal coding agent. You have %s:\n", countWords[len(wall)])
	}
	for _, name := range wall {
		b.WriteString(promptToolLines[name])
	}
	for _, d := range extra {
		b.WriteString("  " + d.Name + " " + schemaFields(d.Schema) + "\n")
	}
	b.WriteString("\n")
	b.WriteString("To CALL a tool, reply with ONLY this and nothing else:\n")
	b.WriteString(_toolFence + "\n{\"tool\":\"<name>\",\"input\":{...}}\n```\n")
	b.WriteString("To FINISH, reply with your final answer as plain text (no block).\n")
	if guard != "" {
		b.WriteString(guard + "\n")
	}
	b.WriteString("\nExample — call a tool:\n")
	b.WriteString(_toolFence + "\n" + promptExamples[wall[0]] + "\n```\n")
	b.WriteString("Example — finish (plain text, no block):\n")
	b.WriteString("main.go defines three functions: New, Run, and Close.\n\n")
	b.WriteString("Conversation so far:\n")
	writeHistoryLines(&b, history)
	b.WriteString("\nYour reply:")
	return b.String()
}

// formatPromptWith renders the prompt for a run with no tools or with a
// system file.
func formatPromptWith(history []Message, wall []string, noTools bool, system string, systemSet bool) string {
	return formatTextToolPrompt(history, wall, noTools, system, systemSet, nil, "")
}

// formatPrompt renders the conversation plus the tool protocol into one
// prompt, offering all four tools.
func formatPrompt(history []Message) string { return formatPromptFor(history, AllToolNames) }

// formatPromptFor renders the prompt offering only the tools of the wall,
// in sprig's order. The example call uses the wall's first tool.
func formatPromptFor(history []Message, wall []string) string {
	return formatTextToolPrompt(history, wall, false, "", false, nil, "")
}

// toolFences are the fenced forms a real model reaches for. The exact sprig tag
// and a generic ```tool are unambiguous intent, so any named tool inside is
// honored. A ```json block is ambiguous (an answer may quote JSON), so it only
// counts when it names an allowed active tool - see requireKnown.
var toolFences = []struct {
	tag          string
	requireKnown bool
}{
	{"```sprig-tool", false},
	{"```tool", false},
	{"```json", true},
}

// parseResponse turns the model's text into a Message using the default built-in
// vocabulary for ambiguous (bare or ```json) calls. Explicit ```sprig-tool and
// ```tool blocks accept any tool name (including mcp__* tools).
func parseResponse(text string) Message {
	return parseResponseAllowed(text, knownTools)
}

// parseResponseFor turns the model's text into a Message, restricting ambiguous
// (bare or ```json) calls strictly to the tools offered on this run. Explicit
// ```sprig-tool and ```tool blocks still parse any named tool so the executor
// and warden enforce the wall explicitly.
func parseResponseFor(text string, wall []string, noTools bool, extra []MCPToolDef) Message {
	allowed := map[string]bool{}
	if !noTools {
		for _, name := range wall {
			if knownTools[name] {
				allowed[name] = true
			}
		}
	}
	for _, d := range extra {
		if d.Name != "" {
			allowed[d.Name] = true
		}
	}
	return parseResponseAllowed(text, allowed)
}

func parseResponseAllowed(text string, allowed map[string]bool) Message {
	if call, ok := parseFencedCall(text, allowed); ok {
		return Message{Role: "assistant", Calls: []ToolCall{call}}
	}
	// No fence: accept the whole reply as a call only if it IS a call object
	// naming an allowed tool - the guard that keeps prose answers from misfiring.
	if call, ok := decodeCall(text, true, allowed); ok {
		return Message{Role: "assistant", Calls: []ToolCall{call}}
	}
	// Forgiving fallback for models (such as Haiku on claude-code) that emit
	// XML <invoke:Read><parameter name="file_path">... blocks instead of a
	// sprig-tool fence. Strictly restricted to allowed tools and routed through
	// the executor and warden.
	if call, ok := parseXMLToolCall(text, allowed); ok {
		return Message{Role: "assistant", Calls: []ToolCall{call}}
	}
	return Message{Role: "assistant", Text: strings.TrimSpace(text)}
}

var (
	codeFenceStripRe  = regexp.MustCompile("(?s)```.*?```")
	xmlToolCallTagRe  = regexp.MustCompile(`(?is)<tool_call(?:\s[^>]*)?>(.*?)</tool_call>`)
	xmlInvokeColonRe  = regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?invoke:([A-Za-z0-9_.-]+)(?:\s[^>]*)?>(.*?)</(?:[a-z0-9_-]+:)?invoke(?::[A-Za-z0-9_.-]+)?>`)
	xmlInvokeAttrRe   = regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?invoke\s+[^>]*\bname\s*=\s*["']([A-Za-z0-9_.-]+)["'][^>]*>(.*?)</(?:[a-z0-9_-]+:)?invoke>`)
	xmlParameterRe    = regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?parameter\s+[^>]*\bname\s*=\s*["']([^"']+)["'][^>]*>(.*?)</(?:[a-z0-9_-]+:)?parameter>`)
	xmlToolAliasNames = map[string]string{
		"read":  "read",
		"write": "write",
		"edit":  "edit",
		"bash":  "bash",
		"spawn": "spawn",
		"help":  "help",
	}
)

func normalizeToolAliases(rawName string, input map[string]any, allowed map[string]bool) (ToolCall, bool) {
	name := strings.TrimSpace(rawName)
	if mapped, ok := xmlToolAliasNames[strings.ToLower(name)]; ok {
		name = mapped
	}
	if !allowed[name] {
		return ToolCall{}, false
	}
	if input == nil {
		input = map[string]any{}
	}
	switch name {
	case "read", "write":
		if _, ok := input["path"]; !ok {
			if fp, ok := input["file_path"]; ok {
				input["path"] = fp
				delete(input, "file_path")
			}
		}
	case "edit":
		if _, ok := input["path"]; !ok {
			if fp, ok := input["file_path"]; ok {
				input["path"] = fp
				delete(input, "file_path")
			}
		}
		if _, ok := input["old"]; !ok {
			if v, ok := input["old_string"]; ok {
				input["old"] = v
				delete(input, "old_string")
			}
		}
		if _, ok := input["new"]; !ok {
			if v, ok := input["new_string"]; ok {
				input["new"] = v
				delete(input, "new_string")
			}
		}
	case "bash":
		if _, ok := input["cmd"]; !ok {
			if v, ok := input["command"]; ok {
				input["cmd"] = v
				delete(input, "command")
			}
		}
	}
	return ToolCall{Name: name, Input: input}, true
}

// parseXMLToolCall recovers a single XML tool invocation (<tool_call>{...}</tool_call>,
// <invoke:Read>..., or <invoke name="Read">...) emitted outside markdown code fences
// when the normalized tool name is in allowed.
func parseXMLToolCall(text string, allowed map[string]bool) (ToolCall, bool) {
	lower := strings.ToLower(text)
	if len(allowed) == 0 || (!strings.Contains(lower, "invoke") && !strings.Contains(lower, "<tool_call")) {
		return ToolCall{}, false
	}
	scan := text
	if strings.Contains(scan, "```") {
		scan = codeFenceStripRe.ReplaceAllString(scan, "")
	}
	if tm := xmlToolCallTagRe.FindStringSubmatch(scan); tm != nil {
		var raw struct {
			Tool      string         `json:"tool"`
			Name      string         `json:"name"`
			Input     map[string]any `json:"input"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(tm[1])), &raw); err == nil {
			n := raw.Name
			if n == "" {
				n = raw.Tool
			}
			in := raw.Input
			if in == nil {
				in = raw.Arguments
			}
			if call, ok := normalizeToolAliases(n, in, allowed); ok {
				return call, true
			}
		}
	}
	var m []string
	if mm := xmlInvokeColonRe.FindStringSubmatch(scan); mm != nil {
		m = mm
	} else if mm := xmlInvokeAttrRe.FindStringSubmatch(scan); mm != nil {
		m = mm
	}
	if m == nil {
		return ToolCall{}, false
	}
	rawName := strings.TrimSpace(m[1])
	body := m[2]
	input := map[string]any{}
	for _, pm := range xmlParameterRe.FindAllStringSubmatch(body, -1) {
		k := strings.TrimSpace(pm[1])
		v := pm[2]
		switch k {
		case "path", "file_path", "cmd", "command", "kind", "query":
			v = strings.TrimSpace(v)
		}
		if k != "" {
			input[k] = v
		}
	}
	return normalizeToolAliases(rawName, input, allowed)
}

// parseFencedCall scans for the first fenced block that decodes to a valid call.
func parseFencedCall(text string, allowed map[string]bool) (ToolCall, bool) {
	for _, fence := range toolFences {
		start := strings.Index(text, fence.tag)
		if start < 0 {
			continue
		}
		rest := text[start+len(fence.tag):]
		end := strings.Index(rest, "```")
		if end < 0 {
			continue
		}
		if call, ok := decodeCall(rest[:end], fence.requireKnown, allowed); ok {
			return call, true
		}
	}
	return ToolCall{}, false
}

// decodeCall parses a JSON call object. requireKnown rejects tools not in
// allowed, so an ambiguous source (a bare reply, a ```json block) cannot invent
// an inactive or arbitrary tool.
func decodeCall(s string, requireKnown bool, allowed map[string]bool) (ToolCall, bool) {
	var call struct {
		Tool  string         `json:"tool"`
		Input map[string]any `json:"input"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &call); err != nil || call.Tool == "" {
		return ToolCall{}, false
	}
	if requireKnown && !allowed[call.Tool] {
		return ToolCall{}, false
	}
	if call.Input == nil {
		call.Input = map[string]any{}
	}
	return ToolCall{Name: call.Tool, Input: call.Input}, true
}
