package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opendaisugi/coppice/internal/willow"
)

// ConversationState is the canonical conversation view object shared across
// Workbench, Approvals, Fleet, and Canopy.
type ConversationState struct {
	ID              string            `json:"id"`
	Title           string            `json:"title"`
	Agent           string            `json:"agent"`
	Workspace       string            `json:"workspace"`
	Cwd             string            `json:"cwd,omitempty"`
	State           string            `json:"state"` // working | needs_you | idle | done | failed
	Mode            string            `json:"mode,omitempty"`
	Kind            string            `json:"kind,omitempty"`
	Warden          string            `json:"warden,omitempty"`
	AgeSec          int64             `json:"age_sec,omitempty"`
	ContextPct      int               `json:"context_pct"`
	LastMessage     string            `json:"last_message,omitempty"`
	Transcript      []TranscriptEntry `json:"transcript,omitempty"`
	PendingApproval *ApprovalState    `json:"pending_approval,omitempty"`
}

// TranscriptEntry is one structured conversation turn for headless sessions.
type TranscriptEntry struct {
	Role string `json:"role"`
	Text string `json:"text"`
	At   string `json:"at,omitempty"`
}

// ApprovalState is one pending warden approval surfaced inline in Workbench
// and in the cross-conversation Approvals view.
type ApprovalState struct {
	ID                string  `json:"id"`
	ToolUseID         string  `json:"tool_use_id"`
	ConversationID    string  `json:"conversation_id"`
	ConversationTitle string  `json:"conversation_title"`
	Workspace         string  `json:"workspace"`
	Agent             string  `json:"agent"`
	Tool              string  `json:"tool"`
	Summary           string  `json:"summary"`
	Command           string  `json:"command,omitempty"`
	Diff              string  `json:"diff,omitempty"`
	Tier              string  `json:"tier"`
	Holder            string  `json:"holder,omitempty"`
	Deadline          float64 `json:"deadline,omitempty"`
	ActionDigest      string  `json:"action_digest"`
}

// WorkspaceState groups conversations by project directory / repository.
type WorkspaceState struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Path            string   `json:"path,omitempty"`
	ActiveCount     int      `json:"active_count"`
	NeedsYouCount   int      `json:"needs_you_count"`
	ConversationIDs []string `json:"conversation_ids"`
}

// PairingState describes safe pairing info (never containing secret tokens).
type PairingState struct {
	URL           string `json:"url"`
	QREndpoint    string `json:"qr_endpoint"`
	Tailscale     bool   `json:"tailscale"`
	TailscaleHTTP bool   `json:"tailscale_http"`
	TailscaleCmd  string `json:"tailscale_cmd"`
	TokenRequired bool   `json:"token_required"`
}

// UnifiedState is the payload returned by GET /api/state.
type UnifiedState struct {
	Revision      uint64              `json:"revision"`
	Hostname      string              `json:"hostname"`
	ServerOnline  bool                `json:"server_online"`
	ServerError   string              `json:"server_error,omitempty"`
	Conversations []ConversationState `json:"conversations"`
	Approvals     []ApprovalState     `json:"approvals"`
	Rooms         []willow.RoomInfo   `json:"rooms"`
	Workspaces    []WorkspaceState    `json:"workspaces"`
	HostHealth    HostHealth          `json:"host_health"`
	Pairing       PairingState        `json:"pairing"`
}

// ApprovalActionDigest computes a deterministic short SHA-256 digest binding an
// approval decision to the exact ask id, tool, summary, and tier.
func ApprovalActionDigest(id, tool, summary, tier string) string {
	sum := sha256.Sum256([]byte(id + "|" + tool + "|" + summary + "|" + tier))
	return hex.EncodeToString(sum[:8])
}

func normalizeConversationState(raw string, hasAsk bool) string {
	if hasAsk {
		return "needs_you"
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "blocked", "needs_you", "waiting", "approval":
		return "needs_you"
	case "working", "running", "active", "thinking", "busy", "live":
		return "working"
	case "done", "exited", "completed", "ended":
		return "done"
	case "failed", "error", "crashed":
		return "failed"
	default:
		return "idle"
	}
}

func workspaceNameFromCwd(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return "workspace"
	}
	base := filepath.Base(filepath.Clean(cwd))
	if base == "" || base == "." || base == "/" {
		return cwd
	}
	return base
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func floatField(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		case int64:
			return float64(v)
		}
	}
	return 0
}

func extractTranscript(m map[string]any) []TranscriptEntry {
	rawList, ok := m["transcript"].([]any)
	if !ok || len(rawList) == 0 {
		return nil
	}
	out := make([]TranscriptEntry, 0, len(rawList))
	for _, item := range rawList {
		row, _ := item.(map[string]any)
		if row == nil {
			continue
		}
		text := stringField(row, "text", "content", "body")
		if text == "" {
			continue
		}
		role := stringField(row, "role", "author")
		if role == "" {
			role = "agent"
		}
		out = append(out, TranscriptEntry{
			Role: role,
			Text: text,
			At:   stringField(row, "at", "ts"),
		})
	}
	return out
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rev := s.rev.Add(1)

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "localhost"
	}

	paneRows := map[string]map[string]any{}
	paneOrder := []string{}
	serverOnline := true
	serverErr := ""

	if msg, err := Call(r.Context(), s.opts.Dial, map[string]any{"cmd": "pane.list"}); err != nil {
		serverOnline = false
		serverErr = "coppice-server did not answer. Run coppice server status."
	} else if res, ok := msg["result"].(map[string]any); ok {
		if list, ok := res["panes"].([]any); ok {
			for _, raw := range list {
				row, _ := raw.(map[string]any)
				id := stringField(row, "id", "pane")
				if id == "" {
					continue
				}
				paneRows[id] = row
				paneOrder = append(paneOrder, id)
			}
		}
	}

	agentRows := map[string]map[string]any{}
	if serverOnline {
		if msg, err := Call(r.Context(), s.opts.Dial, map[string]any{"cmd": "agent.list"}); err == nil {
			if res, ok := msg["result"].(map[string]any); ok {
				if list, ok := res["agents"].([]any); ok {
					for _, raw := range list {
						row, _ := raw.(map[string]any)
						id := stringField(row, "pane", "id")
						if id == "" {
							continue
						}
						agentRows[id] = row
						if _, exists := paneRows[id]; !exists {
							paneOrder = append(paneOrder, id)
						}
					}
				}
			}
		}
	}

	conversations := make([]ConversationState, 0, len(paneOrder))
	approvals := make([]ApprovalState, 0)
	wsMap := map[string]*WorkspaceState{}

	for _, id := range paneOrder {
		p := paneRows[id]
		a := agentRows[id]

		title := stringField(a, "label", "title")
		if title == "" {
			title = stringField(p, "label", "title", "name")
		}
		if title == "" {
			title = id
		}

		agentName := stringField(a, "agent", "kind", "harness", "backend")
		if agentName == "" {
			agentName = stringField(p, "agent", "kind", "command")
		}
		if agentName == "" {
			agentName = "shell"
		}

		cwd := stringField(a, "cwd", "dir")
		if cwd == "" {
			cwd = stringField(p, "cwd", "dir")
		}
		wsName := stringField(a, "workspace")
		if wsName == "" {
			wsName = stringField(p, "workspace")
		}
		if wsName == "" {
			wsName = workspaceNameFromCwd(cwd)
		}

		var pending *ApprovalState
		if a != nil {
			if ask, ok := a["ask"].(map[string]any); ok && ask != nil {
				askID := stringField(ask, "id", "tool_use_id")
				if askID != "" {
					tool := stringField(ask, "tool")
					summary := stringField(ask, "summary", "reason")
					tier := stringField(ask, "tier")
					if tier == "" {
						tier = TierUndoable
					}
					cmdStr := stringField(ask, "command", "summary")
					ap := ApprovalState{
						ID:                askID,
						ToolUseID:         askID,
						ConversationID:    id,
						ConversationTitle: title,
						Workspace:         wsName,
						Agent:             agentName,
						Tool:              tool,
						Summary:           summary,
						Command:           cmdStr,
						Diff:              stringField(ask, "diff", "preview"),
						Tier:              tier,
						Holder:            stringField(ask, "holder"),
						Deadline:          floatField(ask, "deadline"),
						ActionDigest:      ApprovalActionDigest(askID, tool, summary, tier),
					}
					pending = &ap
					approvals = append(approvals, ap)
				}
			}
		}

		rawState := stringField(a, "state")
		if rawState == "" {
			rawState = stringField(p, "state")
		}
		state := normalizeConversationState(rawState, pending != nil)

		ctxPct := int(floatField(a, "context_pct", "ctx_pct"))
		if ctxPct == 0 {
			ctxPct = int(floatField(p, "context_pct", "ctx_pct"))
		}
		if ctxPct < 0 {
			ctxPct = 0
		}
		if ctxPct > 100 {
			ctxPct = 100
		}

		ageSec := int64(floatField(a, "age_sec"))
		if ageSec == 0 {
			ageSec = int64(floatField(p, "age_sec"))
		}

		wardenMode := stringField(a, "warden")
		if wardenMode == "" {
			wardenMode = stringField(p, "warden")
		}
		if wardenMode == "" {
			wardenMode = "enforce"
		}

		lastMsg := stringField(a, "last_message", "summary")
		if lastMsg == "" {
			lastMsg = stringField(p, "last_message", "summary")
		}
		transcript := extractTranscript(a)
		if len(transcript) == 0 {
			transcript = extractTranscript(p)
		}

		conv := ConversationState{
			ID:              id,
			Title:           title,
			Agent:           agentName,
			Workspace:       wsName,
			Cwd:             cwd,
			State:           state,
			Mode:            stringField(p, "mode"),
			Kind:            stringField(p, "kind"),
			Warden:          wardenMode,
			AgeSec:          ageSec,
			ContextPct:      ctxPct,
			LastMessage:     lastMsg,
			Transcript:      transcript,
			PendingApproval: pending,
		}
		conversations = append(conversations, conv)

		wsKey := strings.ToLower(wsName)
		ws, ok := wsMap[wsKey]
		if !ok {
			ws = &WorkspaceState{
				ID:              wsKey,
				Name:            wsName,
				Path:            cwd,
				ConversationIDs: []string{},
			}
			wsMap[wsKey] = ws
		}
		ws.ConversationIDs = append(ws.ConversationIDs, id)
		if state == "working" || state == "needs_you" {
			ws.ActiveCount++
		}
		if state == "needs_you" {
			ws.NeedsYouCount++
		}
	}

	workspaces := make([]WorkspaceState, 0, len(wsMap))
	for _, ws := range wsMap {
		workspaces = append(workspaces, *ws)
	}
	sort.Slice(workspaces, func(i, j int) bool {
		return workspaces[i].Name < workspaces[j].Name
	})

	rooms := []willow.RoomInfo{}
	if listed, err := s.listWillowRooms(); err == nil && listed != nil {
		rooms = listed
	}

	tailscaleCmd := "coppice web serve --tls tailscale --qr"
	if s.opts.TailscaleHTTP {
		tailscaleCmd = "coppice web serve --bind-tailscale-http --listen <tailscale-ip>:9443 --qr"
	}

	out := UnifiedState{
		Revision:      rev,
		Hostname:      hostname,
		ServerOnline:  serverOnline,
		ServerError:   serverErr,
		Conversations: conversations,
		Approvals:     approvals,
		Rooms:         rooms,
		Workspaces:    workspaces,
		HostHealth:    ReadHostHealth("/"),
		Pairing: PairingState{
			URL:           s.publicPairingURL(r),
			QREndpoint:    "/api/qr.svg",
			Tailscale:     s.opts.Tailscale,
			TailscaleHTTP: s.opts.TailscaleHTTP,
			TailscaleCmd:  tailscaleCmd,
			TokenRequired: true,
		},
	}
	writeJSON(w, http.StatusOK, out)
}
