package tui

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/opendaisugi/coppice/internal/textwidth"
)

// PaletteMode identifies which sub-prompt is open inside the ctrl-k Palette.
type PaletteMode int

const (
	PaletteMain PaletteMode = iota
	PaletteRename
	PaletteSwap
	PaletteApprovals
	PaletteRooms
)

// PaletteItem is one selectable entry inside the ctrl-k Palette / Switcher.
type PaletteItem struct {
	Kind   string // "conversation" | "recent" | "action" | "approval" | "room"
	ID     string // pane id, action id, or room name
	Title  string
	Detail string
	Badge  string
}

// PaletteView holds the state of the centered ctrl-k fuzzy Palette / Switcher.
type PaletteView struct {
	Mode     PaletteMode
	Query    string
	Input    string
	TargetID string
	Cursor   int
	All      []PaletteItem
	Filtered []PaletteItem
}

// OpenPalette builds a fresh PaletteView populated with all live conversations,
// recent conversations, and core operator actions.
func OpenPalette(m *Model) *PaletteView {
	p := &PaletteView{Mode: PaletteMain}
	p.All = buildPaletteItems(m)
	p.refilter()
	return p
}

func buildPaletteItems(m *Model) []PaletteItem {
	var items []PaletteItem
	if m != nil {
		for _, r := range m.Rows {
			if r.Parent != "" {
				continue
			}
			title := railName(r)
			detail := strings.TrimSpace(strings.Join([]string{r.Harness, canonicalState(r.State), ageText(r.Age)}, " · "))
			badge := ""
			if r.needsYou() {
				badge = "needs you"
			} else if r.ID == m.activeConversation() {
				badge = "active"
			}
			items = append(items, PaletteItem{
				Kind:   "conversation",
				ID:     r.ID,
				Title:  title,
				Detail: detail,
				Badge:  badge,
			})
		}
	}

	splitDetail := "Show 2 conversations side by side"
	if m != nil && m.Tiles != nil && m.Tiles.Layout != "one" {
		splitDetail = "Return to 1 conversation full viewport"
	}
	approvalBadge := ""
	if m != nil && m.NeedYou > 0 {
		approvalBadge = strings.TrimSpace(approvalCountBadge(m.NeedYou))
	}

	actions := []PaletteItem{
		{Kind: "action", ID: "new", Title: "New conversation", Detail: "Start a fresh agent conversation"},
		{Kind: "action", ID: "rename", Title: "Rename", Detail: "Rename the active conversation"},
		{Kind: "action", ID: "approvals", Title: "Approvals", Detail: "Review pending permission requests", Badge: approvalBadge},
		{Kind: "action", ID: "rooms", Title: "Rooms", Detail: "List local shared rooms"},
		{Kind: "action", ID: "split", Title: "Split view", Detail: splitDetail},
		{Kind: "action", ID: "journal", Title: "Journal", Detail: "Toggle session activity journal"},
		{Kind: "action", ID: "swap", Title: "Switch model/route", Detail: "Change model, route, or harness"},
		{Kind: "action", ID: "raw", Title: "Raw terminal", Detail: "Forward raw keystrokes to active PTY (ctrl-t)"},
	}
	items = append(items, actions...)

	if m != nil {
		for _, r := range m.recent() {
			items = append(items, PaletteItem{
				Kind:   "recent",
				ID:     r.ID,
				Title:  "Resume: " + m.labelOfEnded(r),
				Detail: strings.TrimSpace(r.Harness + " · ended"),
			})
		}
	}
	return items
}

func approvalCountBadge(n int) string {
	if n <= 0 {
		return ""
	}
	if n == 1 {
		return "1 pending"
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.Join([]string{itoa(n), "pending"}, " "), "  ", " "))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// FuzzyScore computes a case-insensitive subsequence match score between query
// and target. Higher scores rank better; returns ok=false when query is not a
// subsequence of target.
func FuzzyScore(query, target string) (int, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 1, true
	}
	t := strings.ToLower(target)
	if idx := strings.Index(t, q); idx >= 0 {
		score := 100 - idx
		if idx == 0 {
			score += 50
		}
		return score, true
	}
	qr := []rune(q)
	tr := []rune(t)
	qi := 0
	score := 0
	consec := 0
	for ti, r := range tr {
		if qi < len(qr) && r == qr[qi] {
			score += 10 + consec*5
			if ti == 0 || !unicode.IsLetter(tr[ti-1]) && !unicode.IsDigit(tr[ti-1]) {
				score += 15
			}
			consec++
			qi++
		} else {
			consec = 0
		}
	}
	if qi < len(qr) {
		return 0, false
	}
	return score, true
}

func (p *PaletteView) refilter() {
	if p == nil {
		return
	}
	type scored struct {
		item  PaletteItem
		score int
		idx   int
	}
	var matches []scored
	for i, it := range p.All {
		hay := it.Title + " " + it.Detail + " " + it.ID
		if sc, ok := FuzzyScore(p.Query, hay); ok {
			matches = append(matches, scored{item: it, score: sc, idx: i})
		}
	}
	if strings.TrimSpace(p.Query) != "" {
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].score != matches[j].score {
				return matches[i].score > matches[j].score
			}
			return matches[i].idx < matches[j].idx
		})
	}
	p.Filtered = make([]PaletteItem, len(matches))
	for i, m := range matches {
		p.Filtered[i] = m.item
	}
	p.Cursor = clamp(p.Cursor, len(p.Filtered))
}

func (p *PaletteView) Move(delta int) {
	if p == nil || len(p.Filtered) == 0 {
		return
	}
	p.Cursor = clamp(p.Cursor+delta, len(p.Filtered))
}

func (p *PaletteView) Selected() (PaletteItem, bool) {
	if p == nil || len(p.Filtered) == 0 || p.Cursor < 0 || p.Cursor >= len(p.Filtered) {
		return PaletteItem{}, false
	}
	return p.Filtered[p.Cursor], true
}

func listLocalRoomNames() []string {
	roomsRoot := strings.TrimSpace(os.Getenv("OPENDAISUGI_ROOMS_DIR"))
	if roomsRoot == "" {
		home, _ := os.UserHomeDir()
		if xdg := strings.TrimSpace(os.Getenv("DAISUGI_DATA_DIR")); xdg != "" {
			roomsRoot = filepath.Join(xdg, "rooms")
		} else if oh := strings.TrimSpace(os.Getenv("OPENDAISUGI_HOME")); oh != "" {
			roomsRoot = filepath.Join(oh, "rooms")
		} else if home != "" {
			roomsRoot = filepath.Join(home, ".opendaisugi", "rooms")
		}
	}
	if roomsRoot == "" {
		return nil
	}
	entries, err := os.ReadDir(roomsRoot)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(roomsRoot, e.Name(), "room.json")); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	sort.Strings(names)
	return names
}

// renderPaletteOverlay composites the centered bordered Palette box over base
// screen lines, keeping every output line strictly cols cells wide.
func renderPaletteOverlay(base []string, p *PaletteView, cols, rows int) []string {
	if p == nil || cols < 24 || rows < 6 || len(base) == 0 {
		return base
	}
	out := append([]string(nil), base...)
	boxW := min(max(cols-8, 36), 68)
	if boxW > cols-2 {
		boxW = cols - 2
	}
	innerW := boxW - 2
	if innerW < 10 {
		return out
	}

	var box []string
	title := " Switch conversation or run command "
	switch p.Mode {
	case PaletteRename:
		title = " Rename conversation "
	case PaletteSwap:
		title = " Switch model / route "
	case PaletteApprovals:
		title = " Pending approvals "
	case PaletteRooms:
		title = " Shared rooms "
	}
	titleCut := textwidth.Truncate(title, innerW)
	dashes := innerW - textwidth.Width(titleCut)
	if dashes < 0 {
		dashes = 0
	}
	box = append(box, sgrAccent+"┌"+titleCut+strings.Repeat("─", dashes)+"┐"+sgrReset)

	if p.Mode == PaletteRename || p.Mode == PaletteSwap {
		promptLabel := "New title: "
		if p.Mode == PaletteSwap {
			promptLabel = "model NAME | route direct|router: "
		}
		line := textwidth.Pad(textwidth.Truncate(" "+promptLabel+p.Input+"_", innerW), innerW)
		box = append(box, sgrAccent+"│"+sgrReset+line+sgrAccent+"│"+sgrReset)
		hint := textwidth.Pad(textwidth.Truncate(" Enter confirm · Esc cancel", innerW), innerW)
		box = append(box, sgrAccent+"│"+sgrReset+sgrFaint+hint+sgrReset+sgrAccent+"│"+sgrReset)
	} else {
		search := " › " + p.Query
		if p.Query == "" {
			search = " › Type to filter conversations or commands..."
		}
		box = append(box, sgrAccent+"│"+sgrReset+textwidth.Pad(textwidth.Truncate(search, innerW), innerW)+sgrAccent+"│"+sgrReset)
		box = append(box, sgrAccent+"├"+strings.Repeat("─", innerW)+"┤"+sgrReset)

		maxVisible := min(max(rows-8, 3), 10)
		start := 0
		if p.Cursor >= maxVisible {
			start = p.Cursor - maxVisible + 1
		}
		if len(p.Filtered) == 0 {
			empty := textwidth.Pad(textwidth.Truncate("  No matches", innerW), innerW)
			box = append(box, sgrAccent+"│"+sgrReset+sgrFaint+empty+sgrReset+sgrAccent+"│"+sgrReset)
		} else {
			end := min(len(p.Filtered), start+maxVisible)
			for i := start; i < end; i++ {
				it := p.Filtered[i]
				mark := "  "
				if i == p.Cursor {
					mark = promptMark
				}
				right := ""
				if it.Badge != "" {
					right = " [" + it.Badge + "]"
				}
				left := mark + it.Title
				if it.Detail != "" {
					left += "  " + it.Detail
				}
				avail := innerW - textwidth.Width(right)
				if avail < 6 {
					avail = innerW
					right = ""
				}
				rowText := textwidth.Pad(textwidth.Truncate(left, avail), avail) + right
				rowText = textwidth.Pad(textwidth.Truncate(rowText, innerW), innerW)
				if i == p.Cursor {
					box = append(box, sgrAccent+"│"+sgrReset+sgrReverse+rowText+sgrReset+sgrAccent+"│"+sgrReset)
				} else {
					box = append(box, sgrAccent+"│"+sgrReset+rowText+sgrAccent+"│"+sgrReset)
				}
			}
		}
	}
	box = append(box, sgrAccent+"└"+strings.Repeat("─", innerW)+"┘"+sgrReset)

	top := max((rows-len(box))/2, 1)
	leftPad := max((cols-boxW)/2, 0)
	rightPad := max(cols-leftPad-boxW, 0)
	for i, line := range box {
		y := top + i
		if y >= 0 && y < len(out)-1 {
			out[y] = strings.Repeat(" ", leftPad) + line + strings.Repeat(" ", rightPad)
		}
	}
	return out
}
