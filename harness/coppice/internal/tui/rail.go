package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
)

// handle applies one decoded keystroke in Conversation Focus or Palette mode.
// quit is true when the operator detached (ctrl-q or second ctrl-c).
func (f *floor) handle(k key) (quit bool, err error) {
	m := f.m

	// Confirm prompt takes priority over everything except ctrl-q.
	if m.Confirm != "" || m.ClearAll {
		if k.kind == keyMouse && (k.click.Release || k.click.Button&32 != 0) {
			return false, nil
		}
		if k.kind == keyByte && k.b == 0x11 {
			f.announceDetach()
			return true, nil
		}
		return false, f.answerConfirm(k)
	}

	// State 2: Palette / Switcher overlay (ctrl-k). Esc ALWAYS closes.
	if m.Palette != nil {
		if k.kind == keyByte && k.b == 0x11 {
			f.announceDetach()
			return true, nil
		}
		return false, f.paletteKey(k)
	}

	// Global control bindings in State 1 (Conversation Focus).
	act := Bind(k)
	if act != ActInterrupt {
		m.DetachArmed = false
	}

	switch act {
	case ActDetach:
		f.announceDetach()
		return true, nil
	case ActInterrupt:
		return f.handleCtrlC()
	case ActPalette:
		m.Message = ""
		m.Palette = OpenPalette(m)
		return false, nil
	case ActSidebar:
		cols, _ := f.o.Size()
		m.SidebarOpen = !sidebarVisible(m, cols)
		m.SidebarSet = true
		return false, nil
	case ActRedraw:
		f.fw.clear = true
		return false, nil
	case ActApprovals:
		m.Message = ""
		m.NextNeed()
		if r, ok := m.Selected(); ok && r.Parent == "" {
			m.SelectConversation(r.ID)
		}
		return false, nil
	case ActRawTerminal:
		return false, f.enterRawTerminal()
	case ActQuickSwitch:
		return false, f.quickSwitch(int(k.b - '0'))
	case ActApproveOnce:
		if m.InlineApproval != nil {
			return false, f.answerInlineApproval(true)
		}
		return false, nil
	case ActNew:
		if m.InlineApproval != nil {
			return false, f.answerInlineApproval(false)
		}
		return false, f.newNear()
	case ActUp:
		f.up()
		return false, nil
	}

	// Journal scrolling when journal view is open.
	if m.Journal != nil {
		f.journalKey(k)
		return false, nil
	}

	switch k.kind {
	case keyUp:
		m.Move(-1)
		if r, ok := m.Selected(); ok && r.Parent == "" {
			m.SelectConversation(r.ID)
		}
	case keyDown:
		m.Move(1)
		if r, ok := m.Selected(); ok && r.Parent == "" {
			m.SelectConversation(r.ID)
		}
	case keyLeft:
		f.draftMove(-1)
	case keyRight:
		f.draftMove(1)
	case keyMouse:
		return false, f.click(k.click)
	case keyByte:
		switch {
		case k.b == 0x15: // ctrl-u clears draft
			m.SetDraft(m.activeConversation(), "", 0)
		case k.b == 0x17: // ctrl-w asks to stop focused conversation
			return false, f.stopKey()
		case k.b == 0x7f || k.b == 0x08:
			f.draftBackspace()
		case k.b == '\r' || k.b == '\n':
			if f.moreWaiting() {
				f.draftInsert(" ")
				return false, nil
			}
			return false, f.submitComposer()
		case k.b >= 0x20 && k.b < 0x7f:
			f.draftInsert(string(rune(k.b)))
		case k.b >= 0x80:
			f.feedDraftRune(k.b)
		}
	}
	return false, nil
}

// handleCtrlC implements predictable smart ctrl-c:
//  1. If active conversation has a non-empty draft -> clear draft.
//  2. Else if active conversation is working -> interrupt active turn.
//  3. Else first press arms detach ("Press ctrl-c again to detach (or ctrl-q)");
//     second press detaches cleanly.
func (f *floor) handleCtrlC() (quit bool, err error) {
	m := f.m
	id := m.activeConversation()
	draft, _ := m.Draft(id)
	if draft != "" {
		m.SetDraft(id, "", 0)
		m.DetachArmed = false
		m.Message = "Draft cleared."
		return false, nil
	}
	if id != "" {
		if r, ok := m.row(id); ok && r.State == "working" {
			m.DetachArmed = false
			if _, err := call(f.o.Socket, "pane.send_text", map[string]any{
				"pane": id, "text": "\x03", "enter": false,
			}); err != nil {
				return false, f.fail(err)
			}
			m.Message = "Interrupted active turn."
			return false, nil
		}
	}
	if !m.DetachArmed {
		m.DetachArmed = true
		m.Message = "Press ctrl-c again to detach (or ctrl-q)"
		return false, nil
	}
	f.announceDetach()
	return true, nil
}

// announceDetach prints how many conversations remain running on coppice-server.
func (f *floor) announceDetach() {
	n := 0
	for _, r := range f.m.Rows {
		if r.Parent == "" {
			n++
		}
	}
	if n == 0 {
		return
	}
	w := f.o.Err
	if w == nil && f.tty {
		w = os.Stderr
	}
	if w == nil {
		return
	}
	if n == 1 {
		_, _ = io.WriteString(w, "1 conversation still running\n")
	} else {
		_, _ = fmt.Fprintf(w, "%d conversations still running\n", n)
	}
}

// enterRawTerminal enters opt-in Raw Terminal mode (ctrl-t) for the active PTY
// conversation inside the same diffed viewport (zero \x1b[2J teardown).
func (f *floor) enterRawTerminal() error {
	m := f.m
	id := m.activeConversation()
	if id == "" {
		m.Message = "No active conversation. Press ^N to start one."
		return nil
	}
	if m.isHeadless(id) {
		m.Message = m.labelOf(id) + " takes whole messages; type directly in the composer."
		return nil
	}
	m.SelectConversation(id)
	m.RawPTY = true
	m.Message = ""
	f.setTyping(id)
	return nil
}

// exitRawTerminal returns from opt-in Raw Terminal mode to Conversation Focus.
func (f *floor) exitRawTerminal() {
	f.m.RawPTY = false
	f.setTyping("")
}

// quickSwitch switches directly to the n-th live conversation (alt-1..9).
func (f *floor) quickSwitch(n int) error {
	if n < 1 {
		return nil
	}
	idx := 0
	for _, r := range f.m.Rows {
		if r.Parent != "" {
			continue
		}
		idx++
		if idx == n {
			f.m.SelectConversation(r.ID)
			return nil
		}
	}
	return nil
}

// answerInlineApproval handles ctrl-y (allow once) and ctrl-n (deny) for the
// inline Approval card. Plain Enter NEVER calls this function.
func (f *floor) answerInlineApproval(allow bool) error {
	m := f.m
	a := m.InlineApproval
	if a == nil {
		return nil
	}
	if a.Trust {
		if _, err := call(f.o.Socket, "pane.trust", map[string]any{"pane": a.Pane, "trust": allow}); err != nil {
			return f.fail(err)
		}
		m.InlineApproval = nil
		if allow {
			m.Message = "Trusted workspace."
		} else {
			m.Message = "Declined workspace trust."
		}
		return f.refresh()
	}
	if a.AskID == "" {
		m.Message = "No actionable approval id on this conversation."
		return nil
	}
	if !allow {
		if _, err := call(f.o.Socket, "agent.deny", map[string]any{"pane": a.Pane, "ask": a.AskID}); err != nil {
			return f.fail(err)
		}
		m.InlineApproval = nil
		m.Message = "Denied."
		return f.refresh()
	}
	params := map[string]any{"pane": a.Pane, "ask": a.AskID}
	if a.Permanent() {
		params["confirm"] = a.Name()
	}
	if _, err := call(f.o.Socket, "agent.allow", params); err != nil {
		return f.fail(err)
	}
	m.InlineApproval = nil
	m.Message = "Allowed once."
	return f.refresh()
}

// submitComposer handles Enter in Conversation Focus.
// Critical safety invariant: plain Enter NEVER approves a pending approval!
func (f *floor) submitComposer() error {
	m := f.m
	m.Message = ""
	id := m.activeConversation()
	draft, _ := m.Draft(id)
	trimmed := strings.TrimSpace(draft)

	if trimmed == "" {
		if m.InlineApproval != nil {
			m.Message = "Use ^Y to allow once or ^N to deny (Enter never approves)."
			return nil
		}
		if id == "" {
			return f.newNear()
		}
		return nil
	}

	// Explicit /command prefix (bare words are never parsed as plumbing).
	if cmd, args, ok := ParseSlashCommand(trimmed); ok {
		m.SetDraft(id, "", 0)
		return f.runSlashCommand(cmd, args)
	}

	if id == "" {
		// Create a default conversation first if none exists.
		newID, err := f.createHarnessPane(f.o.Default)
		if err != nil {
			return f.fail(err)
		}
		if err := f.refresh(); err != nil {
			return err
		}
		m.SelectConversation(newID)
		id = newID
	}

	if m.chatWindow(id) {
		if _, err := call(f.o.Socket, "floor.talk", map[string]any{"text": draft, "act": f.actFor(draft)}); err != nil {
			return f.fail(err)
		}
		f.actDone()
		m.SetDraft(id, "", 0)
		f.readChat()
		return nil
	}
	if m.isHeadless(id) {
		if _, err := call(f.o.Socket, "agent.prompt", map[string]any{"pane": id, "text": draft}); err != nil {
			return f.fail(err)
		}
		m.SetDraft(id, "", 0)
		return nil
	}
	if _, err := call(f.o.Socket, "pane.send_text", map[string]any{
		"pane": id, "text": draft, "enter": true,
	}); err != nil {
		return f.fail(err)
	}
	m.SetDraft(id, "", 0)
	return nil
}

// runSlashCommand executes explicit /command lines from the composer.
func (f *floor) runSlashCommand(cmd string, args []string) error {
	m := f.m
	switch cmd {
	case "new", "open":
		if len(args) > 0 {
			if _, err := f.createHarnessPane(args[0], args[1:]...); err != nil {
				return f.fail(err)
			}
			return f.refresh()
		}
		return f.newNear()
	case "split":
		return f.toggleSplitView()
	case "one":
		return f.setLayout([]string{"one"})
	case "layout":
		return f.setLayout(args)
	case "journal":
		if m.Journal != nil {
			m.Journal = nil
		} else {
			f.openJournal()
		}
		return nil
	case "rooms":
		p := OpenPalette(m)
		f.openPaletteRooms(p)
		m.Palette = p
		return nil
	case "raw":
		return f.enterRawTerminal()
	case "rename":
		id := m.activeConversation()
		if id == "" {
			m.Message = "No active conversation to rename."
			return nil
		}
		label := strings.TrimSpace(strings.Join(args, " "))
		if label == "" {
			p := OpenPalette(m)
			p.Mode = PaletteRename
			p.TargetID = id
			p.Input = textwidth.Printable(m.labelOf(id), 0)
			m.Palette = p
			return nil
		}
		if _, err := call(f.o.Socket, "pane.rename", map[string]any{"pane": id, "label": label}); err != nil {
			return f.fail(err)
		}
		return f.refresh()
	case "close", "stop":
		return f.stopKey()
	case "list":
		return f.refresh()
	default:
		m.Message = "Unknown command /" + cmd + ". Press ^K for commands."
		return nil
	}
}

func (f *floor) toggleSplitView() error {
	m := f.m
	if m.Tiles == nil {
		return nil
	}
	if m.Tiles.Layout == tiles.One {
		return f.setLayout([]string{"focus"})
	}
	return f.setLayout([]string{"one"})
}

// paletteKey handles input while the ctrl-k Palette / Switcher overlay is open.
// Esc ALWAYS closes the palette.
func (f *floor) paletteKey(k key) error {
	m := f.m
	p := m.Palette
	if p == nil {
		return nil
	}
	if k.kind == keyEsc || (k.kind == keyByte && k.b == 0x0b) {
		m.Palette = nil
		return nil
	}

	if p.Mode == PaletteRename || p.Mode == PaletteSwap {
		switch {
		case k.kind == keyByte && (k.b == '\r' || k.b == '\n'):
			val := strings.TrimSpace(p.Input)
			target := p.TargetID
			mode := p.Mode
			m.Palette = nil
			if mode == PaletteRename {
				if val == "" {
					m.Message = "Title cannot be empty."
					return nil
				}
				if _, err := call(f.o.Socket, "pane.rename", map[string]any{"pane": target, "label": val}); err != nil {
					return f.fail(err)
				}
				return f.refresh()
			}
			return f.applySwapInput(target, val)
		default:
			editLine(&p.Input, k)
		}
		return nil
	}

	switch {
	case k.kind == keyUp:
		p.Move(-1)
	case k.kind == keyDown:
		p.Move(1)
	case k.kind == keyByte && (k.b == '\r' || k.b == '\n'):
		it, ok := p.Selected()
		if !ok {
			m.Palette = nil
			return nil
		}
		return f.execPaletteItem(it)
	default:
		if editLine(&p.Query, k) {
			p.refilter()
		}
	}
	return nil
}

func (f *floor) execPaletteItem(it PaletteItem) error {
	m := f.m
	switch it.Kind {
	case "conversation", "approval":
		m.Palette = nil
		m.SelectConversation(it.ID)
		return nil
	case "recent":
		m.Palette = nil
		for _, r := range m.recent() {
			if r.ID == it.ID {
				id, resumed, err := f.resume(r)
				if err != nil {
					return f.fail(err)
				}
				if resumed {
					m.Message = m.labelOfEnded(r) + " resumed."
				} else {
					m.Message = m.labelOfEnded(r) + " started fresh."
				}
				if err := f.refresh(); err != nil {
					return err
				}
				m.SelectConversation(id)
				return nil
			}
		}
		return nil
	case "room":
		m.Palette = nil
		m.Message = "Room " + it.ID + " · run 'sprig room " + it.ID + " --watch' to stream"
		return nil
	case "action":
		switch it.ID {
		case "new":
			m.Palette = nil
			return f.newNear()
		case "rename":
			id := m.activeConversation()
			if id == "" {
				m.Palette = nil
				m.Message = "No active conversation to rename."
				return nil
			}
			m.Palette.Mode = PaletteRename
			m.Palette.TargetID = id
			m.Palette.Input = textwidth.Printable(m.labelOf(id), 0)
			return nil
		case "swap":
			id := m.activeConversation()
			if id == "" {
				m.Palette = nil
				m.Message = "No active conversation."
				return nil
			}
			m.Palette.Mode = PaletteSwap
			m.Palette.TargetID = id
			m.Palette.Input = ""
			return nil
		case "approvals":
			var items []PaletteItem
			for _, r := range m.Rows {
				if r.needsYou() {
					items = append(items, PaletteItem{
						Kind:   "approval",
						ID:     r.ID,
						Title:  railName(r),
						Detail: textwidth.Printable(r.Line, 0),
						Badge:  "needs you",
					})
				}
			}
			if len(items) == 0 {
				m.Palette = nil
				m.Message = "All clear - no pending approvals."
				return nil
			}
			m.Palette.Mode = PaletteApprovals
			m.Palette.Query = ""
			m.Palette.All = items
			m.Palette.refilter()
			return nil
		case "rooms":
			f.openPaletteRooms(m.Palette)
			return nil
		case "split":
			m.Palette = nil
			return f.toggleSplitView()
		case "journal":
			m.Palette = nil
			if m.Journal != nil {
				m.Journal = nil
			} else {
				f.openJournal()
			}
			return nil
		case "raw":
			m.Palette = nil
			return f.enterRawTerminal()
		}
	}
	m.Palette = nil
	return nil
}

func (f *floor) openPaletteRooms(p *PaletteView) {
	names := listLocalRoomNames()
	var items []PaletteItem
	for _, n := range names {
		items = append(items, PaletteItem{
			Kind:   "room",
			ID:     n,
			Title:  n,
			Detail: "Willow shared room",
		})
	}
	p.Mode = PaletteRooms
	p.Query = ""
	p.All = items
	p.refilter()
}

func (f *floor) applySwapInput(id, raw string) error {
	m := f.m
	words := strings.Fields(raw)
	if len(words) != 2 || (words[0] != "model" && words[0] != "route" && words[0] != "loop") {
		m.Message = SwapHint
		return nil
	}
	if words[0] == "loop" {
		res, err := call(f.o.Socket, "agent.move", map[string]any{"pane": id, "harness": words[1], "preview": true})
		if err != nil {
			return f.fail(err)
		}
		m.Confirm, m.ConfirmLoop, m.ConfirmLine = id, words[1], MoveLine(res, words[1])
		return nil
	}
	if words[0] == "route" {
		if words[1] != "direct" && words[1] != "router" {
			m.Message = SwapHint
			return nil
		}
		m.Confirm, m.ConfirmRoute = id, words[1]
		return nil
	}
	res, err := call(f.o.Socket, "agent.set_model", map[string]any{"pane": id, "model": words[1]})
	if err != nil {
		return f.fail(err)
	}
	m.Message = ModelDone(m.labelOf(id), words[1], str(res, "when"))
	return f.refresh()
}

// Draft editing helpers for the active conversation composer.
func (f *floor) headlessInsert(id, s string) {
	line, cur := f.m.Draft(id)
	f.m.SetDraft(id, line[:cur]+s+line[cur:], cur+len(s))
}

func (f *floor) draftInsert(s string) {
	id := f.m.activeConversation()
	f.headlessInsert(id, s)
}

func (f *floor) feedDraftRune(b byte) {
	f.utf8Pending = append(f.utf8Pending, b)
	if !utf8.FullRune(f.utf8Pending) {
		return
	}
	r, size := utf8.DecodeRune(f.utf8Pending)
	if r == utf8.RuneError && size == 1 {
		f.utf8Pending = f.utf8Pending[1:]
		return
	}
	f.draftInsert(string(f.utf8Pending[:size]))
	f.utf8Pending = f.utf8Pending[size:]
}

func (f *floor) draftBackspace() {
	id := f.m.activeConversation()
	line, cur := f.m.Draft(id)
	if cur == 0 {
		return
	}
	_, size := utf8.DecodeLastRuneInString(line[:cur])
	f.m.SetDraft(id, line[:cur-size]+line[cur:], cur-size)
}

func (f *floor) draftMove(dir int) {
	id := f.m.activeConversation()
	line, cur := f.m.Draft(id)
	switch {
	case dir < 0 && cur > 0:
		_, size := utf8.DecodeLastRuneInString(line[:cur])
		f.m.SetDraft(id, line, cur-size)
	case dir > 0 && cur < len(line):
		_, size := utf8.DecodeRuneInString(line[cur:])
		f.m.SetDraft(id, line, cur+size)
	}
}

// editLine applies one key to a single-line text input (used inside Palette).
func editLine(line *string, k key) bool {
	if k.kind != keyByte {
		return false
	}
	switch {
	case k.b == 0x7f || k.b == 0x08:
		if *line != "" {
			_, size := utf8.DecodeLastRuneInString(*line)
			*line = (*line)[:len(*line)-size]
		}
		return true
	case k.b == 0x15:
		*line = ""
		return true
	case k.b >= 0x20:
		*line += string([]byte{k.b})
		return true
	}
	return false
}

// stopKey asks confirmation to stop the focused conversation.
func (f *floor) stopKey() error {
	m := f.m
	id := m.activeConversation()
	if id == "" {
		return nil
	}
	m.Confirm, m.ConfirmMode = id, false
	return nil
}

// answerConfirm handles the confirmation prompt (Enter confirms, Esc cancels).
func (f *floor) answerConfirm(k key) error {
	m := f.m
	id, all, mode, route, loop := m.Confirm, m.ClearAll, m.ConfirmMode, m.ConfirmRoute, m.ConfirmLoop
	m.Confirm, m.ClearAll, m.ConfirmMode, m.ConfirmRoute = "", false, false, ""
	m.ConfirmLoop, m.ConfirmLine = "", ""
	if k.kind != keyByte || (k.b != '\r' && k.b != '\n') {
		return nil
	}
	if loop != "" {
		label := m.labelOf(id)
		res, err := call(f.o.Socket, "agent.move", map[string]any{"pane": id, "harness": loop})
		if err != nil {
			return f.fail(err)
		}
		m.Message = LoopDone(label, loop, str(res, "when"))
		return f.refresh()
	}
	if route != "" {
		label := m.labelOf(id)
		if _, err := call(f.o.Socket, "agent.set_route", map[string]any{"pane": id, "route": route}); err != nil {
			return f.fail(err)
		}
		m.Message = RouteDone(label, route)
		return f.refresh()
	}
	if all {
		return f.clearAll()
	}
	if mode {
		return f.setMode(id, "watching")
	}
	if _, err := call(f.o.Socket, "pane.close", map[string]any{"pane": id}); err != nil {
		return f.fail(err)
	}
	m.Message = m.labelOf(id) + " stopped."
	return f.refresh()
}

func (f *floor) setMode(id, mode string) error {
	if _, err := call(f.o.Socket, "agent.set_mode", map[string]any{"pane": id, "mode": mode}); err != nil {
		return f.fail(err)
	}
	f.m.Message = ModeDone(f.m.labelOf(id), mode)
	return f.refresh()
}

func (f *floor) forget(id string) error {
	f.endedDue = true
	if _, err := call(f.o.Socket, "pane.forget", map[string]any{"pane": id}); err != nil {
		return f.fail(err)
	}
	return f.refresh()
}

func (f *floor) clearAll() error {
	f.endedDue = true
	var tally batch
	for _, r := range f.m.recent() {
		_, err := call(f.o.Socket, "pane.forget", map[string]any{"pane": r.ID})
		if err := tally.add(err); err != nil {
			return err
		}
	}
	f.m.Message = tally.say("Forgot %d ended conversations.")
	return f.refresh()
}

type batch struct {
	done, failed int
	first        error
}

func (b *batch) add(err error) error {
	if err == nil {
		b.done++
		return nil
	}
	if errors.Is(err, attach.ErrServerGone) {
		return err
	}
	b.failed++
	if b.first == nil {
		b.first = err
	}
	return nil
}

func (b *batch) say(format string) string {
	msg := fmt.Sprintf(format, b.done)
	if b.failed > 0 {
		msg += fmt.Sprintf(" %d failed: %v", b.failed, b.first)
	}
	return msg
}

func (f *floor) resume(r Row) (string, bool, error) {
	cols, rows := f.newSize()
	f.endedDue = true
	res, err := call(f.o.Socket, "pane.resume", map[string]any{"pane": r.ID, "cols": cols, "rows": rows})
	if err != nil {
		return "", false, err
	}
	id, _ := res["pane"].(string)
	resumed, _ := res["resumed"].(bool)
	return id, resumed, nil
}

func (m *Model) labelOfEnded(r Row) string {
	if r.Label != "" {
		return textwidth.Printable(r.Label, 0)
	}
	return r.ID
}

// newNear creates a new conversation near the active conversation's workspace.
func (f *floor) newNear() error {
	cols, rows := f.newSize()
	params := map[string]any{"kind": "pty", "cols": cols, "rows": rows}
	if id := f.m.activeConversation(); id != "" {
		params["near"] = id
	}
	res, err := call(f.o.Socket, "pane.create", params)
	if err != nil {
		return f.fail(err)
	}
	id, _ := res["pane"].(string)
	if err := f.refresh(); err != nil {
		return err
	}
	if id != "" {
		f.m.SelectConversation(id)
	}
	f.m.Message = StartedLine(res, "")
	return nil
}

func (f *floor) resumeAllEnded() error {
	m := f.m
	var tally batch
	for _, r := range m.recent() {
		_, _, err := f.resume(r)
		if err := tally.add(err); err != nil {
			return err
		}
	}
	m.Message = tally.say("Started %d conversations again.")
	return f.refresh()
}

func (f *floor) sayRestart() {
	res, err := call(f.o.Socket, "server.status", nil)
	if err != nil {
		return
	}
	back := 0
	if rs, ok := res["restore"].(map[string]any); ok {
		if v, ok := rs["resumable"].(float64); ok {
			back = int(v)
		}
	}
	if back > 0 && f.m.Message == "" {
		f.m.Restarted = back
		f.m.Message = RestartLine(back)
	}
}

// click handles mouse clicks on the sidebar Conversation List or viewport header.
func (f *floor) click(c Click) error {
	m := f.m
	if c.Release || c.Button >= 64 {
		return nil
	}
	cols, _ := f.o.Size()
	if c.Button == 0 && m.EndedY >= 0 && c.Y-1 == m.EndedY {
		m.clearEnded()
		if !m.RecentOpen {
			m.ToggleRecent()
		}
		return nil
	}
	if c.Button == 0 && m.Tiles != nil && OnTiles(m, c.Y) {
		if slot, ok := HitTile(m, c.X); ok {
			shown := m.Tiles.Shown(viewportCount(m, cols))
			if slot < len(shown) && shown[slot] != "" {
				id := shown[slot]
				if c.Y-1 == m.HeaderY && slot < len(m.TileX) && c.X-1 >= m.TileX[slot]+m.TileW[slot]-2 {
					m.Confirm, m.ConfirmMode = id, false
					return nil
				}
				m.Tiles.Focus = slot
				m.SelectConversation(id)
				return nil
			}
		}
	}
	i, ok := HitRow(m, c.Y)
	if !ok {
		return nil
	}
	m.Cursor = i
	m.landed()
	it, ok := m.SelectedItem()
	if !ok {
		return nil
	}
	if it.kind == itemRow && it.row.Parent == "" {
		m.SelectConversation(it.row.ID)
		return nil
	}
	if it.kind == itemFold {
		m.ToggleRecent()
	} else if it.kind == itemGroup {
		m.ToggleGroup(it.group.Key)
	}
	return nil
}

// up handles Esc in Conversation Focus: closes Journal, pops task scope, or
// clears a non-empty draft.
func (f *floor) up() {
	m := f.m
	switch {
	case m.Journal != nil:
		m.Journal = nil
	case len(m.Path) > 0:
		m.Pop()
	default:
		if id := m.activeConversation(); id != "" {
			if d, _ := m.Draft(id); d != "" {
				m.SetDraft(id, "", 0)
			}
		}
	}
}

// Unused helper retained for voice/chat compatibility.
func (f *floor) typeInTile(id string) bool {
	if id == "" || !f.m.has(id) {
		return false
	}
	f.m.SelectConversation(id)
	return true
}

func (f *floor) showNew(id string) {
	if id != "" {
		f.m.SelectConversation(id)
	}
}

// putInSlot puts pane id in slot i.
func (f *floor) putInSlot(id string, i int) {
	ts := f.m.Tiles
	if ts == nil {
		return
	}
	for len(ts.Slots) <= i {
		ts.Slots = append(ts.Slots, "")
	}
	if from, ok := ts.SlotOf(id); ok {
		ts.Slots[from] = ts.Slots[i]
	}
	ts.Slots[i] = id
	ts.Focus = i
}

// Keep unused time import check clean if needed.
var _ = time.Second
