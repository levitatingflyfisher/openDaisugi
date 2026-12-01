package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
	"golang.org/x/term"
)

// Options configures one run of the Calm TUI.
type Options struct {
	Socket string
	// In is read for keystrokes. When it is a terminal file, Run puts it
	// in raw mode for its lifetime.
	In  io.Reader
	Out io.Writer
	// Err receives detach summaries ("N conversations still running"). Defaults
	// to os.Stderr when In is a TTY.
	Err io.Writer
	// Size returns the terminal's columns and rows.
	Size func() (int, int)
	// Cwd is where new conversations open.
	Cwd string
	// Default is the default agent harness. Empty means claude.
	Default string
	// DataDir is where floor.json keeps the layout and lock between runs.
	DataDir string
	// Leave is the key that leaves opt-in Raw Terminal mode. Zero means ctrl-] (0x1d).
	Leave byte
	// Resize, when set, triggers an immediate redraw on terminal resize.
	Resize <-chan os.Signal
	// Views and WebURL are retained for compatibility with CLI options.
	Views  []string
	WebURL string
	// Talk is the voice hold-to-talk key. Zero means config.DefaultTalk.
	Talk byte
}

const (
	// Terminal lifecycle escape sequences.
	altScreenOn     = "\x1b[?1049h"
	altScreenOff    = "\x1b[?1049l"
	bracketPasteOn  = "\x1b[?2004h"
	bracketPasteOff = "\x1b[?2004l"
	syncBegin       = "\x1b[?2026h"
	syncEnd         = "\x1b[?2026l"
	mouseOn         = "\x1b[?1000h\x1b[?1006h"
	mouseOff        = "\x1b[?1000l\x1b[?1006l"
	cursorShow      = "\x1b[?25h"
	cursorHide      = "\x1b[?25l"

	mouseSeqMax   = 32
	escWait       = 50 * time.Millisecond
	pasteWait     = escWait
	frameCoalesce = 33 * time.Millisecond // 30fps PTY frame coalesce cap
	pollEvery     = 10 * time.Second      // slow fallback polling (events.subscribe is primary)
	rpcTimeout    = 3 * time.Second
	callDeadline  = 10 * time.Second
	doubleClick   = 400 * time.Millisecond
)

type reply struct {
	ID     string         `json:"id"`
	Event  string         `json:"event"`
	OK     *bool          `json:"ok"`
	Result map[string]any `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func call(socket, cmd string, params map[string]any) (map[string]any, error) {
	return callWithin(socket, cmd, params, callDeadline)
}

func callCtx(ctx context.Context, socket, cmd string, params map[string]any) (map[string]any, error) {
	d := net.Dialer{}
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot reach the server at %s. Run: coppice server start",
			attach.ErrServerGone, socket)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req := map[string]any{"id": "1", "cmd": cmd}
	for k, v := range params {
		req[k] = v
	}
	if err := proto.NewEncoder(conn).Send(req); err != nil {
		return nil, err
	}
	line, err := proto.NewDecoder(conn).Next()
	if err != nil {
		return nil, err
	}
	var r reply
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, err
	}
	if r.OK == nil || !*r.OK {
		if r.Error != nil {
			return nil, errors.New(r.Error.Message)
		}
		return nil, fmt.Errorf("%s failed with no error message", cmd)
	}
	return r.Result, nil
}

func callWithin(socket, cmd string, params map[string]any, deadline time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	return callCtx(ctx, socket, cmd, params)
}

func listPanes(socket string) ([]map[string]any, error) {
	rows, _, err := listPanesNote(socket)
	return rows, err
}

func floorNote(res map[string]any) string {
	var parts []string
	for _, k := range []string{"unconfined", "unsandboxed"} {
		if s, _ := res[k].(string); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func listPanesNote(socket string) ([]map[string]any, string, error) {
	return listPanesNoteCtx(context.Background(), socket)
}

func listPanesNoteCtx(ctx context.Context, socket string) ([]map[string]any, string, error) {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	res, err := callCtx(ctx, socket, "pane.list", nil)
	if err != nil {
		return nil, "", err
	}
	note := floorNote(res)
	raw, _ := res["panes"].([]any)
	rows := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			rows = append(rows, m)
		}
	}
	return rows, note, nil
}

func listTasks(socket string) ([]map[string]any, error) {
	return listTasksCtx(context.Background(), socket)
}

func listTasksCtx(ctx context.Context, socket string) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	res, err := callCtx(ctx, socket, "task.list", nil)
	if err != nil {
		return nil, err
	}
	raw, _ := res["tasks"].([]any)
	rows := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			rows = append(rows, m)
		}
	}
	return rows, nil
}

func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// visibleWidth returns the printable cell width of a potentially SGR-styled line.
func visibleWidth(s string) int {
	return textwidth.Width(stripSGR(s))
}

// frameWriter implements per-row double-buffered diffing wrapped in DEC
// Synchronized Output (\x1b[?2026h ... \x1b[?2026l), flushed in a single
// out.Write call:
//   - Unchanged rows emit ZERO bytes.
//   - Dirty row i emits \x1b[<i+1>;1H + next[i], with trailing \x1b[K ONLY
//     when visibleWidth(next[i]) < visibleWidth(prev[i]).
//   - NEVER emits leading \x1b[K before painting a row.
//   - Emits \x1b[2J ONLY on resize, ctrl-l manual redraw, or returning from
//     an external child process.
type frameWriter struct {
	out          io.Writer
	last         []string
	lastWidths   []int
	cols         int
	lastX, lastY int
	lastHidden   bool
	clear        bool
}

func sameLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (f *frameWriter) write(lines []string, cols, x, y int, hidden bool) error {
	if !f.clear && f.cols == cols && sameLines(lines, f.last) &&
		f.lastX == x && f.lastY == y && f.lastHidden == hidden {
		return nil
	}

	fullClear := f.clear || f.cols != cols || len(lines) != len(f.last)
	nextWidths := make([]int, len(lines))
	var buf bytes.Buffer
	buf.Grow(512)

	buf.WriteString(syncBegin)
	buf.WriteString(cursorHide)
	if fullClear {
		buf.WriteString("\x1b[2J")
	}

	for i, l := range lines {
		w := visibleWidth(l)
		nextWidths[i] = w
		if !fullClear && i < len(f.last) && f.last[i] == l {
			continue
		}
		fmt.Fprintf(&buf, "\x1b[%d;1H", i+1)
		buf.WriteString(l)
		if !fullClear && i < len(f.lastWidths) && w < f.lastWidths[i] {
			buf.WriteString("\x1b[K")
		}
	}

	fmt.Fprintf(&buf, "\x1b[%d;%dH", y+1, x+1)
	if !hidden {
		buf.WriteString(cursorShow)
	}
	buf.WriteString(syncEnd)

	copied := make([]string, len(lines))
	copy(copied, lines)
	f.last = copied
	f.lastWidths = nextWidths
	f.cols = cols
	f.clear = false
	f.lastX = x
	f.lastY = y
	f.lastHidden = hidden

	_, err := f.out.Write(buf.Bytes())
	return err
}

// key is one decoded keystroke.
type key struct {
	kind  keyKind
	b     byte
	click Click
	kitty kittyKey
}

type keyKind int

const (
	keyByte keyKind = iota
	keyUp
	keyDown
	keyEsc
	keyShiftTab
	keyMouse
	keyKitty
	keyDevice
	keyLeft
	keyRight
	keyAltNum // alt-1..9 quick conversation switch
)

type getByte func(wait time.Duration) (b byte, ok, late bool)

func fromChan(keys <-chan byte) getByte {
	return func(wait time.Duration) (byte, bool, bool) {
		select {
		case b, ok := <-keys:
			return b, ok, false
		case <-time.After(wait):
			return 0, true, true
		}
	}
}

func readKey(keys <-chan byte, b byte) (out []key, closed bool) {
	return readKeyFrom(fromChan(keys), b)
}

func readKeyFrom(get getByte, b byte) (out []key, closed bool) {
	if b != 0x1b {
		return []key{{kind: keyByte, b: b}}, false
	}
	c, ok, late := get(escWait)
	switch {
	case late:
		return []key{{kind: keyEsc}}, false
	case !ok:
		return []key{{kind: keyEsc}}, true
	case c >= '1' && c <= '9':
		return []key{{kind: keyAltNum, b: c}}, false
	case c != '[' && c != 'O':
		return []key{{kind: keyEsc}, {kind: keyByte, b: c}}, false
	}
	seq := []byte{0x1b, c}
	for {
		d, ok, late := get(escWait)
		if late {
			return nil, false
		}
		if !ok {
			return nil, true
		}
		seq = append(seq, d)
		if len(seq) == 3 && d == '<' {
			continue
		}
		if len(seq) >= 3 && string(seq[:3]) == sgrMousePrefix {
			if len(seq) > mouseSeqMax {
				return nil, false
			}
			if d == 'M' || d == 'm' {
				if click, ok := ParseSGR(seq); ok {
					return []key{{kind: keyMouse, click: click}}, false
				}
				return nil, false
			}
			continue
		}
		if d >= '@' && d <= '~' {
			switch d {
			case 'A':
				return []key{{kind: keyUp}}, false
			case 'B':
				return []key{{kind: keyDown}}, false
			case 'C':
				return []key{{kind: keyRight}}, false
			case 'D':
				return []key{{kind: keyLeft}}, false
			case 'Z':
				return []key{{kind: keyShiftTab}}, false
			case 'u':
				if k, ok := parseKittyCSI(seq); ok {
					return []key{{kind: keyKitty, kitty: k}}, false
				}
			case 'c':
				if len(seq) >= 3 && seq[2] == '?' {
					return []key{{kind: keyDevice}}, false
				}
			}
			// Bracketed paste markers (200~, 201~) and unknown CSI sequences are dropped cleanly.
			return nil, false
		}
	}
}

type lineRes struct {
	line []byte
	err  error
}

// stateSnapshot is an immutable snapshot produced off the main keystroke loop
// by the background snapshot worker goroutine.
type stateSnapshot struct {
	panes       []map[string]any
	note        string
	panesErr    error
	tasks       []map[string]any
	tasksErr    error
	ended       []map[string]any
	hasEnded    bool
	facts       *Facts
	stewardPane string
	hasFacts    bool
	chat        []ChatMsg
	chatErr     string
	hasChat     bool
	now         float64
}

type floor struct {
	act   struct{ line, id string }
	o     Options
	m     *Model
	fw    *frameWriter
	keys  <-chan byte
	lines <-chan lineRes
	conn  net.Conn
	enc   *proto.Encoder

	detaching map[string]bool
	tty       bool
	sizes     map[string]Size
	sizing    map[string]bool
	kr        *attach.KeyReader
	holdC     <-chan time.Time
	textQ     []typed
	textBusy  bool

	lastPress time.Time
	lastSlot  int
	lastPane  string
	promoted  chan string
	endedDue  bool
	endedRead time.Time
	replay    []byte

	pauseUntil time.Time
	pauseC     <-chan time.Time
	dragFrom   string

	// Coalesced PTY rendering flag (flushed at 33ms / 30fps).
	dirty bool
	// Async snapshot channels.
	snapC      chan stateSnapshot
	refreshReq chan struct{}

	sp           speaker
	rec          *clip
	recFor       string
	recTo        *voiceTarget
	voiceDone    chan voiceResult
	checking     bool
	voiceChecked chan voiceCheck
	watching     bool
	voiceLines   chan voiceLine
	stopWatch    chan struct{}
	keysToTalk   time.Time
	awaitDevice  bool
	hearing      int
	utf8Pending  []byte
}

const keyPause = 750 * time.Millisecond

func (f *floor) pauseKeys(text string) {
	f.exitRawTerminal()
	for {
		b, more, open := f.nextKey()
		if !more || !open {
			break
		}
		if _, closed := readKeyFrom(f.get, b); closed {
			break
		}
	}
	f.pauseUntil = time.Now().Add(keyPause)
	f.pauseC = time.After(keyPause)
	f.m.Paused = text
}

func (f *floor) paused() bool { return time.Now().Before(f.pauseUntil) }

func (f *floor) keepTyping(n int) {
	m := f.m
	if !m.RawPTY || m.Typing == "" {
		return
	}
	if !m.has(m.Typing) {
		name := m.nameOf(m.Typing)
		f.pauseKeys(name + " ended. Returned to coppice.")
		m.cursorToEnded(m.Typing)
		return
	}
	if m.Tiles != nil && n > 0 {
		if slot, ok := m.Tiles.SlotOf(m.Typing); !ok || slot >= n {
			m.Tiles.Fill(m.Typing)
		}
	}
}

type typed struct {
	pane string
	b    []byte
}

func (f *floor) send(req map[string]any) error {
	_ = f.conn.SetWriteDeadline(time.Now().Add(callDeadline))
	defer func() { _ = f.conn.SetWriteDeadline(time.Time{}) }()
	return f.enc.Send(req)
}

func (f *floor) syncTiles() error {
	if f.conn == nil || f.enc == nil || f.m.Tiles == nil {
		return nil
	}
	cols, _ := f.o.Size()
	n := viewportCount(f.m, cols)
	shown := map[string]bool{}
	for _, id := range f.m.Tiles.Shown(n) {
		if id != "" {
			shown[id] = true
		}
	}
	if len(shown) == 0 {
		if active := f.m.activeConversation(); active != "" {
			shown[active] = true
		}
	}
	if f.m.RawPTY && f.m.Typing != "" && !shown[f.m.Typing] {
		f.pauseKeys(f.m.nameOf(f.m.Typing) + " left the screen. Returned to coppice.")
	}
	for id := range shown {
		size, sized := f.m.TileSizes[id]
		if _, ok := f.m.Screens[id]; ok {
			if sized && f.sizes[id] != size && !f.sizing[id] {
				if err := f.send(map[string]any{
					"id": "vr-" + id, "cmd": "pane.resize", "pane": id, "cols": size.Cols, "rows": size.Rows,
				}); err != nil {
					return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
				}
				f.sizes[id] = size
				f.sizing[id] = true
			}
			continue
		}
		if f.detaching[id] {
			continue
		}
		req := map[string]any{"id": "va-" + id, "cmd": "pane.attach", "pane": id}
		if sized {
			req["cols"], req["rows"] = size.Cols, size.Rows
		}
		if err := f.send(req); err != nil {
			return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
		}
		f.m.Screens[id] = attach.NewScreen(0, 0)
		if sized {
			f.sizes[id] = size
			f.sizing[id] = true
		}
	}
	for id := range f.m.Screens {
		if shown[id] {
			continue
		}
		if err := f.detachTile(id); err != nil {
			return err
		}
	}
	return nil
}

func (f *floor) detachTile(id string) error {
	delete(f.m.Screens, id)
	delete(f.sizes, id)
	delete(f.sizing, id)
	f.detaching[id] = true
	if f.conn == nil || f.enc == nil {
		return nil
	}
	if err := f.send(map[string]any{"id": "vd-" + id, "cmd": "pane.detach", "pane": id}); err != nil {
		return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
	}
	return nil
}

func (f *floor) detachReply(ev map[string]any) bool {
	id := str(ev, "id")
	if !strings.HasPrefix(id, "vd-") {
		return false
	}
	delete(f.detaching, strings.TrimPrefix(id, "vd-"))
	return true
}

func replyError(ev map[string]any) string {
	if ok, isBool := ev["ok"].(bool); !isBool || ok {
		return ""
	}
	if e, _ := ev["error"].(map[string]any); e != nil {
		if msg := str(e, "message"); msg != "" {
			return msg
		}
	}
	return "the server refused with no message"
}

func (f *floor) inputReply(ev map[string]any) (bool, error) {
	id := str(ev, "id")
	if pane, ok := strings.CutPrefix(id, "va-"); ok {
		if _, watched := f.m.Screens[pane]; watched {
			delete(f.sizing, pane)
		}
		return true, nil
	}
	isText := strings.HasPrefix(id, "vt-")
	if !isText && !strings.HasPrefix(id, "vr-") {
		return false, nil
	}
	if msg := replyError(ev); msg != "" {
		f.m.Message = msg
	}
	if !isText {
		if _, watched := f.m.Screens[strings.TrimPrefix(id, "vr-")]; watched {
			delete(f.sizing, strings.TrimPrefix(id, "vr-"))
		}
		return true, nil
	}
	f.textBusy = false
	return true, f.pumpText()
}

func (f *floor) setTyping(id string) {
	f.holdC = nil
	if f.kr != nil {
		f.replay = append(f.replay, f.kr.Held()...)
	}
	f.kr = nil
	f.utf8Pending = nil
	f.m.Typing = id
	if id == "" || !f.m.RawPTY {
		return
	}
	leave := f.o.Leave
	if leave == 0 {
		leave = 0x1d // ctrl-] returns from Raw Terminal to Conversation Focus
	}
	f.kr = attach.NewKeyReader(leave)
	f.kr.ReportMouse = true
	f.kr.DropReports = true
}

func (f *floor) armHold() {
	if f.kr != nil && f.kr.Pending() {
		f.holdC = time.After(f.kr.Hold())
		return
	}
	f.holdC = nil
}

func (f *floor) typeKeys(b byte) (closed bool, err error) {
	if f.kr == nil {
		f.setTyping(f.m.Typing)
		if f.kr == nil {
			return false, nil
		}
	}
	for {
		if f.talkWants(b) {
			f.replay = append([]byte{b}, f.replay...)
			break
		}
		act, out := f.kr.Feed(b)
		if err := f.typedAction(act, out); err != nil {
			return false, err
		}
		if act != attach.ActNone || !f.m.RawPTY || f.m.Typing == "" {
			break
		}
		next, more, open := f.nextKey()
		if !open {
			closed = true
			break
		}
		if !more {
			break
		}
		b = next
	}
	f.armHold()
	return closed, f.pumpText()
}

func (f *floor) get(wait time.Duration) (byte, bool, bool) {
	if len(f.replay) > 0 {
		b := f.replay[0]
		f.replay = f.replay[1:]
		return b, true, false
	}
	if f.keys == nil {
		return 0, false, true
	}
	return fromChan(f.keys)(wait)
}

func (f *floor) nextKey() (b byte, more, open bool) {
	if len(f.replay) > 0 {
		b, f.replay = f.replay[0], f.replay[1:]
		return b, true, true
	}
	if f.keys == nil {
		return 0, false, false
	}
	select {
	case b, ok := <-f.keys:
		return b, ok, ok
	default:
		return 0, false, true
	}
}

func (f *floor) moreWaiting() bool {
	b, ok, late := f.get(pasteWait)
	if late || !ok {
		return false
	}
	f.replay = append([]byte{b}, f.replay...)
	return true
}

func (f *floor) flushHold() error {
	f.holdC = nil
	if f.kr == nil {
		return nil
	}
	if err := f.typedAction(f.kr.Flush()); err != nil {
		return err
	}
	return f.pumpText()
}

func (f *floor) typedAction(act attach.Action, out []byte) error {
	switch act {
	case attach.ActDetach:
		f.exitRawTerminal()
	case attach.ActMouse:
		if c, ok := ParseSGR(out); ok {
			return f.click(c)
		}
	default:
		if f.m.RawPTY && f.m.Typing != "" && len(out) > 0 {
			f.queueText(f.m.Typing, out)
		}
	}
	return nil
}

func (f *floor) queueText(pane string, b []byte) {
	if n := len(f.textQ); n > 0 && f.textQ[n-1].pane == pane {
		f.textQ[n-1].b = append(f.textQ[n-1].b, b...)
		return
	}
	f.textQ = append(f.textQ, typed{pane: pane, b: append([]byte{}, b...)})
}

func (f *floor) pumpText() error {
	if f.conn == nil || f.enc == nil {
		return nil
	}
	for !f.textBusy && len(f.textQ) > 0 {
		head := f.textQ[0]
		text, rest := wholeRunes(head.b)
		kept := len(rest) > 0 && len(f.textQ) == 1
		if kept {
			f.textQ[0].b = rest
		} else {
			f.textQ = f.textQ[1:]
		}
		if text == "" {
			if kept {
				return nil
			}
			continue
		}
		if err := f.send(map[string]any{
			"id": "vt-" + head.pane, "cmd": "pane.send_text", "pane": head.pane, "text": text, "enter": false,
		}); err != nil {
			return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
		}
		f.textBusy = true
	}
	return nil
}

func wholeRunes(b []byte) (string, []byte) {
	var out []byte
	for i := 0; i < len(b); {
		if !utf8.FullRune(b[i:]) {
			return string(out), append([]byte{}, b[i:]...)
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		out = append(out, b[i:i+size]...)
		i += size
	}
	return string(out), nil
}

func (f *floor) detachAll() {
	for id := range f.m.Screens {
		_ = f.detachTile(id)
	}
}

func (f *floor) applyFrame(line []byte, ev map[string]any) bool {
	sc := f.m.Screens[str(ev, "pane")]
	if sc == nil {
		return false
	}
	var fr proto.Frame
	if err := json.Unmarshal(line, &fr); err != nil {
		return false
	}
	sc.Apply(fr)
	return true
}

// startSnapshotWorker moves blocking socket RPC polling off the main keystroke
// loop into a background goroutine with explicit context timeouts.
func (f *floor) startSnapshotWorker(done <-chan struct{}) {
	go func() {
		ticker := time.NewTicker(pollEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
			case <-f.refreshReq:
			}
			snap := fetchSnapshot(done, f.o.Socket)
			select {
			case f.snapC <- snap:
			default:
				// Replace unread stale snapshot with newer one.
				select {
				case <-f.snapC:
				default:
				}
				select {
				case f.snapC <- snap:
				case <-done:
					return
				}
			}
		}
	}()
}

func fetchSnapshot(done <-chan struct{}, socket string) stateSnapshot {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	defer cancel()

	var snap stateSnapshot
	snap.now = nowSeconds()
	snap.panes, snap.note, snap.panesErr = listPanesNoteCtx(ctx, socket)
	if snap.panesErr != nil {
		return snap
	}
	snap.tasks, snap.tasksErr = listTasksCtx(ctx, socket)

	// Ended panes (best-effort).
	eCtx, eCancel := context.WithTimeout(ctx, rpcTimeout)
	if res, err := callCtx(eCtx, socket, "pane.list", map[string]any{"ended": true}); err == nil {
		raw, _ := res["panes"].([]any)
		for _, r := range raw {
			if p, ok := r.(map[string]any); ok {
				snap.ended = append(snap.ended, p)
			}
		}
		snap.hasEnded = true
	}
	eCancel()

	// Facts (best-effort).
	fCtx, fCancel := context.WithTimeout(ctx, rpcTimeout)
	if res, err := callCtx(fCtx, socket, "floor.facts", nil); err == nil {
		snap.facts = decodeFacts(res)
		if sm, _ := res["steward"].(map[string]any); sm != nil {
			snap.stewardPane = str(sm, "pane")
		}
		snap.hasFacts = true
	}
	fCancel()

	// Chat (best-effort when a chat helper exists).
	if snap.stewardPane != "" {
		cCtx, cCancel := context.WithTimeout(ctx, rpcTimeout)
		if res, err := callCtx(cCtx, socket, "floor.chat", nil); err == nil {
			snap.chat = decodeChat(res)
			snap.hasChat = true
		} else {
			snap.chatErr = err.Error()
			snap.hasChat = true
		}
		cCancel()
	}

	return snap
}

func (f *floor) applySnapshot(snap stateSnapshot) error {
	if snap.panesErr != nil {
		return f.fail(snap.panesErr)
	}
	f.m.Unconfined = snap.note
	was := map[string]bool{}
	for _, r := range f.m.Rows {
		if r.Parent == "" {
			was[r.ID] = true
		}
	}
	keep := f.m.selectedKey()
	if snap.tasksErr == nil {
		f.m.Tasks = DecodeTasks(snap.tasks)
	}
	f.m.Apply(snap.panes, snap.now)
	if snap.hasEnded {
		f.m.ApplyEnded(snap.ended, snap.now)
		for _, r := range f.m.Ended {
			if was[r.ID] && !f.m.has(r.ID) {
				f.m.noteEnded(r)
			}
		}
	}
	if was[keep] && !f.m.has(keep) {
		f.m.cursorToEnded(keep)
	}
	if snap.hasFacts {
		f.m.Facts = snap.facts
		if snap.stewardPane != "" && snap.stewardPane != f.m.StewardID {
			f.setSteward(snap.stewardPane)
		}
	}
	if snap.hasChat {
		if snap.chatErr != "" {
			f.m.ChatErr = snap.chatErr
		} else {
			f.m.ChatErr = ""
			f.m.Chat = snap.chat
		}
	}
	f.ensureActive()
	return nil
}

// Run opens the Calm TUI and drives it until the operator detaches, In closes,
// or the server goes away. Restores the terminal on normal exit, panic, SIGINT,
// and SIGTERM.
func Run(o Options) error {
	if o.Default == "" {
		o.Default = "claude"
	}
	if o.Size == nil {
		o.Size = func() (int, int) { return 120, 40 }
	}
	if o.Leave == 0 {
		o.Leave = 0x1d // ctrl-]
	}

	tty := false
	var restoreOnce sync.Once
	restore := func() {}
	sigC := make(chan os.Signal, 2)
	if f, ok := o.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		st, err := term.MakeRaw(int(f.Fd()))
		if err != nil {
			return err
		}
		tty = true
		_, _ = io.WriteString(o.Out, altScreenOn+bracketPasteOn+mouseOn)
		restore = func() {
			restoreOnce.Do(func() {
				_, _ = io.WriteString(o.Out, bracketPasteOff+mouseOff+altScreenOff+cursorShow)
				_ = term.Restore(int(f.Fd()), st)
			})
		}
		signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sigC)
		defer func() {
			if r := recover(); r != nil {
				restore()
				panic(r)
			}
			restore()
		}()
	}

	conn, err := net.Dial("unix", o.Socket)
	if err != nil {
		return fmt.Errorf("%w: cannot reach the server at %s. Run: coppice server start",
			attach.ErrServerGone, o.Socket)
	}
	defer conn.Close()
	enc, dec := proto.NewEncoder(conn), proto.NewDecoder(conn)
	_ = conn.SetDeadline(time.Now().Add(callDeadline))
	if err := enc.Send(map[string]any{
		"id": "sub", "cmd": "events.subscribe", "kinds": []string{"state"}, "panes": "*",
	}); err != nil {
		return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
	}
	for {
		line, err := dec.Next()
		if err != nil {
			return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
		}
		var r reply
		if err := json.Unmarshal(line, &r); err != nil {
			continue
		}
		if r.ID != "sub" {
			continue
		}
		if r.OK == nil || !*r.OK {
			msg := "no error message"
			if r.Error != nil {
				msg = r.Error.Message
			}
			return fmt.Errorf("events.subscribe: %s", msg)
		}
		break
	}
	if err := enc.Send(map[string]any{
		"id": "sub-more", "cmd": "events.subscribe", "kinds": []string{"note", "child"}, "panes": "*",
	}); err != nil {
		return fmt.Errorf("%w: %v", attach.ErrServerGone, err)
	}
	_ = conn.SetDeadline(time.Time{})

	done := make(chan struct{})
	defer close(done)
	lines := make(chan lineRes, 1)
	go func() {
		for {
			line, err := dec.Next()
			select {
			case lines <- lineRes{line, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	resize := o.Resize
	if resize == nil && tty {
		c, stop := notifyResize()
		defer stop()
		resize = c
	}

	cols, _ := o.Size()
	layout, locked := readFloorState(o.DataDir)
	ts := tiles.New(layout, max(windowCount(cols), 1))
	ts.Locked = locked
	f := &floor{
		o: o,
		m: &Model{
			Default: o.Default,
			Tiles:   ts,
			Screens: map[string]*attach.Screen{},
			Drafts:  map[string]string{},
			Leave:   o.Leave,
			Talk:    o.Talk,
		},
		fw:           &frameWriter{out: o.Out},
		keys:         attach.ReadKeys(o.In),
		lines:        lines,
		conn:         conn,
		enc:          enc,
		detaching:    map[string]bool{},
		tty:          tty,
		sizes:        map[string]Size{},
		sizing:       map[string]bool{},
		promoted:     make(chan string, 1),
		snapC:        make(chan stateSnapshot, 1),
		refreshReq:   make(chan struct{}, 1),
		voiceDone:    make(chan voiceResult, 4),
		voiceChecked: make(chan voiceCheck, 1),
		voiceLines:   make(chan voiceLine, 1),
		stopWatch:    make(chan struct{}),
	}
	defer close(f.stopWatch)
	defer f.detachAll()
	defer f.stopVoice()

	f.seedNotes()
	f.readFacts()
	f.readChat()
	if err := f.refresh(); err != nil {
		return err
	}
	f.sayRestart()
	f.selectInitial()
	if err := f.render(); err != nil {
		return err
	}

	// Background snapshot poller keeps blocking socket RPCs off the keystroke loop.
	f.startSnapshotWorker(done)

	// 33ms (30fps) frame coalescing ticker for streaming PTY output.
	frameTicker := time.NewTicker(frameCoalesce)
	defer frameTicker.Stop()

	for {
		if len(f.replay) > 0 {
			b := f.replay[0]
			f.replay = f.replay[1:]
			end, err := f.key(b)
			if err != nil || end {
				return err
			}
			continue
		}
		select {
		case <-sigC:
			f.announceDetach()
			restore()
			return nil
		case b, ok := <-f.keys:
			if !ok {
				return nil
			}
			end, err := f.key(b)
			if err != nil || end {
				return err
			}
		case <-resize:
			f.fw.clear = true
			f.dirty = false
			if err := f.render(); err != nil {
				return err
			}
		case <-frameTicker.C:
			if f.dirty {
				f.dirty = false
				if err := f.render(); err != nil {
					return err
				}
			}
		case snap := <-f.snapC:
			f.m.expireEnded(time.Now())
			if err := f.applySnapshot(snap); err != nil {
				return err
			}
			if f.m.Journal != nil {
				f.readJournal()
			}
			f.dirty = false
			if err := f.render(); err != nil {
				return err
			}
		case <-f.pauseC:
			f.pauseC = nil
			f.m.Paused = ""
			if err := f.render(); err != nil {
				return err
			}
		case msg := <-f.promoted:
			f.m.Message = msg
			if err := f.render(); err != nil {
				return err
			}
		case c := <-f.voiceChecked:
			f.voiceCheckDone(c)
			if err := f.render(); err != nil {
				return err
			}
		case l := <-f.voiceLines:
			f.voiceProgressed(l)
			if err := f.render(); err != nil {
				return err
			}
		case r := <-f.voiceDone:
			if err := f.voiceHeard(r); err != nil {
				return err
			}
			if err := f.render(); err != nil {
				return err
			}
		case <-f.holdC:
			if err := f.flushHold(); err != nil {
				return err
			}
			if err := f.render(); err != nil {
				return err
			}
		case r := <-f.lines:
			if r.err != nil {
				return fmt.Errorf("%w: the event connection closed", attach.ErrServerGone)
			}
			var ev map[string]any
			if err := json.Unmarshal(r.line, &ev); err != nil {
				continue
			}
			changed := f.detachReply(ev)
			input, err := f.inputReply(ev)
			if err != nil {
				return err
			}
			changed = changed || input
			switch ev["event"] {
			case "state":
				f.m.Event(ev)
				changed = true
				if ended(ev) {
					select {
					case f.refreshReq <- struct{}{}:
					default:
					}
				}
			case "note":
				f.m.AddNote(str(ev, "text"))
				changed = true
			case "child":
				f.m.Child(ev)
				changed = true
			case "frame":
				// Coalesce incoming PTY chunks at 30fps instead of synchronously
				// re-rendering and re-syncing tiles on every single chunk.
				if f.applyFrame(r.line, ev) {
					f.dirty = true
				}
			}
			if changed {
				f.dirty = false
				if err := f.render(); err != nil {
					return err
				}
			}
		}
	}
}

func ended(ev map[string]any) bool {
	if str(ev, "state") != proto.StateDone {
		return false
	}
	src := str(ev, "source")
	return src == proto.SrcProcess || src == proto.SrcHeadless
}

// selectInitial picks the first conversation needing approval (or first active
// conversation) into Conversation Focus without locking into Raw Terminal mode.
func (f *floor) selectInitial() {
	m := f.m
	target := ""
	for _, r := range m.treeRows() {
		if r.needsYou() {
			target = r.ID
			break
		}
	}
	if target == "" {
		for _, r := range m.treeRows() {
			if r.Parent == "" {
				target = r.ID
				break
			}
		}
	}
	if target != "" {
		m.SelectConversation(target)
	}
}

func (f *floor) ensureActive() {
	m := f.m
	if m.ActiveID != "" && m.has(m.ActiveID) {
		if m.Tiles != nil {
			if _, ok := m.Tiles.SlotOf(m.ActiveID); !ok {
				m.Tiles.Fill(m.ActiveID)
			}
		}
		return
	}
	f.selectInitial()
}

func (f *floor) growSlots(n int) {
	ts := f.m.Tiles
	if ts == nil || ts.Layout == tiles.One {
		return
	}
	for len(ts.Slots) < n {
		ts.Slots = append(ts.Slots, "")
	}
}

// key handles one keystroke byte and flushes the diff immediately (<16ms).
func (f *floor) key(b byte) (end bool, err error) {
	if f.sp.recording || f.fenced() {
		return f.speakKey(b)
	}
	if !f.paused() && b == f.m.talkKey() {
		return f.speakKey(b)
	}
	if f.hearing == 0 && !f.checking {
		f.m.Voice = ""
	}
	if f.paused() {
		_, closed := readKeyFrom(f.get, b)
		return closed, nil
	}
	f.m.keyPressed()
	if f.m.Restarted > 0 {
		resume := b == 'R' && !f.m.RawPTY && !f.m.modal()
		f.m.Restarted = 0
		f.m.Message = ""
		if resume {
			if err := f.resumeAllEnded(); err != nil {
				return false, err
			}
			f.dirty = false
			return false, f.render()
		}
	}
	if f.m.RawPTY && f.m.Typing != "" {
		closed, err := f.typeKeys(b)
		if err != nil {
			return false, err
		}
		f.dirty = false
		if err := f.render(); err != nil {
			return false, err
		}
		return closed, nil
	}
	ks, closed := readKeyFrom(f.get, b)
	for _, k := range ks {
		quit, err := f.handle(k)
		if err != nil {
			return false, err
		}
		if quit {
			return true, nil
		}
		f.dirty = false
		if err := f.render(); err != nil {
			return false, err
		}
	}
	return closed, nil
}

func (f *floor) fail(err error) error {
	if errors.Is(err, attach.ErrServerGone) {
		return err
	}
	f.m.Message = err.Error()
	return nil
}

func (f *floor) refresh() error {
	list, note, err := listPanesNote(f.o.Socket)
	if err != nil {
		return f.fail(err)
	}
	f.m.Unconfined = note
	was := map[string]bool{}
	for _, r := range f.m.Rows {
		if r.Parent == "" {
			was[r.ID] = true
		}
	}
	tasks, err := listTasks(f.o.Socket)
	if err != nil {
		f.m.Tasks = nil
		f.m.Apply(list, nowSeconds())
		f.ensureActive()
		return f.fail(err)
	}
	keep := f.m.selectedKey()
	f.m.Tasks = DecodeTasks(tasks)
	f.m.Apply(list, nowSeconds())
	if f.endedWanted(was, time.Now()) {
		if err := f.refreshEnded(was); err != nil {
			return err
		}
	}
	if was[keep] && !f.m.has(keep) {
		f.m.cursorToEnded(keep)
	}
	f.ensureActive()
	return nil
}

const endedEvery = 10 * time.Second

func (f *floor) endedWanted(was map[string]bool, now time.Time) bool {
	want := f.endedDue || f.m.RecentOpen || now.Sub(f.endedRead) >= endedEvery
	for id := range was {
		if !f.m.has(id) {
			want = true
		}
	}
	if want {
		f.endedDue, f.endedRead = false, now
	}
	return want
}

func (f *floor) refreshEnded(was map[string]bool) error {
	res, err := call(f.o.Socket, "pane.list", map[string]any{"ended": true})
	if err != nil {
		if strings.HasPrefix(err.Error(), "no command ") {
			return nil
		}
		return f.fail(err)
	}
	raw, _ := res["panes"].([]any)
	list := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if p, ok := r.(map[string]any); ok {
			list = append(list, p)
		}
	}
	f.m.ApplyEnded(list, nowSeconds())
	for _, r := range f.m.Ended {
		if was[r.ID] && !f.m.has(r.ID) {
			f.m.noteEnded(r)
		}
	}
	return nil
}

func (f *floor) render() error {
	cols, rows := f.o.Size()
	n := viewportCount(f.m, cols)
	f.growSlots(n)
	f.keepTyping(n)
	lines := Render(f.m, cols, rows)
	if err := f.fw.write(lines, cols, f.m.CursorX, f.m.CursorY, f.m.CursorHidden); err != nil {
		return err
	}
	return f.syncTiles()
}

func (f *floor) createPane(argv []string) (string, error) {
	return f.create(map[string]any{"cmd_argv": argv})
}

func (f *floor) createHarnessPane(name string, args ...string) (string, error) {
	params := map[string]any{"harness": name}
	if len(args) > 0 {
		params["args"] = args
	}
	return f.create(params)
}

func (f *floor) newSize() (cols, rows int) {
	m := f.m
	if m.Tiles != nil && len(m.TileW) > 0 && m.WinRows > 0 {
		slot := min(max(m.Tiles.Focus, 0), len(m.TileW)-1)
		return m.TileW[slot], m.WinRows
	}
	cols, rows = f.o.Size()
	if rows > 3 {
		rows -= 3
	}
	return cols, rows
}

func (f *floor) create(extra map[string]any) (string, error) {
	res, err := f.createReply(extra)
	if err != nil {
		return "", err
	}
	id, _ := res["pane"].(string)
	return id, nil
}

func (f *floor) createReply(extra map[string]any) (map[string]any, error) {
	cols, rows := f.newSize()
	params := map[string]any{"cwd": f.o.Cwd, "kind": "pty", "cols": cols, "rows": rows}
	for k, v := range extra {
		params[k] = v
	}
	res, err := call(f.o.Socket, "pane.create", params)
	if err != nil {
		return nil, err
	}
	if id, _ := res["pane"].(string); id == "" {
		return nil, errors.New("the server created no pane. Run: coppice pane list")
	}
	return res, nil
}

func (f *floor) seedNotes() {
	res, err := call(f.o.Socket, "floor.notes", nil)
	if err != nil {
		return
	}
	raw, _ := res["notes"].([]any)
	for _, n := range raw {
		if m, ok := n.(map[string]any); ok {
			f.m.AddNote(str(m, "text"))
		}
	}
}

func (f *floor) talk(line string) error {
	m := f.m
	res, err := call(f.o.Socket, "floor.talk", map[string]any{"text": line, "act": f.actFor(line)})
	if err != nil {
		return f.fail(err)
	}
	f.actDone()
	id := str(res, "pane")
	m.Message = talkMessage(res)
	if err := f.refresh(); err != nil {
		return err
	}
	if id != "" && id != m.StewardID {
		f.setSteward(id)
	}
	f.readChat()
	if id != "" {
		m.SelectConversation(id)
	}
	return nil
}

func talkMessage(res map[string]any) string {
	label := str(res, "label")
	if label == "" {
		label = "the agent"
	}
	if note := str(res, "note"); note != "" {
		return note
	}
	if b, _ := res["started"].(bool); b {
		return label + " starts. Your words go once it is ready."
	}
	if n, _ := res["queued"].(float64); n > 1 {
		return fmt.Sprintf("Sent to %s. %d messages queued.", label, int(n))
	}
	return "Sent to " + label + "."
}

var promoteWait = 30 * time.Second

func promote(socket, id, label, line, finished string, done chan<- string) {
	secs := int(promoteWait / time.Second)
	end := time.Now().Add(promoteWait)
	var err error
	for _, until := range []string{"working", "idle"} {
		left := time.Until(end)
		if left <= 0 {
			err = errors.New("timed out")
			break
		}
		if _, err = callWithin(socket, "agent.wait", map[string]any{
			"pane": id, "until": until, "timeout_ms": int(left / time.Millisecond),
		}, left+callDeadline); err != nil {
			break
		}
	}
	if err != nil {
		done <- fmt.Sprintf("%s did not go idle in %d s, so nothing was sent.", label, secs)
		return
	}
	if _, err := call(socket, "pane.send_text", map[string]any{
		"pane": id, "text": line, "enter": true,
	}); err != nil {
		done <- "cannot send the page to " + label + ": " + err.Error()
		return
	}
	done <- finished
}

func promotedMessage(label, task string) string {
	if task == "" {
		return label + " is ready."
	}
	return label + " is ready for task " + task + "."
}

func (f *floor) setLayout(words []string) error {
	m := f.m
	if len(words) != 1 {
		m.Message = layoutNeedsMessage
		return nil
	}
	layout, ok := parseLayout(words[0])
	if !ok {
		m.Message = layoutNeedsMessage
		return nil
	}
	if m.Tiles.Locked {
		m.Message = lockedMessage
		return nil
	}
	var order []string
	seen := map[string]bool{}
	if active := m.activeConversation(); active != "" {
		order = append(order, active)
		seen[active] = true
	}
	for _, id := range m.Tiles.Slots {
		if id != "" && !seen[id] {
			order = append(order, id)
			seen[id] = true
		}
	}
	for _, id := range m.rosterOrder() {
		if !seen[id] {
			order = append(order, id)
			seen[id] = true
		}
	}
	n := 1
	if layout != tiles.One {
		n = 2
	}
	ts := tiles.New(layout, n)
	if err := ts.Reset(order); err != nil {
		m.Message = tilesMessage(err)
		return nil
	}
	m.Tiles = ts
	return f.saveFloor()
}

func (f *floor) saveFloor() error {
	if err := writeFloorState(f.o.DataDir, f.m.Tiles.Layout, f.m.Tiles.Locked); err != nil {
		f.m.Message = "cannot write " + filepath.Join(f.o.DataDir, floorFile) + ": " + err.Error()
	}
	return nil
}
