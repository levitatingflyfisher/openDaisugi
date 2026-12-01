package sprig

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func probeFrom(bins map[string]bool, env map[string]string) RouteProbe {
	return RouteProbe{
		LookPath: func(file string) (string, error) {
			if bins[file] {
				return "/mock/bin/" + file, nil
			}
			return "", errors.New("not found")
		},
		Getenv: func(key string) string {
			return env[key]
		},
	}
}

func TestResolveRouteAllFourExplicitAndAutoPriority(t *testing.T) {
	cases := []struct {
		name        string
		route       string
		bins        map[string]bool
		env         map[string]string
		wantBackend string
		wantWire    string
		wantBase    string
	}{
		{
			name:        "explicit agy",
			route:       "agy",
			wantBackend: "agy",
			wantWire:    "agy",
		},
		{
			name:        "explicit claude",
			route:       "claude",
			wantBackend: "claude",
			wantWire:    "claude-code",
		},
		{
			name:        "explicit opencode",
			route:       "opencode",
			wantBackend: "opencode",
			wantWire:    "opencode",
		},
		{
			name:        "explicit local default url",
			route:       "local",
			wantBackend: "local",
			wantWire:    "openai",
			wantBase:    DefaultLocalBaseURL,
		},
		{
			name:        "auto prefers agy first",
			route:       "auto",
			bins:        map[string]bool{"agy": true, "claude": true, "opencode": true},
			env:         map[string]string{"SPRIG_LOCAL_BASE_URL": "http://127.0.0.1:8080/v1"},
			wantBackend: "agy",
			wantWire:    "agy",
		},
		{
			name:        "auto falls back to claude when agy missing",
			route:       "auto",
			bins:        map[string]bool{"claude": true, "opencode": true},
			wantBackend: "claude",
			wantWire:    "claude-code",
		},
		{
			name:        "auto falls back to opencode when agy and claude missing",
			route:       "auto",
			bins:        map[string]bool{"opencode": true},
			wantBackend: "opencode",
			wantWire:    "opencode",
		},
		{
			name:        "auto falls back to local when cli binaries missing",
			route:       "auto",
			env:         map[string]string{"SPRIG_LOCAL_BASE_URL": "http://127.0.0.1:9999/v1"},
			wantBackend: "local",
			wantWire:    "openai",
			wantBase:    "http://127.0.0.1:9999/v1",
		},
		{
			name:        "auto respects SPRIG_ROUTE_ORDER",
			route:       "auto",
			bins:        map[string]bool{"agy": true, "opencode": true},
			env:         map[string]string{"SPRIG_ROUTE_ORDER": "opencode,agy"},
			wantBackend: "opencode",
			wantWire:    "opencode",
		},
	}

	allowAgy(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveRoute(tc.route, "", "", probeFrom(tc.bins, tc.env))
			if err != nil {
				t.Fatalf("ResolveRoute(%q) error = %v", tc.route, err)
			}
			if got.Backend != tc.wantBackend || got.Wire != tc.wantWire || got.BaseURL != tc.wantBase {
				t.Fatalf("got %+v, want backend=%q wire=%q base=%q", got, tc.wantBackend, tc.wantWire, tc.wantBase)
			}
		})
	}

	if _, err := ResolveRoute("auto", "", "", probeFrom(nil, nil)); err == nil {
		t.Fatal("expected error when no backend is available for --route auto")
	}
	if _, err := ResolveRoute("bogus", "", "", probeFrom(nil, nil)); err == nil {
		t.Fatal("expected error for unknown --route")
	}
}

func TestCLIRouteMocksAllFourBackendsEndToEnd(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	fakeDir := t.TempDir()

	// 1. Mock agy CLI
	writeFakeAgy(t, fakeDir, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    res = {"conversation_id": "c-r", "status": "SUCCESS", "response": "answer-from-agy"}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)

	// 2. Mock claude CLI
	claudeBin := filepath.Join(fakeDir, "claude")
	claudeSrc := "#!/usr/bin/env python3\nimport json, sys\n_ = sys.stdin.read()\nprint(json.dumps({'type':'result','result':'answer-from-claude','usage':{'input_tokens':5,'output_tokens':3}}))\n"
	if err := os.WriteFile(claudeBin, []byte(claudeSrc), 0o755); err != nil {
		t.Fatal(err)
	}

	// 3. Mock opencode CLI
	writeFakeOpenCode(t, fakeDir, `
_ = sys.stdin.read()
print(json.dumps({"type": "text", "part": {"text": "answer-from-opencode"}}))
print(json.dumps({"type": "step_finish", "part": {"tokens": {"input": 7, "output": 4}}}))
`)

	// 4. Mock local OpenAI-compatible HTTP server (zero external network)
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": "answer-from-local"},
			}},
			"usage": map[string]any{"prompt_tokens": 9, "completion_tokens": 5},
		})
	}))
	defer localSrv.Close()

	t.Setenv("PATH", fakeDir+":"+os.Getenv("PATH"))
	t.Setenv("SPRIG_LOCAL_BASE_URL", localSrv.URL+"/v1")
	t.Setenv("SPRIG_LOCAL_MODEL", "mock-local-q4")

	routes := []struct {
		route string
		want  string
	}{
		{"agy", "answer-from-agy"},
		{"claude", "answer-from-claude"},
		{"opencode", "answer-from-opencode"},
		{"local", "answer-from-local"},
	}

	for _, tc := range routes {
		t.Run("route-"+tc.route, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := (&CLI{Version: "t", NewModel: DefaultNewModel}).Run([]string{
				"--warden=false",
				"--route", tc.route,
				"say hello",
			}, strings.NewReader(""), &out, &errb)
			if code != 0 {
				t.Fatalf("--route %s exit %d, stderr=%s", tc.route, code, errb.String())
			}
			if got := strings.TrimSpace(out.String()); got != tc.want {
				t.Fatalf("--route %s stdout = %q, want %q", tc.route, got, tc.want)
			}
		})
	}

	// --route auto uses injected RouteProbe to select opencode when agy/claude are absent.
	probe := probeFrom(map[string]bool{"opencode": true}, nil)
	var out, errb bytes.Buffer
	code := (&CLI{Version: "t", NewModel: DefaultNewModel, RouteProbe: &probe}).Run([]string{
		"--warden=false",
		"--route", "auto",
		"say hello",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 || strings.TrimSpace(out.String()) != "answer-from-opencode" {
		t.Fatalf("--route auto got code=%d out=%q err=%q", code, out.String(), errb.String())
	}

	// Combining --route and --wire fails with exit 2.
	out.Reset()
	errb.Reset()
	code = (&CLI{Version: "t", NewModel: DefaultNewModel}).Run([]string{
		"--warden=false",
		"--route", "agy",
		"--wire", "claude-code",
		"say hello",
	}, strings.NewReader(""), &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "cannot be combined") {
		t.Fatalf("expected exit 2 on --route + --wire, got code=%d stderr=%q", code, errb.String())
	}
}
