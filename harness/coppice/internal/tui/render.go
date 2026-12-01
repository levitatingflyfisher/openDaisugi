package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
)

// SGR codes used across the Calm TUI. Every styled line ends with sgrReset.
const (
	sgrAmber      = "\x1b[33m"
	sgrAmberBadge = "\x1b[1;30;43m"
	sgrBlue       = "\x1b[34m"
	sgrGreen      = "\x1b[32m"
	sgrRed        = "\x1b[31m"
	sgrFaint      = "\x1b[2m"
	sgrReverse    = "\x1b[7m"
	sgrAccent     = "\x1b[1;36m"
	sgrReset      = "\x1b[0m"
)

// promptMark leads the composer line and marks the active row.
const promptMark = "› "

// divider stands between the sidebar and the conversation viewport, or between split panes.
const (
	divider       = "│"
	accentDivider = "┃"
)

// closeMark ends live conversation headers for mouse stop.
const closeMark = "×"

// Responsive sidebar layout constants: 24-column Conversation List shown
// automatically when cols >= 110 (toggleable anywhere with ctrl-b).
const (
	sidebarCols    = 24
	sidebarMinCols = 110
	minSplitPane   = 40
	maxIndent      = 4
)

// composerPlaceholder is shown in the composer when the draft is empty.
const (
	composerPlaceholder = "Message active conversation and press Enter...  (^K switch/cmd)"
	headlessPlaceholder = composerPlaceholder
	headlessMark        = "> "
)

// sidebarVisible reports whether the 24-column Conversation List sidebar is drawn.
func sidebarVisible(m *Model, cols int) bool {
	if cols < sidebarCols+20 {
		return false
	}
	if m != nil && m.SidebarSet {
		return m.SidebarOpen
	}
	return cols >= sidebarMinCols
}

// windowCount returns how many conversation viewports fit under the active layout.
// Default layout is tiles.One (1 conversation = 1 full viewport at any width).
// Split view (tiles.Focus or tiles.All) is strictly opt-in via the ctrl-k palette.
func windowCount(cols int) int {
	if cols < 20 {
		return 0
	}
	return 1
}

// viewportCount returns the active number of conversation viewports for m at cols.
func viewportCount(m *Model, cols int) int {
	if cols < 20 {
		return 0
	}
	if m == nil || m.Tiles == nil || m.Tiles.Layout == tiles.One {
		return 1
	}
	avail := cols
	if sidebarVisible(m, cols) {
		avail -= sidebarCols + 1
	}
	n := avail / (minSplitPane + 1)
	if n < 1 {
		return 1
	}
	if n > 2 && m.Tiles.Layout == tiles.Focus {
		return 2
	}
	return n
}

// splitWidths distributes columns between optional sidebar (0 or 24 cols) and n viewports.
func splitWidths(m *Model, cols, n int) (rail int, widths []int) {
	if sidebarVisible(m, cols) {
		rail = sidebarCols
	}
	if n < 1 {
		n = 1
	}
	dividers := n - 1
	if rail > 0 {
		dividers++
	}
	avail := cols - rail - dividers
	if avail < 0 {
		avail = 0
	}
	widths = make([]int, n)
	each := avail / n
	for i := range widths {
		widths[i] = each
	}
	widths[n-1] += avail - each*n
	return rail, widths
}

// footerText returns the permanent, honest 1-line scaffolding footer for the
// current explicit state.
func footerText(m *Model) string {
	switch {
	case m.RawPTY:
		return "RAW TERMINAL   ctrl-] return to coppice"
	case m.Palette != nil:
		if m.Palette.Mode == PaletteRename || m.Palette.Mode == PaletteSwap {
			return "Enter confirm   Esc close"
		}
		return "↑↓ select   Enter run   Esc close"
	case m.Confirm != "" || m.ClearAll:
		return "Enter confirm   Esc cancel"
	case m.InlineApproval != nil:
		return "^Y allow once   ^N deny   ^K details/cmd   ^Q detach"
	case m.Journal != nil:
		return "↑↓ scroll   Esc close journal   ^K switch/cmd   ^Q detach"
	}
	approvals := "^G approvals"
	if m.NeedYou > 0 {
		approvals = fmt.Sprintf("^G approvals (%d)", m.NeedYou)
	}
	return fmt.Sprintf("^K switch/cmd   ^B list   ^N new   %s   ^T raw terminal   ^Q detach", approvals)
}

// footerLines always emits a single honest 1-line scaffolding footer.
func footerLines(m *Model, cols int) []string {
	text := footerText(m)
	padded := textwidth.Pad(textwidth.Truncate(text, cols), cols)
	if m.RawPTY {
		return []string{sgrAmberBadge + padded + sgrReset}
	}
	if m.InlineApproval != nil {
		return []string{sgrAmber + padded + sgrReset}
	}
	return []string{sgrFaint + padded + sgrReset}
}

// wrapWords wraps text at spaces into at most max lines of at most cols cells.
func wrapWords(text string, cols, max int) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(text) {
		switch {
		case cur == "":
			cur = w
		case len(lines) < max-1 && textwidth.Width(cur+" "+w) > cols:
			lines = append(lines, cur)
			cur = w
		default:
			cur += " " + w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// cutSGR cuts a colored line to exactly w cells while preserving SGR sequences.
func cutSGR(s string, w int) string {
	if w <= 0 {
		return ""
	}
	type piece struct {
		codes string
		r     rune
	}
	var pieces []piece
	var plain strings.Builder
	pending := ""
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] == ';' || (s[j] >= '0' && s[j] <= '9')) {
				j++
			}
			if j < len(s) && s[j] == 'm' {
				pending += s[i : j+1]
				i = j + 1
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		pieces = append(pieces, piece{pending, r})
		pending = ""
		plain.WriteRune(r)
		i += size
	}
	kept := textwidth.Truncate(plain.String(), w)
	n, tail := len(pieces), ""
	if kept != plain.String() {
		tail = textwidth.Ellipsis
		n = utf8.RuneCountInString(strings.TrimSuffix(kept, tail))
	}
	var b strings.Builder
	for _, p := range pieces[:n] {
		b.WriteString(p.codes)
		b.WriteRune(p.r)
	}
	b.WriteString(tail)
	b.WriteString(sgrReset)
	if pad := w - textwidth.Width(kept); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
	return b.String()
}

// stateColor encodes operator state only: amber = needs you, red = failed,
// muted blue = working, green = done, faint = idle.
func stateColor(state string) string {
	switch state {
	case "blocked", replyMark:
		return sgrAmber
	case "failed":
		return sgrRed
	case "working":
		return sgrBlue
	case "done":
		return sgrGreen
	}
	return sgrFaint
}

// stripSGR removes every SGR sequence (ESC [ ... m) from s.
func stripSGR(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] == ';' || (s[j] >= '0' && s[j] <= '9')) {
				j++
			}
			if j < len(s) && s[j] == 'm' {
				i = j
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ageText quantizes age into coarse buckets so idle conversation rows never
// churn on every poll tick: now (<1m), 1m (<5m), 5m (<15m), 15m (<1h), 1h+.
func ageText(age float64) string {
	switch {
	case age < 60:
		return "now"
	case age < 5*60:
		return "1m"
	case age < 15*60:
		return "5m"
	case age < 60*60:
		return "15m"
	default:
		return "1h+"
	}
}

// bar is line 0: canonical title · agent · state + approvals summary.
func bar(m *Model) string { return barLine(m, 0) }

// barLine renders the top status bar using canonical operator vocabulary.
func barLine(m *Model, cols int) string {
	head := "coppice"
	for _, id := range m.Path {
		head += " › " + textwidth.Printable(m.taskLabel(id), 0)
	}
	if id := m.activeConversation(); id != "" {
		if r, ok := m.row(id); ok {
			parts := []string{textwidth.Printable(railName(r), 0)}
			if h := textwidth.Printable(r.Harness, 0); h != "" {
				parts = append(parts, h)
			}
			parts = append(parts, canonicalState(r.State))
			head += " · " + strings.Join(parts, " · ")
		}
	}
	var suffix string
	switch m.NeedYou {
	case 0:
		suffix = " · all clear"
	case 1:
		suffix = " · 1 needs you"
	default:
		suffix = fmt.Sprintf(" · %d need you", m.NeedYou)
	}
	if cols > 0 && textwidth.Width(head+suffix) > cols {
		room := cols - textwidth.Width(suffix)
		if room > 4 {
			head = textwidth.Truncate(head, room)
		}
	}
	return head + suffix
}

func changedText(files []string) string {
	if len(files) == 0 {
		return ""
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = textwidth.Printable(f, 0)
	}
	return "workspace config changed: " + strings.Join(out, ", ")
}

func lookingText(names []string) string {
	if len(names) == 0 {
		return ""
	}
	shown := make([]string, 0, len(names))
	for _, n := range names {
		shown = append(shown, textwidth.Printable(n, 0))
	}
	return "· " + strings.Join(shown, ", ") + " looking"
}

func noRows(n int) []int {
	at := make([]int, n)
	for i := range at {
		at[i] = -1
	}
	return at
}

func fit(lines []string, height int) []string {
	if height < 0 {
		height = 0
	}
	if len(lines) > height {
		return lines[:height]
	}
	return lines
}

func fitAt(at []int, height int) []int {
	if height < 0 {
		height = 0
	}
	if len(at) > height {
		return at[:height]
	}
	return at
}

// railName is a conversation's title (label, or id when unlabeled).
func railName(r Row) string {
	label := textwidth.Printable(r.Label, 0)
	if label == "" {
		label = r.ID
		if r.Parent != "" && r.Child != "" {
			label = r.Child
		}
	}
	return label
}

// sidebarRowLine renders one conversation row inside the 24-col Conversation List.
func sidebarRowLine(r Row, active, cursor bool, cols int) string {
	mark := " "
	if active {
		mark = "›"
	}
	dot := "○"
	switch r.State {
	case "blocked":
		dot = "!"
	case "working":
		dot = "●"
	case "done":
		dot = "✓"
	case "failed":
		dot = "×"
	}
	age := ageText(r.Age)
	name := railName(r)
	if r.Parent != "" {
		name = " " + name
	}
	prefix := mark + " " + dot + " "
	suffix := " " + age
	avail := cols - textwidth.Width(prefix) - textwidth.Width(suffix)
	if avail < 3 {
		avail = max(cols-textwidth.Width(prefix), 1)
		suffix = ""
	}
	line := textwidth.Pad(prefix+textwidth.Pad(textwidth.Truncate(name, avail), avail)+suffix, cols)
	color := stateColor(r.State)
	if active || cursor {
		color += sgrReverse
	}
	return color + line + sgrReset
}

// sidebarBody renders the 24-column Conversation List sidebar.
func sidebarBody(m *Model, cols, height int) (lines []string, at []int) {
	if height <= 0 {
		return nil, nil
	}
	items := m.items()
	m.norm(items)
	activeID := m.activeConversation()

	lines = append(lines, sgrFaint+textwidth.Pad(textwidth.Truncate(" CONVERSATIONS", cols), cols)+sgrReset)
	at = append(at, -1)

	if len(m.visible()) == 0 {
		lines = append(lines, sgrFaint+textwidth.Pad(textwidth.Truncate(" No active threads", cols), cols)+sgrReset)
		at = append(at, -1)
	}

	cursorAt := -1
	for i, it := range items {
		if it.kind == itemFold {
			lines = append(lines, textwidth.Pad("", cols))
			at = append(at, -1)
		}
		if i == m.Cursor {
			cursorAt = len(lines)
		}
		switch it.kind {
		case itemGroup:
			lines = append(lines, groupLine(m, it.group, false, false, cols))
		case itemRow:
			r := it.row
			lines = append(lines, sidebarRowLine(r, r.ID == activeID, i == m.Cursor, cols))
		default:
			lines = append(lines, recentLine(m, it, i == m.Cursor, false, cols))
		}
		at = append(at, i)
	}
	if height > 0 && cursorAt >= height {
		shift := cursorAt - height + 1
		lines = lines[shift:]
		at = at[shift:]
		cursorAt = height - 1
	}
	m.bodyCur = cursorAt
	for len(lines) < height {
		lines = append(lines, textwidth.Pad("", cols))
		at = append(at, -1)
	}
	return fit(lines, height), fitAt(at, height)
}

func (m *Model) defaultHarness() string {
	if m.Default == "" {
		return "claude"
	}
	return m.Default
}

func (m *Model) stackLines(id string) int {
	if r, ok := m.row(id); ok && r.Stack != "" {
		return 1
	}
	return 0
}

func dropCells(s string, n int) (rest string, dropped int) {
	w := 0
	for i, r := range s {
		if w >= n {
			return s[i:], w
		}
		w += textwidth.Width(string(r))
	}
	return "", w
}

func headlessVisible(line string, cur, w int) (text string, cursorCol int) {
	if w <= 0 {
		return "", 0
	}
	if cur < 0 || cur > len(line) {
		cur = len(line)
	}
	full := promptMark + line
	cursorW := textwidth.Width(promptMark + line[:cur])
	want := cursorW - (w - 1)
	if want < 0 {
		want = 0
	}
	shown, dropped := dropCells(full, want)
	return textwidth.Pad(textwidth.Truncate(shown, w), w), cursorW - dropped
}

// approvalCardLines renders the inline Approval card directly above the composer.
func approvalCardLines(a *ApprovalCard, cols int) []string {
	if a == nil || cols < 16 {
		return nil
	}
	inner := cols - 2
	title := " APPROVAL NEEDED "
	if a.Trust {
		title = " TRUST WORKSPACE "
	}
	dashes := inner - textwidth.Width(title)
	if dashes < 0 {
		dashes = 0
	}
	actionLine := textwidth.Printable(a.Summary, 0)
	if actionLine == "" {
		actionLine = "Agent requested permission"
	}
	meta := []string{}
	if a.Scope != "" {
		meta = append(meta, "scope: "+a.Scope)
	}
	if a.Reason != "" {
		meta = append(meta, a.Reason)
	}
	metaText := strings.Join(meta, " · ")
	if metaText == "" {
		metaText = "Press ^Y to allow once or ^N to deny (Enter never approves)"
	}

	out := []string{
		sgrAmber + "┌" + textwidth.Truncate(title, inner) + strings.Repeat("─", dashes) + "┐" + sgrReset,
		sgrAmber + "│" + sgrReset + textwidth.Pad(textwidth.Truncate(" "+actionLine, inner), inner) + sgrAmber + "│" + sgrReset,
		sgrAmber + "│" + sgrReset + sgrFaint + textwidth.Pad(textwidth.Truncate(" "+metaText, inner), inner) + sgrReset + sgrAmber + "│" + sgrReset,
		sgrAmber + "└" + strings.Repeat("─", inner) + "┘" + sgrReset,
	}
	return out
}

// viewportLines renders one conversation viewport of w x h cells.
func viewportLines(m *Model, id string, i, w, h int, showSplitNum bool) []string {
	if h <= 0 {
		return nil
	}
	if id == "" {
		lines := []string{
			sgrFaint + textwidth.Pad(textwidth.Truncate("No active conversation. Press ^N to start "+m.defaultHarness()+", or ^K for commands.", w), w) + sgrReset,
		}
		for len(lines) < h {
			lines = append(lines, textwidth.Pad("", w))
		}
		return lines
	}

	color := sgrFaint
	title := id
	if r, ok := m.row(id); ok {
		color = stateColor(r.State)
		parts := []string{railName(r)}
		if r.Harness != "" {
			parts = append(parts, textwidth.Printable(r.Harness, 0))
		}
		parts = append(parts, canonicalState(r.State))
		if r.Worktree != "" {
			parts = append(parts, dirBase(r.Worktree))
		}
		title = strings.Join(parts, " · ")
	}
	prefix := ""
	if showSplitNum {
		prefix = fmt.Sprintf("%d ", i+1)
	}
	active := id == m.activeConversation()
	if active && m.RawPTY {
		color = sgrAmberBadge
	} else if active {
		color = sgrAccent
	}

	end := ""
	if w > 8 {
		end = " " + closeMark
	}
	room := max(w-textwidth.Width(end), 1)
	lines := []string{color + textwidth.Pad(textwidth.Truncate(prefix+title, room), room) + end + sgrReset}

	if r, ok := m.row(id); ok && r.Stack != "" && len(lines) < h {
		lines = append(lines, sgrFaint+textwidth.Pad(textwidth.Truncate("  "+r.Stack, w), w)+sgrReset)
	}
	if m.chatWindow(id) {
		m.ChatSeen = lastReply(m.Chat)
		lines = append(lines, chatLines(m, w, h-len(lines))...)
	} else if sc := m.Screens[id]; sc != nil {
		for _, l := range sc.Lines() {
			if len(lines) >= h {
				break
			}
			lines = append(lines, cutSGR(l, w))
		}
	} else if r, ok := m.row(id); ok && r.Line != "" && len(lines) < h {
		lines = append(lines, textwidth.Pad(textwidth.Truncate("  "+textwidth.Printable(r.Line, 0), w), w))
	}
	for len(lines) < h {
		lines = append(lines, textwidth.Pad("", w))
	}
	return lines[:h]
}

// Render lays out the Calm TUI as exactly rows lines of exactly cols cells.
// Structure:
//   Line 0: Top status bar (title · agent · state · all clear / N need you)
//   Middle: Optional 24-col Conversation List sidebar (cols >= 110 or ^B) +
//           Active Conversation full viewport (or 2-pane split if opted in via ^K)
//   Above composer: Optional inline Approval card + status messages
//   Composer line: Active conversation draft (omitted while in Raw Terminal)
//   Last line: Permanent honest 1-line scaffolding footer
//   Overlay: Centered ctrl-k Palette / Switcher when open
func Render(m *Model, cols, rows int) []string {
	m.RowAt, m.TileAt, m.TileY, m.TileSizes = nil, nil, nil, map[string]Size{}
	m.TileX, m.TileW, m.HeaderY, m.EndedY, m.shown, m.RailW = nil, nil, -1, -1, 0, 0
	m.CursorX, m.CursorY, m.CursorHidden, m.WinRows = 0, 0, false, 0
	if rows <= 0 || cols <= 0 {
		return nil
	}

	m.syncInlineApproval()

	head := []string{textwidth.Pad(barLine(m, cols), cols)}
	if m.Facts != nil && cols >= factsMinCols {
		head = append(head, sgrFaint+textwidth.Pad(textwidth.Truncate(factsLine(m), cols), cols)+sgrReset)
	}
	if wardenHintShown(m.Facts) && cols >= hintMinCols {
		head = append(head, textwidth.Pad(wardenHint, cols))
	}

	var tail []string
	if m.InlineApproval != nil && !m.RawPTY {
		tail = append(tail, approvalCardLines(m.InlineApproval, cols)...)
	}
	for _, n := range m.Notes {
		n = textwidth.Printable(n, 0)
		tail = append(tail, sgrFaint+textwidth.Pad(textwidth.Truncate("  "+n, cols), cols)+sgrReset)
	}
	if m.Paused != "" {
		tail = append(tail, sgrAmber+textwidth.Pad(textwidth.Truncate(textwidth.Printable(m.Paused, 0), cols), cols)+sgrReset)
	}
	for _, l := range wrapWords(textwidth.Printable(m.Voice, 0), cols, 2) {
		tail = append(tail, sgrAmber+textwidth.Pad(textwidth.Truncate(l, cols), cols)+sgrReset)
	}
	endedAt := -1
	if m.EndedLine != "" {
		color := ""
		if m.EndedSticky {
			color = sgrAmber
		}
		endedAt = len(tail)
		tail = append(tail, color+textwidth.Pad(textwidth.Truncate(textwidth.Printable(m.EndedLine, 0), cols), cols)+sgrReset)
	}
	if m.Unconfined != "" {
		tail = append(tail, sgrAmber+textwidth.Pad(textwidth.Truncate(textwidth.Printable(m.Unconfined, 0), cols), cols)+sgrReset)
	}
	if m.Message != "" {
		tail = append(tail, textwidth.Pad(textwidth.Truncate(textwidth.Printable(m.Message, 0), cols), cols))
	}

	// Composer line sits directly above the 1-line footer (except in Raw Terminal).
	composerLineIdx := -1
	composerPrompt := ""
	if !m.RawPTY {
		composerLineIdx = len(tail)
		if m.Confirm != "" || m.ClearAll {
			composerPrompt = promptMark + m.PromptLine()
			tail = append(tail, sgrAmber+textwidth.Pad(textwidth.Truncate(composerPrompt, cols), cols)+sgrReset)
		} else {
			draft, cur := m.Draft(m.activeConversation())
			if draft == "" {
				tail = append(tail, sgrFaint+textwidth.Pad(textwidth.Truncate(promptMark+composerPlaceholder, cols), cols)+sgrReset)
				composerPrompt = promptMark
			} else {
				shown, _ := headlessVisible(draft, cur, cols)
				tail = append(tail, shown)
				composerPrompt = promptMark + draft
			}
		}
	}

	// Permanent 1-line scaffolding footer is always the last line.
	tail = append(tail, footerLines(m, cols)...)

	bodyH := rows - len(head) - len(tail)
	if bodyH < 0 {
		bodyH = 0
	}

	nPanes := viewportCount(m, cols)
	var shownIDs []string
	if m.Tiles != nil && nPanes > 0 {
		shownIDs = m.Tiles.Shown(nPanes)
	}
	if len(shownIDs) == 0 {
		if active := m.activeConversation(); active != "" {
			shownIDs = []string{active}
		}
	}
	if len(shownIDs) > nPanes && nPanes > 0 {
		shownIDs = shownIDs[:nPanes]
	}
	m.shown = len(shownIDs)

	railW, widths := splitWidths(m, cols, max(len(shownIDs), 1))
	m.RailW = railW
	tileAt := noRows(cols)
	x := railW
	if railW > 0 {
		x++
	}
	for i, w := range widths {
		if i > 0 {
			x++
		}
		m.TileX = append(m.TileX, x)
		m.TileW = append(m.TileW, w)
		for k := 0; k < w && x+k < cols; k++ {
			if i < len(shownIDs) {
				tileAt[x+k] = i
			}
		}
		x += w
	}

	var left []string
	var at []int
	if railW > 0 {
		left, at = sidebarBody(m, railW, bodyH)
	} else {
		at = noRows(bodyH)
	}

	paneLines := make([][]string, len(widths))
	for i, w := range widths {
		id := ""
		if i < len(shownIDs) {
			id = shownIDs[i]
		}
		paneLines[i] = viewportLines(m, id, i, w, bodyH, len(widths) > 1)
		innerH := bodyH - 1 - m.stackLines(id)
		if id != "" && w > 0 && innerH > 0 {
			m.TileSizes[id] = Size{Cols: w, Rows: innerH}
		}
	}

	var journal []string
	if m.Journal != nil {
		jw := cols
		if railW > 0 {
			jw = max(cols-railW-1, 0)
		}
		journal = journalLines(m, jw, bodyH)
		tileAt = noRows(cols)
	}

	mid := make([]string, bodyH)
	for y := 0; y < bodyH; y++ {
		var b strings.Builder
		if railW > 0 {
			b.WriteString(left[y])
			if m.RawPTY {
				b.WriteString(sgrAmber + accentDivider + sgrReset)
			} else {
				b.WriteString(sgrFaint + divider + sgrReset)
			}
		}
		if journal != nil {
			b.WriteString(journal[y])
		} else {
			for i := range paneLines {
				if i > 0 {
					b.WriteString(sgrFaint + divider + sgrReset)
				}
				b.WriteString(paneLines[i][y])
			}
		}
		mid[y] = b.String()
	}

	lines := make([]string, 0, rows)
	lines = append(lines, head...)
	lines = append(lines, mid...)
	at = append(noRows(len(head)), at...)
	onTiles := make([]bool, len(lines))
	for i := len(head); i < len(onTiles); i++ {
		onTiles[i] = journal == nil
	}
	for len(lines) < rows-len(tail) {
		lines = append(lines, textwidth.Pad("", cols))
		at = append(at, -1)
		onTiles = append(onTiles, false)
	}
	tailTop := len(lines)
	lines = append(lines, tail...)
	at = append(at, noRows(len(lines)-len(at))...)
	onTiles = append(onTiles, make([]bool, len(lines)-len(onTiles))...)

	drop := 0
	if len(lines) > rows {
		drop = len(lines) - rows
		lines = lines[drop:]
		at = at[drop:]
		onTiles = onTiles[drop:]
	}
	m.RowAt, m.TileAt, m.TileY = at, tileAt, onTiles
	bodyTop := len(head) - drop
	if bodyH > 0 {
		m.HeaderY = bodyTop
		m.WinRows = bodyH - 1
	}
	if endedAt >= 0 {
		m.EndedY = tailTop + endedAt - drop
	}

	// Place hardware cursor cleanly.
	placeCursor(m, cols, rows, bodyTop, bodyH, tailTop-drop, composerLineIdx, composerPrompt)

	// Composite centered ctrl-k Palette overlay on top when open.
	if m.Palette != nil {
		lines = renderPaletteOverlay(lines, m.Palette, cols, rows)
	}
	return lines
}

func placeCursor(m *Model, cols, rows, bodyTop, bodyH, tailTop, composerLineIdx int, composerPrompt string) {
	x, y := 0, rows-2
	switch {
	case m.Palette != nil:
		m.CursorHidden = true
	case m.RawPTY && len(m.TileX) > 0:
		active := m.activeConversation()
		slot := 0
		if m.Tiles != nil {
			for i, id := range m.Tiles.Shown(len(m.TileX)) {
				if id == active {
					slot = i
					break
				}
			}
		}
		cx, cy := 0, 0
		if sc := m.Screens[active]; sc != nil {
			cx, cy = sc.Cursor()
		}
		top := 1 + m.stackLines(active)
		if cx < 0 || cy < 0 || cx >= m.TileW[slot] || cy >= bodyH-top {
			m.CursorHidden = true
		}
		cx = min(max(cx, 0), max(m.TileW[slot]-1, 0))
		cy = min(max(cy, 0), max(bodyH-top-1, 0))
		x, y = m.TileX[slot]+cx, bodyTop+top+cy
	case composerLineIdx >= 0:
		y = tailTop + composerLineIdx
		if m.Confirm != "" || m.ClearAll {
			x = textwidth.Width(composerPrompt)
		} else {
			draft, cur := m.Draft(m.activeConversation())
			if draft == "" {
				x = textwidth.Width(promptMark)
			} else {
				_, x = headlessVisible(draft, cur, cols)
			}
		}
	}
	m.CursorX = min(max(x, 0), max(cols-1, 0))
	m.CursorY = min(max(y, 0), max(rows-1, 0))
}
