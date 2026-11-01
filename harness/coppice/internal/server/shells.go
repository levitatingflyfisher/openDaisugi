package server

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/opendaisugi/coppice/internal/detect"
)

// shellsFooter matches the count of background shells in the footer a
// harness draws under its input box: "1 shell still running".
var shellsFooter = regexp.MustCompile(`(?:^|[^0-9A-Za-z])([1-9][0-9]{0,3}) shells? still running\b`)

// shellsRunning is how many background shells the harness in lp says still
// run, or 0 when it says none or shows no input box. A harness whose turn
// has ended reads idle whether a shell runs on or not, so the count is a
// fact of its own beside the state: a watcher that waits for idle can tell
// an agent that waits on its own shell from one that is done.
//
// Only the lines under the input box are read. The same words in the
// transcript, or typed into the box, are not the footer and do not count.
func shellsRunning(lp *LivePane) int {
	if lp.PTY == nil || lp.Grid == nil {
		return 0
	}
	in, _, err := detectionInput(lp)
	if err != nil {
		return 0
	}
	// The input box is the text between two rules. With fewer there is no
	// box, and everything on the screen would read as the footer.
	rules := 0
	for _, l := range strings.Split(in.Screen, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "───") {
			rules++
		}
	}
	if rules < 2 {
		return 0
	}
	m := shellsFooter.FindStringSubmatch(detect.Region(in, "after_last_horizontal_rule"))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}
