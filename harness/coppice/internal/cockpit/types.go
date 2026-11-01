// Package cockpit implements the local-first live Agent Bus HTTP + SSE server
// and embedded multi-skin command UI for coppice.
package cockpit

import "time"

// Snapshot is the canonical telemetry and control state streamed over /api/state
// and /api/events.
type Snapshot struct {
	Mode             string              `json:"mode"`
	Timestamp        time.Time           `json:"timestamp"`
	Hostname         string              `json:"hostname"`
	UptimeSec        int64               `json:"uptime_sec"`
	AuthRequired     bool                `json:"auth_required"`
	Adapters         []string            `json:"adapters"`
	Observers        []ObserverStatus    `json:"observers"`
	Host             HostHealth          `json:"host"`
	Pulse            *PulseSnapshot      `json:"pulse,omitempty"`
	SiteHealth       *SiteCheckinSummary `json:"site_health,omitempty"`
	RecentCommits    []GitCommit         `json:"recent_commits"`
	Controls         ControlState        `json:"controls"`
	Audit            []AuditEntry        `json:"audit"`
	Pairing          PairingInfo         `json:"pairing"`
	StewardReady     bool                `json:"steward_ready"`
	StewardBackends  []string            `json:"steward_backends"`
	StewardTurnCount int                 `json:"steward_turn_count"`
}

// SiteCheckinSummary holds the parsed morning health check for hosted domains.
type SiteCheckinSummary struct {
	CheckedAt  string             `json:"checked_at"`
	Total      int                `json:"total"`
	Green      int                `json:"green"`
	Degraded   int                `json:"degraded"`
	MinTLSDays float64            `json:"min_tls_days"`
	Domains    []SiteDomainHealth `json:"domains"`
}

// SiteDomainHealth summarizes one domain from site-checkin.json.
type SiteDomainHealth struct {
	Domain       string  `json:"domain"`
	OK           bool    `json:"ok"`
	TLSDays      float64 `json:"tls_days"`
	HomeStatus   int     `json:"home_status"`
	BotsOK       bool    `json:"bots_ok"`
	StandardOK   bool    `json:"standard_ok"`
}

// TrellisItem describes one study primer / course found in the Trellis directory.
type TrellisItem struct {
	Name    string `json:"name"`
	File    string `json:"file"`
	SizeKB  int64  `json:"size_kb"`
	Updated string `json:"updated"`
	Href    string `json:"href,omitempty"`
}

// ObserverStatus is a read-only summary from a registered external harness
// observer such as the hermes SQLite state observer.
type ObserverStatus struct {
	Name         string  `json:"name"`
	ReadOnly     bool    `json:"read_only"`
	Available    bool    `json:"available"`
	Status       string  `json:"status"`
	SessionID    string  `json:"session_id,omitempty"`
	MessageCount int     `json:"message_count"`
	LastRole     string  `json:"last_role,omitempty"`
	LastAt       float64 `json:"last_at,omitempty"`
	Note         string  `json:"note,omitempty"`
}

// HostHealth holds live host resource metrics read directly from Linux /proc
// and statfs without spawning subprocesses.
type HostHealth struct {
	CPUCores     int     `json:"cpu_cores"`
	Load1        float64 `json:"load_1"`
	Load5        float64 `json:"load_5"`
	Load15       float64 `json:"load_15"`
	MemTotalMB   int64   `json:"mem_total_mb"`
	MemUsedMB    int64   `json:"mem_used_mb"`
	MemAvailMB   int64   `json:"mem_avail_mb"`
	MemUsedPct   int     `json:"mem_used_pct"`
	DiskTotalGB  float64 `json:"disk_total_gb"`
	DiskFreeGB   float64 `json:"disk_free_gb"`
	DiskUsedPct  int     `json:"disk_used_pct"`
	RunningProcs int     `json:"running_procs"`
	TotalProcs   int     `json:"total_procs"`
	UptimeSec    int64   `json:"uptime_sec"`
}

// PulseSnapshot mirrors the structured workshop-pulse JSON snapshot when available.
type PulseSnapshot struct {
	Title       string        `json:"title"`
	GeneratedAt string        `json:"generated_at"`
	AsOf        string        `json:"as_of"`
	Summary     PulseSummary  `json:"summary"`
	Pillars     []PulsePillar `json:"pillars"`
	Entities    []PulseEntity `json:"entities"`
	Repos       []PulseRepo   `json:"repos"`
}

// PulseSummary holds aggregate counts from pulse.json.
type PulseSummary struct {
	Entities          int `json:"entities"`
	Pillars           int `json:"pillars"`
	AvgProgress       int `json:"avg_progress"`
	Ready             int `json:"ready"`
	OwnerCalls        int `json:"owner_calls"`
	OwnerGates        int `json:"owner_gates"`
	ReposScanned      int `json:"repos_scanned"`
	ReposTouchedToday int `json:"repos_touched_today"`
	ReposDirty        int `json:"repos_dirty"`
	LivePreviews      int `json:"live_previews"`
	LiveDomains       int `json:"live_domains"`
}

// PulsePillar describes one venture pillar / factory lane.
type PulsePillar struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"short_name"`
	Color     string `json:"color"`
	DarkColor string `json:"dark_color"`
	NorthStar string `json:"north_star"`
	Order     int    `json:"order"`
}

// PulseEntity describes one workshop lead, venture, or consultant entity.
type PulseEntity struct {
	ID            int           `json:"id"`
	Slug          string        `json:"slug"`
	Name          string        `json:"name"`
	Category      string        `json:"category"`
	Pillar        string        `json:"pillar"`
	ProgressPct   int           `json:"progress_pct"`
	NorthStar     string        `json:"north_star"`
	LatestShipped string        `json:"latest_shipped"`
	OwnerCall     string        `json:"owner_call"`
	Role          string        `json:"role"`
	Status        string        `json:"status"`
	StatusLabel   string        `json:"status_label"`
	PriorityTier  string        `json:"priority_tier"`
	DomainOrRepo  string        `json:"domain_or_repo"`
	TodayWins     []string      `json:"today_wins,omitempty"`
	P0            []string      `json:"p0,omitempty"`
	OwnerGates    []string      `json:"owner_gates,omitempty"`
	PreviewLinks  []PreviewLink `json:"preview_links,omitempty"`
}

// PreviewLink is a clickable preview link for an entity.
type PreviewLink struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}

// PulseRepo describes a scanned git repository from pulse.json.
type PulseRepo struct {
	Name       string `json:"name"`
	Branch     string `json:"branch"`
	SHA        string `json:"sha"`
	CommitDate string `json:"commit_date"`
	CommitTS   int64  `json:"commit_ts"`
	Subject    string `json:"subject"`
	DirtyFiles int    `json:"dirty_files"`
	Worktrees  int    `json:"worktrees"`
}

// GitCommit is a recent git commit across tracked local repositories.
type GitCommit struct {
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	SHA        string `json:"sha"`
	Subject    string `json:"subject"`
	CommitDate string `json:"commit_date"`
	CommitTS   int64  `json:"commit_ts"`
	DirtyFiles int    `json:"dirty_files"`
}

// ControlState holds live operator control state mutated via safe allowlisted
// POST /api/action calls.
type ControlState struct {
	PinnedTasks  []string      `json:"pinned_tasks"`
	PausedLanes  []string      `json:"paused_lanes"`
	ActiveSkin   string        `json:"active_skin"`
	StewardNotes []StewardNote `json:"steward_notes"`
}

// StewardNote is a timestamped operator note sent to the Steward feed.
type StewardNote struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

// AuditEntry records every accepted or rejected operator action in the ring buffer.
type AuditEntry struct {
	Seq       int64     `json:"seq"`
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	Target    string    `json:"target,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	Accepted  bool      `json:"accepted"`
	Source    string    `json:"source,omitempty"`
}

// ActionRequest is the JSON payload accepted by POST /api/action.
type ActionRequest struct {
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Lane   string `json:"lane,omitempty"`
	Task   string `json:"task,omitempty"`
	Note   string `json:"note,omitempty"`
	Skin   string `json:"skin,omitempty"`
}

// ActionResponse is returned by POST /api/action.
type ActionResponse struct {
	OK       bool         `json:"ok"`
	Error    string       `json:"error,omitempty"`
	Entry    AuditEntry   `json:"entry"`
	Controls ControlState `json:"controls"`
}

// PairingInfo provides local and Tailscale mobile pairing details.
type PairingInfo struct {
	URL           string `json:"url"`
	Tailscale     bool   `json:"tailscale"`
	TailscaleHTTP bool   `json:"tailscale_http"`
	TailscaleCmd  string `json:"tailscale_cmd"`
	QREndpoint    string `json:"qr_endpoint"`
	TokenRequired bool   `json:"token_required"`
}

// LoginRequest is the JSON payload accepted by POST /api/login.
type LoginRequest struct {
	Token string `json:"token"`
}

// LoginResponse is returned by POST /api/login.
type LoginResponse struct {
	OK            bool   `json:"ok"`
	Authenticated bool   `json:"authenticated"`
	Error         string `json:"error,omitempty"`
}

// StewardChatRequest is the JSON payload accepted by POST /api/steward.
type StewardChatRequest struct {
	Message     string `json:"message"`
	Backend     string `json:"backend,omitempty"`
	Repo        string `json:"repo,omitempty"`
	QuickAction string `json:"quick_action,omitempty"`
	Target      string `json:"target,omitempty"`
	Async       bool   `json:"async,omitempty"`
}

// StewardTurn represents one user-to-steward interaction persisted in JSONL.
type StewardTurn struct {
	ID          string    `json:"id"`
	Timestamp   time.Time `json:"timestamp"`
	Message     string    `json:"message"`
	Reply       string    `json:"reply,omitempty"`
	Backend     string    `json:"backend"`
	BackendUsed string    `json:"backend_used,omitempty"`
	Model       string    `json:"model,omitempty"`
	Repo        string    `json:"repo,omitempty"`
	QuickAction string    `json:"quick_action,omitempty"`
	Status      string    `json:"status"` // "running" | "done" | "error"
	Error       string    `json:"error,omitempty"`
	DurationMS  int64     `json:"duration_ms,omitempty"`
	PandoLogged bool      `json:"pando_logged"`
}

// StewardStreamEvent is broadcast over SSE as `event: steward_turn`.
type StewardStreamEvent struct {
	Phase string      `json:"phase"` // "start" | "delta" | "done" | "error"
	Delta string      `json:"delta,omitempty"`
	Turn  StewardTurn `json:"turn"`
}

// StewardPostResponse is returned by POST /api/steward.
type StewardPostResponse struct {
	OK    bool        `json:"ok"`
	Error string      `json:"error,omitempty"`
	Turn  StewardTurn `json:"turn"`
}

// StewardHistoryResponse is returned by GET /api/steward/history.
type StewardHistoryResponse struct {
	OK             bool          `json:"ok"`
	DefaultBackend string        `json:"default_backend"`
	Backends       []string      `json:"backends"`
	Turns          []StewardTurn `json:"turns"`
}
