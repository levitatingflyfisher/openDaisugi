package sprig

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/bits"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultGUIVLAModel is the default Western open-weight local vision model
// for GUI perception under OriginGuard.
const DefaultGUIVLAModel = "google/gemma-4-e4b-it"

// DefaultGUIKeepLatestScreenshots is the MM-ContextFold K window for active
// GUI screenshots kept as raw image parts in prompt history.
const DefaultGUIKeepLatestScreenshots = 2

// GUIActionType enumerates the normalized [0,1] GUI computer-use actions.
type GUIActionType string

const (
	GUIActionClick         GUIActionType = "click"
	GUIActionDoubleClick   GUIActionType = "double_click"
	GUIActionDrag          GUIActionType = "drag"
	GUIActionTypeText      GUIActionType = "type_text"
	GUIActionPressKey      GUIActionType = "press_key"
	GUIActionScroll        GUIActionType = "scroll"
	GUIActionWait          GUIActionType = "wait"
	GUIActionScreenshot    GUIActionType = "screenshot"
	GUIActionStopDone      GUIActionType = "stop_done"
	GUIActionEscalateHuman GUIActionType = "escalate_human"
)

// NormalizedBox matches Canopy's ImageAnnotator [0,1] bounding-box space.
type NormalizedBox struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	Label string  `json:"label,omitempty"`
}

func roundUnit4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func isFiniteUnit(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0.0 && v <= 1.0
}

// Validate checks that b is a valid non-empty bounding box within [0,1].
func (b NormalizedBox) Validate() error {
	if !isFiniteUnit(b.X) || !isFiniteUnit(b.Y) || !isFiniteUnit(b.W) || !isFiniteUnit(b.H) {
		return fmt.Errorf("box coordinates must be finite and within [0,1]: %+v", b)
	}
	if b.W <= 0 || b.H <= 0 {
		return fmt.Errorf("box width and height must be positive: w=%.4f h=%.4f", b.W, b.H)
	}
	if b.X+b.W > 1.0001 || b.Y+b.H > 1.0001 {
		return fmt.Errorf("box extends outside [0,1]: x+w=%.4f y+h=%.4f", b.X+b.W, b.Y+b.H)
	}
	return nil
}

// Contains reports whether normalized point (x, y) lies inside b.
func (b NormalizedBox) Contains(x, y float64) bool {
	return x >= b.X && x <= b.X+b.W && y >= b.Y && y <= b.Y+b.H
}

// Center returns the normalized midpoint (cx, cy) of b.
func (b NormalizedBox) Center() (float64, float64) {
	return roundUnit4(b.X + b.W/2), roundUnit4(b.Y + b.H/2)
}

// SensitiveRegion marks a UI region fenced by GUISafetyPolicy.
type SensitiveRegion struct {
	ID              string        `json:"id"`
	Category        string        `json:"category"` // "password" | "banking" | "checkout" | "system_settings" | "destructive"
	Box             NormalizedBox `json:"box"`
	RequireApproval bool          `json:"require_approval"`
}

// ApprovalDiffGrant represents an explicit human approval issued from Canopy's
// A2UI ApprovalDiff surface (role="user_ui_event", action="approve").
type ApprovalDiffGrant struct {
	SurfaceID  string        `json:"surface_id"`
	Token      string        `json:"token"`
	Category   string        `json:"category"`
	Box        NormalizedBox `json:"box"`
	ApprovedBy string        `json:"approved_by"`
	ExpiresAt  time.Time     `json:"expires_at"`
}

// A2UIApprovalRequest is an a2ui-1.0 declarative ApprovalDiff + ImageAnnotator
// payload emitted when GUISafetyPolicy pauses on a sensitive target region.
type A2UIApprovalRequest struct {
	Version    string         `json:"version"`
	SurfaceID  string         `json:"surface_id"`
	Title      string         `json:"title"`
	Category   string         `json:"category"`
	RegionID   string         `json:"region_id"`
	Action     GUIAction      `json:"action"`
	TargetBox  NormalizedBox  `json:"target_box"`
	Reason     string         `json:"reason"`
	Components []map[string]any `json:"components"`
}

// GUIAction is one normalized-coordinate GUI command proposed by a VLM or controller.
type GUIAction struct {
	Type          GUIActionType `json:"type"`
	X             float64       `json:"x,omitempty"`
	Y             float64       `json:"y,omitempty"`
	EndX          float64       `json:"end_x,omitempty"`
	EndY          float64       `json:"end_y,omitempty"`
	Text          string        `json:"text,omitempty"`
	Key           string        `json:"key,omitempty"`
	ScrollDX      float64       `json:"scroll_dx,omitempty"`
	ScrollDY      float64       `json:"scroll_dy,omitempty"`
	WaitMS        int           `json:"wait_ms,omitempty"`
	Reason        string        `json:"reason,omitempty"`
	TargetLabel   string        `json:"target_label,omitempty"`
	ApprovalToken string        `json:"approval_token,omitempty"`
}

// Signature returns a quantized deterministic signature used for loop detection.
func (a GUIAction) Signature() string {
	qx := math.Round(a.X*20) / 20
	qy := math.Round(a.Y*20) / 20
	switch a.Type {
	case GUIActionClick, GUIActionDoubleClick:
		return fmt.Sprintf("%s@(%.2f,%.2f)", a.Type, qx, qy)
	case GUIActionDrag:
		qex := math.Round(a.EndX*20) / 20
		qey := math.Round(a.EndY*20) / 20
		return fmt.Sprintf("%s@(%.2f,%.2f)->(%.2f,%.2f)", a.Type, qx, qy, qex, qey)
	case GUIActionTypeText:
		return fmt.Sprintf("%s:%q", a.Type, strings.TrimSpace(a.Text))
	case GUIActionPressKey:
		return fmt.Sprintf("%s:%s", a.Type, strings.ToUpper(strings.TrimSpace(a.Key)))
	case GUIActionScroll:
		return fmt.Sprintf("%s@(%.2f,%.2f)d(%.2f,%.2f)", a.Type, qx, qy, math.Round(a.ScrollDX*10)/10, math.Round(a.ScrollDY*10)/10)
	default:
		return string(a.Type)
	}
}

// ScreenObservation captures a GUI screen frame, its perceptual dHash, and metadata.
type ScreenObservation struct {
	Step              int               `json:"step"`
	Width             int               `json:"width"`
	Height            int               `json:"height"`
	ImagePNG          []byte            `json:"-"`
	DHash             uint64            `json:"dhash"`
	MediaHandle       string            `json:"media_handle,omitempty"`
	MIME              string            `json:"mime,omitempty"`
	AccessibilityText string            `json:"accessibility_text,omitempty"`
	FocusedCategory   string            `json:"focused_category,omitempty"`
	SensitiveBoxes    []SensitiveRegion `json:"sensitive_boxes,omitempty"`
	Timestamp         time.Time         `json:"timestamp"`
}

// ComputeImageDHash computes a deterministic 64-bit difference perceptual hash
// (9x8 grayscale grid, horizontal gradient bits) from PNG/JPEG bytes.
func ComputeImageDHash(raw []byte) (uint64, int, int, error) {
	if len(raw) == 0 {
		return 0, 0, 0, errors.New("empty image buffer")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0, 0, 0, fmt.Errorf("decode image for dhash: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0, 0, 0, errors.New("zero-sized image")
	}
	const cols = 9
	const rows = 8
	var lum [rows][cols]uint32
	for gy := 0; gy < rows; gy++ {
		sy := b.Min.Y + (gy*h)/rows
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		for gx := 0; gx < cols; gx++ {
			sx := b.Min.X + (gx*w)/cols
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			r, g, bl, _ := img.At(sx, sy).RGBA()
			// ITU-R BT.601 luma approximation in 16-bit channel space.
			lum[gy][gx] = (299*r + 587*g + 114*bl) / 1000
		}
	}
	var hash uint64
	var bit uint
	for gy := 0; gy < rows; gy++ {
		for gx := 0; gx < cols-1; gx++ {
			if lum[gy][gx] > lum[gy][gx+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return hash, w, h, nil
}

// HammingDistance64 returns the bit distance between two 64-bit perceptual hashes.
func HammingDistance64(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}

// GUIDriver is the pluggable backend executing normalized [0,1] GUI actions.
type GUIDriver interface {
	Name() string
	ScreenSize(ctx context.Context) (int, int, error)
	Capture(ctx context.Context) (ScreenObservation, error)
	Execute(ctx context.Context, act GUIAction) (ScreenObservation, error)
}

// ADBCommandRunner executes one adb command, injectable for deterministic tests.
type ADBCommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ADBEmulatorDriver drives an Android emulator or device through adb shell input
// and adb exec-out screencap, translating normalized [0,1] coordinates to device pixels.
type ADBEmulatorDriver struct {
	ADBPath      string
	Serial       string
	ScreenWidth  int
	ScreenHeight int
	CmdRunner    ADBCommandRunner
	Now          func() time.Time

	mu   sync.Mutex
	step int
}

var adbWMSizeRe = regexp.MustCompile(`(\d+)x(\d+)`)

var adbKeycodeRe = regexp.MustCompile(`^KEYCODE_[A-Z0-9_]+$`)

func (d *ADBEmulatorDriver) Name() string { return "adb_emulator" }

func (d *ADBEmulatorDriver) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now().UTC()
}

func (d *ADBEmulatorDriver) runADB(ctx context.Context, extra ...string) ([]byte, error) {
	bin := strings.TrimSpace(d.ADBPath)
	if bin == "" {
		bin = "adb"
	}
	var args []string
	if strings.TrimSpace(d.Serial) != "" {
		args = append(args, "-s", strings.TrimSpace(d.Serial))
	}
	args = append(args, extra...)
	if d.CmdRunner != nil {
		return d.CmdRunner(ctx, bin, args...)
	}
	return exec.CommandContext(ctx, bin, args...).Output()
}

// ScreenSize returns cached or queried Android screen pixel dimensions.
func (d *ADBEmulatorDriver) ScreenSize(ctx context.Context) (int, int, error) {
	d.mu.Lock()
	if d.ScreenWidth > 0 && d.ScreenHeight > 0 {
		w, h := d.ScreenWidth, d.ScreenHeight
		d.mu.Unlock()
		return w, h, nil
	}
	d.mu.Unlock()

	out, err := d.runADB(ctx, "shell", "wm", "size")
	if err != nil {
		return 0, 0, fmt.Errorf("adb wm size: %w", err)
	}
	matches := adbWMSizeRe.FindAllStringSubmatch(string(out), -1)
	if len(matches) == 0 {
		return 0, 0, fmt.Errorf("adb wm size: unexpected output %q", strings.TrimSpace(string(out)))
	}
	// Last match wins (Override size overrides Physical size).
	last := matches[len(matches)-1]
	w, err1 := strconv.Atoi(last[1])
	h, err2 := strconv.Atoi(last[2])
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("adb wm size: invalid dimensions %q", last[0])
	}
	d.mu.Lock()
	d.ScreenWidth = w
	d.ScreenHeight = h
	d.mu.Unlock()
	return w, h, nil
}

// NormalizedToPixels converts normalized [0,1] coordinates into integer pixel coordinates.
func NormalizedToPixels(x, y float64, width, height int) (int, int, error) {
	if !isFiniteUnit(x) || !isFiniteUnit(y) {
		return 0, 0, fmt.Errorf("normalized coordinates out of [0,1]: (%.4f, %.4f)", x, y)
	}
	if width <= 0 || height <= 0 {
		return 0, 0, fmt.Errorf("invalid screen dimensions %dx%d", width, height)
	}
	px := int(math.Round(x * float64(width-1)))
	py := int(math.Round(y * float64(height-1)))
	return px, py, nil
}

// Capture grabs a PNG screenshot via adb exec-out screencap -p and computes its dHash.
func (d *ADBEmulatorDriver) Capture(ctx context.Context) (ScreenObservation, error) {
	raw, err := d.runADB(ctx, "exec-out", "screencap", "-p")
	if err != nil {
		return ScreenObservation{}, fmt.Errorf("adb screencap: %w", err)
	}
	w, h, _ := d.ScreenSize(ctx)
	dhash, iw, ih, derr := ComputeImageDHash(raw)
	if derr == nil && iw > 0 && ih > 0 {
		w, h = iw, ih
	} else {
		// Deterministic hash fallback if test stub returned synthetic bytes.
		sum := sha256.Sum256(raw)
		for i := 0; i < 8; i++ {
			dhash = (dhash << 8) | uint64(sum[i])
		}
	}
	sum := sha256.Sum256(raw)
	d.mu.Lock()
	step := d.step
	d.mu.Unlock()
	return ScreenObservation{
		Step:        step,
		Width:       w,
		Height:      h,
		ImagePNG:    raw,
		DHash:       dhash,
		MediaHandle: MediaHandlePrefix + hex.EncodeToString(sum[:]),
		MIME:        "image/png",
		Timestamp:   d.now(),
	}, nil
}

var adbKeycodeMap = map[string]string{
	"BACK":      "KEYCODE_BACK",
	"HOME":      "KEYCODE_HOME",
	"ENTER":     "KEYCODE_ENTER",
	"RETURN":    "KEYCODE_ENTER",
	"TAB":       "KEYCODE_TAB",
	"ESCAPE":    "KEYCODE_ESCAPE",
	"ESC":       "KEYCODE_ESCAPE",
	"BACKSPACE": "KEYCODE_DEL",
	"DELETE":    "KEYCODE_FORWARD_DEL",
	"UP":        "KEYCODE_DPAD_UP",
	"DOWN":      "KEYCODE_DPAD_DOWN",
	"LEFT":      "KEYCODE_DPAD_LEFT",
	"RIGHT":     "KEYCODE_DPAD_RIGHT",
	"SPACE":     "KEYCODE_SPACE",
}

// sanitizeADBText converts plain text into adb shell input text safe encoding.
func sanitizeADBText(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("type_text requires non-empty text")
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r == ' ':
			b.WriteString("%s")
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '-' || r == '_' || r == '@' || r == '/' || r == ':' || r == ',':
			b.WriteRune(r)
		default:
			return "", fmt.Errorf("type_text contains disallowed character %q for adb input", r)
		}
	}
	return b.String(), nil
}

// Execute runs one normalized GUI action over adb and returns the post-action screenshot.
func (d *ADBEmulatorDriver) Execute(ctx context.Context, act GUIAction) (ScreenObservation, error) {
	w, h, err := d.ScreenSize(ctx)
	if err != nil {
		return ScreenObservation{}, err
	}
	switch act.Type {
	case GUIActionClick:
		px, py, err := NormalizedToPixels(act.X, act.Y, w, h)
		if err != nil {
			return ScreenObservation{}, err
		}
		if _, err := d.runADB(ctx, "shell", "input", "tap", strconv.Itoa(px), strconv.Itoa(py)); err != nil {
			return ScreenObservation{}, err
		}
	case GUIActionDoubleClick:
		px, py, err := NormalizedToPixels(act.X, act.Y, w, h)
		if err != nil {
			return ScreenObservation{}, err
		}
		for i := 0; i < 2; i++ {
			if _, err := d.runADB(ctx, "shell", "input", "tap", strconv.Itoa(px), strconv.Itoa(py)); err != nil {
				return ScreenObservation{}, err
			}
		}
	case GUIActionDrag:
		x1, y1, err := NormalizedToPixels(act.X, act.Y, w, h)
		if err != nil {
			return ScreenObservation{}, err
		}
		x2, y2, err := NormalizedToPixels(act.EndX, act.EndY, w, h)
		if err != nil {
			return ScreenObservation{}, err
		}
		if _, err := d.runADB(ctx, "shell", "input", "swipe",
			strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), "300"); err != nil {
			return ScreenObservation{}, err
		}
	case GUIActionScroll:
		cx, cy := act.X, act.Y
		if cx == 0 && cy == 0 {
			cx, cy = 0.5, 0.5
		}
		ex := math.Max(0.05, math.Min(0.95, cx-act.ScrollDX))
		ey := math.Max(0.05, math.Min(0.95, cy-act.ScrollDY))
		x1, y1, err := NormalizedToPixels(cx, cy, w, h)
		if err != nil {
			return ScreenObservation{}, err
		}
		x2, y2, err := NormalizedToPixels(ex, ey, w, h)
		if err != nil {
			return ScreenObservation{}, err
		}
		if _, err := d.runADB(ctx, "shell", "input", "swipe",
			strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), "250"); err != nil {
			return ScreenObservation{}, err
		}
	case GUIActionTypeText:
		safe, err := sanitizeADBText(act.Text)
		if err != nil {
			return ScreenObservation{}, err
		}
		if _, err := d.runADB(ctx, "shell", "input", "text", safe); err != nil {
			return ScreenObservation{}, err
		}
	case GUIActionPressKey:
		k := strings.ToUpper(strings.TrimSpace(act.Key))
		code, ok := adbKeycodeMap[k]
		if !ok {
			// The code reaches the device shell as one word, so it must be a
			// plain Android key name and nothing more.
			if adbKeycodeRe.MatchString(k) {
				code = k
			} else {
				return ScreenObservation{}, fmt.Errorf("unsupported press_key %q", act.Key)
			}
		}
		if _, err := d.runADB(ctx, "shell", "input", "keyevent", code); err != nil {
			return ScreenObservation{}, err
		}
	case GUIActionWait:
		if act.WaitMS > 0 {
			timer := time.NewTimer(time.Duration(act.WaitMS) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ScreenObservation{}, ctx.Err()
			case <-timer.C:
			}
		}
	case GUIActionScreenshot, GUIActionStopDone, GUIActionEscalateHuman:
		// Capture only.
	default:
		return ScreenObservation{}, fmt.Errorf("unsupported gui action %q", act.Type)
	}
	d.mu.Lock()
	d.step++
	d.mu.Unlock()
	return d.Capture(ctx)
}

// DryRunMockDriver is a deterministic in-memory GUI driver for unit tests and offline evals.
type DryRunMockDriver struct {
	Width        int
	Height       int
	Initial      ScreenObservation
	OnAction     func(act GUIAction, step int, current ScreenObservation) (ScreenObservation, error)
	Now          func() time.Time
	mu           sync.Mutex
	current      ScreenObservation
	step         int
	initialized  bool
	Recorded     []GUIAction
	RecordedPx   [][2]int
}

func (d *DryRunMockDriver) Name() string { return "dry_run_mock" }

func (d *DryRunMockDriver) ensureInitLocked() {
	if d.initialized {
		return
	}
	if d.Width <= 0 {
		d.Width = 1080
	}
	if d.Height <= 0 {
		d.Height = 2400
	}
	d.current = d.Initial
	if d.current.Width <= 0 {
		d.current.Width = d.Width
	}
	if d.current.Height <= 0 {
		d.current.Height = d.Height
	}
	if d.current.MIME == "" {
		d.current.MIME = "image/png"
	}
	if d.current.MediaHandle == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("mock-init-%x-%s", d.current.DHash, d.current.AccessibilityText)))
		d.current.MediaHandle = MediaHandlePrefix + hex.EncodeToString(sum[:])
	}
	d.initialized = true
}

func (d *DryRunMockDriver) ScreenSize(_ context.Context) (int, int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	return d.Width, d.Height, nil
}

func (d *DryRunMockDriver) Capture(_ context.Context) (ScreenObservation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	obs := d.current
	obs.Step = d.step
	if d.Now != nil {
		obs.Timestamp = d.Now()
	} else if obs.Timestamp.IsZero() {
		obs.Timestamp = time.Now().UTC()
	}
	return obs, nil
}

func (d *DryRunMockDriver) Execute(_ context.Context, act GUIAction) (ScreenObservation, error) {
	d.mu.Lock()
	d.ensureInitLocked()
	d.Recorded = append(d.Recorded, act)
	if px, py, err := NormalizedToPixels(act.X, act.Y, d.Width, d.Height); err == nil {
		d.RecordedPx = append(d.RecordedPx, [2]int{px, py})
	}
	d.step++
	step := d.step
	cur := d.current
	handler := d.OnAction
	d.mu.Unlock()

	next := cur
	if handler != nil {
		var err error
		next, err = handler(act, step, cur)
		if err != nil {
			return ScreenObservation{}, err
		}
	}
	if next.Width <= 0 {
		next.Width = d.Width
	}
	if next.Height <= 0 {
		next.Height = d.Height
	}
	if next.MIME == "" {
		next.MIME = "image/png"
	}
	if next.MediaHandle == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("mock-step-%d-%x-%s", step, next.DHash, next.AccessibilityText)))
		next.MediaHandle = MediaHandlePrefix + hex.EncodeToString(sum[:])
	}
	next.Step = step
	if d.Now != nil {
		next.Timestamp = d.Now()
	} else if next.Timestamp.IsZero() {
		next.Timestamp = time.Now().UTC()
	}
	d.mu.Lock()
	d.current = next
	d.mu.Unlock()
	return next, nil
}

// GUISafetyPolicy is the fail-closed Warden action fence for GUI computer-use.
type GUISafetyPolicy struct {
	Model                 string
	AllowRestrictedOrigin bool
	Getenv                func(string) string
	MaxSteps              int
	MaxActionsPerMinute   int
	BlockedCategories     []string
	SensitiveRegions      []SensitiveRegion
	Approvals             map[string]ApprovalDiffGrant
	ExternalWarden        Warden

	mu          sync.Mutex
	actionTimes []time.Time
}

// DefaultGUISafetyPolicy returns a strict fail-closed GUI safety fence.
func DefaultGUISafetyPolicy() *GUISafetyPolicy {
	return &GUISafetyPolicy{
		Model:               DefaultGUIVLAModel,
		MaxSteps:            25,
		MaxActionsPerMinute: 60,
		BlockedCategories:   []string{"password", "banking", "checkout", "system_settings", "destructive"},
		Approvals:           make(map[string]ApprovalDiffGrant),
	}
}

func (p *GUISafetyPolicy) isBlockedCategory(cat string) bool {
	low := strings.ToLower(strings.TrimSpace(cat))
	if low == "" {
		return false
	}
	cats := p.BlockedCategories
	if len(cats) == 0 {
		cats = []string{"password", "banking", "checkout", "system_settings", "destructive"}
	}
	for _, c := range cats {
		if strings.EqualFold(strings.TrimSpace(c), low) {
			return true
		}
	}
	return false
}

func (p *GUISafetyPolicy) hasValidApproval(token, category string, x, y float64, now time.Time) bool {
	tok := strings.TrimSpace(token)
	if tok == "" || p.Approvals == nil {
		return false
	}
	grant, ok := p.Approvals[tok]
	if !ok {
		return false
	}
	if !grant.ExpiresAt.IsZero() && now.After(grant.ExpiresAt) {
		return false
	}
	if grant.Category != "" && !strings.EqualFold(grant.Category, category) {
		return false
	}
	if grant.Box.W > 0 && grant.Box.H > 0 && !grant.Box.Contains(x, y) {
		return false
	}
	return true
}

func buildA2UIApprovalRequest(act GUIAction, reg SensitiveRegion, obs ScreenObservation, reason string) *A2UIApprovalRequest {
	surfaceID := fmt.Sprintf("vla-gui-approve-%s", strings.ReplaceAll(strings.ToLower(reg.ID), " ", "-"))
	if reg.ID == "" {
		surfaceID = fmt.Sprintf("vla-gui-approve-%s", strings.ToLower(reg.Category))
	}
	diffText := fmt.Sprintf("+ action: %s\n+ target: (%.4f, %.4f)\n+ sensitive_category: %s\n+ region: %s",
		act.Type, roundUnit4(act.X), roundUnit4(act.Y), reg.Category, reg.Box.Label)
	comps := []map[string]any{
		{
			"type":      "ApprovalDiff",
			"id":        "approval_diff_1",
			"title":     fmt.Sprintf("Approve %s interaction in %s region", act.Type, reg.Category),
			"base_hash": fmt.Sprintf("%016x", obs.DHash),
			"diff":      diffText,
		},
	}
	if strings.HasPrefix(obs.MediaHandle, MediaHandlePrefix) {
		comps = append(comps, map[string]any{
			"type":      "ImageAnnotator",
			"id":        "annotator_1",
			"media_uri": obs.MediaHandle,
			"boxes": []map[string]any{{
				"x":     roundUnit4(reg.Box.X),
				"y":     roundUnit4(reg.Box.Y),
				"w":     roundUnit4(reg.Box.W),
				"h":     roundUnit4(reg.Box.H),
				"label": reg.Category,
			}},
		})
	}
	return &A2UIApprovalRequest{
		Version:    "a2ui-1.0",
		SurfaceID:  surfaceID,
		Title:      fmt.Sprintf("Approval required: %s (%s)", act.Type, reg.Category),
		Category:   reg.Category,
		RegionID:   reg.ID,
		Action:     act,
		TargetBox:  reg.Box,
		Reason:     reason,
		Components: comps,
	}
}

// CheckAction enforces OriginGuard, step budget, rate cap, normalized [0,1] bounds,
// sensitive target regions (requiring A2UI ApprovalDiff grant), and optional external Warden.
func (p *GUISafetyPolicy) CheckAction(act GUIAction, obs ScreenObservation, step int, now time.Time) (Verdict, *A2UIApprovalRequest) {
	if p == nil {
		return Verdict{Allow: false, Reason: "gui safety policy is nil (fail-closed)"}, nil
	}
	model := strings.TrimSpace(p.Model)
	if model == "" {
		model = DefaultGUIVLAModel
	}
	og := OriginGuard{AllowRestricted: p.AllowRestrictedOrigin, Getenv: p.Getenv}
	if err := og.Check(model); err != nil {
		return Verdict{Allow: false, Reason: err.Error()}, nil
	}

	// StopDone and EscalateHuman are always safe termination actions.
	if act.Type == GUIActionStopDone || act.Type == GUIActionEscalateHuman || act.Type == GUIActionScreenshot {
		return Verdict{Allow: true}, nil
	}

	maxSteps := p.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 25
	}
	if step >= maxSteps {
		return Verdict{Allow: false, Reason: fmt.Sprintf("gui step budget exceeded (%d >= %d)", step, maxSteps)}, nil
	}

	// Enforce rolling 60-second rate cap.
	maxRate := p.MaxActionsPerMinute
	if maxRate <= 0 {
		maxRate = 60
	}
	p.mu.Lock()
	cutoff := now.Add(-time.Minute)
	kept := p.actionTimes[:0]
	for _, ts := range p.actionTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	p.actionTimes = kept
	if len(p.actionTimes) >= maxRate {
		p.mu.Unlock()
		return Verdict{Allow: false, Reason: fmt.Sprintf("gui action rate limit exceeded (%d/min)", maxRate)}, nil
	}
	p.mu.Unlock()

	// Validate action-specific normalized [0,1] coordinates.
	checkXY := false
	switch act.Type {
	case GUIActionClick, GUIActionDoubleClick:
		checkXY = true
		if !isFiniteUnit(act.X) || !isFiniteUnit(act.Y) {
			return Verdict{Allow: false, Reason: fmt.Sprintf("coordinates out of [0,1] bounds: (%.4f, %.4f)", act.X, act.Y)}, nil
		}
	case GUIActionDrag:
		checkXY = true
		if !isFiniteUnit(act.X) || !isFiniteUnit(act.Y) || !isFiniteUnit(act.EndX) || !isFiniteUnit(act.EndY) {
			return Verdict{Allow: false, Reason: "drag coordinates out of [0,1] bounds"}, nil
		}
	case GUIActionScroll:
		if !isFiniteUnit(act.X) || !isFiniteUnit(act.Y) ||
			math.IsNaN(act.ScrollDX) || math.IsInf(act.ScrollDX, 0) ||
			math.IsNaN(act.ScrollDY) || math.IsInf(act.ScrollDY, 0) ||
			math.Abs(act.ScrollDX) > 1.0 || math.Abs(act.ScrollDY) > 1.0 {
			return Verdict{Allow: false, Reason: "scroll coordinates or delta out of [-1,1] bounds"}, nil
		}
	case GUIActionTypeText:
		if strings.TrimSpace(act.Text) == "" {
			return Verdict{Allow: false, Reason: "type_text requires non-empty text"}, nil
		}
	case GUIActionPressKey:
		if strings.TrimSpace(act.Key) == "" {
			return Verdict{Allow: false, Reason: "press_key requires non-empty key"}, nil
		}
	case GUIActionWait:
		if act.WaitMS < 0 || act.WaitMS > 30000 {
			return Verdict{Allow: false, Reason: fmt.Sprintf("wait_ms out of [0,30000] bounds: %d", act.WaitMS)}, nil
		}
	default:
		return Verdict{Allow: false, Reason: fmt.Sprintf("unknown gui action %q (fail-closed)", act.Type)}, nil
	}

	// Combine static policy sensitive regions with per-observation detected sensitive boxes.
	allRegions := make([]SensitiveRegion, 0, len(p.SensitiveRegions)+len(obs.SensitiveBoxes))
	allRegions = append(allRegions, p.SensitiveRegions...)
	allRegions = append(allRegions, obs.SensitiveBoxes...)

	if checkXY {
		for _, reg := range allRegions {
			if err := reg.Box.Validate(); err != nil {
				continue
			}
			hit := reg.Box.Contains(act.X, act.Y) || (act.Type == GUIActionDrag && reg.Box.Contains(act.EndX, act.EndY))
			if !hit {
				continue
			}
			if reg.RequireApproval || p.isBlockedCategory(reg.Category) {
				if !p.hasValidApproval(act.ApprovalToken, reg.Category, act.X, act.Y, now) {
					reason := fmt.Sprintf("blocked sensitive %s region (%s) at (%.4f, %.4f): A2UI ApprovalDiff required",
						reg.Category, reg.Box.Label, act.X, act.Y)
					return Verdict{Allow: false, Reason: reason}, buildA2UIApprovalRequest(act, reg, obs, reason)
				}
			}
		}
	}

	// Block typing into a sensitive focused field (e.g. password/banking) without approval.
	if act.Type == GUIActionTypeText && p.isBlockedCategory(obs.FocusedCategory) {
		if !p.hasValidApproval(act.ApprovalToken, obs.FocusedCategory, act.X, act.Y, now) {
			reg := SensitiveRegion{
				ID:       "focused-" + obs.FocusedCategory,
				Category: obs.FocusedCategory,
				Box:      NormalizedBox{X: 0.1, Y: 0.4, W: 0.8, H: 0.1, Label: obs.FocusedCategory + " input"},
			}
			reason := fmt.Sprintf("blocked type_text into sensitive focused %s field: A2UI ApprovalDiff required", obs.FocusedCategory)
			return Verdict{Allow: false, Reason: reason}, buildA2UIApprovalRequest(act, reg, obs, reason)
		}
	}

	if p.ExternalWarden != nil {
		v := p.ExternalWarden.Check(ToolCall{
			ID:   fmt.Sprintf("vla-gui-%d", step),
			Name: "vla_gui_" + string(act.Type),
			Input: map[string]any{
				"type":   string(act.Type),
				"x":      roundUnit4(act.X),
				"y":      roundUnit4(act.Y),
				"text":   act.Text,
				"key":    act.Key,
				"reason": act.Reason,
			},
		})
		if !v.Allow {
			return v, nil
		}
	}

	p.mu.Lock()
	p.actionTimes = append(p.actionTimes, now)
	p.mu.Unlock()
	return Verdict{Allow: true}, nil
}

// VLAAPhase captures the VLAA-GUI control state machine transitions.
type VLAAPhase string

const (
	VLAAPhaseAct      VLAAPhase = "ACT"
	VLAAPhaseStop     VLAAPhase = "STOP"
	VLAAPhaseRecover  VLAAPhase = "RECOVER"
	VLAAPhaseSearch   VLAAPhase = "SEARCH"
	VLAAPhaseEscalate VLAAPhase = "ESCALATE"
)

// GoalCondition specifies completeness-aware STOP post-conditions.
type GoalCondition struct {
	RequiredText    []string
	ForbiddenText   []string
	TargetDHash     *uint64
	MaxDHashDist    int
	MinStableFrames int
	Predicate       func(ScreenObservation) bool
}

// Matches reports whether obs satisfies all explicit goal post-conditions.
func (g GoalCondition) Matches(obs ScreenObservation) bool {
	hasRule := len(g.RequiredText) > 0 || len(g.ForbiddenText) > 0 || g.TargetDHash != nil || g.Predicate != nil
	if !hasRule {
		return false
	}
	lowerText := strings.ToLower(obs.AccessibilityText)
	for _, req := range g.RequiredText {
		if !strings.Contains(lowerText, strings.ToLower(req)) {
			return false
		}
	}
	for _, forbid := range g.ForbiddenText {
		if strings.Contains(lowerText, strings.ToLower(forbid)) {
			return false
		}
	}
	if g.TargetDHash != nil {
		maxDist := g.MaxDHashDist
		if maxDist <= 0 {
			maxDist = 4
		}
		if HammingDistance64(obs.DHash, *g.TargetDHash) > maxDist {
			return false
		}
	}
	if g.Predicate != nil && !g.Predicate(obs) {
		return false
	}
	return true
}

// GUITurnFrame stores one GUI action and its pre/post observations for folding and loop analysis.
type GUITurnFrame struct {
	Step              int               `json:"step"`
	Phase             VLAAPhase         `json:"phase"`
	Action            GUIAction         `json:"action"`
	BeforeDHash       uint64            `json:"before_dhash"`
	AfterDHash        uint64            `json:"after_dhash"`
	ScreenChanged     bool              `json:"screen_changed"`
	Allowed           bool              `json:"allowed"`
	BlockReason       string            `json:"block_reason,omitempty"`
	UIDiffSummary     string            `json:"ui_diff_summary"`
	Observation       ScreenObservation `json:"observation"`
}

// GUIFoldStats summarizes MM-ContextFold visual token savings across GUI steps.
type GUIFoldStats struct {
	TotalFrames           int      `json:"total_frames"`
	KeptFullScreenshots   int      `json:"kept_full_screenshots"`
	FoldedScreenshots     int      `json:"folded_screenshots"`
	EstimatedTokensBefore int      `json:"estimated_tokens_before"`
	EstimatedTokensAfter  int      `json:"estimated_tokens_after"`
	SavedPercent          float64  `json:"saved_percent"`
	PreservedHandles      []string `json:"preserved_handles,omitempty"`
}

// FoldGUIHistory applies MM-ContextFold to GUI trajectories: it retains only the
// latest keepLatest (default K=2) full screenshots as image ContentParts while
// folding older frames into compact deterministic "[Step N: action -> UI diff]"
// text markers with preserved media handles for on-demand SEARCH recovery.
func FoldGUIHistory(frames []GUITurnFrame, keepLatest int) ([]Message, GUIFoldStats) {
	if keepLatest <= 0 {
		keepLatest = DefaultGUIKeepLatestScreenshots
	}
	stats := GUIFoldStats{TotalFrames: len(frames)}
	if len(frames) == 0 {
		return nil, stats
	}

	// Measure raw uncompacted visual tokens first.
	rawHistory := make([]Message, 0, len(frames))
	for _, f := range frames {
		w, h := f.Observation.Width, f.Observation.Height
		if w <= 0 || h <= 0 {
			w, h = 1080, 2400
		}
		rawPart := ContentPart{
			Type:        "image",
			MediaHandle: f.Observation.MediaHandle,
			MIME:        "image/png",
			Width:       w,
			Height:      h,
		}
		rawHistory = append(rawHistory, Message{Role: "user", Parts: []ContentPart{rawPart}})
	}
	stats.EstimatedTokensBefore = EstimateVisualTokens(rawHistory)

	cut := len(frames) - keepLatest
	if cut < 0 {
		cut = 0
	}

	out := make([]Message, 0, len(frames))
	for i, f := range frames {
		w, h := f.Observation.Width, f.Observation.Height
		if w <= 0 || h <= 0 {
			w, h = 1080, 2400
		}
		if i < cut {
			shortHash := f.Observation.MediaHandle
			if strings.HasPrefix(shortHash, MediaHandlePrefix) {
				hexPart := strings.TrimPrefix(shortHash, MediaHandlePrefix)
				if len(hexPart) > 12 {
					hexPart = hexPart[:12]
				}
				shortHash = MediaHandlePrefix + hexPart
			}
			marker := fmt.Sprintf("[Folded %s (%dx%d): Step %d %s -> %s (dHash %016x->%016x, changed=%t)]",
				shortHash, w, h, f.Step, f.Action.Signature(), f.UIDiffSummary, f.BeforeDHash, f.AfterDHash, f.ScreenChanged)
			out = append(out, Message{
				Role: "user",
				Parts: []ContentPart{{
					Type:        "text",
					Text:        marker,
					MediaHandle: f.Observation.MediaHandle,
					MIME:        "image/png",
					Width:       w,
					Height:      h,
					FoldedText:  f.UIDiffSummary,
				}},
			})
			stats.FoldedScreenshots++
			if f.Observation.MediaHandle != "" {
				stats.PreservedHandles = append(stats.PreservedHandles, f.Observation.MediaHandle)
			}
		} else {
			out = append(out, Message{
				Role: "user",
				Parts: []ContentPart{{
					Type:        "image",
					MediaHandle: f.Observation.MediaHandle,
					MIME:        "image/png",
					Width:       w,
					Height:      h,
					Alt:         f.UIDiffSummary,
				}},
			})
			stats.KeptFullScreenshots++
		}
	}

	stats.EstimatedTokensAfter = EstimateVisualTokens(out)
	if stats.EstimatedTokensBefore > 0 && stats.EstimatedTokensBefore > stats.EstimatedTokensAfter {
		stats.SavedPercent = math.Round(
			(float64(stats.EstimatedTokensBefore-stats.EstimatedTokensAfter)/float64(stats.EstimatedTokensBefore))*1000,
		) / 10
	}
	return out, stats
}

// GUIPlanner proposes the next GUIAction given folded history, current observation,
// and an optional VLAA recovery/search hint.
type GUIPlanner interface {
	Propose(ctx context.Context, obs ScreenObservation, folded []Message, hint string) (GUIAction, error)
}

// GUIPlannerFunc adapts a plain function into a GUIPlanner.
type GUIPlannerFunc func(ctx context.Context, obs ScreenObservation, folded []Message, hint string) (GUIAction, error)

func (f GUIPlannerFunc) Propose(ctx context.Context, obs ScreenObservation, folded []Message, hint string) (GUIAction, error) {
	return f(ctx, obs, folded, hint)
}

// VLAAControllerOptions configures the VLAA-GUI Stop/Recover/Search state machine.
type VLAAControllerOptions struct {
	Driver              GUIDriver
	Policy              *GUISafetyPolicy
	Goal                GoalCondition
	KeepLatestFrames    int // MM-ContextFold K (default 2)
	DHashNoiseThreshold int // max Hamming distance treated as unchanged screen (default 2)
	MaxRecoveryAttempts int // default 3 before escalating to human
	Now                 func() time.Time
}

// VLAARunResult summarizes a completed VLAA-GUI episode.
type VLAARunResult struct {
	Completed           bool                 `json:"completed"`
	FinalPhase          VLAAPhase            `json:"final_phase"`
	StopReason          string               `json:"stop_reason"`
	StepsExecuted       int                  `json:"steps_executed"`
	LoopsDetected       int                  `json:"loops_detected"`
	RecoveriesTriggered int                  `json:"recoveries_triggered"`
	SafetyBlocks        int                  `json:"safety_blocks"`
	PendingApproval     *A2UIApprovalRequest `json:"pending_approval,omitempty"`
	FoldStats           GUIFoldStats         `json:"fold_stats"`
	Frames              []GUITurnFrame       `json:"frames"`
}

// VLAAController runs the completeness-aware STOP, loop-breaker RECOVER, and
// MM-ContextFold SEARCH loop over any GUIDriver and GUISafetyPolicy.
type VLAAController struct {
	opts             VLAAControllerOptions
	frames           []GUITurnFrame
	stateHashes      []uint64
	noopCounts       map[string]int
	pairCounts       map[string]int
	stableMatchCount int
	recoveryCount    int
	loopsDetected    int
	safetyBlocks     int
}

// NewVLAAController builds a VLAA-GUI controller with safe defaults.
func NewVLAAController(opts VLAAControllerOptions) *VLAAController {
	if opts.Policy == nil {
		opts.Policy = DefaultGUISafetyPolicy()
	}
	if opts.KeepLatestFrames <= 0 {
		opts.KeepLatestFrames = DefaultGUIKeepLatestScreenshots
	}
	if opts.DHashNoiseThreshold <= 0 {
		opts.DHashNoiseThreshold = 2
	}
	if opts.MaxRecoveryAttempts <= 0 {
		opts.MaxRecoveryAttempts = 3
	}
	return &VLAAController{
		opts:       opts,
		noopCounts: make(map[string]int),
		pairCounts: make(map[string]int),
	}
}

func (c *VLAAController) now() time.Time {
	if c.opts.Now != nil {
		return c.opts.Now()
	}
	return time.Now().UTC()
}

func (c *VLAAController) checkGoalComplete(obs ScreenObservation, prevDHash uint64, hasPrev bool) bool {
	if !c.opts.Goal.Matches(obs) {
		c.stableMatchCount = 0
		return false
	}
	need := c.opts.Goal.MinStableFrames
	if need <= 0 {
		need = 1
	}
	if !hasPrev || HammingDistance64(prevDHash, obs.DHash) <= c.opts.DHashNoiseThreshold || need == 1 {
		c.stableMatchCount++
	} else {
		c.stableMatchCount = 1
	}
	return c.stableMatchCount >= need
}

func (c *VLAAController) detectLoop(sig string, beforeHash, afterHash uint64) (bool, string) {
	changed := HammingDistance64(beforeHash, afterHash) > c.opts.DHashNoiseThreshold
	if !changed {
		key := fmt.Sprintf("%s|%016x", sig, beforeHash)
		c.noopCounts[key]++
		if c.noopCounts[key] >= 2 {
			return true, fmt.Sprintf("repeated no-op transition %s on dHash %016x (%dx)", sig, beforeHash, c.noopCounts[key])
		}
	}

	c.stateHashes = append(c.stateHashes, afterHash)
	n := len(c.stateHashes)
	// Detect A -> B -> A oscillation across consecutive states.
	if n >= 3 && HammingDistance64(c.stateHashes[n-1], c.stateHashes[n-3]) <= c.opts.DHashNoiseThreshold &&
		HammingDistance64(c.stateHashes[n-1], c.stateHashes[n-2]) > c.opts.DHashNoiseThreshold {
		pairKey := fmt.Sprintf("%016x->%016x", beforeHash, afterHash)
		c.pairCounts[pairKey]++
		if c.pairCounts[pairKey] >= 1 && n >= 4 &&
			HammingDistance64(c.stateHashes[n-2], c.stateHashes[n-4]) <= c.opts.DHashNoiseThreshold {
			return true, fmt.Sprintf("oscillating A->B->A UI cycle (%016x <-> %016x)", c.stateHashes[n-2], c.stateHashes[n-1])
		}
		if c.pairCounts[pairKey] >= 2 {
			return true, fmt.Sprintf("repeated UI bounce cycle (%016x -> %016x)", beforeHash, afterHash)
		}
	}
	return false, ""
}

func (c *VLAAController) nextRecoveryAction(loopReason string) (VLAAPhase, GUIAction, string) {
	c.recoveryCount++
	if c.recoveryCount > c.opts.MaxRecoveryAttempts {
		return VLAAPhaseEscalate, GUIAction{
			Type:   GUIActionEscalateHuman,
			Reason: fmt.Sprintf("loop-breaker recovery budget exhausted after %d attempts: %s", c.opts.MaxRecoveryAttempts, loopReason),
		}, "recovery budget exhausted"
	}
	switch c.recoveryCount {
	case 1:
		return VLAAPhaseSearch, GUIAction{
			Type:     GUIActionScroll,
			X:        0.5,
			Y:        0.5,
			ScrollDY: 0.35,
			Reason:   "VLAA RECOVER/SEARCH step 1: scroll viewport and refresh accessibility tree after " + loopReason,
		}, "RECOVER: previous action looped (" + loopReason + "); scrolled viewport, inspect updated accessibility tree and pick an alternate target"
	case 2:
		return VLAAPhaseRecover, GUIAction{
			Type:   GUIActionPressKey,
			Key:    "BACK",
			Reason: "VLAA RECOVER step 2: dismiss modal or step back after " + loopReason,
		}, "RECOVER: dismissed blocking dialog via BACK; re-plan from current screen without repeating failed click"
	default:
		return VLAAPhaseSearch, GUIAction{
			Type:   GUIActionPressKey,
			Key:    "ESCAPE",
			Reason: "VLAA RECOVER step 3: escape focus trap after " + loopReason,
		}, "RECOVER: sent ESCAPE to clear focus trap; try an alternate element or stop/escalate"
	}
}

func summarizeUIDiff(before, after ScreenObservation, changed bool) string {
	if !changed {
		return "no visual change"
	}
	if after.AccessibilityText != "" && after.AccessibilityText != before.AccessibilityText {
		return "UI updated: " + collapseFoldText(after.AccessibilityText, 90)
	}
	return fmt.Sprintf("screen changed (hamming=%d)", HammingDistance64(before.DHash, after.DHash))
}

// Run executes a full bounded VLAA-GUI episode with Stop, Recover, Search,
// MM-ContextFold, and Warden GUISafetyPolicy enforcement.
func (c *VLAAController) Run(ctx context.Context, planner GUIPlanner) (VLAARunResult, error) {
	if c.opts.Driver == nil {
		return VLAARunResult{}, errors.New("vlaa controller requires a GUIDriver")
	}
	if planner == nil {
		return VLAARunResult{}, errors.New("vlaa controller requires a GUIPlanner")
	}

	obs, err := c.opts.Driver.Capture(ctx)
	if err != nil {
		return VLAARunResult{}, fmt.Errorf("initial capture: %w", err)
	}
	c.stateHashes = append(c.stateHashes, obs.DHash)

	// Immediate completeness check: avoid spending even 1 turn if already satisfied.
	if c.checkGoalComplete(obs, obs.DHash, false) {
		_, stats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
		return VLAARunResult{
			Completed:  true,
			FinalPhase: VLAAPhaseStop,
			StopReason: "goal post-conditions satisfied on initial observation",
			FoldStats:  stats,
			Frames:     c.frames,
		}, nil
	}

	maxSteps := c.opts.Policy.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 25
	}
	recoveryHint := ""
	var pendingRecovery *GUIAction
	pendingPhase := VLAAPhaseAct

	for step := 0; step < maxSteps; step++ {
		folded, foldStats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
		var act GUIAction
		phase := VLAAPhaseAct

		if pendingRecovery != nil {
			act = *pendingRecovery
			phase = pendingPhase
			pendingRecovery = nil
		} else {
			act, err = planner.Propose(ctx, obs, folded, recoveryHint)
			if err != nil {
				return VLAARunResult{
					Completed:           false,
					FinalPhase:          VLAAPhaseEscalate,
					StopReason:          "planner error: " + err.Error(),
					StepsExecuted:       len(c.frames),
					LoopsDetected:       c.loopsDetected,
					RecoveriesTriggered: c.recoveryCount,
					SafetyBlocks:        c.safetyBlocks,
					FoldStats:           foldStats,
					Frames:              c.frames,
				}, err
			}
			recoveryHint = ""
		}

		if act.Type == GUIActionStopDone {
			completed := c.opts.Goal.Matches(obs) || (len(c.opts.Goal.RequiredText) == 0 && c.opts.Goal.TargetDHash == nil && c.opts.Goal.Predicate == nil)
			return VLAARunResult{
				Completed:           completed,
				FinalPhase:          VLAAPhaseStop,
				StopReason:          nonEmptyOr(act.Reason, "planner signaled stop_done"),
				StepsExecuted:       len(c.frames),
				LoopsDetected:       c.loopsDetected,
				RecoveriesTriggered: c.recoveryCount,
				SafetyBlocks:        c.safetyBlocks,
				FoldStats:           foldStats,
				Frames:              c.frames,
			}, nil
		}
		if act.Type == GUIActionEscalateHuman {
			return VLAARunResult{
				Completed:           false,
				FinalPhase:          VLAAPhaseEscalate,
				StopReason:          nonEmptyOr(act.Reason, "escalated to human operator"),
				StepsExecuted:       len(c.frames),
				LoopsDetected:       c.loopsDetected,
				RecoveriesTriggered: c.recoveryCount,
				SafetyBlocks:        c.safetyBlocks,
				FoldStats:           foldStats,
				Frames:              c.frames,
			}, nil
		}

		// Fail-closed Warden action fence check BEFORE executing on driver.
		verdict, approvalReq := c.opts.Policy.CheckAction(act, obs, step, c.now())
		if !verdict.Allow {
			c.safetyBlocks++
			c.frames = append(c.frames, GUITurnFrame{
				Step:          step + 1,
				Phase:         VLAAPhaseEscalate,
				Action:        act,
				BeforeDHash:   obs.DHash,
				AfterDHash:    obs.DHash,
				ScreenChanged: false,
				Allowed:       false,
				BlockReason:   verdict.Reason,
				UIDiffSummary: "blocked by GUISafetyPolicy",
				Observation:   obs,
			})
			_, stats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
			return VLAARunResult{
				Completed:           false,
				FinalPhase:          VLAAPhaseEscalate,
				StopReason:          verdict.Reason,
				StepsExecuted:       len(c.frames),
				LoopsDetected:       c.loopsDetected,
				RecoveriesTriggered: c.recoveryCount,
				SafetyBlocks:        c.safetyBlocks,
				PendingApproval:     approvalReq,
				FoldStats:           stats,
				Frames:              c.frames,
			}, nil
		}

		before := obs
		nextObs, err := c.opts.Driver.Execute(ctx, act)
		if err != nil {
			_, stats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
			return VLAARunResult{
				Completed:           false,
				FinalPhase:          VLAAPhaseEscalate,
				StopReason:          "driver execution failed: " + err.Error(),
				StepsExecuted:       len(c.frames),
				LoopsDetected:       c.loopsDetected,
				RecoveriesTriggered: c.recoveryCount,
				SafetyBlocks:        c.safetyBlocks,
				FoldStats:           stats,
				Frames:              c.frames,
			}, err
		}

		changed := HammingDistance64(before.DHash, nextObs.DHash) > c.opts.DHashNoiseThreshold
		frame := GUITurnFrame{
			Step:          step + 1,
			Phase:         phase,
			Action:        act,
			BeforeDHash:   before.DHash,
			AfterDHash:    nextObs.DHash,
			ScreenChanged: changed,
			Allowed:       true,
			UIDiffSummary: summarizeUIDiff(before, nextObs, changed),
			Observation:   nextObs,
		}
		c.frames = append(c.frames, frame)
		obs = nextObs

		// 1. Completeness-aware STOP check immediately after action.
		if c.checkGoalComplete(obs, before.DHash, true) {
			_, stats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
			return VLAARunResult{
				Completed:           true,
				FinalPhase:          VLAAPhaseStop,
				StopReason:          fmt.Sprintf("goal post-conditions verified at step %d", step+1),
				StepsExecuted:       len(c.frames),
				LoopsDetected:       c.loopsDetected,
				RecoveriesTriggered: c.recoveryCount,
				SafetyBlocks:        c.safetyBlocks,
				FoldStats:           stats,
				Frames:              c.frames,
			}, nil
		}

		// 2. Loop-breaker RECOVER check.
		if phase == VLAAPhaseAct {
			if looped, reason := c.detectLoop(act.Signature(), before.DHash, obs.DHash); looped {
				c.loopsDetected++
				rPhase, rAct, rHint := c.nextRecoveryAction(reason)
				if rPhase == VLAAPhaseEscalate {
					_, stats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
					return VLAARunResult{
						Completed:           false,
						FinalPhase:          VLAAPhaseEscalate,
						StopReason:          rAct.Reason,
						StepsExecuted:       len(c.frames),
						LoopsDetected:       c.loopsDetected,
						RecoveriesTriggered: c.recoveryCount,
						SafetyBlocks:        c.safetyBlocks,
						FoldStats:           stats,
						Frames:              c.frames,
					}, nil
				}
				pendingRecovery = &rAct
				pendingPhase = rPhase
				recoveryHint = rHint
			}
		}
	}

	_, stats := FoldGUIHistory(c.frames, c.opts.KeepLatestFrames)
	return VLAARunResult{
		Completed:           false,
		FinalPhase:          VLAAPhaseEscalate,
		StopReason:          fmt.Sprintf("step budget exhausted (%d steps)", maxSteps),
		StepsExecuted:       len(c.frames),
		LoopsDetected:       c.loopsDetected,
		RecoveriesTriggered: c.recoveryCount,
		SafetyBlocks:        c.safetyBlocks,
		FoldStats:           stats,
		Frames:              c.frames,
	}, nil
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}

// VLAAGUITool adapts a GUIDriver + GUISafetyPolicy to sprig's standard Tool interface.
type VLAAGUITool struct {
	Driver GUIDriver
	Policy *GUISafetyPolicy
	Now    func() time.Time
	mu     sync.Mutex
	step   int
}

func (t *VLAAGUITool) Name() string { return "vla_gui" }

func (t *VLAAGUITool) Run(in map[string]any) (string, error) {
	if t.Driver == nil || t.Policy == nil {
		return "", errors.New("vla_gui: driver and policy are required")
	}
	act := GUIAction{
		Type:          GUIActionType(strings.ToLower(strings.TrimSpace(str(in["type"])))),
		X:             floatArg(in["x"]),
		Y:             floatArg(in["y"]),
		EndX:          floatArg(in["end_x"]),
		EndY:          floatArg(in["end_y"]),
		Text:          str(in["text"]),
		Key:           str(in["key"]),
		ScrollDX:      floatArg(in["scroll_dx"]),
		ScrollDY:      floatArg(in["scroll_dy"]),
		WaitMS:        intArg(in["wait_ms"]),
		Reason:        str(in["reason"]),
		ApprovalToken: str(in["approval_token"]),
	}
	ctx := context.Background()
	obs, err := t.Driver.Capture(ctx)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if t.Now != nil {
		now = t.Now()
	}
	t.mu.Lock()
	step := t.step
	t.mu.Unlock()

	verdict, req := t.Policy.CheckAction(act, obs, step, now)
	if !verdict.Allow {
		if req != nil {
			b, _ := json.Marshal(req)
			return string(b), errors.New(verdict.Reason)
		}
		return "", errors.New(verdict.Reason)
	}
	next, err := t.Driver.Execute(ctx, act)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.step++
	t.mu.Unlock()
	out, _ := json.Marshal(map[string]any{
		"ok":           true,
		"step":         next.Step,
		"dhash":        fmt.Sprintf("%016x", next.DHash),
		"media_handle": next.MediaHandle,
		"width":        next.Width,
		"height":       next.Height,
	})
	return string(out), nil
}

func floatArg(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}
