package sprig

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DefaultMMFoldAfter is the default turn age after which raw visual parts
// (images and storyboards) are folded out of active prompt history into
// compact deterministic markers, based on MM-ContextFold (arXiv:2609.23121).
const DefaultMMFoldAfter = 4

// ContextFoldStats summarizes what FoldVisualHistory compacted on a call.
type ContextFoldStats struct {
	FoldedParts            int
	KeptVisualParts        int
	EstimatedTokensBefore  int
	EstimatedTokensAfter   int
	PreservedMediaHandles  []string
}

// FoldVisualHistory implements MM-ContextFold (arXiv:2609.23121) without
// mutating the caller's history slice. Any visual ContentPart ("image" or
// "video") whose message has at least foldAfter subsequent assistant turns
// is replaced in the active prompt view with a deterministic compact text
// marker:
//
//	[Folded media://sha256:<short> (WxH, mime): <prior model visual summary or alt>]
//
// The full media://sha256:<64-hex> handle remains preserved on the original
// Message in Agent.History and on the folded ContentPart.MediaHandle so the
// model or operator can re-inspect the original blob on demand.
// Because static prefixes (model, system, tools) are never touched and markers
// contain no timestamps or random fields, KV-prefix stability is preserved.
func FoldVisualHistory(history []Message, foldAfter int) ([]Message, ContextFoldStats) {
	stats := ContextFoldStats{
		EstimatedTokensBefore: EstimateVisualTokens(history),
	}
	if len(history) == 0 {
		return nil, stats
	}
	if foldAfter <= 0 {
		out := cloneHistoryShallow(history)
		stats.EstimatedTokensAfter = stats.EstimatedTokensBefore
		for _, m := range history {
			for _, p := range m.Parts {
				if isVisualPart(p) {
					stats.KeptVisualParts++
				}
			}
		}
		return out, stats
	}

	// Count how many assistant turns appear strictly after each message index i.
	assistantAfter := make([]int, len(history))
	seenAssistants := 0
	for i := len(history) - 1; i >= 0; i-- {
		assistantAfter[i] = seenAssistants
		if history[i].Role == "assistant" {
			seenAssistants++
		}
	}

	out := make([]Message, len(history))
	for i, m := range history {
		cp := m
		if len(m.Parts) == 0 {
			out[i] = cp
			continue
		}
		shouldFold := assistantAfter[i] >= foldAfter
		nextParts := make([]ContentPart, len(m.Parts))
		for j, p := range m.Parts {
			if !isVisualPart(p) {
				nextParts[j] = p
				continue
			}
			if !shouldFold {
				nextParts[j] = p
				stats.KeptVisualParts++
				continue
			}
			summary := resolveFoldSummary(history, i, p)
			marker := formatFoldedVisualMarker(p, summary)
			nextParts[j] = ContentPart{
				Type:        "text",
				Text:        marker,
				MediaHandle: p.MediaHandle,
				SHA256:      p.SHA256,
				MIME:        p.MIME,
				Width:       p.Width,
				Height:      p.Height,
				Alt:         p.Alt,
				FoldedText:  summary,
			}
			stats.FoldedParts++
			if p.MediaHandle != "" {
				stats.PreservedMediaHandles = append(stats.PreservedMediaHandles, p.MediaHandle)
			}
		}
		cp.Parts = nextParts
		out[i] = cp
	}
	stats.EstimatedTokensAfter = EstimateVisualTokens(out)
	return out, stats
}

func cloneHistoryShallow(history []Message) []Message {
	out := make([]Message, len(history))
	for i, m := range history {
		cp := m
		if len(m.Parts) > 0 {
			cp.Parts = append([]ContentPart(nil), m.Parts...)
		}
		out[i] = cp
	}
	return out
}

func isVisualPart(p ContentPart) bool {
	return p.Type == "image" || p.Type == "video"
}

func resolveFoldSummary(history []Message, msgIdx int, p ContentPart) string {
	if s := collapseFoldText(p.FoldedText, 160); s != "" {
		return s
	}
	// Look for the immediately following assistant response that observed this turn.
	for k := msgIdx + 1; k < len(history); k++ {
		if history[k].Role == "assistant" {
			if s := collapseFoldText(history[k].Text, 160); s != "" {
				return s
			}
			// If that assistant turn was a pure tool call, check one more turn for text.
			continue
		}
		if history[k].Role == "user" {
			break
		}
	}
	if s := collapseFoldText(p.Alt, 120); s != "" {
		return s
	}
	if p.Path != "" {
		return filepath.Base(p.Path)
	}
	return "visual attachment"
}

func collapseFoldText(raw string, maxRunes int) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return ""
	}
	joined := strings.Join(fields, " ")
	runes := []rune(joined)
	if len(runes) <= maxRunes {
		return joined
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
}

func formatFoldedVisualMarker(p ContentPart, summary string) string {
	shortHex := strings.TrimSpace(p.SHA256)
	if shortHex == "" && strings.HasPrefix(p.MediaHandle, MediaHandlePrefix) {
		shortHex = strings.TrimPrefix(p.MediaHandle, MediaHandlePrefix)
	}
	if len(shortHex) > 12 {
		shortHex = shortHex[:12]
	}
	if shortHex == "" {
		shortHex = "unknown"
	}
	mimeType := strings.TrimSpace(p.MIME)
	if mimeType == "" {
		mimeType = "image/unknown"
	}
	meta := mimeType
	if p.Width > 0 && p.Height > 0 {
		meta = fmt.Sprintf("%dx%d, %s", p.Width, p.Height, mimeType)
	}
	return fmt.Sprintf("[Folded %s%s (%s): %s]", MediaHandlePrefix, shortHex, meta, summary)
}

// EstimateVisualTokens estimates the active visual token footprint across history.
// Raw images cost ~(W*H)/750 (min 280, default 1120 when dimensions unknown);
// raw videos cost 2240 per 10s (min 2240); folded text markers cost ~len(text)/4.
func EstimateVisualTokens(history []Message) int {
	total := 0
	for _, m := range history {
		for _, p := range m.Parts {
			total += EstimatePartVisualTokens(p)
		}
	}
	return total
}

// EstimatePartVisualTokens estimates the visual token cost of one ContentPart.
func EstimatePartVisualTokens(p ContentPart) int {
	switch p.Type {
	case "image":
		if p.Width > 0 && p.Height > 0 {
			tok := (p.Width * p.Height) / 750
			if tok < 280 {
				return 280
			}
			if tok > 2240 {
				return 2240
			}
			return tok
		}
		return 1120
	case "video":
		if p.DurationMS > 0 {
			secs := int(p.DurationMS / 1000)
			if secs < 1 {
				secs = 1
			}
			return secs * 263
		}
		return 2240
	case "text":
		if strings.HasPrefix(p.Text, "[Folded "+MediaHandlePrefix) {
			tok := (len(p.Text) + 3) / 4
			if tok < 1 {
				return 1
			}
			return tok
		}
		return 0
	default:
		return 0
	}
}

// RecoverMediaHandle searches the preserved session history for a full
// media://sha256:<64-hex> handle matching a short hex prefix from a folded marker.
func RecoverMediaHandle(history []Message, shortHex string) (string, bool) {
	needle := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(shortHex, MediaHandlePrefix)))
	if len(needle) < 6 {
		return "", false
	}
	for _, m := range history {
		for _, p := range m.Parts {
			if p.MediaHandle != "" {
				hexSum, err := ParseMediaHandle(p.MediaHandle)
				if err == nil && strings.HasPrefix(hexSum, needle) {
					return p.MediaHandle, true
				}
			}
		}
	}
	return "", false
}
