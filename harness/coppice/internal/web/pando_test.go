package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakePando writes a daisugi that answers the pando read verbs with canned
// JSON and records its argv, one call per line.
func fakePando(t *testing.T, script string) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "argv.log")
	body := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1 $2\" in\n" + script + "\n*) echo 'not faked' >&2; exit 2 ;;\nesac\n"
	bin := filepath.Join(dir, "daisugi")
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_DAISUGI_BIN", bin)
	t.Setenv("COPPICE_DAISUGI_DATA_DIR", "")
	return log
}

const pandoFake = `"pando stores") echo '["home","scratch","work"]' ;;
"pando status") echo '{"store":"work","messages":12,"pending":1,"not_in_view":3}' ;;
"pando view") echo '[{"id":"0+8","text":"we chose sqlite"},{"id":"8+4","text":"the site went public"}]' ;;
"pando branches") echo '[{"path":"fir","state":"open","messages":7,"newest":"pando view on the floor"},{"path":"fir/laptop","state":"open","messages":2561,"newest":"old chats"}]' ;;
"pando routes") echo '[{"id":"dir:/w/openDaisugi-worktrees/lead-a","branch":"fir"},{"id":"claude:abc","branch":"fir"}]' ;;
"pando log") printf '%s\n' '{"i":10,"kind":"user","date":"TODAY","text":"first today"}' '{"i":11,"kind":"assistant","date":"TODAY","text":"second today"}' ;;
"pando zoom") case "$3 $4" in
  "0 8") printf '0+4|the first half\n4+4|the second half\n' ;;
  "4 1") echo '{"text":"the fourth message, word for word"}' ;;
  *) echo 'pando: node bad' >&2; exit 1 ;;
  esac ;;`

func TestPandoRouteGivesTheViewBranchesStatusAndToday(t *testing.T) {
	day := time.Now().UTC().Format("2006-01-02")
	log := fakePando(t, strings.ReplaceAll(pandoFake, "TODAY", day))
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, body := getWith(t, ts.URL+"/api/pando", tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	var got struct {
		Store    string           `json:"store"`
		Stores   []string         `json:"stores"`
		View     []map[string]any `json:"view"`
		Branches []map[string]any `json:"branches"`
		Status   map[string]any   `json:"status"`
		Today    struct {
			Day      string           `json:"day"`
			Messages []map[string]any `json:"messages"`
		} `json:"today"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if got.Store != "work" || len(got.View) != 2 || got.View[0]["id"] != "0+8" || len(got.Branches) != 2 {
		t.Errorf("reply %s", body)
	}
	if got.Branches[0]["venture"] != "openDaisugi" || got.Branches[1]["venture"] != "openDaisugi" {
		t.Errorf("the branches carry no venture: %v", got.Branches)
	}
	if got.Today.Day != day || len(got.Today.Messages) != 2 || got.Status["messages"] != float64(12) {
		t.Errorf("today or status wrong: %s", body)
	}
	for _, s := range got.Stores {
		if s == "home" {
			t.Errorf("the home store is offered: %v", got.Stores)
		}
	}
	argv := strings.Join(calls(t, log), "\n")
	for _, want := range []string{"pando view --json --store work", "pando branches --json --store work", "pando log --day " + day + " --json --store work"} {
		if !strings.Contains(argv, want) {
			t.Errorf("no call %q in\n%s", want, argv)
		}
	}
	for _, verb := range []string{"append", "tend", "import", "close", "follow", "migrate"} {
		if strings.Contains(argv, "pando "+verb) {
			t.Errorf("the route ran a writing verb %q:\n%s", verb, argv)
		}
	}
}

func TestPandoRouteNeverShowsTheHomeStore(t *testing.T) {
	log := fakePando(t, pandoFake)
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})
	for _, u := range []string{"/api/pando?store=home", "/api/pando/zoom?store=home&id=0&n=1", "/api/pando?store=HOME"} {
		resp, body := getWith(t, ts.URL+u, tok)
		if resp.StatusCode != 403 && resp.StatusCode != 400 {
			t.Errorf("%s answered %d: %s", u, resp.StatusCode, body)
		}
	}
	if argv := calls(t, log); strings.Contains(strings.Join(argv, "\n"), "home") {
		t.Errorf("daisugi was asked about the home store: %q", argv)
	}
}

func TestPandoRouteChecksItsInput(t *testing.T) {
	fakePando(t, pandoFake)
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})
	for _, u := range []string{
		"/api/pando?store=-x", "/api/pando?store=a%20b", "/api/pando?branch=../x",
		"/api/pando?branch=-x", "/api/pando/zoom?id=-1&n=1", "/api/pando/zoom?id=0&n=3",
		"/api/pando/zoom?id=a&n=1", "/api/pando/zoom?id=0&n=1&branch=a//b",
	} {
		if resp, body := getWith(t, ts.URL+u, tok); resp.StatusCode != 400 {
			t.Errorf("%s answered %d, want 400: %s", u, resp.StatusCode, body)
		}
	}
}

func TestPandoZoomOpensANodeToItsHalvesAndAMessageWordForWord(t *testing.T) {
	log := fakePando(t, pandoFake)
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, body := getWith(t, ts.URL+"/api/pando/zoom?id=0&n=8&branch=fir/laptop", tok)
	if resp.StatusCode != 200 || !strings.Contains(body, `"children":[{"id":"0+4","text":"the first half"},{"id":"4+4","text":"the second half"}]`) {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	resp, body = getWith(t, ts.URL+"/api/pando/zoom?id=4&n=1", tok)
	if resp.StatusCode != 200 || !strings.Contains(body, `"text":"the fourth message, word for word"`) {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	argv := calls(t, log)
	if len(argv) != 2 || argv[0] != "pando zoom 0 8 --store work --branch fir/laptop" || argv[1] != "pando zoom 4 1 --json --store work" {
		t.Errorf("argv = %q", argv)
	}
	if resp, body := getWith(t, ts.URL+"/api/pando/zoom?id=16&n=16", tok); resp.StatusCode != 404 || !strings.Contains(body, "node bad") {
		t.Errorf("a bad node answered %d: %s", resp.StatusCode, body)
	}
}

func TestProjectOfNamesTheProjectOfAClone(t *testing.T) {
	for dir, want := range map[string]string{
		"/w/openDaisugi-worktrees/lead-a": "openDaisugi",
		"/w/Trefoil":                      "Trefoil",
		"/w/Trefoil/":                     "Trefoil",
		"/w/-worktrees/x":                 "x",
		"rel":                             "",
	} {
		if got := projectOf(dir); got != want {
			t.Errorf("projectOf(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestPandoRouteNeedsTheToken(t *testing.T) {
	fakePando(t, pandoFake)
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})
	for _, u := range []string{"/api/pando", "/api/pando/zoom?id=0&n=1"} {
		if resp, _ := getWith(t, ts.URL+u, "wrong"); resp.StatusCode != 401 {
			t.Errorf("%s answered %d without the token", u, resp.StatusCode)
		}
	}
}
