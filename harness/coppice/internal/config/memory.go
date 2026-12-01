package config

import (
	"fmt"
	"regexp"
)

// Memory is the [memory] table: how the floor keeps one pane's memory
// apart from the next.
//
//	[memory]
//	pane_scope = "on"
//	slice = "app-coppice.slice"
//	pane_high = "4G"
//	pane_max = "6G"
//	pane_swap_max = "2G"
//
//	[memory.label.Cedar]
//	max = "12G"
type Memory struct {
	// PaneScope says whether each pane starts in a systemd scope of its
	// own: "on" or "off". With no key it is "off".
	PaneScope *string `toml:"pane_scope,omitempty"`
	// Slice is the slice the scopes go in. With no key it is
	// DefaultMemorySlice. slice = "" uses systemd's own default.
	Slice *string `toml:"slice,omitempty"`
	// PaneHigh, PaneMax and PaneSwapMax are a pane's MemoryHigh,
	// MemoryMax and MemorySwapMax, in systemd's spelling.
	PaneHigh    *string `toml:"pane_high,omitempty"`
	PaneMax     *string `toml:"pane_max,omitempty"`
	PaneSwapMax *string `toml:"pane_swap_max,omitempty"`
	// PaneCPUWeight is a pane's CPUWeight. With no key it is 100,
	// systemd's normal: nothing crashes for CPU, so panes are weighed and
	// not queued. A heavy job in its own scope should take less.
	PaneCPUWeight *int `toml:"pane_cpu_weight,omitempty"`
	// PaneOomd is how willing oomd is to take a pane's scope: "avoid"
	// (the default), "omit" or "none". The floor sheds in the owner's
	// order before oomd acts; this makes oomd take a job before a pane.
	PaneOomd *string `toml:"pane_oomd,omitempty"`
	// WarnPressure and ShedPressure are per cent of memory pressure (the
	// kernel's "full avg10" for the user's app.slice, the figure oomd
	// reads). At the first the floor warns and grants no heavy job. At
	// the second it sheds. With no key they are 15 and 25; oomd acts at
	// 50 held for 20 s on this box.
	WarnPressure *int `toml:"warn_pressure,omitempty"`
	ShedPressure *int `toml:"shed_pressure,omitempty"`
	// ShedBelowMB is the MemAvailable under which the floor may shed, and
	// only after the pressure has held at shed_pressure for 20 s. With no
	// key it is 8000.
	ShedBelowMB *int `toml:"shed_below_mb,omitempty"`
	// ShedOrder is the labels of the panes in the order they are shed,
	// first to last. A pane with a label that is not listed goes before
	// every listed one. With no key it is the reverse of recover.order.
	ShedOrder []string `toml:"shed_order,omitempty"`
	// Label gives one pane, by its label, caps of its own.
	Label map[string]MemoryCaps `toml:"label,omitempty"`
}

// MemoryCaps is one [memory.label.<label>] table. An empty cap keeps the
// default.
type MemoryCaps struct {
	High    string `toml:"high,omitempty"`
	Max     string `toml:"max,omitempty"`
	SwapMax string `toml:"swap_max,omitempty"`
}

// The defaults of the [memory] table. A pane at rest holds under half a
// gigabyte (read on the box, 10 November 2026), so 4G slows only a pane
// that runs a job it should have put in a scope of its own.
const (
	DefaultMemorySlice = "app-coppice.slice"
	DefaultPaneHigh    = "4G"
	DefaultPaneMax     = "6G"
	DefaultPaneSwapMax = "2G"
)

// PaneScopeOn reports whether panes start in scopes.
func (m Memory) PaneScopeOn() bool { return m.PaneScope != nil && *m.PaneScope == "on" }

// SliceName is the slice of the scopes.
func (m Memory) SliceName() string { return orDefault(m.Slice, DefaultMemorySlice) }

// PaneCaps is the default caps of a pane.
func (m Memory) PaneCaps() MemoryCaps {
	return MemoryCaps{
		High:    orDefault(m.PaneHigh, DefaultPaneHigh),
		Max:     orDefault(m.PaneMax, DefaultPaneMax),
		SwapMax: orDefault(m.PaneSwapMax, DefaultPaneSwapMax),
	}
}

// CPUWeight is a pane's CPU weight.
func (m Memory) CPUWeight() int {
	if m.PaneCPUWeight == nil {
		return 100
	}
	return *m.PaneCPUWeight
}

// OomdPref is a pane's ManagedOOMPreference, or "" for none.
func (m Memory) OomdPref() string {
	switch v := orDefault(m.PaneOomd, "avoid"); v {
	case "avoid", "omit":
		return v
	}
	return ""
}

// Pressures are the warn and shed levels in per cent.
func (m Memory) Pressures() (warn, shed int) {
	warn, shed = 15, 25
	if m.WarnPressure != nil {
		warn = *m.WarnPressure
	}
	if m.ShedPressure != nil {
		shed = *m.ShedPressure
	}
	return warn, shed
}

// ShedBelow is the MemAvailable in MB under which the floor may shed.
func (m Memory) ShedBelow() int {
	if m.ShedBelowMB != nil {
		return *m.ShedBelowMB
	}
	return 8000
}

// ShedOrderOr is the order panes are shed in: shed_order, or the reverse
// of recoverOrder.
func (m Memory) ShedOrderOr(recoverOrder []string) []string {
	if m.ShedOrder != nil {
		return m.ShedOrder
	}
	out := make([]string, 0, len(recoverOrder))
	for i := len(recoverOrder) - 1; i >= 0; i-- {
		out = append(out, recoverOrder[i])
	}
	return out
}

func orDefault(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

var memorySize = regexp.MustCompile(`^([0-9]+[KMGT]?|infinity)$`)
var sliceName = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.slice$`)

// CheckMemory is a config error for a [memory] value that is not what its
// key takes. Each value goes into a command line, so nothing else passes.
func (c Config) CheckMemory() error {
	m := c.Memory
	if m.PaneScope != nil && *m.PaneScope != "on" && *m.PaneScope != "off" {
		return fmt.Errorf("memory.pane_scope must be \"on\" or \"off\", not %q.", *m.PaneScope)
	}
	if m.Slice != nil && *m.Slice != "" && !sliceName.MatchString(*m.Slice) {
		return fmt.Errorf("memory.slice must be a slice name such as %s, not %q.", DefaultMemorySlice, *m.Slice)
	}
	size := func(key, v string) error {
		if v != "" && !memorySize.MatchString(v) {
			return fmt.Errorf("memory.%s must be a size such as 4G, or infinity, not %q.", key, v)
		}
		return nil
	}
	for _, kv := range [][2]string{{"pane_high", orDefault(m.PaneHigh, "")},
		{"pane_max", orDefault(m.PaneMax, "")}, {"pane_swap_max", orDefault(m.PaneSwapMax, "")}} {
		if err := size(kv[0], kv[1]); err != nil {
			return err
		}
	}
	if w := m.PaneCPUWeight; w != nil && (*w < 1 || *w > 10000) {
		return fmt.Errorf("memory.pane_cpu_weight must be from 1 to 10000 (100 is normal), not %d.", *w)
	}
	if o := m.PaneOomd; o != nil && *o != "avoid" && *o != "omit" && *o != "none" {
		return fmt.Errorf("memory.pane_oomd must be \"avoid\", \"omit\" or \"none\", not %q.", *o)
	}
	warn, shed := m.Pressures()
	if warn < 1 || shed > 100 || warn >= shed {
		return fmt.Errorf("memory.warn_pressure (%d) must be 1 or more and below memory.shed_pressure (%d), which is 100 at most.", warn, shed)
	}
	for label, l := range m.Label {
		for _, kv := range [][2]string{{"high", l.High}, {"max", l.Max}, {"swap_max", l.SwapMax}} {
			if err := size("label."+label+"."+kv[0], kv[1]); err != nil {
				return err
			}
		}
	}
	return nil
}
