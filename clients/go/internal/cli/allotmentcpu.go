package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// allotProcRoot is where the CPU line reads the machine. A var so a test
// can give it a folder of its own.
var allotProcRoot = "/proc"

// allotCPULine is the CPU's line in the status. The CPU is the third
// resource the owner named, beside the graphics card and memory. Nothing
// crashes for want of CPU, so it is weighed and not queued: a pane's scope
// has CPUWeight 100 and a heavy job's 20. The line says that, with the
// load and the share of the last ten seconds in which some task waited
// for a CPU.
func allotCPULine(host string) string {
	line := fmt.Sprintf("%s cpu  %d cores", host, runtime.NumCPU())
	if b, err := os.ReadFile(filepath.Join(allotProcRoot, "loadavg")); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				line += fmt.Sprintf("  load %.1f", v)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(allotProcRoot, "pressure", "cpu")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(l, "some ") {
				continue
			}
			for _, kv := range strings.Fields(l) {
				if v, ok := strings.CutPrefix(kv, "avg10="); ok {
					if p, err := strconv.ParseFloat(v, 64); err == nil {
						line += fmt.Sprintf("  pressure %.1f %%", p)
					}
				}
			}
		}
	}
	return line + "  (weighed, not queued: panes 100, heavy jobs 20)"
}
