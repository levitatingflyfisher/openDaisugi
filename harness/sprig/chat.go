package sprig

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// runChatSubcommand handles `sprig chat [name]` and `sprig resume [id] [--pick]`.
func (c *CLI) runChatSubcommand(subcmd string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Separate flags and optional positional name/id.
	var flags []string
	var pos []string
	pickFlag := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if a == "--pick" || a == "-pick" {
			pickFlag = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			// Preserve value argument for known non-bool flags.
			if !strings.Contains(a, "=") && i+1 < len(args) && flagTakesValue(a) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}

	sessDir := extractFlagValue(flags, "--session-dir")
	if sessDir == "" {
		sessDir = DefaultSessionDir()
	}

	var targetID string
	var title string
	if subcmd == "resume" {
		if len(pos) > 0 {
			targetID = pos[0]
		} else {
			cwd, _ := os.Getwd()
			if pickFlag {
				sessions, err := ListSessions(sessDir)
				if err != nil {
					fmt.Fprintln(stderr, "sprig resume:", err)
					return 1
				}
				if len(sessions) == 0 {
					fmt.Fprintln(stderr, "sprig resume: no saved sessions found. Start one with: sprig chat")
					return 1
				}
				shown := sessions
				if len(shown) > 9 {
					shown = shown[:9]
				}
				for i, s := range shown {
					label := s.Title
					if label == "" {
						label = filepath.Base(s.Cwd)
					}
					fmt.Fprintf(stderr, "  %d) %s  [%s]  %s (%d turns)\n", i+1, shortSessionID(s.ID), s.Backend, label, s.Turns)
				}
				fmt.Fprint(stderr, "Pick session [1]: ")
				sc := bufio.NewScanner(stdin)
				choice := 1
				if sc.Scan() {
					line := strings.TrimSpace(sc.Text())
					if line != "" {
						if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(shown) {
							choice = n
						} else {
							fmt.Fprintf(stderr, "sprig resume: invalid selection %q\n", line)
							return 2
						}
					}
				}
				targetID = shown[choice-1].ID
			} else {
				latest, ok, err := LatestSessionForCwd(sessDir, cwd)
				if err != nil {
					fmt.Fprintln(stderr, "sprig resume:", err)
					return 1
				}
				if !ok {
					fmt.Fprintln(stderr, "sprig resume: no saved sessions found. Start one with: sprig chat")
					return 1
				}
				targetID = latest.ID
			}
		}
		if _, err := os.Stat(filepath.Join(sessDir, targetID+".jsonl")); err != nil {
			fmt.Fprintf(stderr, "sprig resume: session %q not found in %s\n", targetID, sessDir)
			return 1
		}
	} else {
		if len(pos) > 0 {
			title = strings.Join(pos, " ")
		}
		targetID = extractFlagValue(flags, "--session")
		if targetID == "" {
			targetID = defaultSessionID()
		}
	}

	// Best-effort registration with coppice-server if reachable.
	sock := defaultCoppiceSocket(os.Getenv)
	registered := registerChatWithCoppice(sock, targetID, title)
	if c.stderrIsTTY(stderr) && !hasBoolFlag(flags, "-s", "--silent") && !hasBoolFlag(flags, "--json") {
		if registered {
			fmt.Fprintf(stderr, "sprig: conversation %s registered with coppice-server\n", shortSessionID(targetID))
		} else {
			fmt.Fprintf(stderr, "sprig: local session %s (%s) · type /help or /exit\n", shortSessionID(targetID), sessDir)
		}
	}

	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	isResume := subcmd == "resume"
	turn := 0
	for {
		if c.stderrIsTTY(stderr) {
			fmt.Fprint(stderr, "you> ")
		}
		if !sc.Scan() {
			break
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		switch {
		case line == "/exit" || line == "/quit":
			return 0
		case line == "/help":
			fmt.Fprintln(stderr, "Chat commands: /session (show id), /history (show turns), /exit (leave)")
			continue
		case line == "/session":
			fmt.Fprintf(stdout, "%s\n", targetID)
			continue
		case line == "/history":
			entries, err := HeadPath(filepath.Join(sessDir, targetID+".jsonl"))
			if err != nil {
				fmt.Fprintln(stderr, "sprig chat: no history yet")
			} else {
				for _, m := range HistoryFromEntries(entries) {
					fmt.Fprintf(stdout, "[%s] %s\n", m.Role, truncateRunes(strings.TrimSpace(m.Text), 120))
				}
			}
			continue
		}

		runArgs := append([]string(nil), flags...)
		if extractFlagValue(runArgs, "--session-dir") == "" {
			runArgs = append(runArgs, "--session-dir", sessDir)
		}
		if isResume || turn > 0 {
			runArgs = append(runArgs, "--resume", targetID)
		} else {
			if extractFlagValue(runArgs, "--session") == "" {
				runArgs = append(runArgs, "--session", targetID)
			}
		}
		if title != "" && !isResume && turn == 0 {
			runArgs = append(runArgs, "--title", title)
		}
		runArgs = append(runArgs, "--", line)
		code := c.runOneShot(runArgs, strings.NewReader(""), stdout, stderr, true)
		if code != 0 && code != 3 {
			// Keep the interactive session alive after a turn error on TTY,
			// or exit non-zero on scripted non-TTY input.
			if !c.stdinIsTTY(stdin) {
				return code
			}
		}
		turn++
	}
	return 0
}

func registerChatWithCoppice(sock, sessionID, title string) bool {
	if sock == "" {
		return false
	}
	conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(150 * time.Millisecond))
	cwd, _ := os.Getwd()
	req := map[string]any{
		"id":         "sprig-reg",
		"cmd":        "session.register",
		"session_id": sessionID,
		"title":      title,
		"cwd":        cwd,
		"harness":    "sprig",
	}
	b, err := json.Marshal(req)
	if err != nil {
		return false
	}
	_, err = conn.Write(append(b, '\n'))
	return err == nil
}

func shortSessionID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func flagTakesValue(f string) bool {
	switch f {
	case "--route", "-route", "--wire", "-wire", "-m", "--model", "-model",
		"--profile", "-profile", "--persona", "--max-turns", "--max-tokens",
		"--context-ceiling", "--max-context-tokens", "--soft-compact-tokens",
		"--thinking-level", "--cached-content", "--hooks-config",
		"--attach", "--attach-b64", "--skill-dir", "--skills-dir",
		"--warden-cmd", "--warden-narrow", "--session-dir", "--session", "--resume", "--tools",
		"--system-file", "--key-fd", "--base-url", "--tree-cmd", "--spawn-keys-fd",
		"--mcp-config", "--step-timeout", "--scrub-env", "--pando", "--pando-store",
		"--pando-line", "--room", "--title":
		return true
	}
	return false
}

func extractFlagValue(args []string, name string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == name && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], name+"=") {
			return strings.TrimPrefix(args[i], name+"=")
		}
	}
	return ""
}

func hasBoolFlag(args []string, names ...string) bool {
	for _, a := range args {
		for _, n := range names {
			if a == n || a == n+"=true" {
				return true
			}
		}
	}
	return false
}
