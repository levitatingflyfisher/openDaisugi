package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// localData is a data home whose config.yaml records url as this machine's
// model server (llm_base_url, llm_host_kind openai), as `daisugi tiers
// setup` does, and names one agent profile "p" on it.
func localData(t *testing.T, url, profile string, recorded bool) string {
	t.Helper()
	data := t.TempDir()
	cfg := "agent_profiles:\n  p: " + profile + "\n"
	if recorded {
		cfg += "llm_base_url: '" + url + "/v1'\nllm_host_kind: openai\n"
	}
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := pandoRun(t, data, strings.Repeat("word ", 300), nil, "pando", "append", "-"); code != 0 {
		t.Fatal(errs)
	}
	return data
}

// The owner's ruling: a local model is free, so Pando's summary call to a
// local profile names no max_tokens and thinking is never cut off. A paid
// profile (here: an Ollama cloud model, which runs on ollama.com though the
// server is on loopback) keeps its cap.
func TestPandoLocalProfileSendsNoMaxTokensAndAPaidOneKeepsItsCap(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"a short summary line"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		recorded bool
		model    string
		has      bool
	}{{true, "openai/m", false}, {true, "openai/m-cloud", true}} {
		profile := "{wire: openai, base_url: '" + srv.URL + "/v1', model: " + tc.model + "}"
		data := localData(t, srv.URL, profile, tc.recorded)
		mu.Lock()
		bodies = nil
		mu.Unlock()
		code, out, errs := pandoRun(t, data, "", nil, "pando", "tend", "--profile", "p")
		if code != 0 || !strings.Contains(out, "built: 1, fell back to clipped: 0") {
			t.Fatalf("local %v: %d %q %q", tc.recorded, code, out, errs)
		}
		mu.Lock()
		if len(bodies) != 1 || strings.Contains(bodies[0], `"max_tokens"`) != tc.has {
			t.Fatalf("local %v: want max_tokens %v, got %v", tc.recorded, tc.has, bodies)
		}
		if tc.has && !strings.Contains(bodies[0], `"max_tokens":1024`) {
			t.Fatalf("the paid cap is 1024: %v", bodies)
		}
		mu.Unlock()
	}
}

// A local call is bounded by wall time (timeout_s, else LocalCallTimeout).
// A reply slower than that delays the node; asked again, it is still
// delayed, never clipped.
func TestPandoLocalCallPastTheWallTimeDelaysTheNodeAndNeverClips(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"late"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	data := localData(t, srv.URL, "{wire: openai, base_url: '"+srv.URL+"/v1', model: openai/m, timeout_s: 1}", true)
	for range 2 {
		start := time.Now()
		code, out, errs := pandoRun(t, data, "", nil, "pando", "tend", "--profile", "p")
		if code != 1 || !strings.Contains(out, "built: 0, fell back to clipped: 0") || !strings.Contains(out, "pending: 1") ||
			!strings.Contains(errs, "timed out") {
			t.Fatalf("%d %q %q", code, out, errs)
		}
		if d := time.Since(start); d > 2500*time.Millisecond {
			t.Fatalf("the wall bound is 1 s; the run took %s", d)
		}
	}
	code, out, _ := pandoRun(t, data, "", nil, "pando", "view")
	if code != 0 || strings.Contains(out, "[clipped]") {
		t.Fatalf("a timed-out node is never clipped: %q", out)
	}
}

// The trial through the real summarizer: the server's finish_reason reaches
// the report, and the preflight stops on an empty reply and on a length
// stop. --show-profile prints the setup with no key.
func TestPandoTrialReadsTheServersFinishReason(t *testing.T) {
	for _, tc := range []struct {
		body, stop string
		code       int
	}{
		{`{"choices":[{"message":{"content":"a short summary line"},"finish_reason":"stop"}]}`, `"stop": "stop"`, 0},
		{`{"choices":[{"message":{"content":""},"finish_reason":"stop"}]}`, `"stop": "empty"`, 1},
		{`{"choices":[{"message":{"content":"","reasoning_content":"r"},"finish_reason":"length"}]}`, `"stop": "length"`, 1},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, tc.body)
		}))
		data := localData(t, srv.URL, "{wire: openai, base_url: '"+srv.URL+"/v1', model: openai/m}", true)
		before := treeBytes(t, filepath.Join(data, "pando"))
		rep := filepath.Join(t.TempDir(), "r.json")
		code, out, errs := pandoRun(t, data, "", nil, "pando", "tend", "--profile", "p", "--trial", "1", "--report", rep)
		srv.Close()
		b, _ := os.ReadFile(rep)
		if code != tc.code || !strings.Contains(string(b), tc.stop) || !strings.Contains(out, "local, max_tokens none sent") {
			t.Fatalf("%s: %d %q %q %s", tc.stop, code, out, errs, b)
		}
		if after := treeBytes(t, filepath.Join(data, "pando")); after != before || before == "" {
			t.Fatal("the trial wrote the store")
		}
		code, out, _ = pandoRun(t, data, "", nil, "pando", "status")
		if code != 0 || !strings.Contains(out, "1") {
			t.Fatalf("status: %q", out)
		}
	}
}

func TestPandoShowProfileHasNoKey(t *testing.T) {
	data := localData(t, "http://127.0.0.1:9", "{wire: openai, base_url: 'http://127.0.0.1:9/v1', model: openai/m, key_env: SUMKEY, thinking: off}", true)
	code, out, errs := pandoRun(t, data, "", []string{"SUMKEY=sk-very-secret-key-123456"}, "pando", "tend", "--profile", "p", "--show-profile")
	want := "profile p: wire openai, base URL http://127.0.0.1:9/v1, model openai/m, local, max_tokens none sent, thinking off, wall time 5m0s\n"
	if code != 0 || out != want || strings.Contains(out+errs, "sk-very") || strings.Contains(out+errs, "SUMKEY") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
}

// treeBytes is every file under dir, its path and bytes, in one string.
func treeBytes(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		b.WriteString(p + "\x00" + string(data) + "\x00")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// agent-profiles list shows the summary settings as the table names them,
// as the oracle's list_rows does, and never the key (tests/test_agent_profiles_list.py).
func TestAgentProfilesListShowsTheSummarySettings(t *testing.T) {
	data := t.TempDir()
	cfg := "agent_profiles:\n  g: {wire: openai, base_url: 'http://h:1/v1', model: openai/m, key_env: GKEY, max_tokens: 4096, thinking: 'off', timeout_s: 300}\n  p: {wire: openai}\n"
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := pandoRun(t, data, "", []string{"GKEY=sk-very-secret-key-123456"}, "agent-profiles", "list", "--json")
	want := `[{"base_url":"http://h:1/v1","key_set":true,"max_tokens":4096,"model":"openai/m","name":"g","pando_store":null,"thinking":"off","timeout_s":300,"wire":"openai"},` +
		`{"base_url":null,"key_set":true,"max_tokens":null,"model":null,"name":"p","pando_store":null,"thinking":null,"timeout_s":null,"wire":"openai"}]`
	if code != 0 || strings.TrimSpace(out) != want || strings.Contains(out+errs, "sk-very") {
		t.Fatalf("%d\ngot  %s\nwant %s\n%q", code, out, want, errs)
	}
	code, out, _ = pandoRun(t, data, "", nil, "agent-profiles", "list")
	if code != 0 || out != "g\topenai\thttp://h:1/v1\topenai/m\tkey not set\tmax_tokens 4096\tthinking off\ttimeout_s 300\tpando_store -\n"+
		"p\topenai\t-\t-\tkey set\tmax_tokens -\tthinking -\ttimeout_s -\tpando_store -\n" {
		t.Fatalf("%q", out)
	}
}
