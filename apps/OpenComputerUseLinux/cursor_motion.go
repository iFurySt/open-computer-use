package main

// Pure-Go port of macOS CursorMotionModel + VisualCursorSupport timing/dynamics:
// heading-driven candidate Bezier paths (direct / turn / brake / orbit), 240 Hz
// Velocity-Verlet progress spring (response=1.4, dampingFraction=0.9), visual tip
// & heading springs with body lag, adaptive burst tempo, and idle rotate-shake.
// All geometry uses native y-down screen coordinates (matching X11 and Wayland).

import (
	"math"
	"os"
	"strconv"
	"strings"
)

type cursorPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func (p cursorPoint) add(v cursorVec) cursorPoint { return cursorPoint{X: p.X + v.DX, Y: p.Y + v.DY} }
func (p cursorPoint) sub(q cursorPoint) cursorVec { return cursorVec{DX: p.X - q.X, DY: p.Y - q.Y} }
func (p cursorPoint) subVec(v cursorVec) cursorPoint {
	return cursorPoint{X: p.X - v.DX, Y: p.Y - v.DY}
}
func (p cursorPoint) dist(q cursorPoint) float64 { return math.Hypot(p.X-q.X, p.Y-q.Y) }

type cursorVec struct {
	DX float64
	DY float64
}

func (v cursorVec) add(w cursorVec) cursorVec     { return cursorVec{DX: v.DX + w.DX, DY: v.DY + w.DY} }
func (v cursorVec) scale(f float64) cursorVec     { return cursorVec{DX: v.DX * f, DY: v.DY * f} }
func (v cursorVec) length() float64               { return math.Hypot(v.DX, v.DY) }
func (v cursorVec) perpendicular() cursorVec      { return cursorVec{DX: -v.DY, DY: v.DX} }
func (v cursorVec) normalized() cursorVec {
	l := math.Max(v.length(), 0.001)
	return cursorVec{DX: v.DX / l, DY: v.DY / l}
}

type cursorRect struct {
	X, Y, Width, Height float64
}

func (r cursorRect) containsPadded(p cursorPoint, pad float64) bool {
	return p.X >= r.X-pad && p.X <= r.X+r.Width+pad && p.Y >= r.Y-pad && p.Y <= r.Y+r.Height+pad
}

type cursorSegment struct {
	End      cursorPoint
	Control1 cursorPoint
	Control2 cursorPoint
}

type cursorPath struct {
	Start      cursorPoint
	End        cursorPoint
	Segments   []cursorSegment
	CurveScale float64
}

func (p cursorPath) sample(progress float64) (cursorPoint, cursorVec) {
	if len(p.Segments) == 0 {
		return p.Start, cursorVec{DX: 1, DY: 0}
	}
	clamped := clampFloat(progress, 0, 1)
	n := len(p.Segments)
	var idx int
	var localT float64
	if clamped >= 1 {
		idx = n - 1
		localT = 1
	} else {
		scaled := clamped * float64(n)
		idx = minIntValue(int(scaled), n-1)
		localT = scaled - float64(idx)
	}
	seg := p.Segments[idx]
	segStart := p.Start
	if idx > 0 {
		segStart = p.Segments[idx-1].End
	}
	pt := sampleCubic(segStart, seg.Control1, seg.Control2, seg.End, localT)
	tan := sampleCubicTangent(segStart, seg.Control1, seg.Control2, seg.End, localT).normalized()
	return pt, tan
}

func (p cursorPath) point(progress float64) cursorPoint {
	pt, _ := p.sample(progress)
	return pt
}

func (p cursorPath) tangent(progress float64) cursorVec {
	_, tan := p.sample(progress)
	return tan
}

type cursorMeasurement struct {
	Length            float64
	AngleChangeEnergy float64
	MaxAngleChange    float64
	TotalTurn         float64
	StaysInBounds     bool
}

func (p cursorPath) measure(bounds *cursorRect, minStep float64, samplesPerSegment int) cursorMeasurement {
	if minStep <= 0 {
		minStep = 0.01
	}
	if samplesPerSegment < 1 {
		samplesPerSegment = 24
	}
	var totalLength, angleEnergy, maxAngleChange, totalTurn float64
	staysInBounds := bounds == nil || bounds.containsPadded(p.Start, 20)
	prev := p.Start
	hasPrevAngle := false
	var prevAngle float64

	totalSteps := maxIntValue(len(p.Segments)*samplesPerSegment, 1)
	for step := 1; step <= totalSteps; step++ {
		pt := p.point(float64(step) / float64(totalSteps))
		delta := pt.sub(prev)
		stepLen := delta.length()
		if bounds != nil && staysInBounds {
			staysInBounds = bounds.containsPadded(pt, 20)
		}
		if stepLen > minStep {
			angle := math.Atan2(delta.DY, delta.DX)
			totalLength += stepLen
			if hasPrevAngle {
				d := normalizeAngle(angle - prevAngle)
				angleEnergy += d * d
				ad := math.Abs(d)
				if ad > maxAngleChange {
					maxAngleChange = ad
				}
				totalTurn += ad
			}
			prevAngle = angle
			hasPrevAngle = true
			prev = pt
		}
	}
	return cursorMeasurement{
		Length:            totalLength,
		AngleChangeEnergy: angleEnergy,
		MaxAngleChange:    maxAngleChange,
		TotalTurn:         totalTurn,
		StaysInBounds:     staysInBounds,
	}
}

type cursorMotionCandidate struct {
	ID          string
	Kind        string
	Side        int
	Path        cursorPath
	Measurement cursorMeasurement
	Score       float64
}

// --- progress spring (macOS CursorMotionSpringConfiguration.official) ---------

type cursorSpringConfig struct {
	Response              float64
	DampingFraction       float64
	Stiffness             float64
	Drag                  float64
	DT                    float64
	CloseEnoughProgress   float64
	CloseEnoughDistance   float64
	IdleVelocityThreshold float64
}

func newCursorSpringConfig(response, dampingFraction, dt float64) cursorSpringConfig {
	const idleThreshold = 28800.0
	rawStiffness := math.Inf(1)
	if response > 0 {
		w := (2 * math.Pi) / response
		rawStiffness = w * w
	}
	stiffness := math.Min(rawStiffness, idleThreshold)
	drag := 2 * dampingFraction * math.Sqrt(stiffness)
	return cursorSpringConfig{
		Response:              response,
		DampingFraction:       dampingFraction,
		Stiffness:             stiffness,
		Drag:                  drag,
		DT:                    dt,
		CloseEnoughProgress:   1,
		CloseEnoughDistance:   0.01,
		IdleVelocityThreshold: idleThreshold,
	}
}

var (
	officialProgressSpring = newCursorSpringConfig(1.4, 0.9, 1.0/240.0)
	officialCloseEnough    = computeCloseEnoughTime(officialProgressSpring)
)

type cursorSpringState struct {
	Time     float64
	Velocity float64
	Force    float64
}

func advanceProgressSpringStep(current, target float64, state cursorSpringState, cfg cursorSpringConfig) (float64, cursorSpringState) {
	halfDT := cfg.DT * 0.5
	vHalf := state.Velocity + state.Force*halfDT
	next := current + vHalf*cfg.DT
	force := cfg.Stiffness*(target-next) - cfg.Drag*vHalf
	vel := vHalf + force*halfDT
	return next, cursorSpringState{
		Time:     state.Time + cfg.DT,
		Velocity: vel,
		Force:    force,
	}
}

func advanceProgressSpring(current, target float64, state cursorSpringState, cfg cursorSpringConfig, targetTime float64) (float64, cursorSpringState) {
	if targetTime-state.Time > 5 {
		state.Time = targetTime - 5
	}
	for state.Time < targetTime {
		current, state = advanceProgressSpringStep(current, target, state, cfg)
	}
	return current, state
}

func isProgressCloseEnough(progress, target float64, cfg cursorSpringConfig) bool {
	return progress >= cfg.CloseEnoughProgress && math.Abs(target-progress) <= cfg.CloseEnoughDistance
}

func computeCloseEnoughTime(cfg cursorSpringConfig) float64 {
	var current float64
	var state cursorSpringState
	for step := 1; step <= 4096; step++ {
		current, state = advanceProgressSpring(current, 1, state, cfg, float64(step)*cfg.DT)
		if isProgressCloseEnough(current, 1, cfg) {
			return state.Time
		}
	}
	return 1.43
}

// --- heading-driven candidate path selection ----------------------------------

const (
	headingDefaultStartHandle = 0.29
	headingDefaultEndHandle   = 0.08
	headingDefaultArcSize     = 0.06
	headingDefaultArcFlow     = 0.64
	headingNormEps            = 0.001
	cursorNeutralHeading      = -(3 * math.Pi / 4) // pointing up-left in y-down screen coordinates
)

type motionMetrics struct {
	Start, End       cursorPoint
	DX, DY, Distance float64
	Direction        cursorVec
	Normal           cursorVec
	FarFactor        float64
}

func newMotionMetrics(start, end cursorPoint) motionMetrics {
	dx, dy := end.X-start.X, end.Y-start.Y
	dist := math.Max(math.Hypot(dx, dy), 1)
	dir := normalizeOrDefault(cursorVec{DX: dx, DY: dy})
	norm := normalizeOrDefault(cursorVec{DX: -dir.DY, DY: dir.DX})
	return motionMetrics{
		Start:     start,
		End:       end,
		DX:        dx,
		DY:        dy,
		Distance:  dist,
		Direction: dir,
		Normal:    norm,
		FarFactor: clampFloat((dist-180)/540, 0, 1),
	}
}

type motionDescriptor struct {
	id, family                               string
	side                                     int
	startReachScale, endReachScale           float64
	startLineWeight, endLineWeight           float64
	startHeadingWeight, endHeadingWeight     float64
	startNormalScale, endNormalScale         float64
	startGuideNormalBias, endGuideNormalBias float64
	startFlowWeight, endFlowWeight           float64
	flowShift, arcScale, scoreBias           float64
}

func headingDrivenCandidates(start, end cursorPoint, bounds *cursorRect, startForward, endForward cursorVec) []cursorMotionCandidate {
	metrics := newMotionMetrics(start, end)
	sFwd := normalizeOrDefault(startForward)
	eFwd := normalizeOrDefault(endForward)
	prefSide := preferredTurnSide(metrics, sFwd, eFwd)

	turnDemand := math.Min(math.Abs(signedAngle(sFwd, metrics.Direction))/math.Pi, 1)
	arrivalDemand := math.Min(math.Abs(signedAngle(metrics.Direction, eFwd))/math.Pi, 1)
	directness := clampFloat(1-math.Max(turnDemand, arrivalDemand*0.82), 0, 1)

	descs := headingDescriptors(metrics, prefSide)
	out := make([]cursorMotionCandidate, 0, len(descs))
	for _, d := range descs {
		path := buildHeadingPath(start, end, metrics, d, sFwd, eFwd)
		m := path.measure(bounds, 0.01, 24)
		score := scoreHeadingCandidate(m, path, d, metrics.Distance, sFwd, eFwd, prefSide, turnDemand, arrivalDemand, directness)
		kind := "arched"
		if d.family == "direct" {
			kind = "base"
		}
		out = append(out, cursorMotionCandidate{
			ID:          d.id,
			Kind:        kind,
			Side:        d.side,
			Path:        path,
			Measurement: m,
			Score:       score,
		})
	}
	return out
}

func chooseBestCursorCandidate(candidates []cursorMotionCandidate) (cursorMotionCandidate, bool) {
	if len(candidates) == 0 {
		return cursorMotionCandidate{}, false
	}
	var pool []cursorMotionCandidate
	for _, c := range candidates {
		if c.Measurement.StaysInBounds {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		pool = candidates
	}
	best := pool[0]
	for _, c := range pool[1:] {
		if c.Score < best.Score || (c.Score == best.Score && c.ID < best.ID) {
			best = c
		}
	}
	return best, true
}

func buildHeadingPath(start, end cursorPoint, metrics motionMetrics, d motionDescriptor, startForward, endForward cursorVec) cursorPath {
	dist := metrics.Distance
	flow := clampFloat(headingDefaultArcFlow+d.flowShift, 0, 1)
	flowBias := (flow - 0.5) * dist * 0.18

	baseStartReach := dist * (0.10 + headingDefaultStartHandle*0.56)
	baseEndReach := dist * (0.11 + headingDefaultEndHandle*0.62)
	distanceLift := 0.68 + metrics.FarFactor*0.56
	baseArcHeight := math.Min(math.Max(dist*(0.10+headingDefaultArcSize*0.92)*d.arcScale*distanceLift, 20), dist*0.96)

	sideSign := float64(d.side)
	arcVec := metrics.Normal.scale(baseArcHeight * sideSign)

	startGuide := resolvedGuide(metrics.Direction, startForward, metrics.Normal, sideSign, d.startLineWeight, d.startHeadingWeight, d.startGuideNormalBias)
	endGuide := resolvedGuide(metrics.Direction, endForward, metrics.Normal, sideSign, d.endLineWeight, d.endHeadingWeight, d.endGuideNormalBias)

	startReach := math.Max(baseStartReach*d.startReachScale+flowBias*d.startFlowWeight, 12)
	endReach := math.Max(baseEndReach*d.endReachScale-flowBias*d.endFlowWeight, 12)
	c1 := start.add(startGuide.scale(startReach)).add(arcVec.scale(d.startNormalScale))
	c2 := end.subVec(endGuide.scale(endReach)).add(arcVec.scale(d.endNormalScale))

	resolvedArc := baseArcHeight * math.Max(math.Max(math.Abs(d.startNormalScale), math.Abs(d.endNormalScale)), 0.12)
	return cursorPath{
		Start: start,
		End:   end,
		Segments: []cursorSegment{
			{End: end, Control1: c1, Control2: c2},
		},
		CurveScale: resolvedArc,
	}
}

func scoreHeadingCandidate(
	m cursorMeasurement,
	path cursorPath,
	d motionDescriptor,
	distance float64,
	startForward, endForward cursorVec,
	preferredSide int,
	turnDemand, arrivalDemand, directness float64,
) float64 {
	dist := math.Max(distance, 1)
	excess := math.Max((m.Length/dist)-1, 0)
	startTan := normalizeOrDefault(path.tangent(0.04))
	endTan := normalizeOrDefault(path.tangent(0.96))
	startErr := math.Abs(signedAngle(startForward, startTan))
	endErr := math.Abs(signedAngle(endTan, endForward))

	turnWeight := 12.0
	if d.side == 0 {
		turnWeight = 10.0
	}
	score := d.scoreBias +
		excess*180 +
		m.AngleChangeEnergy*90 +
		m.MaxAngleChange*85 +
		m.TotalTurn*turnWeight +
		startErr*150 +
		endErr*120

	if d.side == 0 {
		score += turnDemand*130 + arrivalDemand*30
	} else {
		score += directness * 90
		if d.side != preferredSide {
			score += math.Max(turnDemand, 0.45) * 200
		}
	}

	switch d.family {
	case "turn":
		score += (1 - turnDemand) * 55
	case "brake":
		score += (1 - arrivalDemand) * 40
	case "orbit":
		score += directness * 70
	case "direct":
		score += math.Max(turnDemand-0.12, 0) * 80
	}
	if !m.StaysInBounds {
		score += 90
	}
	return score
}

func headingDescriptors(metrics motionMetrics, preferredSide int) []motionDescriptor {
	orbitScale := 0.82 + metrics.FarFactor*0.26
	turnaroundScale := 0.90 + metrics.FarFactor*0.30
	brakingScale := 0.74 + metrics.FarFactor*0.24

	return []motionDescriptor{
		{"direct-tight", "direct", 0, 0.90, 0.86, 1.12, 1.04, 0.18, 0.20, 0.02, 0.02, 0, 0, 0.02, 0.02, -0.02, 0.16, 18},
		{"direct-soft", "direct", 0, 0.98, 0.94, 1.04, 0.96, 0.22, 0.28, 0.04, 0.08, 0, 0.04, 0.04, 0.08, 0.02, 0.24, 24},
		{"turn-primary-tight", "turn", preferredSide, 1.26, 1.30, -0.24, -0.04, 1.50, 1.18, 0.46, 0.08, 0.30, 0.16, -0.30, 0.20, -0.08, turnaroundScale, 40},
		{"turn-primary-wide", "turn", preferredSide, 1.30, 1.36, -0.28, -0.10, 1.54, 1.24, 0.58, 0.12, 0.34, 0.20, -0.34, 0.24, 0.06, turnaroundScale * 1.06, 46},
		{"brake-primary-tight", "brake", preferredSide, 0.92, 1.42, 0.50, -0.20, 0.70, 1.52, 0.16, 0.20, 0.10, 0.26, 0.10, 0.32, -0.04, brakingScale, 44},
		{"brake-primary-wide", "brake", preferredSide, 0.98, 1.50, 0.44, -0.26, 0.74, 1.62, 0.22, 0.26, 0.12, 0.32, 0.14, 0.38, 0.04, brakingScale * 1.04, 50},
		{"orbit-primary-tight", "orbit", preferredSide, 0.90, 0.98, 0.72, 0.76, 0.30, 0.22, 0.90, 0.82, 0.16, 0.06, 0.26, 0.12, -0.06, orbitScale, 54},
		{"orbit-primary-wide", "orbit", preferredSide, 0.94, 1.02, 0.68, 0.82, 0.28, 0.22, 1.02, 0.94, 0.18, 0.08, 0.30, 0.16, 0.06, orbitScale * 1.06, 60},
		{"turn-secondary", "turn", -preferredSide, 1.18, 1.26, -0.18, 0.02, 1.32, 1.08, 0.34, 0.06, 0.22, 0.14, -0.20, 0.14, 0.02, turnaroundScale * 0.92, 88},
		{"brake-secondary", "brake", -preferredSide, 0.90, 1.34, 0.52, -0.16, 0.62, 1.40, 0.12, 0.18, 0.08, 0.20, 0.10, 0.28, -0.02, brakingScale * 0.92, 96},
	}
}

func preferredTurnSide(metrics motionMetrics, startForward, endForward cursorVec) int {
	startDelta := signedAngle(startForward, metrics.Direction)
	if math.Abs(startDelta) > 0.16 {
		if startDelta > 0 {
			return 1
		}
		return -1
	}
	endDelta := signedAngle(metrics.Direction, endForward)
	if math.Abs(endDelta) > 0.18 {
		if endDelta > 0 {
			return -1
		}
		return 1
	}
	if math.Abs(metrics.DY) > math.Abs(metrics.DX)*0.72 {
		if metrics.DY > 0 {
			return -1
		}
		return 1
	}
	if metrics.DX >= 0 {
		return 1
	}
	return -1
}

func resolvedGuide(line, forward, normal cursorVec, sideSign, lineW, headingW, normalBias float64) cursorVec {
	return normalizeOrDefault(
		line.scale(lineW).add(forward.scale(headingW)).add(normal.scale(normalBias * sideSign)),
	)
}

func normalizeOrDefault(v cursorVec) cursorVec {
	l := math.Max(v.length(), headingNormEps)
	return cursorVec{DX: v.DX / l, DY: v.DY / l}
}

func signedAngle(a, b cursorVec) float64 {
	return math.Atan2(a.DX*b.DY-a.DY*b.DX, a.DX*b.DX+a.DY*b.DY)
}

func normalizeAngle(angle float64) float64 {
	for angle > math.Pi {
		angle -= 2 * math.Pi
	}
	for angle < -math.Pi {
		angle += 2 * math.Pi
	}
	return angle
}

// --- visual dynamics springs (tip + heading + body lag) -----------------------

type cursorVisualDynamicsConfig struct {
	TipSpring              cursorSpringConfig
	AngleSpring            cursorSpringConfig
	HeadingVelocityFloor   float64
	AnimatedAngleOffsetMax float64
	BodyOffsetScale        float64
	BodyOffsetMax          float64
	BodyLateralScale       float64
	BodyLateralMax         float64
}

var officialVisualDynamics = cursorVisualDynamicsConfig{
	TipSpring:              newCursorSpringConfig(0.18, 0.76, 1.0/240.0),
	AngleSpring:            newCursorSpringConfig(0.24, 0.82, 1.0/240.0),
	HeadingVelocityFloor:   14,
	AnimatedAngleOffsetMax: 0.26,
	BodyOffsetScale:        0.0012,
	BodyOffsetMax:          2.4,
	BodyLateralScale:       0.06,
	BodyLateralMax:         1.4,
}

type cursorVisualDynamicsState struct {
	Time          float64
	TipPosition   cursorPoint
	TipVelocity   cursorVec
	TipForce      cursorVec
	Angle         float64
	AngleVelocity float64
	AngleForce    float64
}

type cursorVisualRenderState struct {
	TipPosition      cursorPoint
	Rotation         float64
	CursorBodyOffset cursorVec
}

func newVisualDynamicsState(tip cursorPoint, t float64) cursorVisualDynamicsState {
	return cursorVisualDynamicsState{Time: t, TipPosition: tip}
}

func advanceVisualDynamics(
	state cursorVisualDynamicsState,
	targetTip cursorPoint,
	targetTime float64,
	idleAngleOffset float64,
	baseHeading float64,
	cfg cursorVisualDynamicsConfig,
) (cursorVisualDynamicsState, cursorVisualRenderState) {
	if targetTime-state.Time > 1 {
		state.Time = targetTime - (1.0 / 60.0)
	}
	for state.Time < targetTime {
		state = advanceVisualDynamicsStep(state, targetTip, baseHeading, cfg)
	}
	return state, visualRenderState(state, idleAngleOffset, baseHeading, cfg)
}

func advanceVisualDynamicsStep(
	state cursorVisualDynamicsState,
	targetTip cursorPoint,
	baseHeading float64,
	cfg cursorVisualDynamicsConfig,
) cursorVisualDynamicsState {
	dt := cfg.TipSpring.DT
	halfDT := dt * 0.5

	tipVHalf := state.TipVelocity.add(state.TipForce.scale(halfDT))
	nextTip := state.TipPosition.add(tipVHalf.scale(dt))
	tipDisp := targetTip.sub(nextTip)
	tipForce := tipDisp.scale(cfg.TipSpring.Stiffness).add(tipVHalf.scale(-cfg.TipSpring.Drag))
	tipVel := tipVHalf.add(tipForce.scale(halfDT))

	targetAngle := 0.0
	if tipVel.length() > cfg.HeadingVelocityFloor {
		targetAngle = normalizeAngle(math.Atan2(tipVel.DY, tipVel.DX) - baseHeading)
	}

	angVHalf := state.AngleVelocity + state.AngleForce*halfDT
	nextAngle := normalizeAngle(state.Angle + angVHalf*dt)
	angErr := normalizeAngle(targetAngle - nextAngle)
	angForce := angErr*cfg.AngleSpring.Stiffness - cfg.AngleSpring.Drag*angVHalf
	angVel := angVHalf + angForce*halfDT

	return cursorVisualDynamicsState{
		Time:          state.Time + dt,
		TipPosition:   nextTip,
		TipVelocity:   tipVel,
		TipForce:      tipForce,
		Angle:         nextAngle,
		AngleVelocity: angVel,
		AngleForce:    angForce,
	}
}

func visualRenderState(
	state cursorVisualDynamicsState,
	idleAngleOffset float64,
	baseHeading float64,
	cfg cursorVisualDynamicsConfig,
) cursorVisualRenderState {
	speed := state.TipVelocity.length()
	var dir cursorVec
	if speed > 0.001 {
		dir = state.TipVelocity.normalized()
	} else {
		dir = cursorVec{DX: math.Cos(baseHeading + idleAngleOffset), DY: math.Sin(baseHeading + idleAngleOffset)}
	}
	bodyBack := dir.scale(-math.Min(speed*cfg.BodyOffsetScale, cfg.BodyOffsetMax))
	latAmt := clampFloat(state.AngleVelocity*cfg.BodyLateralScale, -cfg.BodyLateralMax, cfg.BodyLateralMax)
	bodyOffset := bodyBack.add(dir.perpendicular().scale(latAmt))

	return cursorVisualRenderState{
		TipPosition: state.TipPosition,
		Rotation: normalizeAngle(
			state.Angle + clampFloat(idleAngleOffset, -cfg.AnimatedAngleOffsetMax, cfg.AnimatedAngleOffsetMax),
		),
		CursorBodyOffset: bodyOffset,
	}
}

// --- tempo, idle sway, and configuration --------------------------------------

// adaptiveCursorTempo shrinks toward floor as actions arrive back-to-back and
// relaxes back to 1 after relaxedGap seconds of quiet (matching macOS).
func adaptiveCursorTempo(previous, gap, relaxedGap, floor float64) float64 {
	if relaxedGap <= 0 {
		relaxedGap = 2
	}
	calm := clampFloat(gap/relaxedGap, 0, 1)
	recovered := previous + (1-previous)*calm
	return math.Max(math.Min(floor, 1), recovered*(0.6+0.4*calm))
}

func visualCursorIdleAngle(phase float64) float64 {
	return math.Sin(phase*0.8) * 0.09
}

func visualCursorEnabled() bool {
	return visualCursorEnabledFromEnv(os.Getenv("OPEN_COMPUTER_USE_VISUAL_CURSOR"))
}

func visualCursorEnabledFromEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func visualCursorBurstFloor() float64 {
	return visualCursorBurstFloorFromEnv(os.Getenv("OPEN_COMPUTER_USE_CURSOR_BURST_FLOOR"))
}

func visualCursorBurstFloorFromEnv(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0.15
	}
	return math.Min(v, 1)
}

func visualCursorDurationScale() float64 {
	return visualCursorDurationScaleFromEnv(os.Getenv("OPEN_COMPUTER_USE_CURSOR_DURATION_SCALE"))
}

func visualCursorDurationScaleFromEnv(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 1.0
	}
	return v
}

func visualCursorForcePresent() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OPEN_COMPUTER_USE_VISUAL_CURSOR_FORCE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func sampleCubic(start, c1, c2, end cursorPoint, t float64) cursorPoint {
	omt := 1 - t
	omt2 := omt * omt
	t2 := t * t
	return cursorPoint{
		X: omt2*omt*start.X + 3*omt2*t*c1.X + 3*omt*t2*c2.X + t2*t*end.X,
		Y: omt2*omt*start.Y + 3*omt2*t*c1.Y + 3*omt*t2*c2.Y + t2*t*end.Y,
	}
}

func sampleCubicTangent(start, c1, c2, end cursorPoint, t float64) cursorVec {
	omt := 1 - t
	return cursorVec{
		DX: 3*omt*omt*(c1.X-start.X) + 6*omt*t*(c2.X-c1.X) + 3*t*t*(end.X-c2.X),
		DY: 3*omt*omt*(c1.Y-start.Y) + 6*omt*t*(c2.Y-c1.Y) + 3*t*t*(end.Y-c2.Y),
	}
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
