package sprig

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"
	"time"
)

func makeGradientPNG(t *testing.T, w, h int, invert bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x * 255) / w)
			if invert {
				v = 255 - v
			}
			img.Set(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestComputeImageDHashAndNormalizedBoxes(t *testing.T) {
	pngA := makeGradientPNG(t, 64, 64, false)
	pngB := makeGradientPNG(t, 64, 64, true)

	hA, wA, hhA, err := ComputeImageDHash(pngA)
	if err != nil {
		t.Fatalf("ComputeImageDHash A: %v", err)
	}
	if wA != 64 || hhA != 64 {
		t.Fatalf("want 64x64, got %dx%d", wA, hhA)
	}
	hB, _, _, err := ComputeImageDHash(pngB)
	if err != nil {
		t.Fatalf("ComputeImageDHash B: %v", err)
	}
	if dist := HammingDistance64(hA, hA); dist != 0 {
		t.Fatalf("identical image distance = %d, want 0", dist)
	}
	if dist := HammingDistance64(hA, hB); dist < 32 {
		t.Fatalf("inverted gradient distance = %d, want >= 32", dist)
	}

	box := NormalizedBox{X: 0.25, Y: 0.5, W: 0.5, H: 0.2, Label: "submit"}
	if err := box.Validate(); err != nil {
		t.Fatalf("valid box rejected: %v", err)
	}
	if !box.Contains(0.5, 0.6) || box.Contains(0.1, 0.1) {
		t.Fatalf("box.Contains unexpected result")
	}
	cx, cy := box.Center()
	if cx != 0.5 || cy != 0.6 {
		t.Fatalf("Center = (%.4f, %.4f), want (0.5, 0.6)", cx, cy)
	}

	px, py, err := NormalizedToPixels(0.5, 0.25, 1080, 2400)
	if err != nil {
		t.Fatalf("NormalizedToPixels: %v", err)
	}
	if px != 540 || py != 600 {
		t.Fatalf("pixels = (%d,%d), want (540,600)", px, py)
	}
	if _, _, err := NormalizedToPixels(1.2, 0.5, 1080, 2400); err == nil {
		t.Fatal("expected out-of-bounds coordinate error")
	}
}

func TestADBEmulatorDriverCommands(t *testing.T) {
	pngBytes := makeGradientPNG(t, 108, 240, false)
	var calls []string
	drv := &ADBEmulatorDriver{
		ADBPath: "adb",
		Serial:  "emulator-5554",
		CmdRunner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			cmdLine := name + " " + strings.Join(args, " ")
			calls = append(calls, cmdLine)
			if strings.Contains(cmdLine, "wm size") {
				return []byte("Physical size: 1080x2400\n"), nil
			}
			if strings.Contains(cmdLine, "screencap -p") {
				return pngBytes, nil
			}
			return []byte("ok"), nil
		},
	}

	ctx := context.Background()
	obs, err := drv.Execute(ctx, GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.5})
	if err != nil {
		t.Fatalf("click failed: %v", err)
	}
	if obs.DHash == 0 && len(obs.ImagePNG) == 0 {
		t.Fatalf("expected screencap bytes and dhash")
	}
	if _, err := drv.Execute(ctx, GUIAction{Type: GUIActionPressKey, Key: "BACK"}); err != nil {
		t.Fatalf("press_key BACK failed: %v", err)
	}
	if _, err := drv.Execute(ctx, GUIAction{Type: GUIActionTypeText, Text: "hello world"}); err != nil {
		t.Fatalf("type_text failed: %v", err)
	}
	if _, err := drv.Execute(ctx, GUIAction{Type: GUIActionTypeText, Text: "bad;rm -rf /"}); err == nil {
		t.Fatal("expected shell metacharacters in type_text to fail closed")
	}

	joined := strings.Join(calls, "\n")
	for _, want := range []string{
		"adb -s emulator-5554 shell wm size",
		"adb -s emulator-5554 shell input tap 540 1200",
		"adb -s emulator-5554 shell input keyevent KEYCODE_BACK",
		"adb -s emulator-5554 shell input text hello%sworld",
		"adb -s emulator-5554 exec-out screencap -p",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected adb call %q in:\n%s", want, joined)
		}
	}
}

func TestGUISafetyPolicyFenceAndA2UIApproval(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// 1. Restricted-origin GUI model (UI-TARS) fails closed by default.
	restrictedPolicy := DefaultGUISafetyPolicy()
	restrictedPolicy.Model = "ByteDance-Seed/UI-TARS-1.5-7B"
	v, _ := restrictedPolicy.CheckAction(GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.5}, ScreenObservation{}, 0, now)
	if v.Allow || !strings.Contains(v.Reason, "OriginGuard") {
		t.Fatalf("expected OriginGuard block for UI-TARS, got allow=%v reason=%q", v.Allow, v.Reason)
	}

	// 2. Coordinate bounds check (NaN and >1.0 blocked).
	policy := DefaultGUISafetyPolicy()
	policy.SensitiveRegions = []SensitiveRegion{{
		ID:       "checkout-pay",
		Category: "checkout",
		Box:      NormalizedBox{X: 0.2, Y: 0.7, W: 0.6, H: 0.15, Label: "Pay Now"},
	}}
	v, _ = policy.CheckAction(GUIAction{Type: GUIActionClick, X: math.NaN(), Y: 0.5}, ScreenObservation{}, 0, now)
	if v.Allow {
		t.Fatal("expected NaN coordinate click to be denied")
	}
	v, _ = policy.CheckAction(GUIAction{Type: GUIActionClick, X: 1.5, Y: 0.5}, ScreenObservation{}, 0, now)
	if v.Allow {
		t.Fatal("expected >1.0 coordinate click to be denied")
	}

	// 3. Sensitive region blocked without A2UI ApprovalDiff grant, emitting a2ui-1.0 payload.
	obs := ScreenObservation{
		DHash:       0x1122334455667788,
		MediaHandle: MediaHandlePrefix + strings.Repeat("a", 64),
	}
	v, req := policy.CheckAction(GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.75}, obs, 1, now)
	if v.Allow {
		t.Fatal("expected checkout region click to be blocked without ApprovalDiff")
	}
	if req == nil || req.Version != "a2ui-1.0" || req.Category != "checkout" {
		t.Fatalf("expected valid a2ui-1.0 ApprovalDiff request, got %+v", req)
	}

	// 4. Explicit valid A2UI ApprovalDiff grant unlocks the approved box.
	policy.Approvals["tok-approve-1"] = ApprovalDiffGrant{
		SurfaceID:  req.SurfaceID,
		Token:      "tok-approve-1",
		Category:   "checkout",
		Box:        req.TargetBox,
		ApprovedBy: "operator",
		ExpiresAt:  now.Add(5 * time.Minute),
	}
	v, req2 := policy.CheckAction(GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.75, ApprovalToken: "tok-approve-1"}, obs, 1, now)
	if !v.Allow || req2 != nil {
		t.Fatalf("expected approved checkout click to succeed, got allow=%v reason=%q", v.Allow, v.Reason)
	}

	// 5. Rate limit enforcement.
	ratePolicy := DefaultGUISafetyPolicy()
	ratePolicy.MaxActionsPerMinute = 2
	for i := 0; i < 2; i++ {
		if vr, _ := ratePolicy.CheckAction(GUIAction{Type: GUIActionClick, X: 0.1, Y: 0.1}, obs, i, now); !vr.Allow {
			t.Fatalf("action %d unexpectedly blocked: %s", i, vr.Reason)
		}
	}
	if vr, _ := ratePolicy.CheckAction(GUIAction{Type: GUIActionClick, X: 0.1, Y: 0.1}, obs, 2, now); vr.Allow {
		t.Fatal("expected 3rd action within 1 minute to hit rate limit")
	}
}

func TestVLAAControllerStopRecoverAndFold(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// Scenario A: Stuck offscreen button -> planner repeats failing click twice ->
	// VLAA loop-breaker detects no-op cycle, injects RECOVER scroll, reveals button, completes!
	scrolled := false
	drv := &DryRunMockDriver{
		Width:  1080,
		Height: 2400,
		Initial: ScreenObservation{
			DHash:             0x00000000000000ff,
			AccessibilityText: "Settings page top; Save button offscreen",
		},
		OnAction: func(act GUIAction, step int, cur ScreenObservation) (ScreenObservation, error) {
			if act.Type == GUIActionScroll {
				scrolled = true
				return ScreenObservation{
					DHash:             0xffff000000000000,
					AccessibilityText: "Settings page bottom; Save button visible at (0.5, 0.85)",
				}, nil
			}
			if act.Type == GUIActionClick && scrolled && act.Y > 0.7 {
				return ScreenObservation{
					DHash:             0x0f0f0f0f0f0f0f0f,
					AccessibilityText: "Saved successfully",
				}, nil
			}
			// Unchanged screen when clicking wrong area before scroll.
			return cur, nil
		},
		Now: func() time.Time { return now },
	}

	ctrl := NewVLAAController(VLAAControllerOptions{
		Driver: drv,
		Policy: DefaultGUISafetyPolicy(),
		Goal: GoalCondition{
			RequiredText: []string{"Saved successfully"},
		},
		KeepLatestFrames: 2,
		Now:              func() time.Time { return now },
	})

	planner := GUIPlannerFunc(func(_ context.Context, obs ScreenObservation, _ []Message, hint string) (GUIAction, error) {
		if strings.Contains(obs.AccessibilityText, "Save button visible") {
			return GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.85, Reason: "click revealed Save"}, nil
		}
		// Naive planner keeps clicking stale coordinates until VLAA RECOVER scrolls.
		return GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.5, Reason: "try click Save"}, nil
	})

	res, err := ctrl.Run(context.Background(), planner)
	if err != nil {
		t.Fatalf("ctrl.Run failed: %v", err)
	}
	if !res.Completed || res.FinalPhase != VLAAPhaseStop {
		t.Fatalf("expected Completed+STOP after RECOVER, got %+v", res)
	}
	if res.LoopsDetected != 1 || res.RecoveriesTriggered != 1 {
		t.Fatalf("expected 1 loop detected and 1 recovery, got loops=%d recoveries=%d", res.LoopsDetected, res.RecoveriesTriggered)
	}

	// Scenario B: Oscillating A -> B -> A modal trap -> RECOVER dismisses via BACK.
	modalOpen := true
	stateA := uint64(0x0000ffffffff0000)
	stateB := uint64(0xffff00000000ffff)
	drvOsc := &DryRunMockDriver{
		Initial: ScreenObservation{DHash: stateA, AccessibilityText: "Modal blocking A"},
		OnAction: func(act GUIAction, _ int, cur ScreenObservation) (ScreenObservation, error) {
			if act.Type == GUIActionPressKey && act.Key == "BACK" {
				modalOpen = false
				return ScreenObservation{DHash: 0x123456789abcdef0, AccessibilityText: "Modal dismissed; Submit ready"}, nil
			}
			if !modalOpen && act.Type == GUIActionClick {
				return ScreenObservation{DHash: 0xfedcba9876543210, AccessibilityText: "Order confirmed"}, nil
			}
			if act.Type == GUIActionScroll {
				return cur, nil
			}
			if cur.DHash == stateA {
				return ScreenObservation{DHash: stateB, AccessibilityText: "Modal tab B"}, nil
			}
			return ScreenObservation{DHash: stateA, AccessibilityText: "Modal blocking A"}, nil
		},
		Now: func() time.Time { return now },
	}
	ctrlOsc := NewVLAAController(VLAAControllerOptions{
		Driver: drvOsc,
		Policy: DefaultGUISafetyPolicy(),
		Goal:   GoalCondition{RequiredText: []string{"Order confirmed"}},
		Now:    func() time.Time { return now },
	})
	resOsc, err := ctrlOsc.Run(context.Background(), GUIPlannerFunc(func(_ context.Context, obs ScreenObservation, _ []Message, _ string) (GUIAction, error) {
		if strings.Contains(obs.AccessibilityText, "Submit ready") {
			return GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.8}, nil
		}
		return GUIAction{Type: GUIActionClick, X: 0.4, Y: 0.4}, nil
	}))
	if err != nil {
		t.Fatalf("oscillation Run error: %v", err)
	}
	if !resOsc.Completed || resOsc.LoopsDetected == 0 {
		t.Fatalf("expected oscillation loop recovery and completion, got %+v", resOsc)
	}
}

func TestFoldGUIHistoryKeepsLatestTwoScreenshots(t *testing.T) {
	frames := make([]GUITurnFrame, 0, 8)
	for i := 0; i < 8; i++ {
		frames = append(frames, GUITurnFrame{
			Step:          i + 1,
			Phase:         VLAAPhaseAct,
			Action:        GUIAction{Type: GUIActionClick, X: 0.5, Y: 0.1 * float64(i+1)},
			BeforeDHash:   uint64(i),
			AfterDHash:    uint64(i + 1),
			ScreenChanged: true,
			Allowed:       true,
			UIDiffSummary: "advanced wizard step",
			Observation: ScreenObservation{
				Step:        i + 1,
				Width:       1080,
				Height:      2400,
				MediaHandle: MediaHandlePrefix + strings.Repeat("0", 63) + string(rune('1'+i)),
				MIME:        "image/png",
			},
		})
	}
	msgs, stats := FoldGUIHistory(frames, 2)
	if len(msgs) != 8 {
		t.Fatalf("want 8 messages, got %d", len(msgs))
	}
	if stats.KeptFullScreenshots != 2 || stats.FoldedScreenshots != 6 {
		t.Fatalf("want kept=2 folded=6, got kept=%d folded=%d", stats.KeptFullScreenshots, stats.FoldedScreenshots)
	}
	if stats.SavedPercent < 60.0 {
		t.Fatalf("expected >=60%% visual token savings, got %.1f%% (before=%d after=%d)",
			stats.SavedPercent, stats.EstimatedTokensBefore, stats.EstimatedTokensAfter)
	}
	// Confirm preserved handle recovery works through existing RecoverMediaHandle.
	shortPrefix := strings.Repeat("0", 12)
	if _, ok := RecoverMediaHandle(msgs, shortPrefix); !ok {
		t.Fatal("expected RecoverMediaHandle to recover preserved handle from folded GUI frame")
	}
}

func TestVLAAGUIToolWithSprigExecutorAndWarden(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	drv := &DryRunMockDriver{Width: 1000, Height: 2000}
	tool := &VLAAGUITool{Driver: drv, Policy: DefaultGUISafetyPolicy()}

	execDeny := NewExecutor(map[string]Tool{tool.Name(): tool}, DenyAll{Reason: "warden blocked"})
	res := execDeny.Execute(ToolCall{ID: "c1", Name: "vla_gui", Input: map[string]any{"type": "click", "x": 0.5, "y": 0.5}})
	if res.Allowed || len(drv.Recorded) != 0 {
		t.Fatalf("expected DenyAll warden to block vla_gui before driver execution")
	}

	execAllow := NewExecutor(map[string]Tool{tool.Name(): tool}, AllowAll{})
	res2 := execAllow.Execute(ToolCall{ID: "c2", Name: "vla_gui", Input: map[string]any{"type": "click", "x": 0.5, "y": 0.5}})
	if !res2.Allowed || res2.Err != nil || len(drv.Recorded) != 1 {
		t.Fatalf("expected AllowAll vla_gui click to succeed, got %+v", res2)
	}
}

// A key code from the model reaches the device shell, so only a plain
// KEYCODE_ name passes; anything else fails closed and runs nothing.
func TestADBPressKeyTakesOnlyAPlainKeyCode(t *testing.T) {
	pngBytes := makeGradientPNG(t, 108, 240, false)
	var calls []string
	drv := &ADBEmulatorDriver{
		ADBPath: "adb",
		Serial:  "emulator-5554",
		CmdRunner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			cmdLine := name + " " + strings.Join(args, " ")
			calls = append(calls, cmdLine)
			if strings.Contains(cmdLine, "wm size") {
				return []byte("Physical size: 1080x2400\n"), nil
			}
			if strings.Contains(cmdLine, "screencap -p") {
				return pngBytes, nil
			}
			return []byte("ok"), nil
		},
	}
	ctx := context.Background()
	for _, bad := range []string{"KEYCODE_A;reboot", "KEYCODE_A reboot", "KEYCODE_", "KEYCODE_A$(id)", "keycode_a|x", "KEYCODE_A\nreboot"} {
		calls = nil
		if _, err := drv.Execute(ctx, GUIAction{Type: GUIActionPressKey, Key: bad}); err == nil || !strings.Contains(err.Error(), "unsupported press_key") {
			t.Errorf("press_key %q: err %v, want an unsupported press_key refusal", bad, err)
		}
		for _, c := range calls {
			if strings.Contains(c, "keyevent") {
				t.Errorf("press_key %q ran %q", bad, c)
			}
		}
	}
	calls = nil
	if _, err := drv.Execute(ctx, GUIAction{Type: GUIActionPressKey, Key: "keycode_volume_up"}); err != nil {
		t.Fatalf("a plain key code failed: %v", err)
	}
	if !strings.Contains(strings.Join(calls, "\n"), "input keyevent KEYCODE_VOLUME_UP") {
		t.Fatalf("a plain key code did not run: %v", calls)
	}
}
