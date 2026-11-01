package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A status page as the steward's hourly roll writes it. The names are made
// up.
const statusPage = `# Status now

Rewritten each full hour by the steward. Last roll: **12 November, 01:00**.

## Needs you

1. **Acme's first sale:** book the lawyer's hour.
2. **Zeta:** whether to pay for the review (the steward is writing the case).

## The leads

| Lead | Doing now | Finished since last roll | Waits on |
|---|---|---|---|
| Ann (Acme) | The remaining asks | **Acme 1.2 out** | Nobody |
| Bo (Zeta tools) | Idle: ` + "`branch-x`" + ` is ready | Nine commits | Board: rule on two rows |

## Drift

Not a lead row.
`

func withStatusPage(t *testing.T, page string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "status-now.md")
	if page != "" {
		if err := os.WriteFile(path, []byte(page), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(dir, "cfg")
	if err := os.MkdirAll(filepath.Join(cfg, "coppice"), 0o700); err != nil {
		t.Fatal(err)
	}
	toml := "[floor]\nstatus_page = \"" + path + "\"\n"
	if err := os.WriteFile(filepath.Join(cfg, "coppice", "coppice.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", cfg)
	return path
}

// The floor's Status view shows the steward's status page,
// read-only: what needs the owner, and one row per lead.
func TestStatusRouteParsesTheStewardsPage(t *testing.T) {
	withStatusPage(t, statusPage)
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, body := getWith(t, ts.URL+"/api/status", tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	var got struct {
		Configured bool     `json:"configured"`
		Roll       string   `json:"roll"`
		Needs      []string `json:"needs"`
		Leads      []struct {
			Lead, Venture, Doing, Finished, Waits string
		} `json:"leads"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Configured || got.Roll != "12 November, 01:00" {
		t.Errorf("configured %v, roll %q", got.Configured, got.Roll)
	}
	if len(got.Needs) != 2 || got.Needs[0] != "Acme's first sale: book the lawyer's hour." {
		t.Errorf("needs %q", got.Needs)
	}
	if len(got.Leads) != 2 {
		t.Fatalf("leads %+v", got.Leads)
	}
	a, b := got.Leads[0], got.Leads[1]
	if a.Lead != "Ann" || a.Venture != "Acme" || a.Finished != "Acme 1.2 out" || a.Waits != "Nobody" {
		t.Errorf("first row %+v", a)
	}
	if b.Lead != "Bo" || b.Venture != "Zeta tools" || b.Doing != "Idle: branch-x is ready" || b.Waits != "Board: rule on two rows" {
		t.Errorf("second row %+v", b)
	}
}

// With no status_page, or a page that is missing, the route says so and
// shows nothing; it never fails the floor.
func TestStatusRouteWithNoPage(t *testing.T) {
	withStatusPage(t, "")
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, body := getWith(t, ts.URL+"/api/status", tok)
	if resp.StatusCode != 200 || !strings.Contains(body, `"configured":true`) || !strings.Contains(body, `"missing":true`) {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	resp, body = getWith(t, ts.URL+"/api/status", tok)
	if resp.StatusCode != 200 || !strings.Contains(body, `"configured":false`) {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
}

// The route asks for the token like every other.
func TestStatusRouteNeedsTheToken(t *testing.T) {
	withStatusPage(t, statusPage)
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})
	resp, _ := getWith(t, ts.URL+"/api/status", "wrong")
	if resp.StatusCode == 200 {
		t.Fatal("the status route answered without the token")
	}
}
