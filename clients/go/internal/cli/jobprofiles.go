package cli

// The agent profiles an llm step runs on: job/profiles.py. A profile is
// resolved from config.yaml's agent_profiles in the data home, its key
// read once, and called by its wire: claude-code as `claude -p` with the
// profile's model, agy over its locked stream-json wire in a private empty
// folder, anthropic and openai as one HTTP call. opencode does not run
// job steps.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/job"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pandoskip"
)

// jobClaudeDefaultModel is the model a claude-code profile that names
// none runs on.
const jobClaudeDefaultModel = "haiku"

// jobProfileResolver is profiles.configured_resolver.
func (e *Env) jobProfileResolver(dataDir string, client *llm.Client) func(string) (*job.Target, string) {
	table := agentprof.Resolve(agentprof.ConfiguredTable(dataDir), e.lookup)
	return func(name string) (*job.Target, string) {
		n := name
		p, why := table.Lookup(&n)
		if p == nil {
			if why == "" {
				why = "no agent profile named '" + name + "'"
			}
			return nil, why
		}
		return e.jobTarget(name, p, dataDir, client), ""
	}
}

func (e *Env) jobTarget(name string, p *agentprof.Profile, dataDir string, client *llm.Client) *job.Target {
	model, base, key := "", "", ""
	if p.Model != nil {
		model = *p.Model
	}
	if p.BaseURL != nil {
		base = *p.BaseURL
	}
	if p.Key != nil {
		key = *p.Key
	}
	timeout := llm.Timeout(e.lookup)
	if p.TimeoutS != nil {
		timeout = float64(*p.TimeoutS)
	}
	limit := time.Duration(timeout * float64(time.Second))
	t := &job.Target{Name: name, Wire: p.Wire, Model: model}
	switch p.Wire {
	case "opencode":
		t.Call = func(string, []string) (string, error) {
			return "", &job.CallError{Class: "RuntimeError", Msg: "the " + p.Wire + " wire does not run job steps"}
		}
	case "claude-code":
		if model == "" {
			t.Model = jobClaudeDefaultModel
		}
		t.Call = func(prompt string, tools []string) (string, error) {
			var extra []string
			if len(tools) > 0 {
				extra = searchClaudeArgs
			}
			text, class, err := client.ClaudeModelText(t.Model, prompt, limit, extra...)
			if err != nil {
				return "", &job.CallError{Class: class, Msg: llm.PlainText(err)}
			}
			return text, nil
		}
	case "agy":
		t.Call = func(prompt string, _ []string) (string, error) {
			return e.jobAgyCall(model, prompt, timeout)
		}
	default:
		wireModel := llm.QualifyModel(p.Wire, model)
		t.Local = modelLocalAt(wireModel, base, e.lookup, dataDir)
		opts := llm.BodyOpts{MaxTokens: -1}
		if p.MaxTokens != nil {
			opts.MaxTokens = *p.MaxTokens
		}
		t.Call = func(prompt string, _ []string) (string, error) {
			msgs := []llm.Message{{Role: "user", Content: prompt}}
			reply, err := client.CompleteCtx(context.Background(), wireModel, base, key, msgs, opts, timeout)
			if err != nil {
				return "", &job.CallError{Class: "ModelCallError", Msg: err.Error()}
			}
			return reply.Text, nil
		}
	}
	return t
}

// jobAgyCall is profiles.agy_call: one answer from Antigravity CLI over
// stream-json, in a private empty folder with hooks off and every
// permission denied.
func (e *Env) jobAgyCall(model, prompt string, timeout float64) (string, error) {
	fail := func(class, msg string) (string, error) { return "", &job.CallError{Class: class, Msg: msg} }
	bin, err := lookPath("agy", e.env["PATH"])
	if err != nil {
		return fail("RuntimeError", "agy is not on PATH")
	}
	args := []string{
		"--mode", "plan",
		"--disable-slash-commands",
		"--settings=" + pandoAgySettings,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	}
	if model != "" {
		args = append(args, "--model="+model)
	}
	line, err := json.Marshal(map[string]any{"event": "user", "message": map[string]any{"role": "user", "content": prompt}})
	if err != nil {
		return fail("RuntimeError", err.Error())
	}
	dir, err := os.MkdirTemp("", "daisugi-job-agy-")
	if err != nil {
		return fail(osErrorClass(err), err.Error())
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout*float64(time.Second)))
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = pandoskip.Environ(e.Environ)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.Stdin = bytes.NewReader(append(line, '\n'))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return fail("TimeoutError", fmt.Sprintf("agy took longer than %g s", timeout))
	}
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) {
		return fail(osErrorClass(runErr), runErr.Error())
	}
	text, _, perr := readPandoAgyStream(&out)
	if perr != nil {
		tail := strings.TrimSpace(errb.String())
		if r := []rune(tail); len(r) > 400 {
			tail = string(r[len(r)-400:])
		}
		msg := "agy failed: " + perr.Error()
		if tail != "" {
			msg += " (" + tail + ")"
		}
		return fail("RuntimeError", msg)
	}
	return text, nil
}

// osErrorClass is the oracle's class for a failure to start a process.
func osErrorClass(err error) string {
	if errors.Is(err, os.ErrPermission) {
		return "PermissionError"
	}
	return "OSError"
}
