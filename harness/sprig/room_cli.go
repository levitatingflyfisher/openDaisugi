package sprig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

var sprigRoomNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// DefaultRoomsDir resolves <data_dir>/rooms using the same data home rule as
// Pando and Coppice Willow rooms.
func DefaultRoomsDir() string {
	if override := strings.TrimSpace(os.Getenv("OPENDAISUGI_ROOMS_DIR")); override != "" {
		return filepath.Clean(override)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(sprigDataHome(os.Getenv, home), "rooms")
}

// ValidateRoomName ensures a Willow room name is safe and matches Willow's rules.
func ValidateRoomName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if !sprigRoomNameRe.MatchString(n) || strings.Contains(n, "..") {
		return "", fmt.Errorf("invalid room name %q: use letters, digits, '.', '_' or '-' (1-64 chars)", name)
	}
	return n, nil
}

// RoomEvent is one content-addressed event stored under <rooms>/<room>/events/.
type RoomEvent struct {
	EventID string         `json:"event_id"`
	RoomID  string         `json:"room_id"`
	Author  string         `json:"author"`
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload"`
	Parents []string       `json:"parents"`
	HLCMS   int64          `json:"hlc_ms"`
}

// RoomSummary describes one local Willow room for `sprig room ls`.
type RoomSummary struct {
	Name       string `json:"name"`
	Events     int    `json:"events"`
	LatestAt   int64  `json:"latest_ms,omitempty"`
	LatestLine string `json:"latest_summary,omitempty"`
}

func canonicalWillowJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func computeWillowEventID(roomID, author, kind string, payload map[string]any, parents []string, hlcMS int64) (string, error) {
	if parents == nil {
		parents = []string{}
	}
	sortedParents := append([]string(nil), parents...)
	sort.Strings(sortedParents)
	canon, err := canonicalWillowJSON(map[string]any{
		"author":  author,
		"hlc_ms":  hlcMS,
		"kind":    kind,
		"parents": sortedParents,
		"payload": payload,
		"room_id": roomID,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:])[:24], nil
}

func deriveRoomSummary(text string) string {
	clean := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)), " ")
	if clean == "" {
		return "(empty)"
	}
	r := []rune(clean)
	if len(r) <= 240 {
		return clean
	}
	return string(r[:237]) + "..."
}

func ensureLocalRoom(roomsRoot, name string) (string, error) {
	valid, err := ValidateRoomName(name)
	if err != nil {
		return "", err
	}
	rdir := filepath.Join(roomsRoot, valid)
	if err := os.MkdirAll(filepath.Join(rdir, "events"), 0o700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(rdir, "summaries"), 0o700); err != nil {
		return "", err
	}
	metaPath := filepath.Join(rdir, "room.json")
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		raw, err := canonicalWillowJSON(map[string]any{
			"version":    1,
			"room_id":    valid,
			"created_ms": time.Now().UnixMilli(),
		})
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(metaPath, append([]byte(raw), '\n'), 0o600); err != nil {
			return "", err
		}
	}
	return rdir, nil
}

func loadRoomEvents(rdir string) ([]RoomEvent, error) {
	evDir := filepath.Join(rdir, "events")
	entries, err := os.ReadDir(evDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []RoomEvent
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(evDir, ent.Name()))
		if err != nil {
			continue
		}
		var ev RoomEvent
		if err := json.Unmarshal(raw, &ev); err != nil || ev.EventID == "" {
			continue
		}
		out = append(out, ev)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HLCMS != out[j].HLCMS {
			return out[i].HLCMS < out[j].HLCMS
		}
		return out[i].EventID < out[j].EventID
	})
	return out, nil
}

func roomHeads(events []RoomEvent) []string {
	cited := map[string]bool{}
	for _, ev := range events {
		for _, p := range ev.Parents {
			cited[p] = true
		}
	}
	var heads []string
	for _, ev := range events {
		if !cited[ev.EventID] {
			heads = append(heads, ev.EventID)
		}
	}
	sort.Strings(heads)
	return heads
}

// PostLocalRoomEvent appends a Willow-compatible event to <roomsRoot>/<name>.
func PostLocalRoomEvent(roomsRoot, name, author, kind, text, model string) (RoomEvent, error) {
	rdir, err := ensureLocalRoom(roomsRoot, name)
	if err != nil {
		return RoomEvent{}, err
	}
	if strings.TrimSpace(author) == "" {
		author = defaultRoomAuthor()
	}
	if kind == "" {
		kind = "human"
	}
	events, err := loadRoomEvents(rdir)
	if err != nil {
		return RoomEvent{}, err
	}
	parents := roomHeads(events)
	var maxHLC int64
	for _, ev := range events {
		if ev.HLCMS > maxHLC {
			maxHLC = ev.HLCMS
		}
	}
	ts := time.Now().UnixMilli()
	if ts <= maxHLC {
		ts = maxHLC + 1
	}
	payload := map[string]any{
		"text":    text,
		"summary": deriveRoomSummary(text),
	}
	if model != "" {
		payload["model"] = model
	}
	validName, _ := ValidateRoomName(name)
	evID, err := computeWillowEventID(validName, author, kind, payload, parents, ts)
	if err != nil {
		return RoomEvent{}, err
	}
	if parents == nil {
		parents = []string{}
	}
	ev := RoomEvent{
		EventID: evID,
		RoomID:  validName,
		Author:  author,
		Kind:    kind,
		Payload: payload,
		Parents: parents,
		HLCMS:   ts,
	}
	raw, err := canonicalWillowJSON(map[string]any{
		"author":   ev.Author,
		"event_id": ev.EventID,
		"hlc_ms":   ev.HLCMS,
		"kind":     ev.Kind,
		"parents":  ev.Parents,
		"payload":  ev.Payload,
		"room_id":  ev.RoomID,
	})
	if err != nil {
		return RoomEvent{}, err
	}
	evPath := filepath.Join(rdir, "events", ev.EventID+".json")
	if err := os.WriteFile(evPath, append([]byte(raw), '\n'), 0o600); err != nil {
		return RoomEvent{}, err
	}
	return ev, nil
}

// ListLocalRooms lists all Willow rooms under roomsRoot.
func ListLocalRooms(roomsRoot string) ([]RoomSummary, error) {
	items, err := os.ReadDir(roomsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []RoomSummary
	for _, it := range items {
		if !it.IsDir() {
			continue
		}
		rdir := filepath.Join(roomsRoot, it.Name())
		if _, err := os.Stat(filepath.Join(rdir, "room.json")); err != nil {
			continue
		}
		events, _ := loadRoomEvents(rdir)
		sum := RoomSummary{Name: it.Name(), Events: len(events)}
		if len(events) > 0 {
			last := events[len(events)-1]
			sum.LatestAt = last.HLCMS
			if s, _ := last.Payload["summary"].(string); s != "" {
				sum.LatestLine = s
			} else if t, _ := last.Payload["text"].(string); t != "" {
				sum.LatestLine = deriveRoomSummary(t)
			}
		}
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LatestAt != out[j].LatestAt {
			return out[i].LatestAt > out[j].LatestAt
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func defaultRoomAuthor() string {
	if u := strings.TrimSpace(os.Getenv("USER")); u != "" {
		return u
	}
	return "operator"
}

func formatRoomEventLine(ev RoomEvent) string {
	ts := time.UnixMilli(ev.HLCMS).Format("15:04:05")
	text, _ := ev.Payload["text"].(string)
	if text == "" {
		text, _ = ev.Payload["summary"].(string)
	}
	shortID := ev.EventID
	if len(shortID) > 6 {
		shortID = shortID[:6]
	}
	return fmt.Sprintf("[%s] %s (%s): %s", ts, ev.Author, shortID, strings.TrimSpace(text))
}

func readRoomContext(roomsRoot, roomName string, limit int) string {
	valid, err := ValidateRoomName(roomName)
	if err != nil {
		return ""
	}
	events, err := loadRoomEvents(filepath.Join(roomsRoot, valid))
	if err != nil || len(events) == 0 {
		return ""
	}
	if limit > 0 && len(events) > limit {
		events = events[len(events)-limit:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recent messages from room %q:\n", valid)
	for _, ev := range events {
		b.WriteString(formatRoomEventLine(ev))
		b.WriteByte('\n')
	}
	return b.String()
}

// runRoomCLI implements `sprig room ls` and `sprig room <name> [msg | --watch]`.
func runRoomCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	roomsRoot := DefaultRoomsDir()
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printRoomUsage(stderr)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	if args[0] == "ls" || args[0] == "list" {
		fs := flag.NewFlagSet("sprig room ls", flag.ContinueOnError)
		fs.SetOutput(stderr)
		jsonOut := fs.Bool("json", false, "emit JSON")
		rootFlag := fs.String("rooms-dir", roomsRoot, "override Willow rooms directory")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		rooms, err := ListLocalRooms(*rootFlag)
		if err != nil {
			fmt.Fprintln(stderr, "sprig room:", err)
			return 1
		}
		if *jsonOut {
			if rooms == nil {
				rooms = []RoomSummary{}
			}
			_ = json.NewEncoder(stdout).Encode(map[string]any{"rooms": rooms})
			return 0
		}
		if len(rooms) == 0 {
			fmt.Fprintln(stdout, "No rooms yet. Create one by posting: sprig room <name> \"hello\"")
			return 0
		}
		for _, r := range rooms {
			if r.LatestLine != "" {
				fmt.Fprintf(stdout, "%-20s %3d events  %s\n", r.Name, r.Events, r.LatestLine)
			} else {
				fmt.Fprintf(stdout, "%-20s %3d events\n", r.Name, r.Events)
			}
		}
		return 0
	}

	roomName, err := ValidateRoomName(args[0])
	if err != nil {
		fmt.Fprintln(stderr, "sprig room:", err)
		return 2
	}
	fs := flag.NewFlagSet("sprig room", flag.ContinueOnError)
	fs.SetOutput(stderr)
	watch := fs.Bool("watch", false, "watch room for new messages")
	jsonOut := fs.Bool("json", false, "emit JSON")
	author := fs.String("author", defaultRoomAuthor(), "message author")
	limit := fs.Int("limit", 20, "number of recent messages to display")
	rootFlag := fs.String("rooms-dir", roomsRoot, "override Willow rooms directory")
	watchInterval := fs.Duration("interval", 500*time.Millisecond, "poll interval for --watch")
	watchMax := fs.Int("watch-polls", 0, "stop --watch after N polls (0 = until EOF)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}

	msg := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if msg == "-" {
		b, _ := io.ReadAll(stdin)
		msg = strings.TrimSpace(string(b))
	}
	if msg != "" && *watch {
		fmt.Fprintln(stderr, "sprig room: cannot combine a message with --watch")
		return 2
	}
	if msg != "" {
		ev, err := PostLocalRoomEvent(*rootFlag, roomName, *author, "human", msg, "")
		if err != nil {
			fmt.Fprintln(stderr, "sprig room:", err)
			return 1
		}
		if *jsonOut {
			_ = json.NewEncoder(stdout).Encode(ev)
		} else {
			fmt.Fprintln(stdout, formatRoomEventLine(ev))
		}
		return 0
	}

	rdir := filepath.Join(*rootFlag, roomName)
	if _, err := os.Stat(filepath.Join(rdir, "room.json")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "sprig room: room %q does not exist yet. Post to create it: sprig room %s \"hello\"\n", roomName, roomName)
			return 1
		}
		fmt.Fprintln(stderr, "sprig room:", err)
		return 1
	}

	seen := map[string]bool{}
	printNew := func(initial bool) error {
		events, err := loadRoomEvents(rdir)
		if err != nil {
			return err
		}
		start := 0
		if initial && *limit > 0 && len(events) > *limit {
			start = len(events) - *limit
			for _, ev := range events[:start] {
				seen[ev.EventID] = true
			}
		}
		if *jsonOut && initial && !*watch {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"room": roomName, "events": events[start:]})
			return nil
		}
		for _, ev := range events[start:] {
			if seen[ev.EventID] {
				continue
			}
			seen[ev.EventID] = true
			if *jsonOut {
				_ = json.NewEncoder(stdout).Encode(ev)
			} else {
				fmt.Fprintln(stdout, formatRoomEventLine(ev))
			}
		}
		return nil
	}

	if err := printNew(true); err != nil {
		fmt.Fprintln(stderr, "sprig room:", err)
		return 1
	}
	if !*watch {
		return 0
	}

	interval := *watchInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	polls := 0
	for range ticker.C {
		polls++
		if err := printNew(false); err != nil {
			fmt.Fprintln(stderr, "sprig room:", err)
			return 1
		}
		if *watchMax > 0 && polls >= *watchMax {
			return 0
		}
	}
	return 0
}

func printRoomUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage:
  sprig room ls [--json]                List local Willow rooms
  sprig room <name>                     Show recent messages in a room
  sprig room <name> "<message>"         Post a message (creates room if needed)
  sprig room <name> --watch             Stream new messages in real time`)
}
