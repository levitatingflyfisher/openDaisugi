package web

import (
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/opendaisugi/coppice/internal/config"
)

// The Status view: the steward's status page, read only. The
// page is Markdown the hourly roll rewrites; the floor shows what needs the
// owner and one row per lead, and joins each row to the lead's live pane.

// statusRead is the most of the page the route reads.
const statusRead = 1 << 20

// StatusLead is one row of the page's table of leads.
type StatusLead struct {
	Lead     string `json:"lead"`
	Venture  string `json:"venture"`
	Doing    string `json:"doing"`
	Finished string `json:"finished"`
	Waits    string `json:"waits"`
}

// Status is what the route answers.
type Status struct {
	Configured bool         `json:"configured"`
	Missing    bool         `json:"missing,omitempty"`
	Roll       string       `json:"roll,omitempty"`
	Modified   int64        `json:"modified,omitempty"`
	Needs      []string     `json:"needs"`
	Leads      []StatusLead `json:"leads"`
}

func (s *Server) statusRoutes() {
	s.mux.HandleFunc("GET /api/status", s.guard(s.handleStatus))
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	out := Status{Needs: []string{}, Leads: []StatusLead{}}
	cfg, _, err := config.Load()
	if err != nil || strings.TrimSpace(cfg.Floor.StatusPage) == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Configured = true
	f, err := os.Open(cfg.Floor.StatusPage)
	if err != nil {
		out.Missing = true
		writeJSON(w, http.StatusOK, out)
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		out.Modified = fi.ModTime().Unix()
	}
	b, _ := io.ReadAll(io.LimitReader(f, statusRead))
	parseStatus(string(b), &out)
	writeJSON(w, http.StatusOK, out)
}

var (
	statusRoll     = regexp.MustCompile(`Last roll: \*{0,2}([^*.]+?)\*{0,2}\.`)
	statusNeed     = regexp.MustCompile(`^\d+\.\s+(.*)$`)
	statusLeadCell = regexp.MustCompile(`^(.*?)\s*\(([^()]*)\)\s*$`)
)

// plain drops the Markdown marks a cell or a line may carry.
func plain(s string) string {
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSpace(s)
}

// parseStatus reads the roll's time, the "Needs you" list and the table
// under "The leads". Anything else on the page is left out.
func parseStatus(text string, out *Status) {
	if m := statusRoll.FindStringSubmatch(text); m != nil {
		out.Roll = strings.TrimSpace(m[1])
	}
	section := ""
	header := true
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "## ") {
			section = strings.ToLower(strings.TrimSpace(t[3:]))
			header = true
			continue
		}
		switch section {
		case "needs you":
			if m := statusNeed.FindStringSubmatch(t); m != nil {
				out.Needs = append(out.Needs, plain(m[1]))
			}
		case "the leads":
			if !strings.HasPrefix(t, "|") {
				continue
			}
			cells := strings.Split(strings.Trim(t, "|"), "|")
			if header {
				// The header row and the line under it.
				if strings.Trim(t, "|-: ") == "" {
					header = false
				}
				continue
			}
			for len(cells) < 4 {
				cells = append(cells, "")
			}
			row := StatusLead{Lead: plain(cells[0]), Doing: plain(cells[1]), Finished: plain(cells[2]), Waits: plain(cells[3])}
			if m := statusLeadCell.FindStringSubmatch(row.Lead); m != nil {
				row.Lead, row.Venture = strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
			}
			out.Leads = append(out.Leads, row)
		}
	}
}
