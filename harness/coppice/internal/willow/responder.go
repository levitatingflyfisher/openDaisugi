package willow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ReplyPolicy controls which human room events trigger an automated response.
type ReplyPolicy string

const (
	// PolicySmart replies to human events that either explicitly @mention this
	// responder (or @all/@room) OR contain no @mentions at all. Human messages
	// exclusively addressing another handle (e.g. "@bob check this") are skipped.
	PolicySmart ReplyPolicy = "smart"
	// PolicyMentionOnly replies only when the human message explicitly @mentions
	// this responder's author, one of its aliases, @all, or @room.
	PolicyMentionOnly ReplyPolicy = "mention_only"
	// PolicyAllHuman replies to every non-self human event regardless of @mentions.
	PolicyAllHuman ReplyPolicy = "all_human"
)

// ReplyRequest carries bounded room context and the triggering human event to a
// responder backend (for example a steward runner or test double).
type ReplyRequest struct {
	RoomID       string
	RoomDir      string
	Event        RoomEvent
	ViewMarkdown string
	Mentions     []string
}

// ReplyResponse is the text reply returned by a responder backend.
// When Summary is empty, Responder extracts any inline <summary>...</summary>
// tag or derives a valid single-line summary automatically so bot_reply posts
// always satisfy Willow's strict summary invariant.
type ReplyResponse struct {
	Text    string
	Summary string
	Model   string
}

// ReplyFunc generates an agent reply for a triggering Willow room event.
type ReplyFunc func(ctx context.Context, req ReplyRequest) (ReplyResponse, error)

// ResponderConfig configures a loop-safe Willow room responder.
type ResponderConfig struct {
	Author        string
	Aliases       []string
	IgnoreAuthors []string
	Policy        ReplyPolicy
	MaxViewBytes  int
	Timeout       time.Duration
	MaxConcurrent int
	Reply         ReplyFunc
	OnReply       func(roomName string, reply RoomEvent)
	OnReplyInDir  func(roomName, roomDir string, reply RoomEvent)
	OnError       func(roomName string, ev RoomEvent, err error)
}

// Responder routes qualifying human Willow room events to an agent/steward
// ReplyFunc and posts verified bot_reply events back into the room.
//
// Loop prevention is enforced at four layers:
//  1. Only kind == "human" events can trigger a reply (bot_reply, system, lease are ignored).
//  2. Events authored by the responder itself or any configured IgnoreAuthors are ignored.
//  3. Each (room_id, event_id) is deduplicated in memory so concurrent HTTP posts and
//     background watcher scans never dispatch the same event twice.
//  4. Before dispatching, the room log on disk is checked for an existing bot_reply from
//     this Author whose payload.reply_to already references ev.EventID.
type Responder struct {
	author        string
	handles       map[string]struct{}
	ignoreAuthors map[string]struct{}
	policy        ReplyPolicy
	maxViewBytes  int
	timeout       time.Duration
	replyFn       ReplyFunc
	onReply       func(roomName string, reply RoomEvent)
	onReplyInDir  func(roomName, roomDir string, reply RoomEvent)
	onError       func(roomName string, ev RoomEvent, err error)

	sem chan struct{}
	wg  sync.WaitGroup

	ctx    context.Context
	cancel context.CancelFunc

	mu   sync.Mutex
	seen map[string]struct{}
}

var mentionRe = regexp.MustCompile(`(?:^|[^a-zA-Z0-9._%+-])@([a-zA-Z0-9][a-zA-Z0-9._-]{0,63})`)

// ExtractMentions returns deduplicated, lowercase @handles referenced in text,
// preserving first-appearance order while ignoring email addresses.
func ExtractMentions(text string) []string {
	matches := mentionRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		h := strings.ToLower(strings.TrimSpace(m[1]))
		if h == "" {
			continue
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

// NormalizeReplyPolicy parses a policy string, defaulting unknown/empty values to PolicySmart.
func NormalizeReplyPolicy(raw string) ReplyPolicy {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(PolicyMentionOnly), "mention", "mentions":
		return PolicyMentionOnly
	case string(PolicyAllHuman), "all":
		return PolicyAllHuman
	default:
		return PolicySmart
	}
}

// NewResponder constructs a configured Responder. Returns nil if cfg.Reply is nil.
func NewResponder(cfg ResponderConfig) *Responder {
	if cfg.Reply == nil {
		return nil
	}
	author := strings.TrimSpace(cfg.Author)
	if author == "" {
		author = "steward"
	}
	policy := cfg.Policy
	if policy == "" {
		policy = PolicySmart
	}
	maxView := cfg.MaxViewBytes
	if maxView < MinViewBytes || maxView > DefaultMaxViewBytes {
		maxView = DefaultMaxViewBytes
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	maxConc := cfg.MaxConcurrent
	if maxConc <= 0 {
		maxConc = 2
	}

	handles := make(map[string]struct{}, len(cfg.Aliases)+2)
	handles[strings.ToLower(author)] = struct{}{}
	for _, a := range cfg.Aliases {
		if clean := strings.ToLower(strings.TrimSpace(a)); clean != "" {
			handles[clean] = struct{}{}
		}
	}

	ignored := make(map[string]struct{}, len(cfg.IgnoreAuthors)+1)
	ignored[strings.ToLower(author)] = struct{}{}
	for _, a := range cfg.IgnoreAuthors {
		if clean := strings.ToLower(strings.TrimSpace(a)); clean != "" {
			ignored[clean] = struct{}{}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	return &Responder{
		author:        author,
		handles:       handles,
		ignoreAuthors: ignored,
		policy:        policy,
		maxViewBytes:  maxView,
		timeout:       timeout,
		replyFn:       cfg.Reply,
		onReply:       cfg.OnReply,
		onReplyInDir:  cfg.OnReplyInDir,
		onError:       cfg.OnError,
		sem:           make(chan struct{}, maxConc),
		ctx:           ctx,
		cancel:        cancel,
		seen:          make(map[string]struct{}),
	}
}

// Author returns the bot_reply author identifier used by this responder.
func (r *Responder) Author() string {
	if r == nil {
		return ""
	}
	return r.author
}

// Close cancels in-flight responder calls and waits for all background replies to finish.
func (r *Responder) Close() {
	if r == nil {
		return
	}
	r.cancel()
	r.wg.Wait()
}

// Wait blocks until all currently queued asynchronous replies complete.
func (r *Responder) Wait() {
	if r == nil {
		return
	}
	r.wg.Wait()
}

// ShouldRespond evaluates loop-prevention and @mention routing rules for ev.
func (r *Responder) ShouldRespond(ev RoomEvent) (bool, []string) {
	if r == nil {
		return false, nil
	}
	if ev.Kind != "human" {
		return false, nil
	}
	authorKey := strings.ToLower(strings.TrimSpace(ev.Author))
	if authorKey == "" {
		return false, nil
	}
	if _, skip := r.ignoreAuthors[authorKey]; skip {
		return false, nil
	}
	text := eventTextString(ev)
	mentions := ExtractMentions(text)

	switch r.policy {
	case PolicyAllHuman:
		return true, mentions
	case PolicyMentionOnly:
		return r.mentionsTargetSelf(mentions), mentions
	default: // PolicySmart
		if len(mentions) == 0 {
			return true, nil
		}
		return r.mentionsTargetSelf(mentions), mentions
	}
}

func (r *Responder) mentionsTargetSelf(mentions []string) bool {
	for _, m := range mentions {
		if m == "all" || m == "room" {
			return true
		}
		if _, ok := r.handles[m]; ok {
			return true
		}
	}
	return false
}

func eventSeenKey(roomID, eventID string) string {
	return roomID + "/" + eventID
}

func (r *Responder) markClaimed(roomID, eventID string) bool {
	key := eventSeenKey(roomID, eventID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.seen[key]; exists {
		return false
	}
	r.seen[key] = struct{}{}
	return true
}

func (r *Responder) unmarkClaimed(roomID, eventID string) {
	key := eventSeenKey(roomID, eventID)
	r.mu.Lock()
	delete(r.seen, key)
	r.mu.Unlock()
}

func alreadyRepliedByAuthor(rm *WillowRoom, promptEventID, author string) bool {
	if rm == nil || promptEventID == "" {
		return false
	}
	for _, ev := range rm.Delivered {
		if ev.Kind != "bot_reply" {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(ev.Author), author) {
			continue
		}
		if rt, ok := ev.Payload["reply_to"].(string); ok && rt == promptEventID {
			return true
		}
	}
	return false
}

// HandleEventSync synchronously evaluates ev and, when eligible and not yet
// answered, invokes ReplyFunc and persists a verified bot_reply causally linked
// via reply_to. Returns (replyEvent, responded, err).
func (r *Responder) HandleEventSync(ctx context.Context, roomDir string, ev RoomEvent) (*RoomEvent, bool, error) {
	if r == nil {
		return nil, false, nil
	}
	ok, mentions := r.ShouldRespond(ev)
	if !ok {
		return nil, false, nil
	}
	if !r.markClaimed(ev.RoomID, ev.EventID) {
		return nil, false, nil
	}
	return r.dispatchClaimed(ctx, roomDir, ev, mentions)
}

// HandleEventAsync checks eligibility and schedules a bounded background reply
// goroutine. Returns true when a reply job was queued.
func (r *Responder) HandleEventAsync(roomDir string, ev RoomEvent) bool {
	if r == nil {
		return false
	}
	ok, mentions := r.ShouldRespond(ev)
	if !ok {
		return false
	}
	if !r.markClaimed(ev.RoomID, ev.EventID) {
		return false
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		select {
		case r.sem <- struct{}{}:
		case <-r.ctx.Done():
			r.unmarkClaimed(ev.RoomID, ev.EventID)
			return
		}
		defer func() { <-r.sem }()

		runCtx, cancel := context.WithTimeout(r.ctx, r.timeout)
		defer cancel()
		_, _, _ = r.dispatchClaimed(runCtx, roomDir, ev, mentions)
	}()
	return true
}

func (r *Responder) dispatchClaimed(ctx context.Context, roomDir string, ev RoomEvent, mentions []string) (*RoomEvent, bool, error) {
	rm, err := LoadRoom(roomDir)
	if err != nil {
		r.unmarkClaimed(ev.RoomID, ev.EventID)
		r.reportError(ev.RoomID, ev, err)
		return nil, false, err
	}
	if _, delivered := rm.Delivered[ev.EventID]; !delivered {
		r.unmarkClaimed(ev.RoomID, ev.EventID)
		return nil, false, nil
	}
	if alreadyRepliedByAuthor(rm, ev.EventID, r.author) {
		return nil, false, nil
	}
	md, err := rm.RenderMarkdown(r.maxViewBytes)
	if err != nil {
		r.unmarkClaimed(ev.RoomID, ev.EventID)
		r.reportError(ev.RoomID, ev, err)
		return nil, false, err
	}

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(r.ctx, r.timeout)
		defer cancel()
	}

	resp, err := r.replyFn(ctx, ReplyRequest{
		RoomID:       rm.RoomID,
		RoomDir:      roomDir,
		Event:        ev,
		ViewMarkdown: md,
		Mentions:     mentions,
	})
	if err != nil {
		r.unmarkClaimed(ev.RoomID, ev.EventID)
		r.reportError(rm.RoomID, ev, err)
		return nil, false, err
	}
	rawText := strings.TrimSpace(resp.Text)
	if rawText == "" {
		return nil, false, nil
	}

	cleanText, cleanSummary, err := normalizeBotReply(rawText, resp.Summary)
	if err != nil {
		r.unmarkClaimed(ev.RoomID, ev.EventID)
		r.reportError(rm.RoomID, ev, err)
		return nil, false, err
	}

	posted, err := PostEvent(roomDir, PostEventOptions{
		Author:     r.author,
		Text:       cleanText,
		Summary:    cleanSummary,
		HasSummary: true,
		Kind:       "bot_reply",
		ReplyTo:    ev.EventID,
		Model:      strings.TrimSpace(resp.Model),
	})
	if err != nil {
		r.unmarkClaimed(ev.RoomID, ev.EventID)
		r.reportError(rm.RoomID, ev, err)
		return nil, false, err
	}
	// Mark the bot's own reply as seen too so subsequent scans never touch it.
	r.markClaimed(posted.RoomID, posted.EventID)
	r.mu.Lock()
	onReply := r.onReply
	onReplyInDir := r.onReplyInDir
	r.mu.Unlock()
	if onReply != nil {
		onReply(rm.RoomID, posted)
	}
	if onReplyInDir != nil {
		onReplyInDir(rm.RoomID, roomDir, posted)
	}
	return &posted, true, nil
}

// AttachOnReplyInDir registers an additional thread-safe callback invoked with
// (roomName, roomDir, reply) whenever Responder persists a bot_reply.
func (r *Responder) AttachOnReplyInDir(fn func(roomName, roomDir string, reply RoomEvent)) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	prev := r.onReplyInDir
	r.onReplyInDir = func(roomName, roomDir string, reply RoomEvent) {
		if prev != nil {
			prev(roomName, roomDir, reply)
		}
		fn(roomName, roomDir, reply)
	}
	r.mu.Unlock()
}

func (r *Responder) reportError(roomName string, ev RoomEvent, err error) {
	if r.onError != nil && err != nil {
		r.onError(roomName, ev, err)
	}
}

func normalizeBotReply(rawText, explicitSummary string) (string, string, error) {
	if trimmed := strings.TrimSpace(explicitSummary); trimmed != "" {
		s := DeriveHumanSummary(trimmed)
		if _, _, err := ValidateSummaryValue(s, true); err != nil {
			return "", "", err
		}
		return rawText, s, nil
	}
	if cleanText, cleanSum, err := ExtractSummaryAndText(rawText, nil); err == nil {
		return cleanText, cleanSum, nil
	}
	derived := DeriveHumanSummary(rawText)
	if derived == "" {
		return "", "", fmt.Errorf("could not derive valid summary for bot_reply")
	}
	return rawText, derived, nil
}

// SeedRoom marks all currently delivered events in roomDir as seen without
// generating replies. Useful when attaching a watcher to a room with history.
func (r *Responder) SeedRoom(roomDir string) error {
	if r == nil {
		return nil
	}
	rm, err := LoadRoom(roomDir)
	if err != nil {
		return err
	}
	r.mu.Lock()
	for id := range rm.Delivered {
		r.seen[eventSeenKey(rm.RoomID, id)] = struct{}{}
	}
	r.mu.Unlock()
	return nil
}

// ScanRoom scans a single room directory on disk and synchronously dispatches
// any eligible, unanswered human events (such as messages posted via CLI or sync).
func (r *Responder) ScanRoom(ctx context.Context, roomDir string) (int, error) {
	if r == nil {
		return 0, nil
	}
	rm, err := LoadRoom(roomDir)
	if err != nil {
		return 0, err
	}
	replied := 0
	for _, ev := range rm.OrderedEvents() {
		if ctx != nil && ctx.Err() != nil {
			return replied, ctx.Err()
		}
		_, ok, derr := r.HandleEventSync(ctx, roomDir, ev)
		if derr != nil {
			continue
		}
		if ok {
			replied++
		}
	}
	return replied, nil
}

// ScanRoots scans every valid room directory under roots and dispatches any
// eligible, unanswered human events.
func (r *Responder) ScanRoots(ctx context.Context, roots []string) (int, error) {
	if r == nil {
		return 0, nil
	}
	total := 0
	seenDirs := make(map[string]struct{})
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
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
			if _, dup := seenDirs[rdir]; dup {
				continue
			}
			seenDirs[rdir] = struct{}{}
			if _, serr := os.Stat(filepath.Join(rdir, "room.json")); serr != nil {
				continue
			}
			n, _ := r.ScanRoom(ctx, rdir)
			total += n
		}
	}
	return total, nil
}

// Watch polls rootsFn every interval until ctx is cancelled, detecting new
// human events posted via CLI (`daisugi willow post`) or synced from peers.
// When seedExisting is true, events already present on startup are marked seen
// so historical rooms are not re-answered on server restart.
func (r *Responder) Watch(ctx context.Context, rootsFn func() []string, interval time.Duration, seedExisting bool) {
	if r == nil || rootsFn == nil {
		return
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if seedExisting {
		for _, root := range rootsFn() {
			entries, err := os.ReadDir(root)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
					rdir := filepath.Join(root, entry.Name())
					if _, err := os.Stat(filepath.Join(rdir, "room.json")); err == nil {
						_ = r.SeedRoom(rdir)
					}
				}
			}
		}
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = r.ScanRoots(ctx, rootsFn())
		}
	}
}
