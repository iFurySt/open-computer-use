package main

// Non-blocking Linux visual software cursor controller matching macOS
// SoftwareCursorOverlay + VisualCursorSupport:
//   - Dedicated animation goroutine so tool calls never block on cursor glide.
//   - Generation-based cancellation: a new action or turn-ended notification
//     immediately supersedes the current animation.
//   - Heading-driven candidate Bezier paths + 240 Hz progress & visual dynamics
//     springs on a tempo-paced clock so fast bursts still land accurately.
//   - Click squash-and-bounce, gentle idle rotate-shake, 30 s idle auto-hide
//     with 120 ms smooth fade-out, and optional observation JSON output.

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cursorFrameInterval    = time.Second / 60
	cursorIdleHideDelay    = 30 * time.Second
	cursorFadeOutDuration  = 120 * time.Millisecond
	cursorClickDurationSec = 0.16
)

type cursorCommandKind int

const (
	cursorCmdMoveAndClick cursorCommandKind = iota + 1
	cursorCmdMoveAndSettle
	cursorCmdCarry
	cursorCmdReset
	cursorCmdShutdown
)

type cursorCommand struct {
	kind       cursorCommandKind
	generation uint64
	target     cursorPoint
	from       cursorPoint
	clickCount int
	button     string
	bounds     *cursorRect
	done       chan struct{}
}

type cursorObservationSnapshot struct {
	Phase              string       `json:"phase"`
	TipPosition        *cursorPoint `json:"tipPosition"`
	RestingTipPosition *cursorPoint `json:"restingTipPosition"`
	Rotation           *float64     `json:"rotation"`
	Timestamp          float64      `json:"timestamp"`
}

type visualCursorController struct {
	mu           sync.Mutex
	enabled      bool
	started      bool
	gen          atomic.Uint64
	cmds         chan cursorCommand
	wg           sync.WaitGroup
	openSurface  func() (cursorSurface, error)
	surface      cursorSurface
	frameBuf     []byte
	frameStep    time.Duration
	idleHideWait time.Duration
	obsFile      string
	suspended    atomic.Bool

	// Worker-owned animation state (never touched outside worker goroutine).
	displayedTip    *cursorPoint
	restingTip      *cursorPoint
	dyn             *cursorVisualDynamicsState
	tempo           float64
	lastInteractEnd time.Time
	hasLastInteract bool
	dynClock        float64
	dynWall         time.Time
	hasDynWall      bool
	dynRate         float64
	phase           string
	idlePhase       float64
	idleTicks       int
	hideDeadline    time.Time
	fading          bool
}

var defaultVisualCursor = newVisualCursorController(openDefaultCursorSurface)

func newVisualCursorController(opener func() (cursorSurface, error)) *visualCursorController {
	return &visualCursorController{
		cmds:         make(chan cursorCommand, 32),
		openSurface:  opener,
		frameBuf:     make([]byte, cursorWindowSize*cursorWindowSize*4),
		frameStep:    cursorFrameInterval,
		idleHideWait: cursorIdleHideDelay,
		obsFile:      strings.TrimSpace(os.Getenv("OPEN_COMPUTER_USE_VISUAL_CURSOR_OBSERVATION_FILE")),
		tempo:        1,
		dynRate:      1,
		phase:        "hidden",
	}
}

func openDefaultCursorSurface() (cursorSurface, error) {
	if isWaylandSession() {
		if surf, err := openWaylandCursorSurface(); err == nil {
			return surf, nil
		}
	}
	return openX11CursorSurface()
}

// Enable turns on cursor presentation (called by runMCP or when forced for tests/demos).
func (c *visualCursorController) Enable() {
	if !visualCursorEnabled() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enabled {
		return
	}
	c.enabled = true
	if !c.started {
		c.started = true
		c.wg.Add(1)
		go c.run()
	}
}

func (c *visualCursorController) isActive() bool {
	if visualCursorForcePresent() && visualCursorEnabled() {
		c.Enable()
	}
	c.mu.Lock()
	active := c.enabled && visualCursorEnabled()
	c.mu.Unlock()
	return active
}

func (c *visualCursorController) enqueue(cmd cursorCommand) {
	if !c.isActive() {
		return
	}
	cmd.generation = c.gen.Add(1)
	// Keep the queue non-blocking: drop superseded commands if full.
	for {
		select {
		case c.cmds <- cmd:
			return
		default:
			select {
			case <-c.cmds:
			default:
			}
		}
	}
}

func (c *visualCursorController) MoveAndClick(x, y float64, clickCount int, button string, bounds *frame) {
	if clickCount < 1 {
		clickCount = 1
	}
	c.enqueue(cursorCommand{
		kind:       cursorCmdMoveAndClick,
		target:     cursorPoint{X: x, Y: y},
		clickCount: clickCount,
		button:     button,
		bounds:     frameToCursorRect(bounds),
	})
}

func (c *visualCursorController) MoveAndSettle(x, y float64, bounds *frame) {
	c.enqueue(cursorCommand{
		kind:   cursorCmdMoveAndSettle,
		target: cursorPoint{X: x, Y: y},
		bounds: frameToCursorRect(bounds),
	})
}

func (c *visualCursorController) Carry(fromX, fromY, toX, toY float64, bounds *frame) {
	c.enqueue(cursorCommand{
		kind:   cursorCmdCarry,
		from:   cursorPoint{X: fromX, Y: fromY},
		target: cursorPoint{X: toX, Y: toY},
		bounds: frameToCursorRect(bounds),
	})
}

func (c *visualCursorController) Reset() {
	c.mu.Lock()
	started := c.started
	c.mu.Unlock()
	if !started {
		return
	}
	cmd := cursorCommand{kind: cursorCmdReset, generation: c.gen.Add(1)}
	select {
	case c.cmds <- cmd:
	default:
	}
}

func (c *visualCursorController) Shutdown() {
	c.mu.Lock()
	if !c.started {
		c.mu.Unlock()
		return
	}
	c.enabled = false
	c.started = false
	c.mu.Unlock()

	done := make(chan struct{})
	c.gen.Add(1)
	c.cmds <- cursorCommand{kind: cursorCmdShutdown, done: done}
	<-done
	c.wg.Wait()
}

// SuspendForCapture temporarily unmaps an uncomposited X11 overlay while
// CaptureWindow reads from the root window, returning a resume callback.
func (c *visualCursorController) SuspendForCapture() func() {
	c.mu.Lock()
	surf := c.surface
	c.mu.Unlock()
	if surf == nil || surf.UsesPremultipliedAlpha() {
		return func() {}
	}
	c.suspended.Store(true)
	surf.Hide()
	return func() {
		c.suspended.Store(false)
	}
}

func (c *visualCursorController) isCurrent(gen uint64) bool {
	return c.gen.Load() == gen
}

func (c *visualCursorController) ensureSurface() cursorSurface {
	c.mu.Lock()
	surf := c.surface
	c.mu.Unlock()
	if surf != nil {
		return surf
	}
	if c.openSurface == nil {
		return nil
	}
	opened, err := c.openSurface()
	if err != nil {
		return nil
	}
	c.mu.Lock()
	c.surface = opened
	c.mu.Unlock()
	return opened
}

func (c *visualCursorController) run() {
	defer c.wg.Done()
	defer func() {
		c.mu.Lock()
		if c.surface != nil {
			c.surface.Close()
			c.surface = nil
		}
		c.mu.Unlock()
	}()

	var idleTicker *time.Ticker
	stopIdle := func() {
		if idleTicker != nil {
			idleTicker.Stop()
			idleTicker = nil
		}
	}
	defer stopIdle()

	for {
		var idleCh <-chan time.Time
		if idleTicker != nil {
			idleCh = idleTicker.C
		}
		select {
		case cmd := <-c.cmds:
			stopIdle()
			switch cmd.kind {
			case cursorCmdShutdown:
				c.doReset()
				if cmd.done != nil {
					close(cmd.done)
				}
				return
			case cursorCmdReset:
				c.doReset()
			case cursorCmdMoveAndClick:
				if !c.isCurrent(cmd.generation) {
					continue
				}
				if c.handleMoveAndClick(cmd) && c.isCurrent(cmd.generation) {
					idleTicker = c.startIdle()
				}
			case cursorCmdMoveAndSettle:
				if !c.isCurrent(cmd.generation) {
					continue
				}
				if c.handleMoveAndSettle(cmd) && c.isCurrent(cmd.generation) {
					idleTicker = c.startIdle()
				}
			case cursorCmdCarry:
				if !c.isCurrent(cmd.generation) {
					continue
				}
				if c.handleCarry(cmd) && c.isCurrent(cmd.generation) {
					idleTicker = c.startIdle()
				}
			}
		case <-idleCh:
			if !c.tickIdle() {
				stopIdle()
			}
		}
	}
}

func (c *visualCursorController) handleMoveAndClick(cmd cursorCommand) bool {
	if !c.animateMoveTo(cmd.target, cmd.bounds, cmd.generation) {
		return false
	}
	target := c.clampTip(cmd.target)
	c.restingTip = &target
	if !c.animateClickPulse(target, cmd.clickCount, cmd.button, cmd.generation) {
		return false
	}
	c.lastInteractEnd = time.Now()
	c.hasLastInteract = true
	return true
}

func (c *visualCursorController) handleMoveAndSettle(cmd cursorCommand) bool {
	if !c.animateMoveTo(cmd.target, cmd.bounds, cmd.generation) {
		return false
	}
	target := c.clampTip(cmd.target)
	c.restingTip = &target
	c.phase = "settling"
	c.renderAt(c.advanceDynamics(target, 0, time.Now()), 0, 1, false)
	c.lastInteractEnd = time.Now()
	c.hasLastInteract = true
	return true
}

func (c *visualCursorController) handleCarry(cmd cursorCommand) bool {
	if !c.animateMoveTo(cmd.from, cmd.bounds, cmd.generation) {
		return false
	}
	from := c.clampTip(cmd.from)
	if !c.animateClickPulse(from, 1, "left", cmd.generation) {
		return false
	}
	if !c.animateMoveTo(cmd.target, cmd.bounds, cmd.generation) {
		return false
	}
	to := c.clampTip(cmd.target)
	c.restingTip = &to
	if !c.animateClickPulse(to, 1, "left", cmd.generation) {
		return false
	}
	c.lastInteractEnd = time.Now()
	c.hasLastInteract = true
	return true
}

func (c *visualCursorController) animateMoveTo(rawTarget cursorPoint, bounds *cursorRect, gen uint64) bool {
	surf := c.ensureSurface()
	if surf == nil {
		return false
	}
	target := c.clampTip(rawTarget)
	isFresh := c.displayedTip == nil
	var start cursorPoint
	if isFresh {
		start = c.freshStart(target)
	} else {
		start = *c.displayedTip
	}

	now := time.Now()
	gap := math.Inf(1)
	if c.hasLastInteract {
		gap = now.Sub(c.lastInteractEnd).Seconds()
	}
	c.tempo = adaptiveCursorTempo(c.tempo, gap, 2, visualCursorBurstFloor())
	c.phase = "moving"
	c.fading = false

	scale := visualCursorDurationScale()
	if scale <= 0 {
		st := newVisualDynamicsState(target, c.dynamicsTime(now))
		c.dyn = &st
		c.renderAt(cursorVisualRenderState{TipPosition: target}, 0, 1, true)
		return true
	}

	if isFresh {
		st := newVisualDynamicsState(start, c.dynamicsTime(now))
		c.dyn = &st
		c.renderAt(cursorVisualRenderState{TipPosition: start}, 0, 1, true)
	} else {
		c.seedDynamicsIfNeeded(start, now)
		c.renderAt(c.advanceDynamics(start, 0, now), 0, 1, true)
	}

	if start.dist(target) <= 2 {
		return true
	}

	// Current forward heading in y-down space matches the pointer's current angle.
	curRot := 0.0
	if c.dyn != nil {
		curRot = c.dyn.Angle
	}
	startHeading := cursorNeutralHeading + curRot
	startFwd := cursorVec{DX: math.Cos(startHeading), DY: math.Sin(startHeading)}
	endFwd := cursorVec{DX: math.Cos(cursorNeutralHeading), DY: math.Sin(cursorNeutralHeading)}

	cands := headingDrivenCandidates(start, target, bounds, startFwd, endFwd)
	best, ok := chooseBestCursorCandidate(cands)
	if !ok {
		return true
	}
	path := best.Path

	effectiveScale := scale * c.tempo
	durationSec := officialCloseEnough * effectiveScale
	if durationSec < 0.02 {
		durationSec = 0.02
	}
	c.paceDynamics(true, effectiveScale)
	defer c.paceDynamics(false, 1)

	moveStart := time.Now()
	var progress float64
	var springState cursorSpringState
	frameIdx := 0

	for {
		if !c.isCurrent(gen) {
			return false
		}
		elapsed := time.Since(moveStart).Seconds()
		u := clampFloat(elapsed/durationSec, 0, 1)
		springTime := u * officialCloseEnough
		progress, springState = advanceProgressSpring(progress, 1, springState, officialProgressSpring, springTime)

		pt := path.point(progress)
		raise := frameIdx%6 == 0
		c.renderAt(c.advanceDynamics(pt, 0, time.Now()), 0, 1, raise)
		frameIdx++

		if u >= 1 && isProgressCloseEnough(progress, 1, officialProgressSpring) {
			break
		}
		if u >= 1 && elapsed >= durationSec+0.05 {
			break
		}
		if !c.sleepFrame(gen) {
			return false
		}
	}

	if !c.isCurrent(gen) {
		return false
	}
	c.renderAt(c.advanceDynamics(target, 0, time.Now()), 0, 1, false)
	return true
}

func (c *visualCursorController) animateClickPulse(target cursorPoint, clickCount int, button string, gen uint64) bool {
	if c.ensureSurface() == nil {
		return false
	}
	c.phase = "pulse"
	scale := visualCursorDurationScale()
	if scale <= 0 {
		st := newVisualDynamicsState(target, c.dynamicsTime(time.Now()))
		c.dyn = &st
		c.renderAt(cursorVisualRenderState{TipPosition: target}, 0, 1, true)
		return true
	}
	pulseBias := 1.0
	if strings.EqualFold(button, "right") {
		pulseBias = 0.72
	}
	effectiveScale := scale * c.tempo
	durSec := cursorClickDurationSec * effectiveScale
	if durSec < 0.03 {
		durSec = 0.03
	}

	c.paceDynamics(true, effectiveScale)
	defer c.paceDynamics(false, 1)

	for pulse := 0; pulse < clickCount; pulse++ {
		start := time.Now()
		for {
			if !c.isCurrent(gen) {
				return false
			}
			elapsed := time.Since(start).Seconds()
			u := clampFloat(elapsed/durSec, 0, 1)
			clickProg := math.Sin(u*math.Pi) * pulseBias
			c.renderAt(c.advanceDynamics(target, 0, time.Now()), clickProg, 1, false)
			if u >= 1 {
				break
			}
			if !c.sleepFrame(gen) {
				return false
			}
		}
		if pulse < clickCount-1 {
			pause := time.Duration(0.05 * effectiveScale * float64(time.Second))
			if !c.sleepDuration(pause, gen) {
				return false
			}
		}
	}
	if !c.isCurrent(gen) {
		return false
	}
	c.renderAt(c.advanceDynamics(target, 0, time.Now()), 0, 1, false)
	return true
}

func (c *visualCursorController) startIdle() *time.Ticker {
	if c.restingTip == nil || c.ensureSurface() == nil {
		return nil
	}
	c.phase = "idle"
	c.idlePhase = 0
	c.idleTicks = 0
	c.hideDeadline = time.Now().Add(c.idleHideWait)
	c.fading = false
	return time.NewTicker(c.frameStep)
}

func (c *visualCursorController) tickIdle() bool {
	if c.restingTip == nil || c.surface == nil {
		return false
	}
	now := time.Now()
	if now.After(c.hideDeadline) {
		fadeElapsed := now.Sub(c.hideDeadline)
		if fadeElapsed >= cursorFadeOutDuration {
			c.doReset()
			return false
		}
		u := float64(fadeElapsed) / float64(cursorFadeOutDuration)
		opacity := 1 - (u * u * (3 - 2*u)) // smoothstep ease-in-out
		c.fading = true
		c.renderAt(c.advanceDynamics(*c.restingTip, 0, now), 0, opacity, false)
		return true
	}
	c.idleTicks++
	c.idlePhase += 0.05
	angleOffset := visualCursorIdleAngle(c.idlePhase)
	raise := c.idleTicks%6 == 0
	c.renderAt(c.advanceDynamics(*c.restingTip, angleOffset, now), 0, 1, raise)
	return true
}

func (c *visualCursorController) doReset() {
	c.displayedTip = nil
	c.restingTip = nil
	c.dyn = nil
	c.tempo = 1
	c.hasLastInteract = false
	c.dynClock = 0
	c.hasDynWall = false
	c.dynRate = 1
	c.phase = "hidden"
	c.fading = false
	c.mu.Lock()
	surf := c.surface
	c.mu.Unlock()
	if surf != nil {
		surf.Hide()
	}
	c.writeObservation(nil, nil)
}

func (c *visualCursorController) dynamicsTime(wall time.Time) float64 {
	if c.hasDynWall {
		dt := wall.Sub(c.dynWall).Seconds()
		if dt > 0 {
			c.dynClock += dt * c.dynRate
		}
	}
	c.dynWall = wall
	c.hasDynWall = true
	return c.dynClock
}

func (c *visualCursorController) paceDynamics(paced bool, effectiveScale float64) {
	_ = c.dynamicsTime(time.Now())
	if paced {
		c.dynRate = 1 / math.Max(effectiveScale, 0.001)
	} else {
		c.dynRate = 1
	}
}

func (c *visualCursorController) seedDynamicsIfNeeded(tip cursorPoint, now time.Time) {
	if c.dyn == nil {
		st := newVisualDynamicsState(tip, c.dynamicsTime(now))
		c.dyn = &st
	}
}

func (c *visualCursorController) advanceDynamics(target cursorPoint, idleAngleOffset float64, now time.Time) cursorVisualRenderState {
	t := c.dynamicsTime(now)
	c.seedDynamicsIfNeeded(target, now)
	next, render := advanceVisualDynamics(*c.dyn, target, t, idleAngleOffset, cursorNeutralHeading, officialVisualDynamics)
	c.dyn = &next
	return render
}

func (c *visualCursorController) renderAt(rs cursorVisualRenderState, clickProgress, opacity float64, raise bool) {
	if c.suspended.Load() {
		return
	}
	surf := c.ensureSurface()
	if surf == nil {
		return
	}
	tip := c.clampTip(rs.TipPosition)
	c.displayedTip = &tip
	originX := int(math.Round(tip.X - cursorTipAnchorX))
	originY := int(math.Round(tip.Y - cursorTipAnchorY))

	rasterizeCursorFrame(c.frameBuf, cursorGlyphRenderState{
		Rotation:         rs.Rotation,
		CursorBodyOffset: rs.CursorBodyOffset,
		ClickProgress:    clickProgress,
		Opacity:          opacity,
	}, surf.UsesPremultipliedAlpha())
	_ = surf.Present(originX, originY, c.frameBuf, raise)

	rot := rs.Rotation
	c.writeObservation(&tip, &rot)
}

func (c *visualCursorController) clampTip(p cursorPoint) cursorPoint {
	surf := c.ensureSurface()
	if surf == nil {
		return p
	}
	w, h := surf.ScreenSize()
	if w <= 0 || h <= 0 {
		return p
	}
	return cursorPoint{
		X: clampFloat(p.X, 0, float64(w-1)),
		Y: clampFloat(p.Y, 0, float64(h-1)),
	}
}

func (c *visualCursorController) freshStart(target cursorPoint) cursorPoint {
	// Start cleanly near the top-left origin of the screen (matching macOS defaultInitialTipPosition).
	return c.clampTip(cursorPoint{X: cursorTipAnchorX, Y: cursorTipAnchorY})
}

func (c *visualCursorController) sleepFrame(gen uint64) bool {
	return c.sleepDuration(c.frameStep, gen)
}

func (c *visualCursorController) sleepDuration(d time.Duration, gen uint64) bool {
	if d <= 0 {
		return c.isCurrent(gen)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	<-t.C
	return c.isCurrent(gen)
}

func (c *visualCursorController) writeObservation(tip *cursorPoint, rot *float64) {
	if c.obsFile == "" {
		return
	}
	snap := cursorObservationSnapshot{
		Phase:              c.phase,
		TipPosition:        tip,
		RestingTipPosition: c.restingTip,
		Rotation:           rot,
		Timestamp:          float64(time.Now().UnixNano()) / 1e9,
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	tmp := c.obsFile + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, c.obsFile)
	}
}

func frameToCursorRect(f *frame) *cursorRect {
	if f == nil || f.Width <= 0 || f.Height <= 0 {
		return nil
	}
	return &cursorRect{X: f.X, Y: f.Y, Width: f.Width, Height: f.Height}
}

// elementScreenCenter returns the screen-space center of element (or its record)
// for cosmetic visual cursor placement without blocking or altering tool behavior.
func elementScreenCenter(bounds *frame, record *elementRecord, element *accessible) (float64, float64, bool) {
	if element != nil {
		if f := element.Extents(); f != nil && f.Width > 0 && f.Height > 0 {
			return f.X + f.Width/2, f.Y + f.Height/2, true
		}
	}
	if bounds != nil && record != nil && record.Frame != nil && record.Frame.Width > 0 && record.Frame.Height > 0 {
		return bounds.X + record.Frame.X + record.Frame.Width/2, bounds.Y + record.Frame.Y + record.Frame.Height/2, true
	}
	return 0, 0, false
}
