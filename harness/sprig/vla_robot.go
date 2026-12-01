package sprig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// Default Western open-weight robotics VLA checkpoints under OriginGuard.
const (
	DefaultRobotVLAModel = "lerobot/smolvla_base"
	OpenVLAOFTModel      = "openvla/openvla-7b-oft"
	OpenPi05Model        = "physical-intelligence/pi0.5"

	DefaultRobotControlHz    = 50.0
	DefaultWatchdogTimeoutMS = 250
	DefaultChunkOverlapSteps = 4
	SO101DOF                 = 6
)

// Vec3 is a 3D Cartesian coordinate in meters in the robot base frame.
type Vec3 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

// JointLimit defines hard mechanical position and angular velocity limits for one DOF.
type JointLimit struct {
	Name            string  `json:"name"`
	MinRad          float64 `json:"min_rad"`
	MaxRad          float64 `json:"max_rad"`
	MaxVelRadPerSec float64 `json:"max_vel_rad_per_sec"`
}

// CartesianBox defines the workspace keep-in bounding box in base-frame meters.
type CartesianBox struct {
	MinX float64 `json:"min_x"`
	MaxX float64 `json:"max_x"`
	MinY float64 `json:"min_y"`
	MaxY float64 `json:"max_y"`
	MinZ float64 `json:"min_z"`
	MaxZ float64 `json:"max_z"`
}

// Contains reports whether p lies strictly inside or on the boundary of b.
func (b CartesianBox) Contains(p Vec3) bool {
	return p.X >= b.MinX && p.X <= b.MaxX &&
		p.Y >= b.MinY && p.Y <= b.MaxY &&
		p.Z >= b.MinZ && p.Z <= b.MaxZ
}

// ObstacleCylinder defines a vertical keep-out cylinder in base-frame meters.
type ObstacleCylinder struct {
	ID         string  `json:"id"`
	CenterX    float64 `json:"center_x"`
	CenterY    float64 `json:"center_y"`
	Radius     float64 `json:"radius"`
	MinZ       float64 `json:"min_z"`
	MaxZ       float64 `json:"max_z"`
	ClearanceM float64 `json:"clearance_m"`
}

// SignedDistance returns horizontal signed distance from p to the inflated cylinder
// surface when p.Z overlaps [MinZ-ClearanceM, MaxZ+ClearanceM], or positive clearance otherwise.
func (c ObstacleCylinder) SignedDistance(p Vec3) float64 {
	if p.Z < c.MinZ-c.ClearanceM || p.Z > c.MaxZ+c.ClearanceM {
		zDist := math.Min(math.Abs(p.Z-(c.MinZ-c.ClearanceM)), math.Abs(p.Z-(c.MaxZ+c.ClearanceM)))
		return zDist + 0.05
	}
	radial := math.Hypot(p.X-c.CenterX, p.Y-c.CenterY)
	return radial - (c.Radius + c.ClearanceM)
}

// ForwardKinematicsSO101 computes the end-effector (TCP) Cartesian position in meters
// for a standard 6-DOF SO-101 tabletop arm from joint angles in radians:
// q[0]=shoulder_pan, q[1]=shoulder_lift, q[2]=elbow_flex, q[3]=wrist_flex,
// q[4]=wrist_roll, q[5]=gripper.
func ForwardKinematicsSO101(q []float64) Vec3 {
	if len(q) < 4 {
		return Vec3{}
	}
	const (
		baseHeight = 0.115
		l1         = 0.116
		l2         = 0.135
		l3         = 0.061
	)
	pan := q[0]
	a1 := q[1]
	a2 := q[1] + q[2]
	a3 := q[1] + q[2] + q[3]

	// Planar reach (r) and elevation (z) in the shoulder vertical plane.
	r := l1*math.Sin(a1) + l2*math.Sin(a2) + l3*math.Sin(a3)
	z := baseHeight + l1*math.Cos(a1) + l2*math.Cos(a2) + l3*math.Cos(a3)
	return Vec3{
		X: math.Round(r*math.Cos(pan)*10000) / 10000,
		Y: math.Round(r*math.Sin(pan)*10000) / 10000,
		Z: math.Round(z*10000) / 10000,
	}
}

// SafetyViolation records one specific limit breached during verification.
type SafetyViolation struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// ProvedInvariant records a mathematically enforced bound checked in software.
type ProvedInvariant struct {
	Name     string  `json:"name"`
	Passed   bool    `json:"passed"`
	Measured float64 `json:"measured"`
	Bound    float64 `json:"bound"`
	Unit     string  `json:"unit"`
	Margin   float64 `json:"margin"`
}

// SafetyReceipt is a Proved-vs-Assumed verification receipt emitted for every
// control tick so operators and audits can separate mathematically enforced
// bounds from external physical assumptions.
type SafetyReceipt struct {
	ReceiptID           string            `json:"receipt_id"`
	Timestamp           time.Time         `json:"timestamp"`
	Model               string            `json:"model"`
	OriginVerified      bool              `json:"origin_verified"`
	Allowed             bool              `json:"allowed"`
	EStopLatched        bool              `json:"estop_latched"`
	EStopLatencyMS      float64           `json:"estop_latency_ms"`
	VelocityClamped     bool              `json:"velocity_clamped"`
	EndEffector         Vec3              `json:"end_effector"`
	CommandedJoints     []float64         `json:"commanded_joints"`
	SafeJoints          []float64         `json:"safe_joints"`
	JointVelocities     []float64         `json:"joint_velocities"`
	Violations          []SafetyViolation `json:"violations,omitempty"`
	ProvedInvariants    []ProvedInvariant `json:"proved_invariants"`
	ExternalAssumptions []string          `json:"external_assumptions"`
}

// DefaultPhysicalAssumptions lists the physical-world boundaries outside the
// software safety verifier.
var DefaultPhysicalAssumptions = []string{
	"joint encoder zero-calibration matches kinematic base frame",
	"registered tabletop and keep-out obstacle cylinders have not moved physically",
	"hardware motor-driver E-stop relay de-energizes actuators within electrical spec",
	"manipulated payload mass stays below joint actuator stall torque",
}

// RobotSafetyEnvelope is the fail-closed hardware safety envelope checking
// joint position limits, angular velocity bounds, Cartesian keep-in box,
// keep-out obstacle cylinders, OriginGuard compliance, and dead-man watchdog.
type RobotSafetyEnvelope struct {
	JointLimits           []JointLimit
	WorkspaceBox          CartesianBox
	Obstacles             []ObstacleCylinder
	WatchdogTimeoutMS     int64
	ClampVelocity         bool
	AllowRestrictedOrigin bool
	Getenv                func(string) string
	FK                    func([]float64) Vec3

	mu             sync.Mutex
	lastSafeJoints []float64
	lastHeartbeat  time.Time
	estopLatched   bool
	estopReason    string
}

// DefaultSO101SafetyEnvelope builds a conservative tabletop safety envelope for
// a 6-DOF SO-101 arm with a 250 ms dead-man perception watchdog.
func DefaultSO101SafetyEnvelope(startTime time.Time) *RobotSafetyEnvelope {
	if startTime.IsZero() {
		startTime = time.Now().UTC()
	}
	return &RobotSafetyEnvelope{
		JointLimits: []JointLimit{
			{Name: "shoulder_pan", MinRad: -1.92, MaxRad: 1.92, MaxVelRadPerSec: 2.2},
			{Name: "shoulder_lift", MinRad: -1.57, MaxRad: 1.57, MaxVelRadPerSec: 2.0},
			{Name: "elbow_flex", MinRad: -1.65, MaxRad: 1.65, MaxVelRadPerSec: 2.4},
			{Name: "wrist_flex", MinRad: -1.57, MaxRad: 1.57, MaxVelRadPerSec: 2.8},
			{Name: "wrist_roll", MinRad: -2.60, MaxRad: 2.60, MaxVelRadPerSec: 3.2},
			{Name: "gripper", MinRad: 0.0, MaxRad: 1.15, MaxVelRadPerSec: 3.0},
		},
		WorkspaceBox: CartesianBox{
			MinX: -0.35, MaxX: 0.35,
			MinY: -0.35, MaxY: 0.35,
			MinZ: 0.02, MaxZ: 0.48,
		},
		WatchdogTimeoutMS: DefaultWatchdogTimeoutMS,
		ClampVelocity:     false,
		FK:                ForwardKinematicsSO101,
		lastSafeJoints:    []float64{0, 0.25, 0.35, 0.20, 0, 0.1},
		lastHeartbeat:     startTime,
	}
}

// SetInitialJoints sets the known safe starting posture (validated against limits).
func (e *RobotSafetyEnvelope) SetInitialJoints(q []float64, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(q) != len(e.JointLimits) {
		return fmt.Errorf("initial joints length %d != %d", len(q), len(e.JointLimits))
	}
	for i, val := range q {
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return fmt.Errorf("joint %d is non-finite", i)
		}
		lim := e.JointLimits[i]
		if val < lim.MinRad || val > lim.MaxRad {
			return fmt.Errorf("joint %s initial angle %.3f outside [%.3f, %.3f]", lim.Name, val, lim.MinRad, lim.MaxRad)
		}
	}
	e.lastSafeJoints = append([]float64(nil), q...)
	if !now.IsZero() {
		e.lastHeartbeat = now
	}
	return nil
}

// Heartbeat updates the dead-man perception watchdog timestamp.
func (e *RobotSafetyEnvelope) Heartbeat(now time.Time) {
	e.mu.Lock()
	e.lastHeartbeat = now
	e.mu.Unlock()
}

// TriggerEStop latches emergency stop immediately.
func (e *RobotSafetyEnvelope) TriggerEStop(reason string) {
	e.mu.Lock()
	e.estopLatched = true
	e.estopReason = reason
	e.mu.Unlock()
}

// ResetEStop clears a latched E-stop only with explicit operator confirmation.
func (e *RobotSafetyEnvelope) ResetEStop(operatorConfirm bool, now time.Time) error {
	if !operatorConfirm {
		return errors.New("reset_estop requires explicit operator_confirm=true")
	}
	e.mu.Lock()
	e.estopLatched = false
	e.estopReason = ""
	e.lastHeartbeat = now
	e.mu.Unlock()
	return nil
}

// State returns a snapshot of the last safe joint vector and E-stop status.
func (e *RobotSafetyEnvelope) State() (safeJoints []float64, estop bool, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]float64(nil), e.lastSafeJoints...), e.estopLatched, e.estopReason
}

// VerifyStep checks a single joint target at control step dtSec against all
// safety bounds and returns the safe command, joint velocities, and SafetyReceipt.
func (e *RobotSafetyEnvelope) VerifyStep(model string, target []float64, dtSec float64, now time.Time) ([]float64, []float64, SafetyReceipt) {
	tCheckStart := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()

	if dtSec <= 0 {
		dtSec = 1.0 / DefaultRobotControlHz
	}
	if len(e.lastSafeJoints) != len(e.JointLimits) {
		e.lastSafeJoints = make([]float64, len(e.JointLimits))
	}
	prev := append([]float64(nil), e.lastSafeJoints...)
	zeroVel := make([]float64, len(e.JointLimits))

	fk := e.FK
	if fk == nil {
		fk = ForwardKinematicsSO101
	}

	resolvedModel := strings.TrimSpace(model)
	if resolvedModel == "" {
		resolvedModel = DefaultRobotVLAModel
	}

	receipt := SafetyReceipt{
		Timestamp:           now,
		Model:               resolvedModel,
		CommandedJoints:     append([]float64(nil), target...),
		SafeJoints:          append([]float64(nil), prev...),
		JointVelocities:     zeroVel,
		EndEffector:         fk(prev),
		ExternalAssumptions: append([]string(nil), DefaultPhysicalAssumptions...),
	}

	// 1. OriginGuard model-origin compliance.
	og := OriginGuard{AllowRestricted: e.AllowRestrictedOrigin, Getenv: e.Getenv}
	if err := og.Check(resolvedModel); err != nil {
		receipt.OriginVerified = false
		receipt.Violations = append(receipt.Violations, SafetyViolation{
			Code:   "origin_guard_blocked",
			Detail: err.Error(),
		})
		receipt.ProvedInvariants = append(receipt.ProvedInvariants, ProvedInvariant{
			Name: "origin_guard_non_chinese_default", Passed: false, Measured: 0, Bound: 1, Unit: "bool",
		})
		receipt.ReceiptID = hashSafetyReceipt(receipt)
		return prev, zeroVel, receipt
	}
	receipt.OriginVerified = true
	receipt.ProvedInvariants = append(receipt.ProvedInvariants, ProvedInvariant{
		Name: "origin_guard_non_chinese_default", Passed: true, Measured: 1, Bound: 1, Unit: "bool",
	})

	// 2. Dead-man watchdog heartbeat check.
	timeoutMS := e.WatchdogTimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = DefaultWatchdogTimeoutMS
	}
	hbAgeMS := float64(now.Sub(e.lastHeartbeat).Microseconds()) / 1000.0
	if hbAgeMS < 0 {
		hbAgeMS = 0
	}
	watchdogOK := !e.estopLatched && hbAgeMS <= float64(timeoutMS)
	receipt.ProvedInvariants = append(receipt.ProvedInvariants, ProvedInvariant{
		Name:     "deadman_watchdog_heartbeat",
		Passed:   watchdogOK,
		Measured: math.Round(hbAgeMS*100) / 100,
		Bound:    float64(timeoutMS),
		Unit:     "ms",
		Margin:   math.Round((float64(timeoutMS)-hbAgeMS)*100) / 100,
	})
	if !watchdogOK {
		if !e.estopLatched {
			e.estopLatched = true
			e.estopReason = fmt.Sprintf("dead-man watchdog timeout: %.2f ms > %d ms", hbAgeMS, timeoutMS)
		}
		receipt.EStopLatched = true
		// Measure deterministic software E-stop reaction latency in milliseconds.
		latencyMS := float64(time.Since(tCheckStart).Microseconds()) / 1000.0
		if latencyMS < 0.01 {
			latencyMS = 0.01
		}
		receipt.EStopLatencyMS = math.Round(latencyMS*1000) / 1000
		receipt.Violations = append(receipt.Violations, SafetyViolation{
			Code:   "deadman_watchdog_timeout",
			Detail: e.estopReason,
		})
		receipt.ReceiptID = hashSafetyReceipt(receipt)
		return prev, zeroVel, receipt
	}

	// 3. Dimension & finiteness check.
	if len(target) != len(e.JointLimits) {
		receipt.Violations = append(receipt.Violations, SafetyViolation{
			Code:   "dof_mismatch",
			Detail: fmt.Sprintf("commanded %d joints, want %d", len(target), len(e.JointLimits)),
		})
		receipt.ReceiptID = hashSafetyReceipt(receipt)
		return prev, zeroVel, receipt
	}
	for i, val := range target {
		if math.IsNaN(val) || math.IsInf(val, 0) {
			receipt.Violations = append(receipt.Violations, SafetyViolation{
				Code:   "non_finite_command",
				Detail: fmt.Sprintf("joint %d (%s) is NaN or Inf", i, e.JointLimits[i].Name),
			})
			receipt.ReceiptID = hashSafetyReceipt(receipt)
			return prev, zeroVel, receipt
		}
	}

	// 4. Joint position limits & angular velocity limits.
	candidate := append([]float64(nil), target...)
	vels := make([]float64, len(candidate))
	minPosMargin := math.Inf(1)
	maxVelRatio := 0.0
	posOK := true
	velOK := true

	for i, lim := range e.JointLimits {
		q := candidate[i]
		marginLow := q - lim.MinRad
		marginHigh := lim.MaxRad - q
		margin := math.Min(marginLow, marginHigh)
		if margin < minPosMargin {
			minPosMargin = margin
		}
		if q < lim.MinRad || q > lim.MaxRad {
			posOK = false
			receipt.Violations = append(receipt.Violations, SafetyViolation{
				Code:   "joint_position_limit",
				Detail: fmt.Sprintf("%s=%.4f rad outside [%.4f, %.4f]", lim.Name, q, lim.MinRad, lim.MaxRad),
			})
		}

		vel := (q - prev[i]) / dtSec
		absVel := math.Abs(vel)
		if lim.MaxVelRadPerSec > 0 {
			if ratio := absVel / lim.MaxVelRadPerSec; ratio > maxVelRatio {
				maxVelRatio = ratio
			}
			if absVel > lim.MaxVelRadPerSec+1e-9 {
				if e.ClampVelocity {
					sign := 1.0
					if vel < 0 {
						sign = -1.0
					}
					clampedVel := sign * lim.MaxVelRadPerSec
					candidate[i] = prev[i] + clampedVel*dtSec
					vel = clampedVel
					receipt.VelocityClamped = true
				} else {
					velOK = false
					receipt.Violations = append(receipt.Violations, SafetyViolation{
						Code:   "joint_velocity_limit",
						Detail: fmt.Sprintf("%s velocity %.3f rad/s exceeds %.3f rad/s", lim.Name, absVel, lim.MaxVelRadPerSec),
					})
				}
			}
		}
		vels[i] = math.Round(vel*10000) / 10000
	}

	receipt.ProvedInvariants = append(receipt.ProvedInvariants,
		ProvedInvariant{
			Name:     "joint_position_bounds",
			Passed:   posOK,
			Measured: math.Round(minPosMargin*10000) / 10000,
			Bound:    0.0,
			Unit:     "rad_margin",
			Margin:   math.Round(minPosMargin*10000) / 10000,
		},
		ProvedInvariant{
			Name:     "joint_velocity_bounds",
			Passed:   velOK,
			Measured: math.Round(maxVelRatio*1000) / 1000,
			Bound:    1.0,
			Unit:     "ratio_of_max",
			Margin:   math.Round((1.0-maxVelRatio)*1000) / 1000,
		},
	)

	// 5. Cartesian workspace keep-in box check via forward kinematics.
	eef := fk(candidate)
	boxOK := e.WorkspaceBox.Contains(eef)
	boxMargin := math.Min(
		math.Min(eef.X-e.WorkspaceBox.MinX, e.WorkspaceBox.MaxX-eef.X),
		math.Min(
			math.Min(eef.Y-e.WorkspaceBox.MinY, e.WorkspaceBox.MaxY-eef.Y),
			math.Min(eef.Z-e.WorkspaceBox.MinZ, e.WorkspaceBox.MaxZ-eef.Z),
		),
	)
	receipt.ProvedInvariants = append(receipt.ProvedInvariants, ProvedInvariant{
		Name:     "cartesian_keepin_box",
		Passed:   boxOK,
		Measured: math.Round(boxMargin*10000) / 10000,
		Bound:    0.0,
		Unit:     "m_margin",
		Margin:   math.Round(boxMargin*10000) / 10000,
	})
	if !boxOK {
		receipt.Violations = append(receipt.Violations, SafetyViolation{
			Code: "cartesian_keepin_box",
			Detail: fmt.Sprintf("EEF (%.4f, %.4f, %.4f) outside keep-in box [%.2f..%.2f, %.2f..%.2f, %.2f..%.2f]",
				eef.X, eef.Y, eef.Z,
				e.WorkspaceBox.MinX, e.WorkspaceBox.MaxX,
				e.WorkspaceBox.MinY, e.WorkspaceBox.MaxY,
				e.WorkspaceBox.MinZ, e.WorkspaceBox.MaxZ),
		})
	}

	// 6. Keep-out obstacle cylinder signed-distance checks.
	minObsDist := math.Inf(1)
	obsOK := true
	for _, obs := range e.Obstacles {
		sd := obs.SignedDistance(eef)
		if sd < minObsDist {
			minObsDist = sd
		}
		if sd < 0 {
			obsOK = false
			receipt.Violations = append(receipt.Violations, SafetyViolation{
				Code:   "obstacle_cylinder_collision",
				Detail: fmt.Sprintf("EEF (%.4f, %.4f, %.4f) penetrated keep-out cylinder %q (signed_dist=%.4f m)", eef.X, eef.Y, eef.Z, obs.ID, sd),
			})
		}
	}
	if len(e.Obstacles) > 0 {
		receipt.ProvedInvariants = append(receipt.ProvedInvariants, ProvedInvariant{
			Name:     "obstacle_cylinder_clearance",
			Passed:   obsOK,
			Measured: math.Round(minObsDist*10000) / 10000,
			Bound:    0.0,
			Unit:     "m_clearance",
			Margin:   math.Round(minObsDist*10000) / 10000,
		})
	}

	if len(receipt.Violations) > 0 {
		receipt.Allowed = false
		receipt.ReceiptID = hashSafetyReceipt(receipt)
		return prev, zeroVel, receipt
	}

	// Safe command verified: commit new state.
	e.lastSafeJoints = append([]float64(nil), candidate...)
	receipt.Allowed = true
	receipt.SafeJoints = append([]float64(nil), candidate...)
	receipt.JointVelocities = vels
	receipt.EndEffector = eef
	receipt.ReceiptID = hashSafetyReceipt(receipt)
	return candidate, vels, receipt
}

func hashSafetyReceipt(r SafetyReceipt) string {
	b, _ := json.Marshal(struct {
		Model      string
		Allowed    bool
		EStop      bool
		Safe       []float64
		Violations []SafetyViolation
		Invariants []ProvedInvariant
	}{
		Model:      r.Model,
		Allowed:    r.Allowed,
		EStop:      r.EStopLatched,
		Safe:       r.SafeJoints,
		Violations: r.Violations,
		Invariants: r.ProvedInvariants,
	})
	sum := sha256.Sum256(b)
	return "rcpt-" + hex.EncodeToString(sum[:])[:16]
}

// ActionChunk is a horizon of joint-space setpoints produced asynchronously by
// a robotics VLA policy such as SmolVLA (450M), OpenPi pi0.5, or OpenVLA-OFT.
type ActionChunk struct {
	ID          string      `json:"id"`
	Model       string      `json:"model"`
	ControlHz   float64     `json:"control_hz"`
	Steps       [][]float64 `json:"steps"`
	CreatedAt   time.Time   `json:"created_at"`
	HeartbeatAt time.Time   `json:"heartbeat_at"`
}

// ControlTickResult is emitted on each high-frequency (30-50 Hz) actuator tick.
type ControlTickResult struct {
	TickIndex      int           `json:"tick_index"`
	ChunkID        string        `json:"chunk_id"`
	Blended        bool          `json:"blended"`
	EStopTriggered bool          `json:"estop_triggered"`
	Command        []float64     `json:"command"`
	Velocity       []float64     `json:"velocity"`
	EndEffector    Vec3          `json:"end_effector"`
	Receipt        SafetyReceipt `json:"receipt"`
}

// AsyncActionChunker decouples asynchronous VLM perception (100-300 ms) from
// deterministic 30-50 Hz joint execution using cosine temporal ensembling over
// overlapping chunks and fail-closed RobotSafetyEnvelope enforcement.
type AsyncActionChunker struct {
	Envelope              *RobotSafetyEnvelope
	Model                 string
	ControlHz             float64
	OverlapSteps          int
	AllowRestrictedOrigin bool
	Getenv                func(string) string

	mu               sync.Mutex
	activeChunkID    string
	activeQueue      [][]float64
	blendedRemaining int
	tickIndex        int
	chunksAccepted   int
	blendsApplied    int
	receipts         []SafetyReceipt
}

// NewAsyncActionChunker builds an asynchronous robotics action-chunk controller
// validated through OriginGuard.
func NewAsyncActionChunker(env *RobotSafetyEnvelope, model string, controlHz float64, overlapSteps int) (*AsyncActionChunker, error) {
	if env == nil {
		return nil, errors.New("async action chunker requires a RobotSafetyEnvelope")
	}
	m := strings.TrimSpace(model)
	if m == "" {
		m = DefaultRobotVLAModel
	}
	og := OriginGuard{AllowRestricted: env.AllowRestrictedOrigin, Getenv: env.Getenv}
	if err := og.Check(m); err != nil {
		return nil, err
	}
	if controlHz <= 0 {
		controlHz = DefaultRobotControlHz
	}
	if overlapSteps <= 0 {
		overlapSteps = DefaultChunkOverlapSteps
	}
	return &AsyncActionChunker{
		Envelope:              env,
		Model:                 m,
		ControlHz:             controlHz,
		OverlapSteps:          overlapSteps,
		AllowRestrictedOrigin: env.AllowRestrictedOrigin,
		Getenv:                env.Getenv,
	}, nil
}

// CosineBlendWeight returns the smooth cosine temporal-ensemble weight in (0, 1)
// at overlap index k of total overlap steps.
func CosineBlendWeight(k, overlap int) float64 {
	if overlap <= 0 {
		return 1.0
	}
	alpha := float64(k+1) / float64(overlap+1)
	return 0.5 * (1.0 - math.Cos(math.Pi*alpha))
}

// SubmitChunk ingests a newly predicted VLA action chunk, verifies OriginGuard,
// refreshes the dead-man watchdog heartbeat, and blends overlapping steps via
// cosine temporal ensembling when an active chunk is still executing.
func (c *AsyncActionChunker) SubmitChunk(chunk ActionChunk, now time.Time) error {
	model := strings.TrimSpace(chunk.Model)
	if model == "" {
		model = c.Model
	}
	og := OriginGuard{AllowRestricted: c.AllowRestrictedOrigin, Getenv: c.Getenv}
	if err := og.Check(model); err != nil {
		return err
	}
	if len(chunk.Steps) == 0 {
		return errors.New("action chunk has zero steps")
	}
	dof := len(c.Envelope.JointLimits)
	for i, step := range chunk.Steps {
		if len(step) != dof {
			return fmt.Errorf("chunk step %d has %d joints, want %d", i, len(step), dof)
		}
	}

	hb := chunk.HeartbeatAt
	if hb.IsZero() {
		hb = now
	}
	c.Envelope.Heartbeat(hb)

	c.mu.Lock()
	defer c.mu.Unlock()

	merged := make([][]float64, len(chunk.Steps))
	overlap := 0
	if len(c.activeQueue) > 0 && c.OverlapSteps > 0 {
		overlap = c.OverlapSteps
		if len(c.activeQueue) < overlap {
			overlap = len(c.activeQueue)
		}
		if len(chunk.Steps) < overlap {
			overlap = len(chunk.Steps)
		}
	}

	for i := 0; i < len(chunk.Steps); i++ {
		nextQ := make([]float64, dof)
		if i < overlap {
			w := CosineBlendWeight(i, overlap)
			for j := 0; j < dof; j++ {
				nextQ[j] = (1.0-w)*c.activeQueue[i][j] + w*chunk.Steps[i][j]
			}
		} else {
			copy(nextQ, chunk.Steps[i])
		}
		merged[i] = nextQ
	}

	c.activeQueue = merged
	c.activeChunkID = chunk.ID
	if c.activeChunkID == "" {
		c.activeChunkID = fmt.Sprintf("chunk-%d", c.chunksAccepted+1)
	}
	c.blendedRemaining = overlap
	if overlap > 0 {
		c.blendsApplied++
	}
	c.chunksAccepted++
	return nil
}

// Tick executes one high-frequency control step (at ControlHz) through the
// fail-closed RobotSafetyEnvelope and returns the verified command + receipt.
func (c *AsyncActionChunker) Tick(now time.Time) ControlTickResult {
	c.mu.Lock()
	var target []float64
	blended := false
	chunkID := c.activeChunkID
	if len(c.activeQueue) > 0 {
		target = c.activeQueue[0]
		c.activeQueue = c.activeQueue[1:]
		if c.blendedRemaining > 0 {
			blended = true
			c.blendedRemaining--
		}
	} else {
		safe, _, _ := c.Envelope.State()
		target = safe
	}
	c.tickIndex++
	tickIdx := c.tickIndex
	model := c.Model
	dtSec := 1.0 / c.ControlHz
	c.mu.Unlock()

	safeCmd, vel, receipt := c.Envelope.VerifyStep(model, target, dtSec, now)

	c.mu.Lock()
	c.receipts = append(c.receipts, receipt)
	if len(c.receipts) > 256 {
		c.receipts = c.receipts[len(c.receipts)-256:]
	}
	c.mu.Unlock()

	return ControlTickResult{
		TickIndex:      tickIdx,
		ChunkID:        chunkID,
		Blended:        blended,
		EStopTriggered: receipt.EStopLatched,
		Command:        safeCmd,
		Velocity:       vel,
		EndEffector:    receipt.EndEffector,
		Receipt:        receipt,
	}
}

// Stats returns controller telemetry counters.
func (c *AsyncActionChunker) Stats() (ticks, chunks, blends int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tickIndex, c.chunksAccepted, c.blendsApplied
}

// VLARobotTool exposes AsyncActionChunker + RobotSafetyEnvelope as a sprig Tool
// checked by Executor and Warden.
type VLARobotTool struct {
	Chunker *AsyncActionChunker
	Now     func() time.Time
}

func (t *VLARobotTool) Name() string { return "vla_robot" }

func (t *VLARobotTool) Run(in map[string]any) (string, error) {
	if t.Chunker == nil {
		return "", errors.New("vla_robot: chunker is nil")
	}
	now := time.Now().UTC()
	if t.Now != nil {
		now = t.Now()
	}
	op := strings.ToLower(strings.TrimSpace(str(in["action"])))
	switch op {
	case "status":
		safe, estop, reason := t.Chunker.Envelope.State()
		ticks, chunks, blends := t.Chunker.Stats()
		b, _ := json.Marshal(map[string]any{
			"model":        t.Chunker.Model,
			"control_hz":   t.Chunker.ControlHz,
			"safe_joints":  safe,
			"eef":          ForwardKinematicsSO101(safe),
			"estop":        estop,
			"estop_reason": reason,
			"ticks":        ticks,
			"chunks":       chunks,
			"blends":       blends,
		})
		return string(b), nil
	case "heartbeat":
		t.Chunker.Envelope.Heartbeat(now)
		return `{"ok":true,"action":"heartbeat"}`, nil
	case "reset_estop":
		confirm, _ := in["operator_confirm"].(bool)
		if err := t.Chunker.Envelope.ResetEStop(confirm, now); err != nil {
			return "", err
		}
		return `{"ok":true,"action":"reset_estop"}`, nil
	case "tick":
		res := t.Chunker.Tick(now)
		b, _ := json.Marshal(res)
		if !res.Receipt.Allowed {
			return string(b), fmt.Errorf("vla_robot tick blocked: %d violation(s)", len(res.Receipt.Violations))
		}
		return string(b), nil
	default:
		return "", fmt.Errorf("vla_robot: unsupported action %q", op)
	}
}
