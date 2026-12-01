package tui

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// answerSocket is a fake server that records every request and answers
// ok, or with the refusal refuse returns for it.
type answerSocket struct {
	mu   sync.Mutex
	reqs []map[string]any
	path string
}

func newAnswerSocket(t *testing.T, refuse func(map[string]any) string) *answerSocket {
	t.Helper()
	s := &answerSocket{path: filepath.Join(t.TempDir(), "s.sock")}
	ln, err := net.Listen("unix", s.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, err := bufio.NewReader(c).ReadBytes('\n')
				if err != nil {
					return
				}
				var req map[string]any
				_ = json.Unmarshal(line, &req)
				s.mu.Lock()
				s.reqs = append(s.reqs, req)
				s.mu.Unlock()
				out := map[string]any{"id": req["id"], "ok": true, "result": map[string]any{"panes": []any{}, "tasks": []any{}}}
				if msg := refuse(req); msg != "" {
					out = map[string]any{"id": req["id"], "ok": false,
						"error": map[string]any{"code": "unauthorized", "message": msg}}
				}
				b, _ := json.Marshal(out)
				_, _ = c.Write(append(b, '\n'))
			}()
		}
	}()
	return s
}

func (s *answerSocket) requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.reqs...)
}

func never(map[string]any) string { return "" }

func approvalFloor(t *testing.T, label, tier string, sock *answerSocket) *floor {
	t.Helper()
	ask := map[string]any{"id": "toolu_1", "tool": "Bash", "summary": "git push --force"}
	if tier != "" {
		ask["tier"] = tier
	}
	m := &Model{
		Rows: []Row{{
			ID: "w1:p1", Label: label, State: "blocked",
			Line: "Bash: git push --force", Ask: ask,
		}},
		NeedYou: 1,
	}
	m.SelectConversation("w1:p1")
	f := testFloor(m, 100)
	f.o.Socket = sock.path
	return f
}

func press(t *testing.T, f *floor, keys string) {
	t.Helper()
	for i := 0; i < len(keys); i++ {
		if _, err := f.handle(key{kind: keyByte, b: keys[i]}); err != nil {
			t.Fatal(err)
		}
	}
}

func rendered(f *floor) string {
	return stripSGR(strings.Join(Render(f.m, 100, 20), "\n"))
}

func TestInlineApprovalRendersCardAndFooter(t *testing.T) {
	f := approvalFloor(t, "gear-refactor", "undoable", newAnswerSocket(t, never))
	out := rendered(f)
	for _, want := range []string{"APPROVAL NEEDED", "Bash: git push --force", "^Y allow once", "^N deny"} {
		if !strings.Contains(out, want) {
			t.Fatalf("inline approval missing %q:\n%s", want, out)
		}
	}
}

func TestPlainEnterNeverApprovesInlineApproval(t *testing.T) {
	sock := newAnswerSocket(t, never)
	f := approvalFloor(t, "gear-refactor", "undoable", sock)
	press(t, f, "\r")
	if len(sock.requests()) != 0 {
		t.Fatalf("plain Enter must NEVER send an approval, got %v", sock.requests())
	}
	if f.m.InlineApproval == nil {
		t.Fatal("inline approval must stay visible after plain Enter")
	}
}

func TestCtrlYAllowsOnceAndCtrlNDenies(t *testing.T) {
	sock := newAnswerSocket(t, never)
	f := approvalFloor(t, "gear-refactor", "undoable", sock)
	press(t, f, "\x19") // ctrl-y
	reqs := sock.requests()
	if len(reqs) < 1 || reqs[0]["cmd"] != "agent.allow" || reqs[0]["pane"] != "w1:p1" || reqs[0]["ask"] != "toolu_1" {
		t.Fatalf("ctrl-y requests = %v", reqs)
	}

	sock2 := newAnswerSocket(t, never)
	f2 := approvalFloor(t, "gear-refactor", "permanent", sock2)
	press(t, f2, "\x0e") // ctrl-n
	reqs2 := sock2.requests()
	if len(reqs2) < 1 || reqs2[0]["cmd"] != "agent.deny" || reqs2[0]["pane"] != "w1:p1" || reqs2[0]["ask"] != "toolu_1" {
		t.Fatalf("ctrl-n requests = %v", reqs2)
	}
}

func TestPermanentApprovalPassesConfirmName(t *testing.T) {
	sock := newAnswerSocket(t, never)
	f := approvalFloor(t, "gear-refactor", "permanent", sock)
	press(t, f, "\x19") // ctrl-y
	reqs := sock.requests()
	if len(reqs) < 1 || reqs[0]["cmd"] != "agent.allow" || reqs[0]["confirm"] != "gear-refactor" {
		t.Fatalf("permanent approval requests = %v", reqs)
	}
}

func TestServerRefusalKeepsApprovalVisible(t *testing.T) {
	sock := newAnswerSocket(t, func(req map[string]any) string {
		if req["cmd"] == "agent.allow" {
			return "approval expired"
		}
		return ""
	})
	f := approvalFloor(t, "gear-refactor", "undoable", sock)
	press(t, f, "\x19")
	if !strings.Contains(f.m.Message, "approval expired") {
		t.Fatalf("message = %q", f.m.Message)
	}
	if f.m.InlineApproval == nil {
		t.Fatal("inline approval must stay visible when server refuses")
	}
}
