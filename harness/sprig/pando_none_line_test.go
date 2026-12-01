package sprig

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"
)

func TestPandoStoreNoneCaseInsensitiveCreatesNoNoneStore(t *testing.T) {
	data := memoryHome(t)
	t.Setenv(pando.StoreVar, "work")

	for _, flagVal := range []string{"none", "NONE", "None", " none "} {
		srv := newFakeServer(t, haikuAnswer)
		code, out, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL,
			"--tools", "read", "--warden=false", "--pando-store", flagVal, "hello")
		if code != 0 || !strings.Contains(out, "2026-10-30") {
			t.Fatalf("--pando-store %q: code=%d out=%q err=%q", flagVal, code, out, errs)
		}
		if _, err := os.Stat(filepath.Join(data, "pando", "none")); err == nil {
			t.Fatalf("--pando-store %q created pando/none/ directory", flagVal)
		}
		if _, err := os.Stat(filepath.Join(data, "pando", strings.TrimSpace(flagVal))); err == nil {
			t.Fatalf("--pando-store %q created pando/%s directory", flagVal, strings.TrimSpace(flagVal))
		}
		if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
			t.Fatalf("--pando-store %q mutated env store work: %q", flagVal, got)
		}
		sys, _ := json.Marshal(srv.bodies[0]["system"])
		if strings.Contains(string(sys), "Pando memory") {
			t.Fatalf("--pando-store %q injected memory view into system: %s", flagVal, sys)
		}
		if strings.Count(errs, pando.NoStoreNotice) != 1 {
			t.Fatalf("--pando-store %q expected NoStoreNotice once on stderr, got: %q", flagVal, errs)
		}
	}

	// SPRIG_PANDO_STORE=none also disables memory without creating pando/none/.
	t.Setenv(pando.StoreVar, "NONE")
	srv := newFakeServer(t, haikuAnswer)
	code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL,
		"--tools", "read", "--warden=false", "hello")
	if code != 0 {
		t.Fatalf("env NONE: code=%d err=%q", code, errs)
	}
	if _, err := os.Stat(filepath.Join(data, "pando", "none")); err == nil {
		t.Fatal("SPRIG_PANDO_STORE=NONE created pando/none/")
	}
}

func TestPandoLineFlagAndHookSkipLevel0ModelCompression(t *testing.T) {
	longAnswer := strings.Repeat("detailed technical explanation of the change; ", 20)
	if len(longAnswer) <= pando.DefaultNodeBytes {
		t.Fatalf("test setup: answer too short (%d)", len(longAnswer))
	}

	t.Run("explicit --pando-line flag", func(t *testing.T) {
		data := memoryHome(t)
		var out, errw strings.Builder
		cli := &CLI{
			Version: "t",
			NewModel: func(ModelOptions) (Model, error) {
				return &scriptModel{turns: []Message{{Role: "assistant", Text: longAnswer}}}, nil
			},
		}
		code := cli.Run([]string{"--warden=false", "--pando-store", "work",
			"--pando-line", "Fixed token race in auth.go and verified under -race.",
			"fix the race"}, strings.NewReader(""), &out, &errw)
		if code != 0 {
			t.Fatalf("code=%d err=%q", code, errw.String())
		}
		assertLastMessageSkipsL0Model(t, storeDir(t, data, "work"), "Fixed token race in auth.go and verified under -race.")
	})

	t.Run("--pando-line ask prompts model and extracts pando-line tag", func(t *testing.T) {
		data := memoryHome(t)
		var capturedSystem string
		replyWithTag := longAnswer + "\n<pando-line>Refactored parser and added golden tests.</pando-line>"
		cli := &CLI{
			Version: "t",
			NewModel: func(o ModelOptions) (Model, error) {
				capturedSystem = o.System
				return &scriptModel{turns: []Message{{Role: "assistant", Text: replyWithTag}}}, nil
			},
		}
		var out, errw strings.Builder
		code := cli.Run([]string{"--warden=false", "--pando-store", "work", "--pando-line", "ask", "refactor"},
			strings.NewReader(""), &out, &errw)
		if code != 0 {
			t.Fatalf("code=%d err=%q", code, errw.String())
		}
		if !strings.Contains(capturedSystem, pando.LineAsk) {
			t.Fatalf("--pando-line ask did not include LineAsk in system prompt: %q", capturedSystem)
		}
		if strings.Count(capturedSystem, pando.LineAsk) != 1 {
			t.Fatalf("--pando-line ask duplicated LineAsk (%d times) in system prompt", strings.Count(capturedSystem, pando.LineAsk))
		}
		if strings.Contains(out.String(), "<pando-line>") || strings.Contains(out.String(), "</pando-line>") {
			t.Fatalf("--pando-line ask leaked XML tag into stdout: %q", out.String())
		}
		assertLastMessageSkipsL0Model(t, storeDir(t, data, "work"), "Refactored parser and added golden tests.")
	})

	t.Run("CLI.PandoLine hook passes self-summary through", func(t *testing.T) {
		data := memoryHome(t)
		cli := &CLI{
			Version: "t",
			NewModel: func(ModelOptions) (Model, error) {
				return &scriptModel{turns: []Message{{Role: "assistant", Text: longAnswer}}}, nil
			},
			PandoLine: func(task, answer string, history []Message) string {
				return "Hook summary for: " + task
			},
		}
		var out, errw strings.Builder
		code := cli.Run([]string{"--warden=false", "--pando-store", "work", "audit state"},
			strings.NewReader(""), &out, &errw)
		if code != 0 {
			t.Fatalf("code=%d err=%q", code, errw.String())
		}
		assertLastMessageSkipsL0Model(t, storeDir(t, data, "work"), "Hook summary for: audit state")
	})
}

func assertLastMessageSkipsL0Model(t *testing.T, dir, wantLine string) {
	t.Helper()
	chat, err := pando.Open(context.Background(), pando.Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	lastIdx := chat.Count() - 1
	msg, err := chat.Message(lastIdx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Line != wantLine {
		t.Fatalf("stored Message.Line = %q, want %q", msg.Line, wantLine)
	}
	// Drain all pending nodes via Next(): if the L=0 node for the long assistant
	// reply needed a model call, Next() would return ok == true with ID.L == 0 && ID.I == lastIdx.
	for {
		job, ok, err := chat.Next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if job.ID.L == 0 && job.ID.I == lastIdx {
			t.Fatalf("L=0 node for sprig output requested model compression despite m.Line=%q", msg.Line)
		}
		if err := chat.Commit(job, "merged"); err != nil {
			t.Fatal(err)
		}
	}
	node, ok := chat.Node(pando.NodeID{L: 0, I: lastIdx})
	if !ok {
		t.Fatalf("L=0 node %d missing after Next()", lastIdx)
	}
	if node.Text != wantLine {
		t.Fatalf("L=0 node text = %q, want %q", node.Text, wantLine)
	}
}

func TestPandoLineNoXMLLeakAndPromptIsolationOnClaudeCodeWire(t *testing.T) {
	longBody := strings.Repeat("clean engineering explanation of the fix; ", 25)
	if len(longBody) <= pando.DefaultNodeBytes {
		t.Fatalf("test setup: body too short (%d)", len(longBody))
	}

	t.Run("explicit literal -pando-line omits LineAsk and strips stray XML from json answer", func(t *testing.T) {
		data := memoryHome(t)
		dir := t.TempDir()
		promptFile := filepath.Join(dir, "prompt.txt")
		replyJSON, err := json.Marshal(map[string]any{
			"type":   "result",
			"result": longBody + "\n<pando-line>stray model tag</pando-line>",
			"usage":  map[string]int{"input_tokens": 5, "output_tokens": 5},
		})
		if err != nil {
			t.Fatal(err)
		}
		replyFile := filepath.Join(dir, "reply.json")
		if err := os.WriteFile(replyFile, append(replyJSON, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\ncat > " + promptFile + "\ncat " + replyFile + "\n"
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

		code, out, errs := runSprig(t, "-wire", "claude-code", "-tools", "none", "-warden=false",
			"-pando-store", "work", "-pando-line", "Explicit literal summary.", "-json", "report status")
		if code != 0 {
			t.Fatalf("code=%d out=%q err=%q", code, out, errs)
		}
		promptBytes, err := os.ReadFile(promptFile)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(promptBytes), "<pando-line>") || strings.Contains(string(promptBytes), pando.LineAsk) {
			t.Fatalf("explicit literal -pando-line must not inject LineAsk into claude prompt: %s", promptBytes)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("invalid json stdout %q: %v", out, err)
		}
		ans, _ := doc["answer"].(string)
		if ans != strings.TrimSpace(longBody) {
			t.Fatalf("json .answer = %q, want %q", ans, strings.TrimSpace(longBody))
		}
		if strings.Contains(ans, "<pando-line>") || strings.Contains(ans, "</pando-line>") {
			t.Fatalf("json .answer leaked XML tags: %q", ans)
		}
		assertLastMessageSkipsL0Model(t, storeDir(t, data, "work"), "Explicit literal summary.")
	})

	t.Run("-pando-line ask injects LineAsk once and strips tag from json answer", func(t *testing.T) {
		data := memoryHome(t)
		dir := t.TempDir()
		promptFile := filepath.Join(dir, "prompt.txt")
		replyJSON, err := json.Marshal(map[string]any{
			"type":   "result",
			"result": longBody + "\n\n<pando-line>Captured concise summary.</pando-line>",
			"usage":  map[string]int{"input_tokens": 5, "output_tokens": 5},
		})
		if err != nil {
			t.Fatal(err)
		}
		replyFile := filepath.Join(dir, "reply.json")
		if err := os.WriteFile(replyFile, append(replyJSON, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\ncat > " + promptFile + "\ncat " + replyFile + "\n"
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

		code, out, errs := runSprig(t, "-wire", "claude-code", "-tools", "none", "-warden=false",
			"-pando-store", "work", "-pando-line", "ask", "-json", "report status")
		if code != 0 {
			t.Fatalf("code=%d out=%q err=%q", code, out, errs)
		}
		promptBytes, err := os.ReadFile(promptFile)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(promptBytes), pando.LineAsk); n != 1 {
			t.Fatalf("-pando-line ask expected LineAsk once in prompt, got %d", n)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("invalid json stdout %q: %v", out, err)
		}
		ans, _ := doc["answer"].(string)
		if ans != strings.TrimSpace(longBody) {
			t.Fatalf("json .answer = %q, want %q", ans, strings.TrimSpace(longBody))
		}
		if strings.Contains(ans, "<pando-line>") || strings.Contains(ans, "</pando-line>") {
			t.Fatalf("json .answer leaked XML tags: %q", ans)
		}
		assertLastMessageSkipsL0Model(t, storeDir(t, data, "work"), "Captured concise summary.")
	})
}
