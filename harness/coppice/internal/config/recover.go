package config

import (
	"fmt"
	"time"
)

// Recover is the [recover] table: what the server brings back by itself.
//
//	[recover]
//	auto = true
//	order = ["Cedar", "Larch"]
//	mem_floor_mb = 8000
type Recover struct {
	// Auto says the server brings back a pane that ended with the server
	// or was killed for memory. With no key it is false: an ended pane
	// waits for `coppice pane resume`.
	Auto bool `toml:"auto,omitempty"`
	// Order is the labels that come back first after a restart, in
	// order. The steward always comes back before them.
	Order []string `toml:"order,omitempty"`
	// MemFloorMB is the MemAvailable, in MB, a return waits for. With no
	// key it is DefaultRecoverMemFloorMB. 0 does not wait.
	MemFloorMB *int `toml:"mem_floor_mb,omitempty"`
	// SleepAfterMinutes is how long a pane stays quiet before the floor
	// ends it to free its memory. It wakes on the same session when a
	// send or a timer comes for it. With no key it is
	// DefaultSleepAfterMinutes; 0 never sleeps a pane.
	SleepAfterMinutes *int `toml:"sleep_after_minutes,omitempty"`
}

// DefaultSleepAfterMinutes is the owner's ruling of 12 November 2026: a
// Claude session holds about 290 MB, and seventeen held 4.9 GB.
const DefaultSleepAfterMinutes = 120

// SleepAfter is the sleep wait. 0 means panes never sleep.
func (r Recover) SleepAfter() time.Duration {
	m := DefaultSleepAfterMinutes
	if r.SleepAfterMinutes != nil {
		m = *r.SleepAfterMinutes
	}
	return time.Duration(m) * time.Minute
}

// DefaultRecoverMemFloorMB is the free memory a pane's return waits for.
const DefaultRecoverMemFloorMB = 8000

// MemFloor is the floor in MB.
func (r Recover) MemFloor() int {
	if r.MemFloorMB == nil {
		return DefaultRecoverMemFloorMB
	}
	return *r.MemFloorMB
}

// CheckRecover is a config error for a [recover] value out of range.
func (c Config) CheckRecover() error {
	if m := c.Recover.MemFloorMB; m != nil && *m < 0 {
		return fmt.Errorf("recover.mem_floor_mb must be 0 or more, not %d.", *m)
	}
	if m := c.Recover.SleepAfterMinutes; m != nil && *m < 0 {
		return fmt.Errorf("recover.sleep_after_minutes must be 0 or more, not %d.", *m)
	}
	return nil
}
