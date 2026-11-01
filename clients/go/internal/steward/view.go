package steward

import (
	"fmt"
	"strings"
)

// The view is the memory (S20c). Every turn carries Pando's view of the
// whole chat: fine near now, coarse in the past. Its lines are frozen
// into the system prompt, the cached part of the call, and only the lines
// added since the freeze ride in the user turn. The freeze is kept in the
// store, so consecutive events send the same system bytes and the prompt
// cache holds them; it is made again only when the view changes below its
// fine end (a merge), when the newer lines pass freezeGrowBytes or no
// longer fit the user turn, or when the view budget changes.

// freezeGrowBytes is how many bytes of newer lines the user turn carries
// before the view is frozen again: each freeze is one cache write.
const freezeGrowBytes = 16 << 10

// Default and bounds of the frozen view's budget (config view_bytes).
const (
	DefaultViewBytes = 64 << 10
	MinViewBytes     = 4 << 10
	MaxViewBytes     = 1 << 20
)

// Frozen is the view as frozen into the system prompt: its lines word for
// word ("id|text\n", as Pando gave them) and the budget it was fitted to.
type Frozen struct {
	Lines  []string `json:"lines"`
	Budget int      `json:"budget"`
}

// Freeze reasons.
const (
	FreezeFirst  = "first"  // no view was frozen yet
	FreezeBudget = "budget" // the view budget changed
	FreezeMerge  = "merge"  // the frozen lines are no longer the view's first lines
	FreezeGrown  = "grown"  // the newer lines passed freezeGrowBytes
	FreezeRoom   = "room"   // the newer lines did not fit the user turn
)

// splitPandoView splits a Pando view text into its head paragraph, the
// lines inside <chat> (each with its newline) and the text after the
// block. A text with no chat block is all lines.
func splitPandoView(text string) (head string, lines []string, rest string) {
	open := strings.Index(text, "<chat>\n")
	end := strings.Index(text, "</chat>\n")
	if open < 0 || end < open {
		return "", splitLines(text), ""
	}
	head = strings.TrimRight(text[:open], "\n")
	if head != "" {
		head += "\n"
	}
	return head, splitLines(text[open+len("<chat>\n") : end]), text[end+len("</chat>\n"):]
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if l != "" {
			out = append(out, l+"\n")
		}
	}
	return out
}

// minViewLine is the least a clipped line keeps: its id and a few words.
const minViewLine = 48

// clipLine is l cut to at most n bytes, ending "…\n" when cut.
func clipLine(l string, n int) string {
	if len(l) <= n {
		return l
	}
	return clipBytes(strings.TrimSuffix(l, "\n"), n-len("…\n")) + "…\n"
}

// fitView is the frozen lines in at most budget bytes. When they do not
// fit whole, the longest lines are clipped first, all to one length, the
// most that fits (each keeps its id and the start of its text), so every
// line of the chat stays in sight and short lines stay whole. When even
// lines of minViewLine bytes do not fit, the oldest lines go, counted in
// a first line.
func fitView(lines []string, budget int) string {
	if budget <= 0 {
		return ""
	}
	total := 0
	for _, l := range lines {
		total += len(l)
	}
	if total <= budget {
		return strings.Join(lines, "")
	}
	size := func(ls []string, n int) int {
		s := 0
		for _, l := range ls {
			s += min(len(l), n)
		}
		return s
	}
	keep := lines
	note := ""
	if size(keep, minViewLine) > budget {
		// Drop the oldest until the rest fit at the least length, with
		// room for the count line.
		fit := false
		for i := range lines {
			note = fmt.Sprintf("(%d oldest lines cut to fit the view budget; zoom 0 opens the oldest)\n", i+1)
			if size(lines[i+1:], minViewLine)+len(note) <= budget {
				keep = lines[i+1:]
				fit = true
				break
			}
		}
		if !fit {
			return clipBytes(note, budget)
		}
	}
	room := budget - len(note)
	lo, hi := minViewLine, 0
	for _, l := range keep {
		hi = max(hi, len(l))
	}
	for lo < hi { // the largest n with size(keep, n) <= room
		mid := (lo + hi + 1) / 2
		if size(keep, mid) <= room {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	var b strings.Builder
	b.WriteString(note)
	for _, l := range keep {
		b.WriteString(clipLine(l, lo))
	}
	return b.String()
}

// isPrefix is whether frozen are the first lines of cur.
func isPrefix(frozen, cur []string) bool {
	if len(frozen) > len(cur) {
		return false
	}
	for i := range frozen {
		if frozen[i] != cur[i] {
			return false
		}
	}
	return true
}

// freezeFor is the freeze reason for the view lines cur under budget, given
// the freeze fr, or "" to keep fr (the room rule is the turn's own).
func freezeFor(fr *Frozen, cur []string, budget int) string {
	switch {
	case fr == nil:
		return FreezeFirst
	case fr.Budget != budget:
		return FreezeBudget
	case !isPrefix(fr.Lines, cur):
		return FreezeMerge
	}
	grown := 0
	for _, l := range cur[len(fr.Lines):] {
		grown += len(l)
	}
	if grown > freezeGrowBytes {
		return FreezeGrown
	}
	return ""
}
