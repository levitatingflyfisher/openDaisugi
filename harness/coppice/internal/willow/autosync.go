package willow

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultHTTPAutoSyncInterval = 10 * time.Second
	DefaultGitAutoSyncInterval  = 45 * time.Second
	DefaultDirAutoSyncInterval  = 10 * time.Second
	DefaultGitPushDebounce      = 2 * time.Second
	DefaultAutoSyncMaxBackoff   = 15 * time.Minute
	DefaultAutoSyncTickInterval = 1 * time.Second
)

// SyncStatus captures live background AutoSync telemetry for one room.
type SyncStatus struct {
	AutoSync      bool   `json:"auto_sync"`
	LastSyncAt    int64  `json:"last_sync_at,omitempty"`
	LastSyncError string `json:"last_sync_error,omitempty"`
	NextSyncAt    int64  `json:"next_sync_at,omitempty"`
	InFlight      bool   `json:"sync_in_flight,omitempty"`
	Transport     string `json:"transport,omitempty"`
}

// AutoSyncConfig configures periodic and debounced background room syncing.
type AutoSyncConfig struct {
	HTTPInterval  time.Duration
	GitInterval   time.Duration
	DirInterval   time.Duration
	GitDebounce   time.Duration
	MaxBackoff    time.Duration
	SyncTimeout   time.Duration
	TickInterval  time.Duration
	MaxConcurrent int
	Now           func() time.Time
	// SyncFunc optionally overrides the actual transport sync for unit tests.
	SyncFunc func(roomDir string, remote RemoteConfig, client *http.Client, timeout time.Duration) (SyncResult, error)
	// OnSync runs after every sync attempt (manual, scheduled, or debounced).
	OnSync func(roomName, roomDir string, res SyncResult, err error)
}

type roomSyncEntry struct {
	roomMu        sync.Mutex
	inFlight      bool
	lastSyncAt    time.Time
	nextDueAt     time.Time
	failCount     int
	lastError     string
	transport     string
	debounceTimer *time.Timer
}

// AutoSync runs loop-safe periodic remote syncing and post-triggered debounced
// pushes across all discovered Willow rooms that configure a remote.
type AutoSync struct {
	cfg    AutoSyncConfig
	client *http.Client
	sem    chan struct{}

	mu      sync.Mutex
	rooms   map[string]*roomSyncEntry
	closed  bool
	runCtx  context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewAutoSync constructs a configured AutoSync manager with a reusable HTTP client.
func NewAutoSync(cfg AutoSyncConfig) *AutoSync {
	if cfg.HTTPInterval <= 0 {
		cfg.HTTPInterval = DefaultHTTPAutoSyncInterval
	}
	if cfg.GitInterval <= 0 {
		cfg.GitInterval = DefaultGitAutoSyncInterval
	}
	if cfg.DirInterval <= 0 {
		cfg.DirInterval = DefaultDirAutoSyncInterval
	}
	if cfg.GitDebounce <= 0 {
		cfg.GitDebounce = DefaultGitPushDebounce
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = DefaultAutoSyncMaxBackoff
	}
	if cfg.SyncTimeout <= 0 {
		cfg.SyncTimeout = defaultSyncTimeout
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = DefaultAutoSyncTickInterval
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 4
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())
	a := &AutoSync{
		cfg:    cfg,
		client: NewPersistentHTTPClient(cfg.SyncTimeout),
		sem:    make(chan struct{}, cfg.MaxConcurrent),
		rooms:  make(map[string]*roomSyncEntry),
		runCtx: ctx,
		cancel: cancel,
	}
	return a
}

// Close cancels scheduled debounce timers, waits for active syncs, and closes
// idle HTTP connections.
func (a *AutoSync) Close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.closed = true
	for _, st := range a.rooms {
		if st.debounceTimer != nil {
			st.debounceTimer.Stop()
			st.debounceTimer = nil
		}
	}
	a.mu.Unlock()
	a.cancel()
	a.wg.Wait()
	if a.client != nil {
		if tr, ok := a.client.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
}

// SetOnSync updates the post-sync callback (thread-safe).
func (a *AutoSync) SetOnSync(fn func(roomName, roomDir string, res SyncResult, err error)) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.cfg.OnSync = fn
	a.mu.Unlock()
}

func (a *AutoSync) canonicalKey(roomDir string) string {
	clean := filepath.Clean(strings.TrimSpace(roomDir))
	if abs, err := filepath.Abs(clean); err == nil {
		return resolveExistingPrefix(abs)
	}
	return clean
}

func (a *AutoSync) entryFor(roomDir string) *roomSyncEntry {
	key := a.canonicalKey(roomDir)
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.rooms[key]
	if !ok {
		st = &roomSyncEntry{}
		a.rooms[key] = st
	}
	return st
}

func (a *AutoSync) baseInterval(transport string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "http":
		return a.cfg.HTTPInterval
	case "dir":
		return a.cfg.DirInterval
	default:
		// git, ssh, and any network VCS remote default to 45s cadence.
		return a.cfg.GitInterval
	}
}

func (a *AutoSync) nextBackoff(transport string, failCount int) time.Duration {
	base := a.baseInterval(transport)
	if failCount <= 0 {
		return base
	}
	shift := failCount - 1
	if shift > 6 {
		shift = 6
	}
	delay := base * time.Duration(1<<shift)
	if delay > a.cfg.MaxBackoff {
		delay = a.cfg.MaxBackoff
	}
	return delay
}

func (a *AutoSync) doSync(roomDir string, remote RemoteConfig) (SyncResult, error) {
	if a.cfg.SyncFunc != nil {
		return a.cfg.SyncFunc(roomDir, remote, a.client, a.cfg.SyncTimeout)
	}
	cfg, err := ValidateRemoteConfig(remote.Transport, remote.Target, remote.Branch, remote.AuthToken)
	if err != nil {
		return SyncResult{}, err
	}
	if cfg.Transport == "http" {
		return SyncHTTPWithClient(a.client, roomDir, cfg.Target, cfg.AuthToken)
	}
	return SyncWithRemote(roomDir, cfg, a.cfg.SyncTimeout)
}

// SyncRoomNow runs a serialized, collision-free sync for roomDir right now.
// Manual /sync requests call this so they share the exact per-room lock and
// update AutoSync timestamps and backoff state.
func (a *AutoSync) SyncRoomNow(roomDir string, remote RemoteConfig) (SyncResult, error) {
	if a == nil {
		return SyncWithRemote(roomDir, remote, defaultSyncTimeout)
	}
	st := a.entryFor(roomDir)
	st.roomMu.Lock()
	defer st.roomMu.Unlock()
	return a.executeLocked(st, roomDir, remote)
}

func (a *AutoSync) tryBackgroundSync(roomDir string, remote RemoteConfig) bool {
	if a == nil {
		return false
	}
	st := a.entryFor(roomDir)
	if !st.roomMu.TryLock() {
		return false
	}
	defer st.roomMu.Unlock()
	_, _ = a.executeLocked(st, roomDir, remote)
	return true
}

func (a *AutoSync) executeLocked(st *roomSyncEntry, roomDir string, remote RemoteConfig) (SyncResult, error) {
	a.mu.Lock()
	st.inFlight = true
	st.transport = remote.Transport
	onSync := a.cfg.OnSync
	a.mu.Unlock()

	res, err := a.doSync(roomDir, remote)
	now := a.cfg.Now()

	a.mu.Lock()
	st.inFlight = false
	st.transport = remote.Transport
	if err != nil {
		st.failCount++
		st.lastError = err.Error()
		st.nextDueAt = now.Add(a.nextBackoff(remote.Transport, st.failCount))
	} else {
		st.failCount = 0
		st.lastError = ""
		st.lastSyncAt = now
		st.nextDueAt = now.Add(a.baseInterval(remote.Transport))
	}
	a.mu.Unlock()

	if onSync != nil {
		name := res.RoomID
		if name == "" {
			name = filepath.Base(roomDir)
		}
		onSync(name, roomDir, res, err)
	}
	return res, err
}

// Status returns the current AutoSync telemetry for roomDir.
func (a *AutoSync) Status(roomDir string) SyncStatus {
	if a == nil {
		return SyncStatus{}
	}
	remote, _ := ReadRoomRemote(roomDir)
	if remote == nil {
		return SyncStatus{AutoSync: false}
	}
	key := a.canonicalKey(roomDir)
	a.mu.Lock()
	st, ok := a.rooms[key]
	if !ok {
		a.mu.Unlock()
		return SyncStatus{
			AutoSync:  true,
			Transport: remote.Transport,
		}
	}
	out := SyncStatus{
		AutoSync:      true,
		LastSyncError: st.lastError,
		InFlight:      st.inFlight,
		Transport:     remote.Transport,
	}
	if !st.lastSyncAt.IsZero() {
		out.LastSyncAt = st.lastSyncAt.UnixMilli()
	}
	if !st.nextDueAt.IsZero() {
		out.NextSyncAt = st.nextDueAt.UnixMilli()
	}
	a.mu.Unlock()
	return out
}

// NotifyLocalPost schedules a debounced push after a local human or bot_reply
// event is appended to a room with a configured remote.
func (a *AutoSync) NotifyLocalPost(roomDir string, ev RoomEvent) {
	if a == nil {
		return
	}
	if ev.Kind != "human" && ev.Kind != "bot_reply" {
		return
	}
	remote, err := ReadRoomRemote(roomDir)
	if err != nil || remote == nil {
		return
	}
	a.scheduleDebouncedPush(roomDir, *remote)
}

func (a *AutoSync) scheduleDebouncedPush(roomDir string, remote RemoteConfig) {
	st := a.entryFor(roomDir)
	debounce := a.cfg.GitDebounce
	if strings.EqualFold(remote.Transport, "http") || strings.EqualFold(remote.Transport, "dir") {
		if debounce > 2*time.Second {
			debounce = 2 * time.Second
		}
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
	}
	targetDir := roomDir
	targetRemote := remote
	st.debounceTimer = time.AfterFunc(debounce, func() {
		a.launchSync(a.runCtx, targetDir, targetRemote)
	})
	a.mu.Unlock()
}

func (a *AutoSync) launchSync(ctx context.Context, roomDir string, remote RemoteConfig) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.wg.Add(1)
	a.mu.Unlock()

	go func() {
		defer a.wg.Done()
		select {
		case a.sem <- struct{}{}:
		case <-ctx.Done():
			return
		case <-a.runCtx.Done():
			return
		}
		defer func() { <-a.sem }()
		a.tryBackgroundSync(roomDir, remote)
	}()
}

// ScanOnce discovers rooms across roots and triggers syncs for any remote room
// whose schedule is due. Returns the number of rooms queued for sync.
func (a *AutoSync) ScanOnce(ctx context.Context, roots []string) int {
	if a == nil {
		return 0
	}
	now := a.cfg.Now()
	seenDirs := make(map[string]struct{})
	queued := 0

	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
				continue
			}
			if _, verr := ValidateRoomName(name); verr != nil {
				continue
			}
			rdir := filepath.Join(root, name)
			key := a.canonicalKey(rdir)
			if _, dup := seenDirs[key]; dup {
				continue
			}
			seenDirs[key] = struct{}{}
			if _, serr := os.Stat(filepath.Join(rdir, "room.json")); serr != nil {
				continue
			}
			remote, rerr := ReadRoomRemote(rdir)
			if rerr != nil || remote == nil {
				continue
			}
			st := a.entryFor(rdir)
			a.mu.Lock()
			due := !st.inFlight && (st.nextDueAt.IsZero() || !now.Before(st.nextDueAt))
			if due {
				// Reserve the next window immediately so the next tick does not double-schedule.
				st.nextDueAt = now.Add(a.baseInterval(remote.Transport))
			}
			a.mu.Unlock()
			if due {
				a.launchSync(ctx, rdir, *remote)
				queued++
			}
		}
	}
	return queued
}

// Run polls rootsFn on TickInterval until ctx is cancelled, continuously
// syncing every room that has a configured remote.
func (a *AutoSync) Run(ctx context.Context, rootsFn func() []string) {
	if a == nil || rootsFn == nil {
		return
	}
	// Perform an immediate pass so existing remote rooms sync promptly at boot.
	a.ScanOnce(ctx, rootsFn())

	ticker := time.NewTicker(a.cfg.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.Close()
			return
		case <-a.runCtx.Done():
			return
		case <-ticker.C:
			a.ScanOnce(ctx, rootsFn())
		}
	}
}
