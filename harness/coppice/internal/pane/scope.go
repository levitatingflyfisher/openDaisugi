package pane

import (
	"fmt"
	"regexp"
	"strings"
)

// Caps are the memory limits of one pane's scope, in systemd's own
// spelling ("4G", "512M", "infinity"). An empty one is not set.
type Caps struct {
	// High is MemoryHigh: past it the pane slows down.
	High string
	// Max is MemoryMax: past it the kernel kills inside the pane.
	Max string
	// SwapMax is MemorySwapMax: how much of the pane may sit in swap.
	SwapMax string
	// CPUWeight is the scope's share of the CPU when it is short: 100 is
	// systemd's normal. 0 is not set.
	CPUWeight int
	// OOMPref is ManagedOOMPreference, "avoid" or "omit": how willing
	// oomd is to take this scope. Empty is not set.
	OOMPref string
}

var capText = regexp.MustCompile(`^([0-9]+[KMGT]?|infinity)$`)

// Check says what is wrong with the caps, or nil.
func (c Caps) Check() error {
	for _, kv := range [][2]string{{"high", c.High}, {"max", c.Max}, {"swap_max", c.SwapMax}} {
		if kv[1] != "" && !capText.MatchString(kv[1]) {
			return fmt.Errorf("memory %s = %q is not a size. Write a number with K, M, G or T, such as 4G, or infinity.", kv[0], kv[1])
		}
	}
	if c.CPUWeight < 0 || c.CPUWeight > 10000 {
		return fmt.Errorf("cpu weight = %d is not a weight. Write a number from 1 to 10000; 100 is normal.", c.CPUWeight)
	}
	if c.OOMPref != "" && c.OOMPref != "avoid" && c.OOMPref != "omit" {
		return fmt.Errorf("oomd preference = %q is not one. Write avoid or omit, or leave it out.", c.OOMPref)
	}
	return nil
}

// ScopeUnit is the name of a pane's scope. tag keeps two servers on one
// machine apart, and n keeps two starts of one pane id apart: a scope
// name can be used once while the old one is still being collected.
func ScopeUnit(tag, paneID string, n int64) string {
	return fmt.Sprintf("coppice-pane-%s-%s-%d.scope", CleanID(tag), CleanID(paneID), n)
}

// CleanID is a pane id or a tag as it stands in a scope's name: letters
// and digits kept, anything else a dash.
func CleanID(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// ScopePane is the clean pane id in the name of a pane scope of the
// server with this tag, and false for any other unit. Compare it with
// CleanID of a pane id: the name cannot give the id back exactly.
func ScopePane(tag, unit string) (string, bool) {
	prefix := "coppice-pane-" + CleanID(tag) + "-"
	if !strings.HasPrefix(unit, prefix) || !strings.HasSuffix(unit, ".scope") {
		return "", false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(unit, prefix), ".scope")
	i := strings.LastIndexByte(mid, '-')
	if i <= 0 {
		return "", false
	}
	return mid[:i], true
}

// ScopeWrap is the command prefix that starts a pane in a systemd scope
// of its own, with its own memory limits. Every pane of the floor used to
// share the server's one cgroup, so one kill for memory took them all.
// systemd-run --scope runs the command in place: it stays the server's
// child and keeps its terminal, and only its cgroup changes.
func ScopeWrap(runBin, unit, slice string, c Caps) []string {
	w := []string{runBin, "--user", "--scope", "-q", "--collect", "--unit=" + unit}
	if slice != "" {
		w = append(w, "--slice="+slice)
	}
	if c.High != "" {
		w = append(w, "-p", "MemoryHigh="+c.High)
	}
	if c.Max != "" {
		w = append(w, "-p", "MemoryMax="+c.Max)
	}
	if c.SwapMax != "" {
		w = append(w, "-p", "MemorySwapMax="+c.SwapMax)
	}
	if c.CPUWeight > 0 {
		w = append(w, "-p", fmt.Sprintf("CPUWeight=%d", c.CPUWeight))
	}
	if c.OOMPref != "" {
		w = append(w, "-p", "ManagedOOMPreference="+c.OOMPref)
	}
	return append(w, "--")
}
