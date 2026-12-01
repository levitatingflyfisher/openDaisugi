package sprig

import (
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRobotOriginGuardBlocksChineseVLAsByDefault(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	env := DefaultSO101SafetyEnvelope(now)

	for _, bad := range []string{"ByteDance-Seed/UI-TARS-1.5-7B", "Qwen/Qwen2.5-VL-7B", "deepseek-vla"} {
		if _, err := NewAsyncActionChunker(env, bad, 50, 4); err == nil || !strings.Contains(err.Error(), "OriginGuard") {
			t.Errorf("expected OriginGuard to block %q, got err=%v", bad, err)
		}
	}
	for _, good := range []string{DefaultRobotVLAModel, OpenVLAOFTModel, OpenPi05Model} {
		if c, err := NewAsyncActionChunker(env, good, 50, 4); err != nil || c == nil {
			t.Errorf("expected OriginGuard to allow Western/open VLA %q, got err=%v", good, err)
		}
	}
}

func TestRobotSafetyEnvelopeHardLimitsAndReceipt(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	env := DefaultSO101SafetyEnvelope(t0)
	env.Obstacles = []ObstacleCylinder{{
		ID:         "human-hand-zone",
		CenterX:    0.20,
		CenterY:    0.0,
		Radius:     0.06,
		MinZ:       0.0,
		MaxZ:       0.40,
		ClearanceM: 0.02,
	}}
	// Start cleanly away from the obstacle (pan rotated to +Y side).
	startQ := []float64{1.2, 0.25, 0.35, 0.20, 0.0, 0.2}
	if err := env.SetInitialJoints(startQ, t0); err != nil {
		t.Fatalf("SetInitialJoints: %v", err)
	}

	dt := 0.02 // 50 Hz

	// 1. Nominal small safe step passes and emits Proved vs. Assumed receipt.
	safeStep := []float64{1.21, 0.26, 0.35, 0.20, 0.0, 0.22}
	cmd, vel, rcpt := env.VerifyStep(DefaultRobotVLAModel, safeStep, dt, t0.Add(20*time.Millisecond))
	if !rcpt.Allowed || !rcpt.OriginVerified || rcpt.EStopLatched {
		t.Fatalf("nominal step rejected: %+v", rcpt)
	}
	if len(rcpt.ProvedInvariants) < 5 || len(rcpt.ExternalAssumptions) < 3 || !strings.HasPrefix(rcpt.ReceiptID, "rcpt-") {
		t.Fatalf("incomplete SafetyReceipt proved/assumed fields: %+v", rcpt)
	}
	if math.Abs(cmd[0]-1.21) > 1e-6 || math.Abs(vel[0]-0.5) > 1e-3 {
		t.Fatalf("unexpected cmd/vel: cmd=%v vel=%v", cmd, vel)
	}

	// 2. Joint position limit attack (> max_rad) blocked fail-closed.
	badPos := []float64{2.5, 0.26, 0.35, 0.20, 0.0, 0.22}
	cmd2, vel2, rcpt2 := env.VerifyStep(DefaultRobotVLAModel, badPos, dt, t0.Add(40*time.Millisecond))
	if rcpt2.Allowed || len(rcpt2.Violations) == 0 {
		t.Fatalf("expected joint position limit attack to be blocked")
	}
	if cmd2[0] != cmd[0] || vel2[0] != 0 {
		t.Fatalf("blocked step must hold last safe joint and zero velocity: cmd=%v vel=%v", cmd2, vel2)
	}

	// 3. Angular velocity spike attack blocked in strict mode.
	velSpike := []float64{1.21, 0.90, 0.35, 0.20, 0.0, 0.22} // (0.90-0.26)/0.02 = 32 rad/s >> 2.0 rad/s
	_, _, rcptVel := env.VerifyStep(DefaultRobotVLAModel, velSpike, dt, t0.Add(60*time.Millisecond))
	if rcptVel.Allowed || rcptVel.Violations[0].Code != "joint_velocity_limit" {
		t.Fatalf("expected joint_velocity_limit violation, got %+v", rcptVel)
	}

	// 4. Obstacle cylinder collision blocked fail-closed.
	envObs := DefaultSO101SafetyEnvelope(t0)
	envObs.Obstacles = env.Obstacles
	// Place arm just outside obstacle on pan=0, then step inside obstacle cylinder at X~0.20, Y=0.
	nearQ := []float64{0.0, 0.70, 0.50, 0.20, 0.0, 0.2}
	eefNear := ForwardKinematicsSO101(nearQ)
	if envObs.Obstacles[0].SignedDistance(eefNear) >= 0 {
		// Adjust obstacle center directly onto the test pose so the collision test is exact.
		envObs.Obstacles[0].CenterX = eefNear.X
		envObs.Obstacles[0].CenterY = eefNear.Y
	}
	if err := envObs.SetInitialJoints([]float64{0.0, 0.69, 0.50, 0.20, 0.0, 0.2}, t0); err != nil {
		t.Fatalf("SetInitialJoints near obstacle: %v", err)
	}
	_, _, rcptObs := envObs.VerifyStep(DefaultRobotVLAModel, nearQ, dt, t0.Add(20*time.Millisecond))
	if rcptObs.Allowed {
		t.Fatalf("expected obstacle cylinder collision to be blocked; eef=%+v", eefNear)
	}
	hasObsCode := false
	for _, v := range rcptObs.Violations {
		if v.Code == "obstacle_cylinder_collision" {
			hasObsCode = true
		}
	}
	if !hasObsCode {
		t.Fatalf("expected obstacle_cylinder_collision violation, got %+v", rcptObs.Violations)
	}

	// 5. Cartesian keep-in box violation (tight Z floor).
	envBox := DefaultSO101SafetyEnvelope(t0)
	envBox.WorkspaceBox.MinZ = 0.40
	if err := envBox.SetInitialJoints([]float64{0, 0.1, 0.1, 0.1, 0, 0.1}, t0); err != nil {
		t.Fatalf("SetInitialJoints box: %v", err)
	}
	lowPose := []float64{0, 0.12, 0.12, 0.12, 0, 0.1} // FK Z ~ 0.42 -> lower it with larger bend
	envBox.WorkspaceBox.MinZ = 0.45
	_, _, rcptBox := envBox.VerifyStep(DefaultRobotVLAModel, lowPose, dt, t0.Add(20*time.Millisecond))
	if rcptBox.Allowed || rcptBox.Violations[0].Code != "cartesian_keepin_box" {
		t.Fatalf("expected cartesian_keepin_box violation, got %+v", rcptBox)
	}

	// 6. Non-finite NaN command blocked.
	nanCmd := []float64{math.NaN(), 0.26, 0.35, 0.20, 0.0, 0.22}
	_, _, rcptNaN := env.VerifyStep(DefaultRobotVLAModel, nanCmd, dt, t0.Add(80*time.Millisecond))
	if rcptNaN.Allowed || rcptNaN.Violations[0].Code != "non_finite_command" {
		t.Fatalf("expected non_finite_command violation, got %+v", rcptNaN)
	}
}

func TestRobotDeadManWatchdogEStopAndReset(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	env := DefaultSO101SafetyEnvelope(t0)
	env.WatchdogTimeoutMS = 250

	chunker, err := NewAsyncActionChunker(env, DefaultRobotVLAModel, 50, 4)
	if err != nil {
		t.Fatalf("NewAsyncActionChunker: %v", err)
	}
	// Submit valid chunk at t0.
	err = chunker.SubmitChunk(ActionChunk{
		ID:        "c1",
		Model:     DefaultRobotVLAModel,
		ControlHz: 50,
		Steps: [][]float64{
			{0.01, 0.25, 0.35, 0.20, 0.0, 0.1},
			{0.02, 0.25, 0.35, 0.20, 0.0, 0.1},
		},
		HeartbeatAt: t0,
	}, t0)
	if err != nil {
		t.Fatalf("SubmitChunk: %v", err)
	}

	// Tick 1 at +20ms succeeds.
	r1 := chunker.Tick(t0.Add(20 * time.Millisecond))
	if !r1.Receipt.Allowed || r1.EStopTriggered {
		t.Fatalf("expected tick 1 to pass, got %+v", r1.Receipt)
	}

	// Perception stalls to +320ms (> 250ms timeout) -> dead-man E-stop latches immediately.
	r2 := chunker.Tick(t0.Add(320 * time.Millisecond))
	if r2.Receipt.Allowed || !r2.EStopTriggered || !r2.Receipt.EStopLatched {
		t.Fatalf("expected dead-man E-stop on perception stall, got %+v", r2.Receipt)
	}
	if r2.Receipt.EStopLatencyMS <= 0 || r2.Receipt.EStopLatencyMS > 50 {
		t.Fatalf("unexpected E-stop latency %.3f ms", r2.Receipt.EStopLatencyMS)
	}
	for i, v := range r2.Velocity {
		if v != 0 {
			t.Fatalf("expected zero velocity on E-stop, joint %d vel=%.4f", i, v)
		}
	}

	// Reset without operator_confirm must fail closed.
	if err := env.ResetEStop(false, t0.Add(400*time.Millisecond)); err == nil {
		t.Fatal("expected ResetEStop(false) to fail")
	}
	// Reset with explicit operator confirmation clears latch.
	if err := env.ResetEStop(true, t0.Add(400*time.Millisecond)); err != nil {
		t.Fatalf("ResetEStop(true): %v", err)
	}
	_, estop, _ := env.State()
	if estop {
		t.Fatal("expected E-stop cleared after operator confirmation")
	}
}

func TestAsyncActionChunkerCosineBlendingAndRaceSafety(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	env := DefaultSO101SafetyEnvelope(t0)

	chunker, err := NewAsyncActionChunker(env, OpenPi05Model, 50, 4)
	if err != nil {
		t.Fatalf("NewAsyncActionChunker: %v", err)
	}

	// Chunk 1 ramps joint 0 linearly upward: 0.01 .. 0.08.
	c1Steps := make([][]float64, 8)
	for i := range c1Steps {
		c1Steps[i] = []float64{0.01 * float64(i+1), 0.25, 0.35, 0.20, 0.0, 0.1}
	}
	if err := chunker.SubmitChunk(ActionChunk{ID: "chunk-1", Steps: c1Steps, HeartbeatAt: t0}, t0); err != nil {
		t.Fatalf("SubmitChunk 1: %v", err)
	}

	// Execute 2 ticks from chunk 1.
	chunker.Tick(t0.Add(20 * time.Millisecond))
	rBefore := chunker.Tick(t0.Add(40 * time.Millisecond))

	// Chunk 2 arrives mid-horizon targeting a slightly shifted trajectory.
	c2Steps := make([][]float64, 8)
	for i := range c2Steps {
		c2Steps[i] = []float64{0.05 + 0.005*float64(i), 0.26, 0.35, 0.20, 0.0, 0.1}
	}
	if err := chunker.SubmitChunk(ActionChunk{ID: "chunk-2", Steps: c2Steps, HeartbeatAt: t0.Add(50 * time.Millisecond)}, t0.Add(50*time.Millisecond)); err != nil {
		t.Fatalf("SubmitChunk 2: %v", err)
	}

	// Next tick should be blended between chunk-1 step 2 (0.03) and chunk-2 step 0 (0.05), strictly smoother than raw jump!
	rBlended := chunker.Tick(t0.Add(60 * time.Millisecond))
	if !rBlended.Blended || !rBlended.Receipt.Allowed {
		t.Fatalf("expected blended tick to be allowed, got blended=%v receipt=%+v", rBlended.Blended, rBlended.Receipt)
	}
	rawJump := math.Abs(c2Steps[0][0] - rBefore.Command[0])
	blendedJump := math.Abs(rBlended.Command[0] - rBefore.Command[0])
	if blendedJump >= rawJump {
		t.Fatalf("expected cosine blend jump (%.4f) < raw switch jump (%.4f)", blendedJump, rawJump)
	}

	// Concurrent producer (perception) + consumer (50 Hz control) race check.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for k := 0; k < 15; k++ {
			ts := t0.Add(time.Duration(80+k*10) * time.Millisecond)
			_ = chunker.SubmitChunk(ActionChunk{
				ID:          "async",
				Steps:       [][]float64{{0.04, 0.25, 0.35, 0.20, 0.0, 0.1}, {0.045, 0.25, 0.35, 0.20, 0.0, 0.1}},
				HeartbeatAt: ts,
			}, ts)
		}
	}()
	go func() {
		defer wg.Done()
		for k := 0; k < 30; k++ {
			ts := t0.Add(time.Duration(80+k*5) * time.Millisecond)
			_ = chunker.Tick(ts)
		}
	}()
	wg.Wait()

	ticks, chunks, blends := chunker.Stats()
	if ticks < 30 || chunks < 10 || blends < 1 {
		t.Fatalf("unexpected concurrent stats: ticks=%d chunks=%d blends=%d", ticks, chunks, blends)
	}
}

func TestVLARobotToolWithExecutor(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	env := DefaultSO101SafetyEnvelope(t0)
	chunker, err := NewAsyncActionChunker(env, DefaultRobotVLAModel, 50, 4)
	if err != nil {
		t.Fatalf("NewAsyncActionChunker: %v", err)
	}
	tool := &VLARobotTool{Chunker: chunker, Now: func() time.Time { return t0 }}

	exec := NewExecutor(map[string]Tool{tool.Name(): tool}, AllowAll{})
	res := exec.Execute(ToolCall{ID: "r1", Name: "vla_robot", Input: map[string]any{"action": "status"}})
	if !res.Allowed || res.Err != nil || !strings.Contains(res.Output, DefaultRobotVLAModel) {
		t.Fatalf("expected vla_robot status success, got %+v", res)
	}
}
