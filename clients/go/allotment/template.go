package allotment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
)

// The template of a prompt is what stays the same when a job asks the
// same question about new data. TemplateText builds it from a request:
//
//  1. The system text: the system and developer messages, the
//     generate and Messages wires' "system" (a string or text blocks),
//     the responses wire's "instructions". Claude Code's attribution
//     block (a system block that starts "x-anthropic-billing-header:")
//     is left out: its fingerprint changes with each conversation.
//  2. The user text: the user messages (the text parts of a message of
//     parts), the generate and completions wires' "prompt", the
//     responses and embeddings wires' "input". A tool_result part of a
//     Messages user turn is left out: it is a tool's answer, as a tool
//     turn is on the chat wire.
//  3. In both, masked in this order: a double-quoted run on one line
//     (up to 400 characters, straight or curly quotes) becomes "S"; a
//     UUID becomes H; a run of 6 or more hex digits with at least one
//     digit and one letter (a hash or an id) becomes H; a number, with
//     its dots and commas, becomes 0.
//
// TemplateHash is the first 16 hex digits of the SHA-256 of the masked
// system text, a NUL byte, and the masked user text. The model is not in
// it: the same template on a smaller model is the same template.
// Assistant and tool turns are not in it either; they are answers.

var (
	maskQuoted = regexp.MustCompile(`"[^"\n]{0,400}"|“[^”\n]{0,400}”`)
	maskUUID   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	maskHex    = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]{6,}\b`)
	maskNumber = regexp.MustCompile(`\d+(?:[.,]\d+)*`)
)

func maskTemplate(s string) string {
	s = maskQuoted.ReplaceAllStringFunc(s, func(q string) string {
		if strings.HasPrefix(q, `"`) {
			return `"S"`
		}
		return "“S”"
	})
	s = maskUUID.ReplaceAllString(s, "H")
	s = maskHex.ReplaceAllStringFunc(s, func(h string) string {
		digit, letter := false, false
		for _, c := range strings.TrimPrefix(strings.ToLower(h), "0x") {
			if c >= '0' && c <= '9' {
				digit = true
			} else {
				letter = true
			}
		}
		if digit && letter {
			return "H"
		}
		return h
	})
	return maskNumber.ReplaceAllString(s, "0")
}

// textOf is the text of a content value: a string, or the text of each
// part of a list of parts, one per line.
func textOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, p := range x {
			switch y := p.(type) {
			case string:
				parts = append(parts, y)
			case map[string]any:
				if y["type"] == "tool_result" {
					continue
				}
				if t, ok := y["text"].(string); ok {
					parts = append(parts, t)
				} else if c, ok := y["content"]; ok {
					// A responses wire input item.
					if role, _ := y["role"].(string); role == "" || role == "user" {
						parts = append(parts, textOf(c))
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// attributionPrefix starts the block Claude Code puts first in the
// system: the client version and a fingerprint of the conversation.
const attributionPrefix = "x-anthropic-billing-header:"

// withoutAttribution is a Messages system value with no attribution
// block.
func withoutAttribution(v any) any {
	blocks, ok := v.([]any)
	if !ok {
		return v
	}
	var out []any
	for _, b := range blocks {
		if m, ok := b.(map[string]any); ok {
			if t, _ := m["text"].(string); strings.HasPrefix(strings.TrimSpace(t), attributionPrefix) {
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// templateParts is the system text and the user text of a request.
func templateParts(body []byte) (system, user string) {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return "", ""
	}
	var sys, usr []string
	add := func(to *[]string, v any) {
		if t := textOf(v); t != "" {
			*to = append(*to, t)
		}
	}
	add(&sys, withoutAttribution(m["system"]))
	add(&sys, m["instructions"])
	for _, k := range []string{"systemInstruction", "system_instruction"} {
		if si, ok := m[k].(map[string]any); ok {
			add(&sys, si["parts"])
		}
	}
	add(&usr, m["prompt"])
	if contents, ok := m["contents"].([]any); ok {
		for _, x := range contents {
			item, _ := x.(map[string]any)
			role, _ := item["role"].(string)
			if role == "" || role == "user" {
				add(&usr, item["parts"])
			}
		}
	}
	if msgs, ok := m["messages"].([]any); ok {
		for _, x := range msgs {
			msg, _ := x.(map[string]any)
			switch msg["role"] {
			case "system", "developer":
				add(&sys, msg["content"])
			case "user":
				add(&usr, msg["content"])
			}
		}
	}
	if in, ok := m["input"].([]any); ok {
		for _, x := range in {
			if item, ok := x.(map[string]any); ok {
				switch item["role"] {
				case "system", "developer":
					add(&sys, item["content"])
					continue
				}
			}
			add(&usr, []any{x})
		}
	} else {
		add(&usr, m["input"])
	}
	return strings.Join(sys, "\n"), strings.Join(usr, "\n")
}

// PromptParts returns the raw system text and user text of a model
// request, read from the same fields TemplateHash masks.
func PromptParts(body []byte) (system, user string) {
	return templateParts(body)
}

// TemplateText is the masked system text, a NUL byte and the masked user
// text of a request. Every wire the door knows names its text with the
// fields above, so the route is not needed.
func TemplateText(body []byte) string {
	sys, usr := templateParts(body)
	return maskTemplate(sys) + "\x00" + maskTemplate(usr)
}

// TemplateHash is the template's hash: 16 hex digits.
func TemplateHash(body []byte) string {
	sum := sha256.Sum256([]byte(TemplateText(body)))
	return hex.EncodeToString(sum[:8])
}
