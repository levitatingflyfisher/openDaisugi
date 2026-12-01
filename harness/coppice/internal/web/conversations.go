package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/opendaisugi/coppice/internal/config"
)

type createConversationRequest struct {
	Title     string `json:"title"`
	Agent     string `json:"agent"`
	Workspace string `json:"workspace"`
	Kind      string `json:"kind"`
}

type sendMessageRequest struct {
	Text        string   `json:"text"`
	Kind        string   `json:"kind"`
	Attachments []string `json:"attachments"`
}

func (s *Server) lookPathFn() func(string) (string, error) {
	if s.opts.LookPath != nil {
		return s.opts.LookPath
	}
	return exec.LookPath
}

func resolveShellBinary(lookPath func(string) (string, error)) string {
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		if st, err := os.Stat(sh); err == nil && !st.IsDir() {
			return sh
		}
	}
	for _, cand := range []string{"bash", "zsh", "sh"} {
		if p, err := lookPath(cand); err == nil && p != "" {
			return p
		}
	}
	return "/bin/sh"
}

func resolveConversationWorkspace(raw string) (string, error) {
	home, _ := os.UserHomeDir()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if wd, err := os.Getwd(); err == nil && wd != "" {
			if st, serr := os.Stat(wd); serr == nil && st.IsDir() {
				return wd, nil
			}
		}
		if home != "" {
			if st, serr := os.Stat(home); serr == nil && st.IsDir() {
				return home, nil
			}
		}
		return "", fmt.Errorf("could not determine a default workspace directory; provide an explicit workspace path")
	}
	expanded := expandUserPath(trimmed, home)
	if !filepath.IsAbs(expanded) {
		if abs, err := filepath.Abs(expanded); err == nil {
			expanded = abs
		}
	}
	st, err := os.Stat(expanded)
	if err != nil {
		return "", fmt.Errorf("workspace path %q does not exist", trimmed)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("workspace path %q is not a directory", trimmed)
	}
	return expanded, nil
}

type resolvedConversationLaunch struct {
	Harness string
	CmdArgv []string
	Agent   string
}

func (s *Server) resolveConversationLaunch(requestedAgent string) (resolvedConversationLaunch, error) {
	lookPath := s.lookPathFn()
	agent := strings.ToLower(strings.TrimSpace(requestedAgent))
	if agent == "" {
		agent = "auto"
	}

	if agent == "shell" || agent == "sh" || agent == "bash" || agent == "zsh" {
		return resolvedConversationLaunch{
			CmdArgv: []string{resolveShellBinary(lookPath)},
			Agent:   "shell",
		}, nil
	}

	cfg, hasCfg, cfgErr := config.Load()
	if cfgErr != nil {
		hasCfg = false
	}

	if agent == "auto" {
		if hasCfg && cfg.Default != "" {
			if h, ok := cfg.Harness[cfg.Default]; ok && strings.TrimSpace(h.Command) != "" {
				return resolvedConversationLaunch{
					Harness: cfg.Default,
					Agent:   cfg.Default,
				}, nil
			}
		}
		if found := config.Discover(lookPath); len(found) > 0 {
			cmd := strings.TrimSpace(found[0].Command)
			if cmd == "" {
				cmd = found[0].Path
			}
			return resolvedConversationLaunch{
				CmdArgv: []string{cmd},
				Agent:   found[0].Name,
			}, nil
		}
		if agyPath, err := lookPath("agy"); err == nil && agyPath != "" {
			return resolvedConversationLaunch{
				CmdArgv: []string{agyPath},
				Agent:   "agy",
			}, nil
		}
		return resolvedConversationLaunch{
			CmdArgv: []string{resolveShellBinary(lookPath)},
			Agent:   "shell",
		}, nil
	}

	if hasCfg {
		if h, ok := cfg.Harness[agent]; ok && strings.TrimSpace(h.Command) != "" {
			return resolvedConversationLaunch{
				Harness: agent,
				Agent:   agent,
			}, nil
		}
	}

	for _, f := range config.Discover(lookPath) {
		if strings.EqualFold(f.Name, agent) {
			cmd := strings.TrimSpace(f.Command)
			if cmd == "" {
				cmd = f.Path
			}
			return resolvedConversationLaunch{
				CmdArgv: []string{cmd},
				Agent:   f.Name,
			}, nil
		}
	}

	if binPath, err := lookPath(agent); err == nil && binPath != "" {
		return resolvedConversationLaunch{
			CmdArgv: []string{binPath},
			Agent:   agent,
		}, nil
	}

	return resolvedConversationLaunch{}, fmt.Errorf(
		"agent CLI %q was not found on PATH and is not configured in %s; install it, configure [harness.%s], or choose \"auto\" or \"shell\"",
		agent, config.Path(), agent,
	)
}

func extractRPCError(msg map[string]any) (string, string, bool) {
	okVal, hasOK := msg["ok"].(bool)
	if hasOK && okVal {
		return "", "", false
	}
	errObj, _ := msg["error"].(map[string]any)
	code := stringField(errObj, "code")
	if code == "" {
		code = "rpc_error"
	}
	errMsg := stringField(errObj, "message")
	if errMsg == "" {
		errMsg = "coppice-server rejected the request"
	}
	return code, errMsg, true
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// A conversation can be a shell with no warden: only the operator opens
	// or drives one, never a pane or a lock-screen deny token.
	if !s.operatorOnly(w, r) {
		return
	}
	var req createConversationRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_json",
			"error": "The request body is not valid JSON.",
		})
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "new-conversation"
	}

	cwd, err := resolveConversationWorkspace(req.Workspace)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_workspace",
			"error": err.Error(),
		})
		return
	}

	launch, err := s.resolveConversationLaunch(req.Agent)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "agent_not_found",
			"error": err.Error(),
		})
		return
	}

	rpcReq := map[string]any{
		"cmd":   "pane.create",
		"label": title,
		"cwd":   cwd,
	}
	if kind := strings.ToLower(strings.TrimSpace(req.Kind)); kind == "headless" {
		rpcReq["kind"] = "headless"
		rpcReq["harness"] = launch.Agent
	} else {
		if launch.Harness != "" {
			rpcReq["harness"] = launch.Harness
		}
		if len(launch.CmdArgv) > 0 {
			rpcReq["cmd_argv"] = launch.CmdArgv
		}
	}

	msg, err := Call(r.Context(), s.opts.Dial, rpcReq)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":    false,
			"code":  "server_offline",
			"error": "coppice-server is not running. Start it with 'coppice server start' or launch via 'coppice web'.",
		})
		return
	}
	if code, errMsg, failed := extractRPCError(msg); failed {
		status := http.StatusBadRequest
		if code == "internal" || code == "server_closed" {
			status = http.StatusBadGateway
		}
		writeJSON(w, status, map[string]any{
			"ok":    false,
			"code":  code,
			"error": errMsg,
		})
		return
	}

	res, _ := msg["result"].(map[string]any)
	paneID := stringField(res, "pane", "id")
	label := stringField(res, "label")
	if label == "" {
		label = title
	}
	outCwd := stringField(res, "cwd")
	if outCwd == "" {
		outCwd = cwd
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"id":        paneID,
		"pane":      paneID,
		"label":     label,
		"cwd":       outCwd,
		"workspace": workspaceNameFromCwd(outCwd),
		"agent":     launch.Agent,
	})
}

func (s *Server) handleConversationMessage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// A conversation can be a shell with no warden: only the operator opens
	// or drives one, never a pane or a lock-screen deny token.
	if !s.operatorOnly(w, r) {
		return
	}
	paneID := strings.TrimSpace(r.PathValue("id"))
	if paneID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "missing_pane",
			"error": "conversation id is required",
		})
		return
	}
	var req sendMessageRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_json",
			"error": "The request body is not valid JSON.",
		})
		return
	}
	var cleanAttachments []string
	for _, raw := range req.Attachments {
		h := strings.TrimSpace(raw)
		if h == "" {
			continue
		}
		if !strings.HasPrefix(h, "media://sha256:") || !isStrictSHA256Hex(strings.TrimPrefix(h, "media://sha256:")) {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"code":  "invalid_attachment",
				"error": "attachment handles must have format media://sha256:<64-hex>",
			})
			return
		}
		cleanAttachments = append(cleanAttachments, h)
	}
	if strings.TrimSpace(req.Text) == "" && len(cleanAttachments) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "empty_message",
			"error": "message text or attachment is required",
		})
		return
	}

	sendText := req.Text
	if strings.TrimSpace(sendText) == "" && len(cleanAttachments) > 0 {
		sendText = "Inspect the attached image(s)."
	}
	var rpcReq map[string]any
	if strings.EqualFold(strings.TrimSpace(req.Kind), "headless") {
		rpcReq = map[string]any{
			"cmd":  "agent.prompt",
			"pane": paneID,
			"text": sendText,
		}
		if len(cleanAttachments) > 0 {
			rpcReq["attachments"] = cleanAttachments
		}
	} else {
		ptyText := sendText
		if len(cleanAttachments) > 0 {
			ptyText = ptyText + "\n" + strings.Join(cleanAttachments, " ")
		}
		rpcReq = map[string]any{
			"cmd":   "pane.send_text",
			"pane":  paneID,
			"text":  ptyText,
			"enter": true,
		}
	}

	msg, err := Call(r.Context(), s.opts.Dial, rpcReq)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":    false,
			"code":  "server_offline",
			"error": "coppice-server is not running. Start it with 'coppice server start' or launch via 'coppice web'.",
		})
		return
	}
	if code, errMsg, failed := extractRPCError(msg); failed {
		status := http.StatusBadRequest
		if code == "pane_closed" || code == "no_such_pane" {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{
			"ok":    false,
			"code":  code,
			"error": errMsg,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"pane": paneID,
	})
}
