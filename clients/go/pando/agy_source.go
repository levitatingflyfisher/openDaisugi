package pando

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// AgySrc is the Src tag of an Antigravity CLI (agy) message.
const AgySrc = "agy"

// SrcAgy is the import source name for Antigravity CLI transcripts.
const SrcAgy = "agy"

// AgyBrainEnv is the environment variable that overrides the default
// ~/.gemini/antigravity-cli/brain directory.
const AgyBrainEnv = "AGY_BRAIN_DIR"

// AgyMarkFile is the file in the agy brain dir where a harness that runs agy
// for its own work (a benchmark, a batch job) lists the requests it sends,
// one AgyRequestKey per line, before agy starts. The agy source never logs
// a conversation whose first request is listed: the line is there before
// the transcript, so no poll can take its first message. A line that is
// not a key (a comment) is ignored. The file only grows.
const AgyMarkFile = ".transcript-skip"

// AgyRequestKey is the key of one agy request in AgyMarkFile: "sha256:" and
// the hex SHA-256 of the request with every run of white space made one
// space and the ends trimmed. agy wraps the request and may change its line
// ends; the key does not see that. The text of the request is never kept.
func AgyRequestKey(request string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(request), " ")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// agyMarks reads AgyMarkFile under root. A missing file is an empty set.
func agyMarks(root string) map[string]bool {
	b, err := os.ReadFile(filepath.Join(root, AgyMarkFile))
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "sha256:") {
			out[l] = true
		}
	}
	return out
}

// marksLocked is the marked requests, read again only when the file
// changed. The file grows by one line a request; a poll every few seconds
// must not read it whole each time.
func (s *AgySource) marksLocked() map[string]bool {
	fi, err := os.Stat(filepath.Join(s.Root, AgyMarkFile))
	if err != nil {
		s.marks, s.marksSig = nil, [2]int64{}
		return nil
	}
	sig := [2]int64{fi.ModTime().UnixNano(), fi.Size()}
	if s.marks == nil || sig != s.marksSig {
		s.marks, s.marksSig = agyMarks(s.Root), sig
	}
	return s.marks
}

// AgyBrainDir returns the agy brain directory: AGY_BRAIN_DIR when set,
// else <home>/.gemini/antigravity-cli/brain.
func AgyBrainDir(home string, getenv func(string) string) string {
	if getenv != nil {
		if v := strings.TrimSpace(getenv(AgyBrainEnv)); v != "" {
			return v
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain")
}

// AgySource polls Antigravity CLI (agy) conversation transcripts under Root:
// <Root>/<conv-id>/.system_generated/logs/transcript.jsonl.
// It implements Source and Stateful, storing the last processed step_index
// per conversation id in follow.json and caching per-conversation byte
// offsets in memory so steady-state polls read only newly appended bytes.
type AgySource struct {
	Root string
	// IncludeSystem, when true, also logs SYSTEM_MESSAGE steps as KindNote.
	// By default SYSTEM_MESSAGE and GENERIC steps are skipped.
	IncludeSystem bool
	// SkipSessions, when non-nil, overrides LoadSkip(SkipListPath(c.cfg.Dir)).
	SkipSessions SkipSet

	mu          sync.Mutex
	cursors     map[string]int64
	seen        map[string][2]int64
	offsets     map[string]int64
	compactor   map[string]bool
	parents     map[string]string
	parentKnown map[string]bool
	marks       map[string]bool
	marksSig    [2]int64
}

// Name implements Source.
func (s *AgySource) Name() string { return AgySrc }

// Cursors implements Stateful.
func (s *AgySource) Cursors() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int64, len(s.cursors))
	for k, v := range s.cursors {
		out[k] = v
	}
	return out
}

// SetCursors implements Stateful.
func (s *AgySource) SetCursors(m map[string]int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursors = make(map[string]int64, len(m))
	for k, v := range m {
		s.cursors[k] = v
	}
}

func (s *AgySource) initMapsLocked() {
	if s.cursors == nil {
		s.cursors = map[string]int64{}
	}
	if s.seen == nil {
		s.seen = map[string][2]int64{}
	}
	if s.offsets == nil {
		s.offsets = map[string]int64{}
	}
	if s.compactor == nil {
		s.compactor = map[string]bool{}
	}
	if s.parents == nil {
		s.parents = map[string]string{}
	}
	if s.parentKnown == nil {
		s.parentKnown = map[string]bool{}
	}
}

type agyConv struct {
	id      string
	dir     string
	path    string
	modTime time.Time
	size    int64
}

type agyEntry struct {
	StepIndex  *int64 `json:"step_index"`
	Source     string `json:"source"`
	Type       string `json:"type"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	Content    string `json:"content"`
	Model      string `json:"model"`
	Parent     string `json:"parent"`
	ParentID   string `json:"parent_id"`
	ParentConv string `json:"parent_conversation_id"`
}

func (e agyEntry) parentHint() string {
	for _, v := range []string{e.Parent, e.ParentID, e.ParentConv} {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// listAgyConvs discovers conversation transcripts under root, sorted oldest
// mtime first (tie-broken by conversation id) so historical imports stay
// chronological. A missing root returns (nil, nil).
func listAgyConvs(root string) ([]agyConv, error) {
	if strings.TrimSpace(root) == "" {
		return nil, nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []agyConv
	for _, e := range ents {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		cdir := filepath.Join(root, name)
		tpath := filepath.Join(cdir, ".system_generated", "logs", "transcript.jsonl")
		info, err := os.Stat(tpath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, agyConv{
			id:      name,
			dir:     cdir,
			path:    tpath,
			modTime: info.ModTime(),
			size:    info.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].modTime.Equal(out[j].modTime) {
			return out[i].modTime.Before(out[j].modTime)
		}
		return out[i].id < out[j].id
	})
	return out, nil
}

// Poll implements Source. It scans conversation transcripts under s.Root and
// logs new user and assistant messages into c. A missing Root is a no-op.
func (s *AgySource) Poll(ctx context.Context, c *Chat, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initMapsLocked()

	convs, err := listAgyConvs(s.Root)
	if err != nil {
		return 0, err
	}
	skip := s.SkipSessions
	if skip == nil && c != nil {
		skip = LoadSkip(SkipListPath(c.cfg.Dir))
	}
	marks := s.marksLocked()

	total := 0
	var firstErr error
	for _, conv := range convs {
		if ctx.Err() != nil {
			if firstErr == nil {
				firstErr = ctx.Err()
			}
			break
		}
		if agySkipped(skip, conv.id, conv.path) {
			continue
		}
		cur, hasCursor := s.cursors[conv.id]
		sig := [2]int64{conv.modTime.UnixNano(), conv.size}
		if hasCursor && s.seen[conv.id] == sig {
			continue
		}
		if !hasCursor && !since.IsZero() && conv.modTime.Before(since) {
			continue
		}
		if s.compactor[conv.id] && s.offsets[conv.id] > 0 && conv.size >= s.offsets[conv.id] {
			s.seen[conv.id] = sig
			continue
		}

		parent := s.parentOfLocked(conv.dir, conv.id)
		startOff := int64(0)
		if prevOff := s.offsets[conv.id]; prevOff > 0 && conv.size > prevOff {
			startOff = prevOff
		}

		res, perr := s.pollConv(ctx, c, conv, since, cur, hasCursor, startOff, parent, marks)
		total += res.added
		if res.parent != "" && parent == "" {
			s.parents[conv.id] = res.parent
			s.parentKnown[conv.id] = true
		}
		if res.isCompactor {
			s.compactor[conv.id] = true
		}
		if res.hasLast {
			if !hasCursor || res.lastStep > cur || res.reset {
				s.cursors[conv.id] = res.lastStep
			}
		}
		if res.goodOffset >= startOff {
			s.offsets[conv.id] = res.goodOffset
		}
		if perr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", conv.id, perr)
			}
			continue
		}
		// Only cache sig when every byte up to conv.size parsed cleanly, or
		// when EOF had a trailing partial line (in which case conv.size will
		// grow when the writer finishes the line, invalidating sig).
		s.seen[conv.id] = sig
	}
	return total, firstErr
}

// ScanDry counts conversations and new messages under s.Root without writing
// to any store. Used by `daisugi pando import --source agy --dry-run`.
func (s *AgySource) ScanDry(ctx context.Context, since time.Time, skip SkipSet, hasAct func(string) bool) (chats int, msgs int, err error) {
	convs, err := listAgyConvs(s.Root)
	if err != nil {
		return 0, 0, err
	}
	marks := agyMarks(s.Root)
	for _, conv := range convs {
		if ctx.Err() != nil {
			return chats, msgs, ctx.Err()
		}
		if agySkipped(skip, conv.id, conv.path) {
			continue
		}
		if !since.IsZero() && conv.modTime.Before(since) {
			continue
		}
		parent := detectAgyParent(conv.dir, conv.id)
		res, perr := s.pollConv(ctx, nil, conv, since, 0, false, 0, parent, marks)
		if perr != nil {
			continue
		}
		fresh := 0
		for _, m := range res.dryMsgs {
			if hasAct != nil && hasAct(m.Act) {
				continue
			}
			fresh++
		}
		if fresh > 0 {
			chats++
			msgs += fresh
		}
	}
	return chats, msgs, nil
}

func agySkipped(skip SkipSet, convID, path string) bool {
	if len(skip) == 0 {
		return false
	}
	return skip.Has(convID, path) || skip[AgySrc+":"+convID]
}

type convPollResult struct {
	added       int
	lastStep    int64
	hasLast     bool
	reset       bool
	goodOffset  int64
	isCompactor bool
	parent      string
	dryMsgs     []Live
}

func (s *AgySource) pollConv(ctx context.Context, c *Chat, conv agyConv, since time.Time, cursor int64, hasCursor bool, startOff int64, parent string, marks map[string]bool) (convPollResult, error) {
	var res convPollResult
	res.goodOffset = startOff
	res.parent = parent

	f, err := os.Open(conv.path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return res, nil
		}
		return res, err
	}
	defer f.Close()

	if startOff > 0 {
		if _, err := f.Seek(startOff, io.SeekStart); err != nil {
			return res, err
		}
	}

	br := bufio.NewReaderSize(f, 64*1024)
	off := startOff
	seenFirstUser := startOff > 0
	var maxStep int64
	sawAnyStep := false

	for {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			hasNewline := line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				if hasNewline {
					off += int64(len(line))
					res.goodOffset = off
				}
			} else {
				var entry agyEntry
				if jerr := json.Unmarshal(trimmed, &entry); jerr != nil {
					// A partial or corrupt line at EOF is expected while agy is
					// mid-write: stop here without advancing goodOffset so the
					// next poll retries from this byte offset once complete.
					if errors.Is(rerr, io.EOF) || !hasNewline {
						break
					}
					// A corrupt line in the middle of the file is skipped so the
					// rest of the conversation still ingests cleanly.
					off += int64(len(line))
					res.goodOffset = off
					continue
				}
				if p := entry.parentHint(); p != "" && p != conv.id && res.parent == "" {
					res.parent = p
				}
				if entry.StepIndex == nil || entry.Type == "" {
					off += int64(len(line))
					res.goodOffset = off
					continue
				}
				step := *entry.StepIndex
				if !sawAnyStep || step > maxStep {
					maxStep = step
					sawAnyStep = true
				}

				if entry.Type == "USER_INPUT" && !seenFirstUser {
					seenFirstUser = true
					if strings.Contains(entry.Content, CompactorMarker) {
						res.isCompactor = true
					}
					// A request a harness listed is its own work, not a
					// chat: the conversation is skipped whole, as the
					// compactor's own calls are.
					if len(marks) > 0 && marks[AgyRequestKey(cleanAgyUserContent(entry.Content))] {
						res.isCompactor = true
					}
				}

				if res.isCompactor {
					off += int64(len(line))
					res.goodOffset = off
					res.lastStep = step
					res.hasLast = true
					continue
				}

				if hasCursor && step <= cursor {
					off += int64(len(line))
					res.goodOffset = off
					if !res.hasLast || step > res.lastStep {
						res.lastStep = step
						res.hasLast = true
					}
					continue
				}

				live, ok := agyStepToLive(conv.id, res.parent, entry, conv.modTime, s.IncludeSystem)
				if ok && (hasCursor || since.IsZero() || !live.At.Before(since)) {
					if c != nil {
						fresh, aerr := c.AppendLive(ctx, live)
						if aerr != nil {
							return res, aerr
						}
						if fresh {
							res.added++
						}
					} else {
						res.dryMsgs = append(res.dryMsgs, live)
					}
				}

				off += int64(len(line))
				res.goodOffset = off
				if !res.hasLast || step > res.lastStep {
					res.lastStep = step
					res.hasLast = true
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return res, rerr
		}
	}

	// If the file was scanned from byte 0 and its highest step_index is below
	// the persisted cursor, the transcript was recreated: reset cursor to maxStep.
	if startOff == 0 && hasCursor && sawAnyStep && maxStep < cursor {
		res.lastStep = maxStep
		res.hasLast = true
		res.reset = true
	}
	return res, nil
}

func agyStepToLive(convID, parent string, entry agyEntry, fallbackTS time.Time, includeSystem bool) (Live, bool) {
	if entry.StepIndex == nil {
		return Live{}, false
	}
	ts, ok := ParseImportTime(entry.CreatedAt)
	if !ok {
		if !fallbackTS.IsZero() {
			ts = fallbackTS.UTC().Truncate(time.Second)
		} else {
			ts = time.Now().UTC().Truncate(time.Second)
		}
	}

	rolePrefix := AgySrc
	subagent := parent != ""
	parentSuffix := ""
	if subagent {
		rolePrefix = "agy subagent"
		parentSuffix = " (parent " + shortChat(parent) + ")"
	}

	var kind, who, tag, text, line string
	switch entry.Type {
	case "USER_INPUT":
		text = cleanAgyUserContent(entry.Content)
		if text == "" {
			return Live{}, false
		}
		kind = KindUser
		who = "owner"
		tag = rolePrefix + " user" + parentSuffix
	case "PLANNER_RESPONSE":
		text = strings.TrimSpace(entry.Content)
		if text == "" {
			return Live{}, false
		}
		kind = KindSteward
		who = AgySrc
		if subagent {
			who = "agy subagent"
		}
		tag = rolePrefix + " assistant" + parentSuffix
		line = ReplyLine(text)
	case "SYSTEM_MESSAGE":
		if !includeSystem {
			return Live{}, false
		}
		text = strings.TrimSpace(entry.Content)
		if text == "" {
			return Live{}, false
		}
		kind = KindNote
		who = "agy system"
		tag = rolePrefix + " system" + parentSuffix
	default:
		// GENERIC tool outputs and unknown types are skipped.
		return Live{}, false
	}

	return Live{
		Kind: kind,
		Text: tag + ": " + text,
		At:   ts,
		Act:  fmt.Sprintf("%s:%s:%d", AgySrc, convID, *entry.StepIndex),
		Meta: Meta{
			Src:  AgySrc,
			Chat: AgySrc + ":" + convID,
			Who:  who,
			Tag:  tag,
			Line: line,
		},
	}, true
}

// cleanAgyUserContent extracts the user's real message from an agy USER_INPUT
// content string by unwrapping <USER_REQUEST>...</USER_REQUEST> and dropping
// <ADDITIONAL_METADATA>, <CONTEXT_SUMMARY>, and <USER_SETTINGS_CHANGE> blocks.
func cleanAgyUserContent(raw string) string {
	s := crNewline.Replace(raw)
	const openReq = "<USER_REQUEST>"
	const closeReq = "</USER_REQUEST>"

	if start := strings.Index(s, openReq); start >= 0 {
		rest := s[start+len(openReq):]
		if end := strings.LastIndex(rest, closeReq); end >= 0 {
			s = rest[:end]
		} else {
			s = rest
		}
	}
	s = stripXMLBlock(s, "ADDITIONAL_METADATA")
	s = stripXMLBlock(s, "CONTEXT_SUMMARY")
	s = stripXMLBlock(s, "USER_SETTINGS_CHANGE")
	return strings.TrimSpace(s)
}

// stripXMLBlock removes all <tag>...</tag> blocks from s.
func stripXMLBlock(s, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	for {
		i := strings.Index(s, openTag)
		if i < 0 {
			return s
		}
		after := s[i+len(openTag):]
		j := strings.Index(after, closeTag)
		if j < 0 {
			// Unclosed metadata tag at the tail: drop from openTag to end.
			return s[:i]
		}
		s = s[:i] + after[j+len(closeTag):]
	}
}

func (s *AgySource) parentOfLocked(convDir, convID string) string {
	if s.parentKnown[convID] {
		return s.parents[convID]
	}
	p := detectAgyParent(convDir, convID)
	s.parents[convID] = p
	s.parentKnown[convID] = true
	return p
}

// detectAgyParent inspects a conversation's .system_generated/messages/*.json
// files (and optional metadata.json) to check if it was spawned as a subagent
// of a parent conversation.
func detectAgyParent(convDir, convID string) string {
	// Check optional metadata.json first.
	if b, err := os.ReadFile(filepath.Join(convDir, "metadata.json")); err == nil {
		var meta struct {
			Parent     string `json:"parent"`
			ParentID   string `json:"parent_id"`
			ParentConv string `json:"parent_conversation_id"`
		}
		if json.Unmarshal(b, &meta) == nil {
			for _, v := range []string{meta.Parent, meta.ParentID, meta.ParentConv} {
				if t := strings.TrimSpace(v); t != "" && t != convID {
					return t
				}
			}
		}
	}

	msgDir := filepath.Join(convDir, ".system_generated", "messages")
	ents, err := os.ReadDir(msgDir)
	if err != nil {
		return ""
	}
	checked := 0
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "read.json" {
			continue
		}
		checked++
		if checked > 16 {
			break
		}
		b, err := os.ReadFile(filepath.Join(msgDir, e.Name()))
		if err != nil {
			continue
		}
		var msg struct {
			Sender        string `json:"sender"`
			RenderDetails struct {
				MessageTitle string `json:"messageTitle"`
			} `json:"renderDetails"`
			SourceMetadata struct {
				Tool struct {
					ConversationID string `json:"conversationId"`
					ToolCall       struct {
						Name string `json:"name"`
					} `json:"toolCall"`
				} `json:"tool"`
			} `json:"sourceMetadata"`
		}
		if json.Unmarshal(b, &msg) != nil {
			continue
		}
		if msg.SourceMetadata.Tool.ToolCall.Name == "invoke_subagent" {
			if pid := strings.TrimSpace(msg.SourceMetadata.Tool.ConversationID); pid != "" && pid != convID {
				return pid
			}
		}
		if msg.RenderDetails.MessageTitle == "Message from Parent Agent" {
			if pid := strings.TrimSpace(msg.Sender); pid != "" && pid != convID {
				return pid
			}
		}
	}
	return ""
}
