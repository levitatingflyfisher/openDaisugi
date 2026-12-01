package sprig

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

// rpcRequest is one NDJSON command frame sent to `sprig --rpc` on stdin.
type rpcRequest struct {
	Type   string `json:"type,omitempty"`   // "prompt" (default) or "shutdown"
	ID     string `json:"id,omitempty"`     // optional caller correlation id
	Text   string `json:"text,omitempty"`   // prompt text
	Prompt string `json:"prompt,omitempty"` // alias for text
}

// rpcEvent is one typed NDJSON event frame emitted by `sprig --rpc` on stdout.
// Because every frame is JSON-encoded, literal model output such as "[end]" or
// "[error]" can never forge a control marker.
type rpcEvent struct {
	Type         string `json:"type"`
	ID           string `json:"id,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	ToolID       string `json:"tool_id,omitempty"`
	Tool         string `json:"tool,omitempty"`
	Decision     string `json:"decision,omitempty"`
	Clause       string `json:"clause,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	Text         string `json:"text,omitempty"`
	Answer       string `json:"answer,omitempty"`
	Turns        int    `json:"turns,omitempty"`
	ModelTurns   int    `json:"model_turns,omitempty"`
	Message      string `json:"message,omitempty"`
	WardenDenied bool   `json:"warden_denied,omitempty"`
}

type rpcEmitter struct {
	mu  sync.Mutex
	out io.Writer
}

func (e *rpcEmitter) emit(ev rpcEvent) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	e.mu.Lock()
	defer e.mu.Unlock()
	_, err = e.out.Write(raw)
	return err
}

// rpcObserver streams live structured tool and verdict events as NDJSON frames
// while forwarding every lifecycle hook to the underlying SessionObserver.
type rpcObserver struct {
	emit *rpcEmitter
	next SessionObserver
}

func (o *rpcObserver) OnPrompt(text string) {
	if o.next != nil {
		o.next.OnPrompt(text)
	}
}

func (o *rpcObserver) OnAssistant(model, text string, usage Usage, toolUses []ToolUse) {
	if o.next != nil {
		o.next.OnAssistant(model, text, usage, toolUses)
	}
}

func (o *rpcObserver) OnToolCall(id, name string, input map[string]any) {
	if o.next != nil {
		o.next.OnToolCall(id, name, input)
	}
	_ = o.emit.emit(rpcEvent{Type: "tool", ToolID: id, Tool: name})
}

func (o *rpcObserver) OnVerdict(id string, allow bool, clause string, duration time.Duration) {
	if o.next != nil {
		o.next.OnVerdict(id, allow, clause, duration)
	}
	dec := "allow"
	if !allow {
		dec = "deny"
	}
	_ = o.emit.emit(rpcEvent{
		Type:       "verdict",
		ToolID:     id,
		Decision:   dec,
		Clause:     clause,
		DurationMS: duration.Milliseconds(),
	})
}

func (o *rpcObserver) OnToolResult(id string, ok bool, output string) {
	if o.next != nil {
		o.next.OnToolResult(id, ok, output)
	}
	_ = o.emit.emit(rpcEvent{
		Type:   "tool_result",
		ToolID: id,
		Text:   output,
	})
}

// runRPCLoop runs a persistent multi-turn NDJSON RPC loop over stdin/stdout,
// keeping one warm Agent, Model, ScratchRefStore, and Warden alive across turns.
func runRPCLoop(
	agent *Agent,
	exec *Executor,
	sessionID string,
	stdin io.Reader,
	stdout io.Writer,
	redactKeys []string,
) int {
	em := &rpcEmitter{out: stdout}
	wrappedObs := &rpcObserver{emit: em, next: agent.SessionObserver}
	agent.SessionObserver = wrappedObs
	if exec != nil {
		exec.SessionObserver = wrappedObs
	}
	if err := em.emit(rpcEvent{Type: "ready", SessionID: sessionID}); err != nil {
		return 1
	}
	if stdin == nil {
		_ = em.emit(rpcEvent{Type: "shutdown", SessionID: sessionID})
		return 0
	}
	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = em.emit(rpcEvent{Type: "error", Message: "invalid RPC request JSON: " + err.Error()})
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(req.Type))
		if kind == "shutdown" || kind == "quit" || kind == "exit" {
			break
		}
		prompt := strings.TrimSpace(req.Text)
		if prompt == "" {
			prompt = strings.TrimSpace(req.Prompt)
		}
		if prompt == "" {
			_ = em.emit(rpcEvent{Type: "error", ID: req.ID, Message: "empty prompt"})
			continue
		}
		if exec != nil {
			exec.WardenDenied = false
		}
		if len(agent.History) > 0 {
			agent.SeedHistory = append([]Message(nil), agent.History...)
		}
		rawAnswer, err := agent.Run(prompt)
		if err != nil {
			msg := RedactKeys(err.Error(), redactKeys)
			denied := exec != nil && exec.WardenDenied
			_ = em.emit(rpcEvent{
				Type:         "error",
				ID:           req.ID,
				Message:      msg,
				WardenDenied: denied,
			})
			continue
		}
		answer := stripPandoLineTags(rawAnswer)
		_ = em.emit(rpcEvent{Type: "text", ID: req.ID, Text: answer})
		_ = em.emit(rpcEvent{
			Type:       "turn_done",
			ID:         req.ID,
			Answer:     answer,
			Turns:      len(agent.History),
			ModelTurns: agent.ModelTurns(),
		})
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		_ = em.emit(rpcEvent{Type: "error", Message: "stdin read error: " + err.Error()})
		return 1
	}
	_ = em.emit(rpcEvent{Type: "shutdown", SessionID: sessionID})
	return 0
}
