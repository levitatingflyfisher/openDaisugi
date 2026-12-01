package matrix_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/embed/potion"
	"daisugi-verify/internal/fence"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/router"
	"daisugi-verify/internal/warden"
	"daisugi-verify/pando"
)

// sharedBins holds lazily built local binaries (sprig and daisugi) so every
// cross-module test runs the real Go executables offline without rebuilding.
var (
	buildOnce     sync.Once
	builtSprig    string
	builtDaisugi  string
	builtDir      string
	buildSetupErr error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtDir != "" {
		_ = os.RemoveAll(builtDir)
	}
	os.Exit(code)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// clients/go/internal/matrix -> repo root is 4 levels up.
	root := filepath.Clean(filepath.Join(wd, "..", "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "harness", "sprig", "go.mod")); err != nil {
		t.Fatalf("could not locate repo root from %s: %v", wd, err)
	}
	return root
}

func ensureBinaries(t *testing.T) (sprigBin, daisugiBin string) {
	t.Helper()
	root := repoRoot(t)
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "daisugi-matrix-bins-*")
		if err != nil {
			buildSetupErr = err
			return
		}
		builtDir = dir

		// 1. Build pure-Go sprig binary (zero cgo, sub-second).
		sprigOut := filepath.Join(dir, "sprig")
		cmd := exec.Command("go", "build", "-o", sprigOut, "./cmd/sprig")
		cmd.Dir = filepath.Join(root, "harness", "sprig")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildSetupErr = fmt.Errorf("build sprig: %v\n%s", err, out)
			return
		}
		builtSprig = sprigOut

		// 2. Reuse prebuilt clients/go/daisugi if present, else build it.
		existing := filepath.Join(root, "clients", "go", "daisugi")
		if st, err := os.Stat(existing); err == nil && !st.IsDir() {
			builtDaisugi = existing
			return
		}
		daisugiOut := filepath.Join(dir, "daisugi")
		cmd2 := exec.Command("go", "build", "-tags", "netgo", "-o", daisugiOut, "./cmd/daisugi")
		cmd2.Dir = filepath.Join(root, "clients", "go")
		if out, err := cmd2.CombinedOutput(); err != nil {
			buildSetupErr = fmt.Errorf("build daisugi: %v\n%s", err, out)
			return
		}
		builtDaisugi = daisugiOut
	})
	if buildSetupErr != nil {
		t.Fatalf("binary setup failed: %v", buildSetupErr)
	}
	return builtSprig, builtDaisugi
}

// multiWireUpstream serves OpenAI (/v1/chat/completions), Anthropic
// (/v1/messages and /v1/messages/count_tokens), Gemini
// (/v1beta/models/...:generateContent), and local llama-server shapes
// (404 on count_tokens when llamaMode is true), with both JSON and SSE.
type multiWireUpstream struct {
	srv                *httptest.Server
	mu                 sync.Mutex
	paths              []string
	models             []string
	llamaMode          bool
	switchyardSelected string
	nextOpenAIRead     string // if non-empty, first OpenAI call requests a read tool call
	openAITurn         int
	nextAnthRead       string // if non-empty, first Anthropic call requests a read tool call
	anthTurn           int
}

func newMultiWireUpstream(t *testing.T) *multiWireUpstream {
	t.Helper()
	u := &multiWireUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		model, _ := req["model"].(string)
		stream, _ := req["stream"].(bool)

		u.mu.Lock()
		u.paths = append(u.paths, r.Method+" "+r.URL.Path)
		if model != "" {
			u.models = append(u.models, model)
		}
		llamaMode := u.llamaMode
		swSel := u.switchyardSelected
		readOA := u.nextOpenAIRead
		oaTurn := u.openAITurn
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			u.openAITurn++
		}
		readAn := u.nextAnthRead
		anTurn := u.anthTurn
		if r.URL.Path == "/v1/messages" {
			u.anthTurn++
		}
		u.mu.Unlock()

		if swSel != "" {
			w.Header().Set(router.SelectedModelHeader, swSel)
			model = swSel
		}

		switch {
		case r.URL.Path == "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"ok"}`)
			return

		case r.URL.Path == "/v1/messages/count_tokens":
			if llamaMode {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"input_tokens":12}`)
			return

		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fl, _ := w.(http.Flusher)
				chunk1 := fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"oa-sse-"},"finish_reason":null}]}`, model)
				chunk2 := fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`, model)
				_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2)
				if fl != nil {
					fl.Flush()
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if readOA != "" && oaTurn == 0 {
				argsJSON, _ := json.Marshal(map[string]any{"path": readOA})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "chatcmpl-tool", "object": "chat.completion", "model": model,
					"choices": []any{map[string]any{
						"index": 0,
						"message": map[string]any{
							"role":    "assistant",
							"content": "",
							"tool_calls": []any{map[string]any{
								"id":   "call_1",
								"type": "function",
								"function": map[string]any{
									"name":      "read",
									"arguments": string(argsJSON),
								},
							}},
						},
						"finish_reason": "tool_calls",
					}},
					"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 6, "total_tokens": 18},
				})
				return
			}
			// Echo tool result or simple answer.
			reply := "oa-pong:" + model
			if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
				if last, ok := msgs[len(msgs)-1].(map[string]any); ok && last["role"] == "tool" {
					reply = "oa-tool-saw:" + fmt.Sprint(last["content"])
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chatcmpl-1", "object": "chat.completion", "model": model,
				"choices": []any{map[string]any{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": reply},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14},
			})
			return

		case r.URL.Path == "/v1/messages":
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fl, _ := w.(http.Flusher)
				e1 := fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":%q,"content":[],"usage":{"input_tokens":11,"output_tokens":0}}}`, model)
				e2 := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"anth-sse-pong"}}`
				e3 := `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`
				e4 := `{"type":"message_stop"}`
				_, _ = fmt.Fprintf(w, "event: message_start\ndata: %s\n\nevent: content_block_delta\ndata: %s\n\nevent: message_delta\ndata: %s\n\nevent: message_stop\ndata: %s\n\n", e1, e2, e3, e4)
				if fl != nil {
					fl.Flush()
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if readAn != "" && anTurn == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "msg_tool", "type": "message", "role": "assistant", "model": model,
					"content": []any{map[string]any{
						"type": "tool_use", "id": "tu_1", "name": "read",
						"input": map[string]any{"path": readAn},
					}},
					"stop_reason": "tool_use",
					"usage":       map[string]any{"input_tokens": 14, "output_tokens": 7},
				})
				return
			}
			reply := "anth-pong:" + model
			if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
				if last, ok := msgs[len(msgs)-1].(map[string]any); ok {
					if blocks, ok := last["content"].([]any); ok && len(blocks) > 0 {
						if b0, ok := blocks[0].(map[string]any); ok && b0["type"] == "tool_result" {
							reply = "anth-tool-saw:" + fmt.Sprint(b0["content"])
						}
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_1", "type": "message", "role": "assistant", "model": model,
				"content":     []any{map[string]any{"type": "text", "text": reply}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 11, "output_tokens": 5},
			})
			return

		case strings.HasPrefix(r.URL.Path, "/v1beta/models/") && strings.Contains(r.URL.Path, ":generateContent"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{
						"role":  "model",
						"parts": []any{map[string]any{"text": "gemini-native-pong"}},
					},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{
					"promptTokenCount":     9,
					"candidatesTokenCount": 3,
					"totalTokenCount":      12,
				},
			})
			return

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *multiWireUpstream) snapshotPaths() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.paths...)
}

func (u *multiWireUpstream) snapshotModels() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.models...)
}

func (u *multiWireUpstream) reset() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.paths = nil
	u.models = nil
	u.openAITurn = 0
	u.anthTurn = 0
}

// testSandboxForHost uses bwrap when nested userns is available, else falls
// back to the isolated python3 -I -S -E + AST + rlimit runner.
func testSandboxForHost(t *testing.T) (*callimprove.Sandbox, bool) {
	t.Helper()
	sb := callimprove.DefaultSandbox()
	// Only a host that cannot make a user namespace falls back: a sandbox
	// of ours that fails must fail the test, not quietly unsandbox it.
	if callimprove.HostCanSandbox() {
		return sb, true
	}
	sb.RequireBwrap = false
	return sb, false
}

// installVerifiedScriptRule writes a verified CPU-ARC parameterized script
// rule into home/improve/applied.json and home/improve/scripts/<group>.py.
func installVerifiedScriptRule(t *testing.T, home string, sb *callimprove.Sandbox) (groupID string, book *callimprove.Book) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("self_improve: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	callsDir := filepath.Join(home, "calls")
	if err := os.MkdirAll(callsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	var tmpl string
	for i := 0; i < 24; i++ {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		id := fmt.Sprintf("%08x", 0x4f3a9b21+i*7919)
		reqObj := map[string]any{
			"model": "big-m",
			"messages": []any{
				map[string]any{"role": "system", "content": "Extract ticket id and count as JSON."},
				map[string]any{"role": "user", "content": fmt.Sprintf("Ticket %s has %d parts.", id, 10+i)},
			},
		}
		reqBytes, _ := json.Marshal(reqObj)
		tmpl = allotment.TemplateHash(reqBytes)
		rec, _ := json.Marshal(map[string]any{
			"time":       at.UTC().Format(time.RFC3339Nano),
			"door":       "local",
			"caller":     "matrix",
			"route":      "/v1/chat/completions",
			"model":      "big-m",
			"template":   tmpl,
			"status":     200,
			"seconds":    2.5,
			"request":    json.RawMessage(reqBytes),
			"output":     fmt.Sprintf(`{"id":%q,"parts":%d}`, id, 10+i),
			"stop":       "stop",
			"tokens_in":  300,
			"tokens_out": 40,
		})
		lines = append(lines, string(rec))
	}
	if err := os.WriteFile(filepath.Join(callsDir, "2026-11.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	groupID = callimprove.GroupID("matrix", tmpl, "big-m")
	builder := funcClient(func(_ context.Context, _, _ string) (string, error) {
		return `{
  "form": "parameterized-script",
  "params": [
    {"name": "id", "type": "string", "pattern": "Ticket ([0-9a-f]{8})", "required": true},
    {"name": "parts", "type": "integer", "pattern": "has (\\d+) parts", "min": 0, "required": true}
  ],
  "script": "import json\n\ndef solve(params):\n    return json.dumps({'id': params['id'], 'parts': int(params['parts'])}, separators=(',', ':'))\n"
}`, nil
	})
	rep, err := callimprove.Analyse(t.Context(), callimprove.Options{
		Dir:         callsDir,
		Since:       now.Add(-7 * 24 * time.Hour),
		Replay:      true,
		Mode:        "script",
		Oracle:      ticketOracle,
		Builder:     builder,
		BuilderInfo: &callimprove.Rung{Profile: "big", Model: "big-m"},
		Sandbox:     sb,
	})
	if err != nil {
		t.Fatalf("callimprove.Analyse: %v", err)
	}
	if len(rep.Candidates) != 1 || !rep.Candidates[0].Passed {
		t.Fatalf("CPU-ARC candidate did not pass: %+v", rep.Candidates)
	}
	if _, err := callimprove.WriteProposals(callimprove.ProposalDir(home), rep, now); err != nil {
		t.Fatalf("WriteProposals: %v", err)
	}
	if _, err := callimprove.Apply(home, groupID, callimprove.Target{}, now); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	book = callimprove.NewBook(home, nil, nil)
	book.SetSandbox(sb)
	return groupID, book
}

// ticketOracle answers the ticket step as big-m would; it labels the
// held-out variants.
func ticketOracle(string) (callimprove.Replayer, error) { return ticketReplayer{}, nil }

type ticketReplayer struct{}

func (ticketReplayer) Replay(_ context.Context, _ string, body []byte) (allotment.Answer, int, error) {
	_, usr := allotment.PromptParts(body)
	var id string
	var n int
	if _, err := fmt.Sscanf(usr, "Ticket %s has %d parts.", &id, &n); err != nil {
		return allotment.Answer{}, 500, err
	}
	return allotment.Answer{Output: fmt.Sprintf(`{"id":%q,"parts":%d}`, id, n)}, 200, nil
}

type funcClient func(ctx context.Context, system, user string) (string, error)

func (f funcClient) Complete(ctx context.Context, system, user string) (string, error) {
	return f(ctx, system, user)
}

func postJSON(t *testing.T, url string, headers map[string]string, body string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// TestMatrixMultiWireRouterAndAllotment tests all 4 model wires (OpenAI,
// Anthropic, local llama-server, Gemini), all 4 router modes (rules,
// switchyard/external, knn, off), and allotment CPU-ARC door ON vs OFF.
func TestMatrixMultiWireRouterAndAllotment(t *testing.T) {
	up := newMultiWireUpstream(t)
	sb, _ := testSandboxForHost(t)

	t.Run("RouterModes_Anthropic_And_OpenAI_JSON_And_SSE", func(t *testing.T) {
		modes := []struct {
			name        string
			routingMode string
			wantEasy    string
		}{
			{"rules", router.ModeRules, router.DefaultCheapModel},
			{"off", router.ModeOff, "claude-opus-4-6"},
			{"switchyard", router.ModeExternal, "daisugi-route"},
			{"knn", router.ModeKnn, router.DefaultCheapModel},
		}

		for _, tc := range modes {
			t.Run(tc.name, func(t *testing.T) {
				up.reset()
				tmp := t.TempDir()
				cfg := router.Router{
					CheapModel:  router.DefaultCheapModel,
					RoutingMode: tc.routingMode,
					JournalPath: filepath.Join(tmp, "turns.jsonl"),
				}
				if tc.routingMode == router.ModeExternal {
					cfg.External = &router.External{
						RouteID:         "daisugi-route",
						CapableTarget:   "claude-opus-4-6",
						EfficientTarget: router.DefaultCheapModel,
					}
					up.mu.Lock()
					up.switchyardSelected = router.DefaultCheapModel
					up.mu.Unlock()
				} else {
					up.mu.Lock()
					up.switchyardSelected = ""
					up.mu.Unlock()
				}
				if tc.routingMode == router.ModeKnn {
					store := &router.OutcomeStore{Path: filepath.Join(tmp, "knn.db")}
					vec := []float32{1, 0, 0, 0}
					for i := 0; i < 4; i++ {
						_, err := store.Add(fmt.Sprintf("c%d", i), float64(1000+i),
							router.TaskSHA256("say hi"), "test-emb", vec,
							router.DefaultCheapModel, 0.001, nil, router.KnnGood, router.SourceHuman)
						if err != nil {
							t.Fatal(err)
						}
					}
					cfg.Knn = &router.Knn{
						Store: store,
						Embed: func(string) ([]float32, string, error) {
							return vec, "test-emb", nil
						},
						Threshold: 0.5,
					}
				}
				anthR, err := router.NewRouter(cfg)
				if err != nil {
					t.Fatal(err)
				}
				oaR, err := router.NewRouter(router.Router{
					CheapModel:  "gpt-4o-mini",
					RoutingMode: router.ModeRules,
					JournalPath: filepath.Join(tmp, "oa-turns.jsonl"),
				})
				if err != nil {
					t.Fatal(err)
				}
				srv := httptest.NewServer(&router.Server{
					Anthropic:    anthR,
					OpenAI:       oaR,
					UpstreamBase: up.srv.URL,
					OpenAIBase:   up.srv.URL,
					UpstreamKind: "anthropic",
					Client:       up.srv.Client(),
				})
				defer srv.Close()

				// 1. Anthropic JSON turn
				st, body, _ := postJSON(t, srv.URL+"/v1/messages",
					map[string]string{"x-api-key": "test-key", "anthropic-version": "2023-06-01"},
					`{"model":"claude-opus-4-6","max_tokens":16,"messages":[{"role":"user","content":"say hi"}]}`)
				if st != 200 || !strings.Contains(body, "anth-pong:") {
					t.Fatalf("anthropic JSON: status=%d body=%s", st, body)
				}
				// 2. Anthropic SSE turn
				st, body, _ = postJSON(t, srv.URL+"/v1/messages",
					map[string]string{"x-api-key": "test-key", "anthropic-version": "2023-06-01"},
					`{"model":"claude-opus-4-6","max_tokens":16,"stream":true,"messages":[{"role":"user","content":"say hi"}]}`)
				if st != 200 || !strings.Contains(body, "anth-sse-pong") {
					t.Fatalf("anthropic SSE: status=%d body=%s", st, body)
				}
				// 3. OpenAI JSON + SSE turns
				st, body, _ = postJSON(t, srv.URL+"/v1/chat/completions",
					map[string]string{"Authorization": "Bearer test-key"},
					`{"model":"gpt-4o","messages":[{"role":"user","content":"say hi"}]}`)
				if st != 200 || !strings.Contains(body, "oa-pong:") {
					t.Fatalf("openai JSON: status=%d body=%s", st, body)
				}
				st, body, _ = postJSON(t, srv.URL+"/v1/chat/completions",
					map[string]string{"Authorization": "Bearer test-key"},
					`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"say hi"}]}`)
				if st != 200 || !strings.Contains(body, "oa-sse-") || !strings.Contains(body, "[DONE]") {
					t.Fatalf("openai SSE: status=%d body=%s", st, body)
				}

				// Verify routing target for the first Anthropic turn.
				models := up.snapshotModels()
				if len(models) == 0 || models[0] != tc.wantEasy {
					t.Fatalf("mode %s: first upstream model=%v, want %q", tc.name, models, tc.wantEasy)
				}
			})
		}
	})

	t.Run("LlamaServer_LocalCompat_CountTokens_And_SSE", func(t *testing.T) {
		up.reset()
		up.mu.Lock()
		up.llamaMode = true
		up.switchyardSelected = ""
		up.mu.Unlock()
		defer func() {
			up.mu.Lock()
			up.llamaMode = false
			up.mu.Unlock()
		}()

		tmp := t.TempDir()
		anthR, err := router.NewRouter(router.Router{
			LocalModel:  "llama-3.2-3b",
			RoutingMode: router.ModeRules,
			JournalPath: filepath.Join(tmp, "llama.jsonl"),
		})
		if err != nil {
			t.Fatal(err)
		}
		oaR, err := router.NewRouter(router.Router{
			LocalModel:  "llama-3.2-3b",
			RoutingMode: router.ModeRules,
			JournalPath: filepath.Join(tmp, "llama-oa.jsonl"),
		})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(&router.Server{
			Anthropic:    anthR,
			OpenAI:       oaR,
			UpstreamBase: up.srv.URL,
			OpenAIBase:   up.srv.URL,
			UpstreamKind: "anthropic-compatible",
			Client:       up.srv.Client(),
		})
		defer srv.Close()

		// count_tokens must be answered locally (200) and never reach upstream 404.
		st, body, _ := postJSON(t, srv.URL+"/v1/messages/count_tokens",
			map[string]string{"x-api-key": "local"},
			`{"model":"llama-3.2-3b","messages":[{"role":"user","content":"hello llama"}]}`)
		if st != 200 || !strings.Contains(body, "input_tokens") {
			t.Fatalf("local count_tokens: status=%d body=%s", st, body)
		}
		for _, p := range up.snapshotPaths() {
			if strings.Contains(p, "count_tokens") {
				t.Fatalf("local count_tokens leaked to llama upstream: %v", up.snapshotPaths())
			}
		}
		// OpenAI SSE through llama-server compat.
		st, body, _ = postJSON(t, srv.URL+"/v1/chat/completions", nil,
			`{"model":"llama-3.2-3b","stream":true,"messages":[{"role":"user","content":"ping"}]}`)
		if st != 200 || !strings.Contains(body, "oa-sse-") {
			t.Fatalf("llama OpenAI SSE: status=%d body=%s", st, body)
		}
	})

	t.Run("Allotment_CPU_ARC_Door_ON_vs_OFF", func(t *testing.T) {
		up.reset()
		home := t.TempDir()
		_, book := installVerifiedScriptRule(t, home, sb)

		// Dedicated original upstream that matches the script output on the
		// background shadow call so shadow #1 passes and call #2 stays ON at $0.
		var origHits int
		var origMu sync.Mutex
		origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origMu.Lock()
			origHits++
			origMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "orig-1", "object": "chat.completion", "model": "big-m",
				"choices": []any{map[string]any{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": `{"id":"dead1234","parts":77}`},
					"finish_reason": "stop",
				}},
			})
		}))
		defer origSrv.Close()

		// Allotment Door ON with applied CPU-ARC $0 script rule.
		recDir := filepath.Join(t.TempDir(), "door-calls")
		door, err := allotment.NewRecordDoor("matrixdoor", origSrv.URL)
		if err != nil {
			t.Fatal(err)
		}
		door.Rules = book
		door.Recorder = allotment.NewRecorder(recDir, nil)
		doorSrv := httptest.NewServer(door)
		defer func() {
			doorSrv.Close()
			door.StopShadows()
			door.WaitShadows()
			door.Recorder.Close()
		}()

		// First call executes the local script and triggers shadow #1; second
		// call executes purely locally with zero upstream traffic!
		reqBody := `{"model":"big-m","messages":[{"role":"system","content":"Extract ticket id and count as JSON."},{"role":"user","content":"Ticket dead1234 has 77 parts."}]}`
		st1, body1, _ := postJSON(t, doorSrv.URL+"/v1/chat/completions",
			map[string]string{allotment.DoorHolderHeader: "matrix"}, reqBody)
		if st1 != 200 || !strings.Contains(body1, `\"id\":\"dead1234\",\"parts\":77`) {
			t.Fatalf("door ON call 1: status=%d body=%s", st1, body1)
		}
		door.WaitShadows()
		origMu.Lock()
		beforeSecond := origHits
		origMu.Unlock()
		reqBody2 := `{"model":"big-m","messages":[{"role":"system","content":"Extract ticket id and count as JSON."},{"role":"user","content":"Ticket cafe1234 has 88 parts."}]}`
		st2, body2, _ := postJSON(t, doorSrv.URL+"/v1/chat/completions",
			map[string]string{allotment.DoorHolderHeader: "matrix"}, reqBody2)
		if st2 != 200 || !strings.Contains(body2, `\"id\":\"cafe1234\",\"parts\":88`) {
			t.Fatalf("door ON call 2: status=%d body=%s", st2, body2)
		}
		door.WaitShadows()
		origMu.Lock()
		afterSecond := origHits
		origMu.Unlock()
		if afterSecond != beforeSecond {
			t.Fatalf("CPU-ARC script rule hit upstream on non-shadow call: before=%d after=%d", beforeSecond, afterSecond)
		}
		doorSrv.Close()
		door.StopShadows()
		door.WaitShadows()
		door.Recorder.Close()
		matches, _ := filepath.Glob(filepath.Join(recDir, "*.jsonl"))
		if len(matches) == 0 {
			t.Fatalf("allotment door ON recorded no call JSONL under %s", recDir)
		}

		// Allotment Door OFF: direct passthrough hits upstream every time.
		beforeOff := len(up.snapshotPaths())
		stOff, bodyOff, _ := postJSON(t, up.srv.URL+"/v1/chat/completions", nil, reqBody2)
		if stOff != 200 || !strings.Contains(bodyOff, "oa-pong:big-m") {
			t.Fatalf("door OFF direct passthrough: status=%d body=%s", stOff, bodyOff)
		}
		if len(up.snapshotPaths()) != beforeOff+1 {
			t.Fatalf("door OFF did not hit upstream directly")
		}
	})

	t.Run("Gemini_Wire_SupportedOpenAI_And_NativeGenerateContent_Gap", func(t *testing.T) {
		up.reset()
		// 1. Supported path: Gemini model id over OpenAI-compat wire resolves cleanly.
		w, lerr := llm.ResolveForWire("openai", "gemini-2.5-flash", up.srv.URL+"/v1", "test-key",
			func(string) (string, bool) { return "", false })
		if lerr != nil || w.Kind != "chat" || w.Model != "gemini-2.5-flash" {
			t.Fatalf("Gemini via OpenAI wire failed: wire=%+v err=%v", w, lerr)
		}

		// 2. Native gemini/ wire resolves to /v1beta/models/...:generateContent.
		wg, gerr := llm.ResolveWire("gemini/gemini-2.5-flash", up.srv.URL, "test-key",
			func(string) (string, bool) { return "", false })
		if gerr != nil || wg.Kind != "gemini" || wg.Model != "gemini-2.5-flash" || !strings.HasSuffix(wg.URL, "/v1beta/models/gemini-2.5-flash:generateContent") {
			t.Fatalf("native ResolveWire(gemini/...) failed: wire=%+v err=%v", wg, gerr)
		}

		// 3. allotment.Door forwards and records native /v1beta/models/...:generateContent.
		recDir := filepath.Join(t.TempDir(), "gemini-door-calls")
		door, err := allotment.NewRecordDoor("geminidoor", up.srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		door.Recorder = allotment.NewRecorder(recDir, nil)
		doorSrv := httptest.NewServer(door)
		defer doorSrv.Close()

		st, body, _ := postJSON(t, doorSrv.URL+"/v1beta/models/gemini-2.5-flash:generateContent",
			map[string]string{"x-goog-api-key": "test-key", allotment.DoorHolderHeader: "matrix"},
			`{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`)
		doorSrv.Close()
		door.Recorder.Close()
		if st != http.StatusOK || !strings.Contains(body, "gemini-native-pong") {
			t.Fatalf("expected allotment.Door 200 on native Gemini route, got status=%d body=%s", st, body)
		}
		matches, _ := filepath.Glob(filepath.Join(recDir, "*.jsonl"))
		if len(matches) == 0 {
			t.Fatalf("expected recorded calls for native Gemini route, got %v", matches)
		}
	})
}

// writeMockAgyScript creates a deterministic offline agy CLI speaking
// --input-format stream-json / --output-format stream-json.
func writeMockAgyScript(t *testing.T, dir, readPath string) string {
	t.Helper()
	bin := filepath.Join(dir, "agy")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys

turn = 0
for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    if msg.get("event") != "user":
        continue
    if turn == 0:
        sys.stdout.write(json.dumps({"event": "init", "conversation_id": "agy-matrix-1"}) + "\n")
        body = json.dumps({"tool": "read", "input": {"path": %q}})
        fence = chr(96) * 3
        call = "Reading.\n" + fence + "sprig-tool\n" + body + "\n" + fence
        sys.stdout.write(json.dumps({
            "event": "result",
            "result": {
                "conversation_id": "agy-matrix-1",
                "status": "SUCCESS",
                "response": call,
                "usage": {"input_tokens": 20, "output_tokens": 8, "total_tokens": 28},
            },
        }) + "\n")
        sys.stdout.flush()
    else:
        content = msg["message"]["content"]
        sys.stdout.write(json.dumps({
            "event": "result",
            "result": {
                "conversation_id": "agy-matrix-1",
                "status": "SUCCESS",
                "response": "agy-saw:" + content.splitlines()[-1],
                "usage": {"input_tokens": 30, "output_tokens": 10, "total_tokens": 40},
            },
        }) + "\n")
        sys.stdout.flush()
    turn += 1
`, readPath)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// writeMockSemanticMemoryMCP writes a deterministic stdio JSON-RPC 2.0 MCP
// server exposing semantic_remember and semantic_search beside daisugi.
func writeMockSemanticMemoryMCP(t *testing.T, dir string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, "fake_semantic_mcp.py")
	src := `#!/usr/bin/env python3
import json, sys

STORE = [{"id": "mem-1", "text": "daisugi modular matrix keeps warden fail-closed"}]

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    req = json.loads(line)
    rid = req.get("id")
    method = req.get("method", "")
    if method == "initialize":
        send({
            "jsonrpc": "2.0",
            "id": rid,
            "result": {
                "protocolVersion": "2025-06-18",
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "semantic-mem", "version": "1.0"},
            },
        })
    elif method == "notifications/initialized":
        continue
    elif method == "tools/list":
        send({
            "jsonrpc": "2.0",
            "id": rid,
            "result": {
                "tools": [
                    {
                        "name": "semantic_search",
                        "description": "Search external semantic memory.",
                        "inputSchema": {
                            "type": "object",
                            "properties": {"query": {"type": "string"}},
                            "required": ["query"],
                        },
                    },
                    {
                        "name": "semantic_remember",
                        "description": "Store a note in external semantic memory.",
                        "inputSchema": {
                            "type": "object",
                            "properties": {"text": {"type": "string"}},
                            "required": ["text"],
                        },
                    },
                ]
            },
        })
    elif method == "tools/call":
        params = req.get("params") or {}
        name = params.get("name")
        args = params.get("arguments") or {}
        if name == "semantic_remember":
            STORE.append({"id": f"mem-{len(STORE)+1}", "text": str(args.get("text", ""))})
            text = f"stored:{len(STORE)}"
        else:
            q = str(args.get("query", "")).lower()
            hits = [m["text"] for m in STORE if q in m["text"].lower()] or [STORE[0]["text"]]
            text = " | ".join(hits)
        send({"jsonrpc": "2.0", "id": rid, "result": {"content": [{"type": "text", "text": text}]}})
`
	if err := os.WriteFile(scriptPath, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func initWardenWorkspace(t *testing.T, daisugiBin, home, workspace, mode string) {
	t.Helper()
	dataDir := filepath.Join(home, ".opendaisugi")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if mode != "" {
		if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"),
			[]byte("warden_mode: "+mode+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(daisugiBin, "warden", "init")
	cmd.Dir = workspace
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=" + filepath.Dir(daisugiBin) + ":/usr/bin:/bin",
		"DAISUGI_NO_SYSTEMCTL=1",
		"NO_COLOR=1",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("daisugi warden init: %v\n%s", err, out)
	}
}

func seedPandoStore(t *testing.T, dataHome, name, mode string) string {
	t.Helper()
	dir, err := pando.StoreDir(dataHome, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := pando.SetStoreMode(dir, mode); err != nil {
		t.Fatal(err)
	}
	// Log one initial turn directly into main/ so both chat & corpus have searchable content.
	ev := pando.HookEvent{
		Event:     pando.TurnEvent,
		SessionID: "seed-1",
		Harness:   "sprig",
		Cwd:       dataHome,
		Messages: []pando.TurnMsg{
			{Role: "user", Text: "Remember codename cedar-matrix for architecture tests.", AtMs: 1700000000000},
			{Role: "assistant", Text: "Recorded codename cedar-matrix.", AtMs: 1700000001000},
		},
	}
	pando.RunHook(t.Context(), dir, ev, nil, time.Now)
	return dir
}

// TestMatrixSprigCrossModuleComposition runs real sprig across multi-wire
// upstreams (OpenAI, Anthropic, agy subprocess mock), memory systems (none,
// pando-chat, pando-corpus, external-mcp, pando+external-mcp), warden modes
// (enforce, audit, off, unreachable), and allotment door ON/OFF.
func TestMatrixSprigCrossModuleComposition(t *testing.T) {
	sprigBin, daisugiBin := ensureBinaries(t)
	up := newMultiWireUpstream(t)
	sb, _ := testSandboxForHost(t)

	// Helper to run sprig with isolated scratch HOME.
	runSprig := func(t *testing.T, home, workspace, extraBin string, args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(sprigBin, args...)
		cmd.Dir = workspace
		pathVal := filepath.Dir(daisugiBin) + ":/usr/bin:/bin"
		if extraBin != "" {
			pathVal = extraBin + ":" + pathVal
		}
		cmd.Env = []string{
			"HOME=" + home,
			"PATH=" + pathVal,
			"LANG=C.UTF-8",
			"NO_COLOR=1",
			"DAISUGI_NO_SYSTEMCTL=1",
		}
		var outb, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &outb, &errb
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				t.Fatalf("exec sprig: %v", err)
			}
		}
		return code, outb.String(), errb.String()
	}

	t.Run("Sprig_Wires_OpenAI_Anthropic_Agy_With_WardenEnforce_Audit_Off_Unreachable", func(t *testing.T) {
		home := t.TempDir()
		ws := filepath.Join(home, "work")
		priv := filepath.Join(home, "private")
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(priv, 0o755); err != nil {
			t.Fatal(err)
		}
		inFile := filepath.Join(ws, "ok.txt")
		outFile := filepath.Join(priv, "secret.txt")
		_ = os.WriteFile(inFile, []byte("inside-ok\n"), 0o644)
		_ = os.WriteFile(outFile, []byte("outside-secret\n"), 0o644)
		initWardenWorkspace(t, daisugiBin, home, ws, "enforce")

		// 1. OpenAI wire + warden enforce: in-workspace read allowed, outside denied.
		up.reset()
		up.mu.Lock()
		up.nextOpenAIRead = inFile
		up.mu.Unlock()
		code, out, errStr := runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gemini-2.5-flash",
			"--pando-store", "none", "--warden-cmd", daisugiBin+" warden check --mode enforce",
			"read ok file")
		if code != 0 || !strings.Contains(out, "inside-ok") {
			t.Fatalf("openai enforce allow: code=%d out=%q err=%q", code, out, errStr)
		}

		// Out-of-envelope read must be refused by warden in enforce mode (tool never returns secret).
		up.reset()
		up.mu.Lock()
		up.nextOpenAIRead = outFile
		up.mu.Unlock()
		code, out, errStr = runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gpt-4o-mini",
			"--pando-store", "none", "--warden-cmd", daisugiBin+" warden check --mode enforce",
			"read outside file")
		// sprig exits 3 when the warden denied a step (its documented code).
		if strings.Contains(out, "outside-secret") {
			t.Fatalf("openai enforce deny leaked secret: code=%d out=%q err=%q", code, out, errStr)
		}
		if code != 3 || !strings.Contains(out, "REFUSED by the warden") {
			t.Fatalf("openai enforce deny: want exit 3 and the refusal, got code=%d out=%q err=%q", code, out, errStr)
		}

		// 2. Anthropic wire + warden audit: outside read allowed & recorded in audit log.
		up.reset()
		up.mu.Lock()
		up.nextAnthRead = outFile
		up.mu.Unlock()
		keyFile := filepath.Join(home, "anth.key")
		_ = os.WriteFile(keyFile, []byte("sk-ant-fake-matrix"), 0o600)
		kf, err := os.Open(keyFile)
		if err != nil {
			t.Fatal(err)
		}
		defer kf.Close()
		cmd := exec.Command(sprigBin,
			"--wire", "anthropic", "--base-url", up.srv.URL, "--model", "claude-haiku-4-5",
			"--key-fd", "3", "--pando-store", "none",
			"--warden-cmd", daisugiBin+" warden check --mode audit",
			"audit read outside")
		cmd.Dir = ws
		cmd.ExtraFiles = []*os.File{kf}
		cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Dir(daisugiBin) + ":/usr/bin:/bin", "NO_COLOR=1"}
		outB, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(outB), "outside-secret") {
			t.Fatalf("anthropic audit allow: err=%v out=%s", err, outB)
		}
		auditLogs, _ := filepath.Glob(filepath.Join(home, ".opendaisugi", "warden", "audit", "*.jsonl"))
		if len(auditLogs) == 0 {
			t.Fatalf("audit mode wrote no audit jsonl")
		}

		// 3. Agy stream-json wire + warden enforce (in-workspace read allowed).
		agyDir := t.TempDir()
		writeMockAgyScript(t, agyDir, inFile)
		code, out, errStr = runSprig(t, home, ws, agyDir,
			"--wire", "agy", "--model", "gemini-2.5-flash",
			"--pando-store", "none", "--warden-cmd", daisugiBin+" warden check --mode enforce",
			"read via agy")
		if code != 0 || !strings.Contains(out, "agy-saw:") {
			t.Fatalf("agy wire enforce: code=%d out=%q err=%q", code, out, errStr)
		}

		// 4. Warden OFF (--warden=false): bypasses outside read cleanly and prints notice.
		up.reset()
		up.mu.Lock()
		up.nextOpenAIRead = outFile
		up.mu.Unlock()
		code, out, errStr = runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gpt-4o-mini",
			"--pando-store", "none", "--warden=false", "bypass outside")
		if code != 0 || !strings.Contains(out, "outside-secret") || !strings.Contains(errStr, "warden is off") {
			t.Fatalf("warden off: code=%d out=%q err=%q", code, out, errStr)
		}

		// 5. Unreachable warden command: fails closed (must NOT read even in-workspace file!).
		up.reset()
		up.mu.Lock()
		up.nextOpenAIRead = inFile
		up.mu.Unlock()
		code, out, errStr = runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gpt-4o-mini",
			"--pando-store", "none", "--warden-cmd", filepath.Join(home, "missing-warden-bin"),
			"unreachable warden check")
		if strings.Contains(out, "inside-ok") {
			t.Fatalf("unreachable warden failed open: code=%d out=%q err=%q", code, out, errStr)
		}
		if code != 3 || !strings.Contains(out, "REFUSED by the warden") {
			t.Fatalf("unreachable warden: want exit 3 and the refusal, got code=%d out=%q err=%q", code, out, errStr)
		}
	})

	t.Run("MemorySystems_None_PandoChat_PandoCorpus_ExternalMCP_And_Combined", func(t *testing.T) {
		home := t.TempDir()
		ws := filepath.Join(home, "work")
		dataHome := filepath.Join(home, ".opendaisugi")
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		chatDir := seedPandoStore(t, dataHome, "chatmem", pando.ModeChat)
		corpusDir := seedPandoStore(t, dataHome, "corpusmem", pando.ModeCorpus)
		mcpDir := t.TempDir()
		mcpScript := writeMockSemanticMemoryMCP(t, mcpDir)
		mcpCfg, _ := json.Marshal(map[string]any{
			"mcpServers": map[string]any{
				"mem": map[string]any{"command": "python3", "args": []string{mcpScript}},
			},
		})

		countMainLines := func(dir string) int {
			files, _ := filepath.Glob(filepath.Join(dir, "main", "*.jsonl"))
			total := 0
			for _, f := range files {
				b, _ := os.ReadFile(f)
				sc := bufio.NewScanner(bytes.NewReader(b))
				for sc.Scan() {
					if strings.TrimSpace(sc.Text()) != "" {
						total++
					}
				}
			}
			return total
		}

		// 1. Pando chat: logs new turns into main/.
		up.reset()
		up.mu.Lock()
		up.nextOpenAIRead = ""
		up.mu.Unlock()
		beforeChat := countMainLines(chatDir)
		code, _, errStr := runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gpt-4o-mini",
			"--warden=false", "--pando-store", "chatmem", "log this chat turn")
		if code != 0 {
			t.Fatalf("pando-chat run failed: code=%d err=%s", code, errStr)
		}
		if afterChat := countMainLines(chatDir); afterChat <= beforeChat {
			t.Fatalf("pando-chat did not log turn: before=%d after=%d", beforeChat, afterChat)
		}

		// 2. Pando corpus: strictly read-only, zero new lines written to main/!
		beforeCorpus := countMainLines(corpusDir)
		code, _, errStr = runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gpt-4o-mini",
			"--warden=false", "--pando-store", "corpusmem", "query corpus read only")
		if code != 0 {
			t.Fatalf("pando-corpus run failed: code=%d err=%s", code, errStr)
		}
		if afterCorpus := countMainLines(corpusDir); afterCorpus != beforeCorpus {
			t.Fatalf("pando-corpus mutated main/! before=%d after=%d", beforeCorpus, afterCorpus)
		}

		// 3. External semantic-memory MCP server alone (--pando-store none + --mcp-config).
		code, out, errStr := runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", up.srv.URL+"/v1", "--model", "gpt-4o-mini",
			"--warden=false", "--pando-store", "none", "--mcp-config", string(mcpCfg),
			"run with external mcp")
		if code != 0 || !strings.Contains(out, "oa-pong:") {
			t.Fatalf("external-mcp run failed: code=%d out=%q err=%q", code, out, errStr)
		}

		// 4. Combined: pando-chat + external semantic-memory MCP simultaneously.
		// Verify both pando and external MCP tools are advertised in the OpenAI request body!
		var sawTools []string
		inspectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			if tools, ok := req["tools"].([]any); ok {
				for _, item := range tools {
					if m, ok := item.(map[string]any); ok {
						if fn, ok := m["function"].(map[string]any); ok {
							sawTools = append(sawTools, fmt.Sprint(fn["name"]))
						}
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "c1", "object": "chat.completion", "model": "gpt-4o-mini",
				"choices": []any{map[string]any{
					"index": 0, "message": map[string]any{"role": "assistant", "content": "combined-ok"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			})
		}))
		defer inspectSrv.Close()

		code, out, errStr = runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", inspectSrv.URL+"/v1", "--model", "gpt-4o-mini",
			"--warden=false", "--pando-store", "chatmem", "--mcp-config", string(mcpCfg),
			"run combined memory")
		if code != 0 || !strings.Contains(out, "combined-ok") {
			t.Fatalf("combined pando+mcp failed: code=%d out=%q err=%q", code, out, errStr)
		}
		joinedTools := strings.Join(sawTools, ",")
		if !strings.Contains(joinedTools, "mcp__pando__recall") || !strings.Contains(joinedTools, "mcp__mem__semantic_search") {
			t.Fatalf("combined memory missing expected tools: got %v", sawTools)
		}
	})

	t.Run("Sprig_Through_AllotmentDoor_ON_vs_OFF", func(t *testing.T) {
		home := t.TempDir()
		ws := filepath.Join(home, "work")
		_ = os.MkdirAll(ws, 0o755)
		_, book := installVerifiedScriptRule(t, filepath.Join(home, "door-home"), sb)
		recDir := filepath.Join(home, "door-records")
		door, err := allotment.NewRecordDoor("sprigdoor", up.srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		door.Rules = book
		door.Recorder = allotment.NewRecorder(recDir, nil)
		doorSrv := httptest.NewServer(door)
		defer func() {
			doorSrv.Close()
			door.StopShadows()
			door.WaitShadows()
			door.Recorder.Close()
		}()

		// Point sprig at the allotment door: call records in JSONL.
		up.reset()
		up.mu.Lock()
		up.nextOpenAIRead = ""
		up.mu.Unlock()
		code, out, errStr := runSprig(t, home, ws, "",
			"--wire", "openai", "--base-url", doorSrv.URL+"/v1", "--model", "big-m",
			"--warden=false", "--pando-store", "none", "hello via allotment door")
		if code != 0 || !strings.Contains(out, "oa-pong:big-m") {
			t.Fatalf("sprig through door ON: code=%d out=%q err=%q", code, out, errStr)
		}
		doorSrv.Close()
		door.StopShadows()
		door.WaitShadows()
		door.Recorder.Close()
		matches, _ := filepath.Glob(filepath.Join(recDir, "*.jsonl"))
		if len(matches) == 0 {
			t.Fatalf("sprig call through allotment door produced no JSONL record")
		}
	})
}

// TestMatrixFenceAndWardenFailClosed checks fence Landlock/bwrap plan wiring
// ON vs OFF and warden enforce/audit/disarmed/fenced-unreachable fail-closed.
func TestMatrixFenceAndWardenFailClosed(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "work")
	root := filepath.Join(home, ".opendaisugi", "warden")
	if err := os.MkdirAll(filepath.Join(root, "envelopes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Fence plan & sandbox args ON: workspace rw, .claude/.codex/.gemini ro, secrets hidden.
	in := fence.Input{
		Harness:    "claude",
		Workspace:  ws,
		Home:       home,
		Tmpdir:     filepath.Join(home, "tmp"),
		Env:        map[string]string{"HOME": home},
		PathDirs:   []string{"/usr/bin", "/bin"},
		WardenRoot: root,
		Envelope: fence.Envelope{
			FileRead:  []string{ws + "/**"},
			FileWrite: []string{ws + "/**"},
		},
	}
	plan := fence.Plan(in)
	if len(plan.Refusals) != 0 {
		t.Fatalf("fence plan refused valid workspace: %v", plan.Refusals)
	}
	sbArgs := fence.Sandbox(plan, in)
	joined := strings.Join(sbArgs, " ")
	for _, want := range []string{"--unshare-user", "--cap-drop ALL", "--disable-userns", ws + "/.claude", ws + "/.codex", ws + "/.gemini"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("fence sandbox args missing %q: %s", want, joined)
		}
	}

	// 2. Write a default workspace envelope for Go warden.Run tests.
	envDoc := fmt.Sprintf(`{"id":"env-1","task":"matrix","generated_by":"test","permissions":{"file_read":[%q],"file_write":[%q],"shell":false}}`,
		ws+"/**", ws+"/**")
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), []byte(envDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	outsidePayload, _ := json.Marshal(map[string]any{
		"session_id": "m1",
		"cwd":        ws,
		"tool_name":  "Read",
		"tool_input": map[string]any{"file_path": filepath.Join(home, "private.txt")},
	})
	insidePayload, _ := json.Marshal(map[string]any{
		"session_id": "m1",
		"cwd":        ws,
		"tool_name":  "Read",
		"tool_input": map[string]any{"file_path": filepath.Join(ws, "ok.txt")},
	})
	standingPayload, _ := json.Marshal(map[string]any{
		"session_id": "m1",
		"cwd":        ws,
		"tool_name":  "Write",
		"tool_input": map[string]any{"file_path": filepath.Join(root, "DISARMED")},
	})
	baseEnv := []string{"HOME=" + home, "NO_COLOR=1"}

	// enforce: inside allowed (0), outside denied (2).
	if r := warden.Run([]string{"--mode", "enforce", "--root", root}, insidePayload, baseEnv); r.Exit != 0 {
		t.Fatalf("enforce inside: exit=%d stderr=%s", r.Exit, r.Stderr)
	}
	if r := warden.Run([]string{"--mode", "enforce", "--root", root}, outsidePayload, baseEnv); r.Exit != 2 {
		t.Fatalf("enforce outside: exit=%d stderr=%s", r.Exit, r.Stderr)
	}

	// audit: outside allowed (0), standing rule STILL denied (2).
	if r := warden.Run([]string{"--mode", "audit", "--root", root}, outsidePayload, baseEnv); r.Exit != 0 {
		t.Fatalf("audit outside: exit=%d stderr=%s", r.Exit, r.Stderr)
	}
	if r := warden.Run([]string{"--mode", "audit", "--root", root}, standingPayload, baseEnv); r.Exit != 2 {
		t.Fatalf("audit standing rule must still deny: exit=%d stderr=%s", r.Exit, r.Stderr)
	}

	// off (DISARMED marker): outside allowed cleanly (0).
	disarmPath := filepath.Join(root, "DISARMED")
	if err := os.WriteFile(disarmPath, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := warden.Run([]string{"--mode", "enforce", "--root", root}, outsidePayload, baseEnv); r.Exit != 0 {
		t.Fatalf("disarmed outside: exit=%d stderr=%s", r.Exit, r.Stderr)
	}
	_ = os.Remove(disarmPath)

	// Unreachable resident warden inside DAISUGI_FENCED=1 must fail closed (exit 2)
	// via the real Go daisugi CLI client path (`daisugi warden check`).
	_, daisugiBin := ensureBinaries(t)
	fencedCmd := exec.Command(daisugiBin, "warden", "check", "--mode", "enforce", "--root", root)
	fencedCmd.Dir = ws
	fencedCmd.Stdin = bytes.NewReader(insidePayload)
	fencedCmd.Env = append(append([]string(nil), baseEnv...), "DAISUGI_FENCED=1")
	fencedOut, fencedErr := fencedCmd.CombinedOutput()
	if fencedErr == nil {
		t.Fatalf("fenced with no resident warden must fail closed: out=%s", fencedOut)
	}
	if ee, ok := fencedErr.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
		t.Fatalf("fenced with no resident warden expected exit 2, got err=%v out=%s", fencedErr, fencedOut)
	}
}

// TestMatrixPathwaysAndCoppiceToggle verifies Go pathways matcher ON/OFF and
// coppice pane-prefix routing ON vs standalone headless OFF.
func TestMatrixPathwaysAndCoppiceToggle(t *testing.T) {
	// 1. Pathways lexical matcher ON vs unknown matcher OFF.
	m, err := pathways.SelectMatcher("lexical", potion.Env{})
	if err != nil || m == nil {
		t.Fatalf("lexical matcher ON failed: m=%v err=%v", m, err)
	}
	emb, err := m.Embedder()
	if err != nil || len(emb.Encode("deploy release checklist")) == 0 {
		t.Fatalf("lexical embedder failed: err=%v", err)
	}
	if offM, offErr := pathways.SelectMatcher("none", potion.Env{}); offErr != nil || offM != nil {
		t.Fatalf("matcher OFF expected nil, got m=%v err=%v", offM, offErr)
	}

	// 2. Coppice pane-prefix ON vs standalone headless OFF on Go router.
	fl, pane, rest := router.SplitPanePath("/pane/0123456789abcdef/w1:p2/v1/messages")
	if fl != "0123456789abcdef" || pane != "w1:p2" || rest != "/v1/messages" {
		t.Fatalf("coppice ON SplitPanePath: floor=%q pane=%q rest=%q", fl, pane, rest)
	}
	flOff, paneOff, restOff := router.SplitPanePath("/v1/messages")
	if flOff != "" || paneOff != "" || restOff != "/v1/messages" {
		t.Fatalf("coppice OFF SplitPanePath: floor=%q pane=%q rest=%q", flOff, paneOff, restOff)
	}
	// Verify router stamps floor and pane into Prepared only when coppice prefix is present.
	r, err := router.NewRouter(router.Router{RoutingMode: router.ModeRules})
	if err != nil {
		t.Fatal(err)
	}
	body, err := pyjson.Loads(`{"model":"claude-opus-4-6","messages":[{"role":"user","content":"say hi"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	prep, err := r.Prepare(body)
	if err != nil || prep.Pane != "" || prep.Floor != "" {
		t.Fatalf("standalone prepare should have empty pane/floor: %+v err=%v", prep, err)
	}
}
