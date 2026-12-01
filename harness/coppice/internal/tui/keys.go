package tui

import "strings"

// Action is one global binding in the 2-state Calm TUI keymap.
type Action string

const (
	ActPalette     Action = "palette"
	ActSidebar     Action = "sidebar"
	ActNew         Action = "new"
	ActApprovals   Action = "approvals"
	ActApproveOnce Action = "approve_once"
	ActDeny        Action = "deny"
	ActRawTerminal Action = "raw_terminal"
	ActDetach      Action = "detach"
	ActRedraw      Action = "redraw"
	ActQuickSwitch Action = "quick_switch"
	ActInterrupt   Action = "interrupt"
	ActUp          Action = "up"
	None           Action = ""
)

// Binding is one key in the 1-line scaffolding footer.
type Binding struct {
	Keys   string
	Action Action
	Help   string
}

// Table returns the primary Conversation Focus bindings shown in the 1-line
// scaffolding footer.
func Table() []Binding {
	return []Binding{
		{"^K", ActPalette, "switch/cmd"},
		{"^B", ActSidebar, "list"},
		{"^N", ActNew, "new"},
		{"^G", ActApprovals, "approvals"},
		{"^T", ActRawTerminal, "raw terminal"},
		{"^Q", ActDetach, "detach"},
	}
}

// Keys returns the canonical 1-line footer string for Conversation Focus.
func Keys() string {
	return joinKeys(Table())
}

// joinKeys prints bindings with generous spacing matching the 1-line scaffolding footer.
func joinKeys(table []Binding) string {
	parts := make([]string, 0, len(table))
	for _, b := range table {
		parts = append(parts, b.Keys+" "+b.Help)
	}
	return strings.Join(parts, "   ")
}

// Bind maps a decoded keystroke in Conversation Focus to a global Action.
// Printable characters always return None so they go directly into the active
// conversation composer (zero single-letter rail traps).
func Bind(k key) Action {
	switch k.kind {
	case keyEsc:
		return ActUp
	case keyAltNum:
		return ActQuickSwitch
	case keyShiftTab:
		return ActApprovals
	case keyByte:
		switch k.b {
		case 0x0b: // ctrl-k
			return ActPalette
		case 0x02: // ctrl-b
			return ActSidebar
		case 0x0e: // ctrl-n
			return ActNew
		case 0x07: // ctrl-g
			return ActApprovals
		case 0x19: // ctrl-y
			return ActApproveOnce
		case 0x14: // ctrl-t
			return ActRawTerminal
		case 0x11: // ctrl-q
			return ActDetach
		case 0x0c: // ctrl-l
			return ActRedraw
		case 0x03: // ctrl-c
			return ActInterrupt
		}
	}
	return None
}

// modeSettable is true for a live agent row a warden hook reports a mode for.
func modeSettable(r Row) bool {
	return r.Parent == "" && (r.Mode == "enforcing" || r.Marker == "watching")
}
