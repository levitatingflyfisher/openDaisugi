package cockpit

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/opendaisugi/coppice/internal/willow"
)

const (
	defaultPollInterval  = 2 * time.Second
	maxActionBodyBytes   = 16 * 1024
	maxStewardBodyBytes  = 32 * 1024
	maxConcurrentSteward = 4
	sessionCookieName    = "coppice_cockpit_session"
)

type sseFrame struct {
	event   string
	payload []byte
}

type sseSubscriber struct {
	ch     chan sseFrame
	authed bool
}

// ServerConfig configures the live HTTP + SSE cockpit server.
type ServerConfig struct {
	Collector            *Collector
	Actions              *ActionStore
	StewardRunner        StewardRunner
	StewardStore         *StewardStore
	StateDir             string
	PandoLogger          PandoLogger
	StewardTimeout       time.Duration
	DefaultBackend       string
	Token                string
	PollInterval         time.Duration
	PairingURL           string
	Tailscale            bool
	TailscaleHTTP        bool
	TailscaleAutoSession bool
	StaticFS             fs.FS
	WillowRoomsRoot      string
	WillowResponder      *willow.Responder
}

// Server serves the live Agent Bus API (/api/state, /api/events, /api/action,
// /api/login, /api/steward, /api/steward/history, /api/qr.svg) and the embedded
// modular Phone Steward + Command HUD UI.
type Server struct {
	collector            *Collector
	actions              *ActionStore
	steward              StewardRunner
	stewardStore         *StewardStore
	pandoLogger          PandoLogger
	stewardTimeout       time.Duration
	defaultBackend       string
	token                string
	cookieMAC            string
	pollInterval         time.Duration
	pairingURL           string
	tailscale            bool
	tailscaleHTTP        bool
	tailscaleAutoSession bool
	staticFS             fs.FS
	willowAPI            *willow.API

	mu         sync.RWMutex
	latest     Snapshot
	subs       map[*sseSubscriber]struct{}
	closed     bool
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	asyncWG    sync.WaitGroup
	stewardSem chan struct{}
	mux        *http.ServeMux
}

// NewServer creates a running Server whose background poller broadcasts live
// telemetry snapshots to connected SSE clients. Call Close to stop polling.
func NewServer(cfg ServerConfig) *Server {
	if cfg.Collector == nil {
		cfg.Collector = NewCollector(CollectorConfig{})
	}
	if cfg.Actions == nil {
		cfg.Actions = NewActionStore()
	}
	if cfg.StewardRunner == nil {
		cfg.StewardRunner = NewExecStewardRunner()
	}
	if cfg.StewardStore == nil {
		cfg.StewardStore = NewStewardStore(cfg.StateDir)
	}
	if cfg.PandoLogger == nil {
		cfg.PandoLogger = DefaultPandoLogger
	}
	if cfg.StewardTimeout <= 0 {
		cfg.StewardTimeout = defaultStewardTimeout
	}
	defaultBackend := NormalizeStewardBackend(cfg.DefaultBackend)
	if defaultBackend == "" {
		defaultBackend = "auto"
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.StaticFS == nil {
		cfg.StaticFS = EmbeddedUI()
	}

	tok := strings.TrimSpace(cfg.Token)
	cookieMAC := ""
	if tok != "" {
		mac := hmac.New(sha256.New, []byte(tok))
		_, _ = mac.Write([]byte("coppice-cockpit-session-v1"))
		cookieMAC = hex.EncodeToString(mac.Sum(nil))
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		collector:            cfg.Collector,
		actions:              cfg.Actions,
		steward:              cfg.StewardRunner,
		stewardStore:         cfg.StewardStore,
		pandoLogger:          cfg.PandoLogger,
		stewardTimeout:       cfg.StewardTimeout,
		defaultBackend:       defaultBackend,
		token:                tok,
		cookieMAC:            cookieMAC,
		pollInterval:         cfg.PollInterval,
		pairingURL:           strings.TrimSpace(cfg.PairingURL),
		tailscale:            cfg.Tailscale,
		tailscaleHTTP:        cfg.TailscaleHTTP,
		tailscaleAutoSession: cfg.TailscaleAutoSession,
		staticFS:             cfg.StaticFS,
		subs:                 make(map[*sseSubscriber]struct{}),
		ctx:                  ctx,
		cancel:               cancel,
		done:                 make(chan struct{}),
		stewardSem:           make(chan struct{}, maxConcurrentSteward),
		mux:                  http.NewServeMux(),
	}

	s.willowAPI = &willow.API{
		RoomsRoot: strings.TrimSpace(cfg.WillowRoomsRoot),
		OnMutate: func(_ string) {
			s.refreshWillowRooms()
		},
	}
	if cfg.WillowResponder != nil {
		resp := cfg.WillowResponder
		s.willowAPI.OnPost = func(_ string, roomDir string, ev willow.RoomEvent) {
			resp.HandleEventAsync(roomDir, ev)
		}
	}

	s.registerRoutes()
	s.refresh(ctx)
	go s.pollLoop(ctx)
	return s
}

// Handler returns the HTTP handler for the cockpit server.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		s.mux.ServeHTTP(w, r)
	})
}

// Close stops background telemetry polling, waits for async steward turns, and
// closes active subscriber channels.
func (s *Server) Close() {
	s.cancel()
	<-s.done
	s.asyncWG.Wait()

	s.mu.Lock()
	if !s.closed {
		s.closed = true
		for sub := range s.subs {
			close(sub.ch)
			delete(s.subs, sub)
		}
	}
	s.mu.Unlock()
}

// SetPairingURL updates the pairing URL surfaced in /api/state and /api/qr.svg.
func (s *Server) SetPairingURL(u string) {
	s.mu.Lock()
	s.pairingURL = strings.TrimSpace(u)
	s.latest.Pairing = s.pairingInfoLocked()
	s.mu.Unlock()
}

// Snapshot returns the latest collected Snapshot merged with current controls.
func (s *Server) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap := s.latest
	snap.AuthRequired = s.token != ""
	snap.Controls = s.actions.Controls()
	snap.Audit = s.actions.Audit()
	snap.Pairing = s.pairingInfoLocked()
	snap.StewardReady = s.steward != nil
	snap.StewardBackends = append([]string(nil), allowedStewardBackends...)
	snap.StewardTurnCount = s.stewardStore.Count()
	if snap.WillowRooms == nil {
		snap.WillowRooms = []willow.RoomInfo{}
	}
	return snap
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/events", s.handleEvents)
	s.mux.HandleFunc("/api/action", s.handleAction)
	s.mux.HandleFunc("/api/login", s.handleLogin)
	s.mux.HandleFunc("/api/logout", s.handleLogout)
	s.mux.HandleFunc("/api/steward", s.handleSteward)
	s.mux.HandleFunc("GET /api/steward/history", s.handleStewardHistory)
	s.mux.HandleFunc("GET /api/qr.svg", s.handleQRSVG)
	s.registerWillowRoutes()
	s.mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) pollLoop(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refresh(ctx)
		}
	}
}

func (s *Server) refresh(ctx context.Context) Snapshot {
	snap := s.collector.Collect(ctx)
	rooms := s.listWillowRooms()
	s.mu.Lock()
	snap.AuthRequired = s.token != ""
	snap.Controls = s.actions.Controls()
	snap.Audit = s.actions.Audit()
	snap.Pairing = s.pairingInfoLocked()
	snap.StewardReady = s.steward != nil
	snap.StewardBackends = append([]string(nil), allowedStewardBackends...)
	snap.StewardTurnCount = s.stewardStore.Count()
	snap.WillowRooms = rooms
	s.latest = snap
	s.mu.Unlock()

	s.broadcastSnapshot(snap)
	return snap
}

func (s *Server) broadcastSnapshot(snap Snapshot) {
	payload, err := json.Marshal(snap)
	if err != nil {
		return
	}
	s.broadcastFrame(sseFrame{event: "snapshot", payload: payload}, false)
}

func (s *Server) broadcastStewardEvent(ev StewardStreamEvent) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	// Require authenticated SSE channel when server auth is enabled.
	s.broadcastFrame(sseFrame{event: "steward_turn", payload: payload}, s.token != "")
}

func (s *Server) broadcastFrame(frame sseFrame, authedOnly bool) {
	s.mu.RLock()
	for sub := range s.subs {
		if authedOnly && !sub.authed {
			continue
		}
		select {
		case sub.ch <- frame:
		default:
			// Drop stale frame if slow client has not drained yet.
		}
	}
	s.mu.RUnlock()
}

func (s *Server) subscribe(authed bool) (*sseSubscriber, func()) {
	sub := &sseSubscriber{
		ch:     make(chan sseFrame, 24),
		authed: authed,
	}
	s.mu.Lock()
	if s.closed {
		close(sub.ch)
		s.mu.Unlock()
		return sub, func() {}
	}
	s.subs[sub] = struct{}{}
	s.mu.Unlock()

	return sub, func() {
		s.mu.Lock()
		if _, ok := s.subs[sub]; ok {
			delete(s.subs, sub)
			close(sub.ch)
		}
		s.mu.Unlock()
	}
}

// sanitizePublicPairingURL strips any secret token from query parameters or URL
// fragments so unauthenticated /api/state, /api/events, and /api/qr.svg responses
// never disclose Bearer credentials.
func sanitizePublicPairingURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "http://127.0.0.1:8787/"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "http://127.0.0.1:8787/"
	}
	if u.RawQuery != "" {
		q := u.Query()
		q.Del("token")
		u.RawQuery = q.Encode()
	}
	if u.Fragment != "" {
		if strings.Contains(strings.ToLower(u.Fragment), "token=") {
			u.Fragment = ""
		}
	}
	return u.String()
}

func (s *Server) pairingInfoLocked() PairingInfo {
	u := sanitizePublicPairingURL(s.pairingURL)
	cmd := "coppice-cockpit --tailscale --qr"
	if s.tailscaleHTTP {
		cmd = "coppice-cockpit --bind-tailscale-http --addr <tailscale-ip>:8091"
	} else if s.token != "" {
		cmd = "coppice-cockpit --tailscale --qr --token <secret>"
	}
	return PairingInfo{
		URL:           u,
		Tailscale:     s.tailscale,
		TailscaleHTTP: s.tailscaleHTTP,
		TailscaleCmd:  cmd,
		QREndpoint:    "./api/qr.svg",
		TokenRequired: s.token != "",
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.Snapshot())
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sub, unsub := s.subscribe(s.isAuthorized(r))
	defer unsub()

	initial, err := json.Marshal(s.Snapshot())
	if err == nil {
		if _, werr := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", initial); werr != nil {
			return
		}
		flusher.Flush()
	}

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case frame, open := <-sub.ch:
			if !open {
				return
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame.event, frame.payload); err != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(LoginResponse{OK: false, Error: "method not allowed: use POST"})
		return
	}

	if !s.sameOriginOK(r) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(LoginResponse{OK: false, Error: "forbidden: cross-origin POST /api/login rejected"})
		return
	}

	if s.token == "" {
		_ = json.NewEncoder(w).Encode(LoginResponse{OK: true, Authenticated: true})
		return
	}

	candidate := extractBearerToken(r)
	if candidate == "" {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err == nil && len(body) > 0 && utf8.Valid(body) {
			var req LoginRequest
			if json.Unmarshal(body, &req) == nil {
				candidate = strings.TrimSpace(req.Token)
			}
		}
	}

	if !s.tokenMatches(candidate) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(LoginResponse{OK: false, Authenticated: false, Error: "invalid token"})
		return
	}

	isHTTPS := r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.cookieMAC,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   7 * 24 * 3600,
	})
	_ = json.NewEncoder(w).Encode(LoginResponse{OK: true, Authenticated: true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(LoginResponse{OK: false, Error: "method not allowed: use POST"})
		return
	}
	if !s.sameOriginOK(r) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(LoginResponse{OK: false, Error: "forbidden: cross-origin POST /api/logout rejected"})
		return
	}
	isHTTPS := r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	_ = json.NewEncoder(w).Encode(LoginResponse{OK: true, Authenticated: false})
}

func (s *Server) handleStewardHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if !s.isAuthorized(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "unauthorized: valid Bearer token or session cookie required",
		})
		return
	}

	_ = json.NewEncoder(w).Encode(StewardHistoryResponse{
		OK:             true,
		DefaultBackend: s.defaultBackend,
		Backends:       append([]string(nil), allowedStewardBackends...),
		Turns:          s.stewardStore.History(),
	})
}

func (s *Server) handleSteward(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "method not allowed: use POST",
		})
		return
	}

	if !s.isAuthorized(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "unauthorized: valid Bearer token or session cookie required",
		})
		return
	}

	if !s.sameOriginOK(r) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "forbidden: cross-origin POST /api/steward rejected",
		})
		return
	}

	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "unsupported media type: Content-Type must be application/json",
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxStewardBodyBytes+1))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: false, Error: "could not read request body"})
		return
	}
	if len(body) > maxStewardBodyBytes {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: false, Error: "request body too large"})
		return
	}
	if !utf8.Valid(body) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: false, Error: "request body must be valid UTF-8"})
		return
	}

	var req StewardChatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: false, Error: "invalid JSON payload"})
		return
	}

	backend := NormalizeStewardBackend(req.Backend)
	if backend == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "unsupported backend: choose auto, agy, opencode, or local",
		})
		return
	}
	if strings.TrimSpace(req.Backend) == "" {
		backend = s.defaultBackend
	}

	quickAction := strings.ToLower(strings.TrimSpace(req.QuickAction))
	repo := sanitizeIdentifier(req.Repo, 80)
	message := strings.TrimSpace(req.Message)
	if quickAction == "" && message == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: false, Error: "message or quick_action is required"})
		return
	}
	message = truncateRunes(message, maxStewardMessageLen)

	// Fast built-in safe 1-tap owner actions run directly in Go without spawning LLMs.
	if quickAction != "" {
		turn, statusCode, qerr := s.runQuickAction(r.Context(), quickAction, message, repo, req.Target, r.RemoteAddr)
		if qerr != nil {
			w.WriteHeader(statusCode)
			_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: false, Error: qerr.Error(), Turn: turn})
			return
		}
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: true, Turn: turn})
		return
	}

	select {
	case s.stewardSem <- struct{}{}:
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: "too many concurrent steward turns; wait for an in-flight turn to finish",
		})
		return
	}

	turn := StewardTurn{
		ID:        s.stewardStore.NextID(),
		Timestamp: time.Now().UTC(),
		Message:   message,
		Backend:   backend,
		Repo:      repo,
		Status:    "running",
	}
	s.stewardStore.Upsert(turn, false)
	s.broadcastStewardEvent(StewardStreamEvent{Phase: "start", Turn: turn})

	if req.Async {
		s.asyncWG.Add(1)
		go func() {
			defer func() {
				<-s.stewardSem
				s.asyncWG.Done()
			}()
			_, _ = s.executeStewardTurn(s.ctx, turn)
		}()
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: true, Turn: turn})
		return
	}

	defer func() { <-s.stewardSem }()
	completed, runErr := s.executeStewardTurn(r.Context(), turn)
	if runErr != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(StewardPostResponse{
			OK:    false,
			Error: completed.Error,
			Turn:  completed,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(StewardPostResponse{OK: true, Turn: completed})
}

func (s *Server) executeStewardTurn(parentCtx context.Context, turn StewardTurn) (StewardTurn, error) {
	runCtx, cancel := context.WithTimeout(parentCtx, s.stewardTimeout)
	defer cancel()

	snap := s.Snapshot()
	recentHistory := s.stewardStore.RecentContext(contextHistoryTurns)
	ctxBlock := BuildStewardContext(snap, recentHistory, turn.Repo)

	var streamed strings.Builder
	res, err := s.steward.Run(runCtx, StewardRunRequest{
		Message: turn.Message,
		Backend: turn.Backend,
		Repo:    turn.Repo,
		Context: ctxBlock,
	}, func(delta string) {
		if delta == "" {
			return
		}
		streamed.WriteString(delta)
		partial := turn
		partial.Reply = streamed.String()
		s.stewardStore.Upsert(partial, false)
		s.broadcastStewardEvent(StewardStreamEvent{
			Phase: "delta",
			Delta: delta,
			Turn:  partial,
		})
	})

	if err != nil {
		turn.Status = "error"
		turn.Error = err.Error()
		if streamed.Len() > 0 {
			turn.Reply = streamed.String()
		}
		s.stewardStore.Upsert(turn, true)
		s.broadcastStewardEvent(StewardStreamEvent{Phase: "error", Turn: turn})
		s.broadcastSnapshot(s.Snapshot())
		return turn, err
	}

	turn.Status = "done"
	turn.Reply = res.Reply
	turn.BackendUsed = res.BackendUsed
	turn.Model = res.Model
	turn.DurationMS = res.DurationMS

	if s.pandoLogger != nil {
		pandoLine := fmt.Sprintf("[cockpit-steward:%s] Owner: %s | Steward: %s",
			turn.BackendUsed, truncateRunes(turn.Message, 240), truncateRunes(turn.Reply, 360))
		if perr := s.pandoLogger(s.ctx, pandoLine); perr == nil {
			turn.PandoLogged = true
		}
	}

	s.stewardStore.Upsert(turn, true)
	s.broadcastStewardEvent(StewardStreamEvent{Phase: "done", Turn: turn})
	s.broadcastSnapshot(s.Snapshot())
	return turn, nil
}

func (s *Server) runQuickAction(ctx context.Context, action, message, repo, target, remoteAddr string) (StewardTurn, int, error) {
	start := time.Now()
	turn := StewardTurn{
		ID:          s.stewardStore.NextID(),
		Timestamp:   start.UTC(),
		Message:     message,
		Backend:     "quick",
		BackendUsed: "cockpit-local",
		Model:       "builtin-quick-action",
		Repo:        repo,
		QuickAction: action,
		Status:      "done",
	}

	switch action {
	case "status_summary", "refresh_status":
		if turn.Message == "" {
			turn.Message = "Status Summary"
		}
		snap := s.refresh(ctx)
		if snap.Pulse != nil {
			sum := snap.Pulse.Summary
			turn.Reply = fmt.Sprintf("Status refreshed (%s): %d entities across %d lanes, %d%% avg progress, %d ready, %d pending approvals, %d/%d repos active (%d dirty). Host RAM %d%%, load %.2f.",
				snap.Pulse.GeneratedAt, sum.Entities, sum.Pillars, sum.AvgProgress, sum.Ready, sum.OwnerCalls, sum.ReposTouchedToday, sum.ReposScanned, sum.ReposDirty, snap.Host.MemUsedPct, snap.Host.Load1)
		} else {
			turn.Reply = fmt.Sprintf("Live telemetry refreshed on %s: %d adapters, %d commits indexed, %d shared rooms, RAM %d%% (%d/%d MB), load %.2f, disk %.1f GB free.",
				snap.Hostname, len(snap.Adapters), len(snap.RecentCommits), len(snap.WillowRooms), snap.Host.MemUsedPct, snap.Host.MemUsedMB, snap.Host.MemTotalMB, snap.Host.Load1, snap.Host.DiskFreeGB)
		}

	case "inspect_repo":
		if turn.Message == "" {
			if repo != "" {
				turn.Message = "Inspect Repo: " + repo
			} else {
				turn.Message = "Inspect Repo Status"
			}
		}
		snap := s.Snapshot()
		detail, err := s.collector.InspectRepo(repo, snap.Pulse)
		if err != nil {
			turn.Status = "error"
			turn.Error = err.Error()
			return turn, http.StatusBadRequest, err
		}
		turn.Reply = detail

	case "room_digest":
		if turn.Message == "" {
			turn.Message = "Room Digest"
		}
		snap := s.Snapshot()
		if len(snap.WillowRooms) == 0 {
			turn.Reply = "No shared Willow rooms configured yet. Create or join a room in the Rooms tab to inspect causal branches and summaries."
		} else {
			var b strings.Builder
			b.WriteString(fmt.Sprintf("Shared Rooms Digest (%d rooms):\n", len(snap.WillowRooms)))
			for _, rm := range snap.WillowRooms {
				summary := strings.TrimSpace(rm.LatestSummary)
				if summary == "" {
					summary = "no messages yet"
				}
				b.WriteString(fmt.Sprintf("- %s (%d events, %d heads): %s\n", rm.Name, rm.EventCount, len(rm.Heads), truncateRunes(summary, 90)))
			}
			turn.Reply = strings.TrimSpace(b.String())
		}

	case "approve_queue", "defer_queue":
		item := sanitizeSingleLine(firstNonEmpty(target, message), 200)
		if item == "" {
			return turn, http.StatusBadRequest, fmt.Errorf("%s requires a non-empty target or message", action)
		}
		verb := "approved"
		if action == "defer_queue" {
			verb = "deferred"
		}
		turn.Message = fmt.Sprintf("%s queue item: %s", strings.ToUpper(verb), item)
		_, _, _ = s.actions.Apply(ActionRequest{
			Action: "note_steward",
			Note:   fmt.Sprintf("[%s] %s", verb, item),
		}, remoteAddr)
		turn.Reply = fmt.Sprintf("Recorded owner decision [%s] for \"%s\" in the cockpit audit ring.", verb, item)

	default:
		return turn, http.StatusBadRequest, fmt.Errorf("unsupported quick_action %q", action)
	}

	turn.DurationMS = time.Since(start).Milliseconds()
	if s.pandoLogger != nil {
		line := fmt.Sprintf("[cockpit-quick:%s] %s -> %s", action, truncateRunes(turn.Message, 140), truncateRunes(turn.Reply, 240))
		if perr := s.pandoLogger(s.ctx, line); perr == nil {
			turn.PandoLogged = true
		}
	}
	s.stewardStore.Upsert(turn, true)
	s.broadcastStewardEvent(StewardStreamEvent{Phase: "done", Turn: turn})
	s.broadcastSnapshot(s.Snapshot())
	return turn, http.StatusOK, nil
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(ActionResponse{
			OK:    false,
			Error: "method not allowed: use POST",
		})
		return
	}

	if !s.isAuthorized(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(ActionResponse{
			OK:    false,
			Error: "unauthorized: valid Authorization: Bearer <token> header or session cookie required",
		})
		return
	}

	if !s.sameOriginOK(r) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(ActionResponse{
			OK:    false,
			Error: "forbidden: cross-origin POST /api/action rejected",
		})
		return
	}

	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_ = json.NewEncoder(w).Encode(ActionResponse{
			OK:    false,
			Error: "unsupported media type: Content-Type must be application/json",
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxActionBodyBytes+1))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(ActionResponse{OK: false, Error: "could not read request body"})
		return
	}
	if len(body) > maxActionBodyBytes {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_ = json.NewEncoder(w).Encode(ActionResponse{OK: false, Error: "request body too large"})
		return
	}
	if !utf8.Valid(body) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(ActionResponse{OK: false, Error: "request body must be valid UTF-8"})
		return
	}

	var req ActionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(ActionResponse{OK: false, Error: "invalid JSON payload"})
		return
	}

	entry, controls, applyErr := s.actions.Apply(req, r.RemoteAddr)
	snap := s.Snapshot()
	s.broadcastSnapshot(snap)

	if applyErr != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(ActionResponse{
			OK:       false,
			Error:    applyErr.Error(),
			Entry:    entry,
			Controls: controls,
		})
		return
	}

	_ = json.NewEncoder(w).Encode(ActionResponse{
		OK:       true,
		Entry:    entry,
		Controls: controls,
	})
}

func (s *Server) handleQRSVG(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	u := s.pairingInfoLocked().URL
	s.mu.RUnlock()

	svg, err := RenderQRSVG(u)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, svg)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.staticFS == nil {
		http.NotFound(w, r)
		return
	}

	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}

	data, err := fs.ReadFile(s.staticFS, clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	mintedCookie := false
	if clean == "index.html" {
		if r.Method == http.MethodGet && s.tailscaleAutoSession && s.cookieMAC != "" && isTailscaleRemoteAddr(r.RemoteAddr) {
			isHTTPS := r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
			http.SetCookie(w, &http.Cookie{
				Name:     sessionCookieName,
				Value:    s.cookieMAC,
				Path:     "/",
				HttpOnly: true,
				Secure:   isHTTPS,
				SameSite: http.SameSiteStrictMode,
				MaxAge:   7 * 24 * 3600,
			})
			mintedCookie = true
		}
		data = bytes.Replace(
			data,
			[]byte(`<meta name="coppice-mode" content="static">`),
			[]byte(`<meta name="coppice-mode" content="live">`),
			1,
		)
	}

	w.Header().Set("Content-Type", mimeForPath(clean))
	if mintedCookie {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	_, _ = w.Write(data)
}

func (s *Server) sameOriginOK(r *http.Request) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		ou, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(ou.Host, r.Host) {
			return false
		}
	}
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" && strings.EqualFold(sfs, "cross-site") {
		return false
	}
	return true
}

func (s *Server) isAuthorized(r *http.Request) bool {
	if s.token == "" {
		return true
	}
	if tok := extractBearerToken(r); tok != "" && s.tokenMatches(tok) {
		return true
	}
	if ck, err := r.Cookie(sessionCookieName); err == nil && ck != nil {
		if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(ck.Value)), []byte(s.cookieMAC)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) tokenMatches(got string) bool {
	if s.token == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(auth) < len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(auth[len(prefix):])
}

func isTailscaleRemoteAddr(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return netip.MustParsePrefix("100.64.0.0/10").Contains(addr) ||
		netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(addr)
}

func mimeForPath(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	default:
		return "application/octet-stream"
	}
}
