package sprig

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCoworkerCleanroomSprigProfilesHTTPAndCLI(t *testing.T) {
	t.Run("openai_http_profile_with_warden_and_private_pando", func(t *testing.T) {
		root := t.TempDir()
		home := filepath.Join(root, "home")
		xdgData := filepath.Join(root, "xdg-data")
		xdgConfig := filepath.Join(root, "xdg-config")
		work := filepath.Join(root, "work")
		for _, d := range []string{home, xdgData, xdgConfig, work} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		notePath := filepath.Join(work, "note.txt")
		if err := os.WriteFile(notePath, []byte("coworker-ready\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Mock warden script: records every tool check and exits 0 (allow).
		wardenLog := filepath.Join(root, "warden.log")
		wardenScript := filepath.Join(root, "fake-warden.sh")
		if err := os.WriteFile(wardenScript, []byte("#!/bin/sh\ncat >> '"+wardenLog+"'\necho '' >> '"+wardenLog+"'\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		var turns atomic.Int32
		var gotAuth string
		var gotModel string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotModel = req.Model
			n := turns.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				resp := map[string]any{
					"model": req.Model,
					"choices": []map[string]any{{
						"message": map[string]any{
							"content": "",
							"tool_calls": []map[string]any{{
								"id":   "call_1",
								"type": "function",
								"function": map[string]any{
									"name":      "read",
									"arguments": `{"path":` + jsonString(notePath) + `}`,
								},
							}},
						},
					}},
					"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 5},
				}
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			resp := map[string]any{
				"model": req.Model,
				"choices": []map[string]any{{
					"message": map[string]any{"content": "verified coworker-ready"},
				}},
				"usage": map[string]any{"prompt_tokens": 30, "completion_tokens": 4},
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		dataDir := filepath.Join(xdgData, "opendaisugi")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfgYAML := "default_profile: alice\n" +
			"agent_profiles:\n" +
			"  alice:\n" +
			"    wire: openai\n" +
			"    base_url: " + srv.URL + "/v1\n" +
			"    model: mock-coder\n" +
			"    key_env: COWORKER_API_KEY\n" +
			"    pando_store: alice\n"
		if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", xdgData)
		t.Setenv("XDG_CONFIG_HOME", xdgConfig)
		t.Setenv("COWORKER_API_KEY", "sk-cleanroom-secret")

		var stdout, stderr bytes.Buffer
		cli := &CLI{Version: "test", NewModel: DefaultNewModel}
		code := cli.Run([]string{
			"--profile", "alice",
			"--warden-cmd", wardenScript,
			"read the note",
		}, strings.NewReader(""), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("sprig exited %d\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "verified coworker-ready" {
			t.Fatalf("stdout = %q", stdout.String())
		}
		if gotAuth != "Bearer sk-cleanroom-secret" || gotModel != "mock-coder" {
			t.Fatalf("auth=%q model=%q", gotAuth, gotModel)
		}
		wlog, err := os.ReadFile(wardenLog)
		if err != nil || !strings.Contains(string(wlog), "note.txt") {
			t.Fatalf("warden did not inspect read tool call: %v %s", err, wlog)
		}
		// Private Pando store received the logged run.
		pandoDir := filepath.Join(dataDir, "pando", "alice")
		if ents, err := os.ReadDir(pandoDir); err != nil || len(ents) == 0 {
			t.Fatalf("private pando store %s empty or missing: %v %v", pandoDir, err, ents)
		}
	})

	t.Run("agy_cli_profile_zero_network_zero_claude", func(t *testing.T) {
		root := t.TempDir()
		home := filepath.Join(root, "home")
		xdgData := filepath.Join(root, "xdg-data")
		xdgConfig := filepath.Join(root, "xdg-config")
		fakeBin := filepath.Join(root, "bin")
		for _, d := range []string{home, xdgData, xdgConfig, fakeBin} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}

		writeFakeAgy(t, fakeBin, `
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    sys.stdout.write(json.dumps({"event": "init", "conversation_id": "conv-1", "init": {"permission_mode": "request-review"}}) + "\n")
    sys.stdout.write(json.dumps({
        "event": "result",
        "result": {
            "conversation_id": "conv-1",
            "status": "SUCCESS",
            "response": "agy cleanroom ok",
            "usage": {"input_tokens": 10, "output_tokens": 3, "total_tokens": 13},
        },
    }) + "\n")
    sys.stdout.flush()
    break
`)

		dataDir := filepath.Join(xdgData, "opendaisugi")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfgYAML := "default_profile: bob-agy\n" +
			"agent_profiles:\n" +
			"  bob-agy:\n" +
			"    wire: agy\n" +
			"    pando_store: bob\n"
		if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", xdgData)
		t.Setenv("XDG_CONFIG_HOME", xdgConfig)
		t.Setenv("PATH", fakeBin+":/usr/bin:/bin")

		var stdout, stderr bytes.Buffer
		cli := &CLI{Version: "test", NewModel: DefaultNewModel}
		code := cli.Run([]string{
			"--profile", "bob-agy",
			"--warden=false",
			"say hello",
		}, strings.NewReader(""), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("sprig --profile bob-agy exited %d\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "agy cleanroom ok" {
			t.Fatalf("stdout = %q", stdout.String())
		}
		pandoDir := filepath.Join(dataDir, "pando", "bob")
		if ents, err := os.ReadDir(pandoDir); err != nil || len(ents) == 0 {
			t.Fatalf("private pando store %s empty or missing: %v %v", pandoDir, err, ents)
		}
	})
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
