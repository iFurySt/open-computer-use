package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestOfficialProgressSpringConvergesLikeMacOS(t *testing.T) {
	// macOS CursorMotionProgressAnimator.closeEnoughTime() settles around 343/240 = 1.429 s.
	if officialCloseEnough < 1.35 || officialCloseEnough > 1.50 {
		t.Fatalf("officialCloseEnough = %v, want ~1.43s", officialCloseEnough)
	}
	prog, state := advanceProgressSpring(0, 1, cursorSpringState{}, officialProgressSpring, officialCloseEnough)
	if !isProgressCloseEnough(prog, 1, officialProgressSpring) {
		t.Fatalf("progress %v did not reach closeEnough at t=%v (vel=%v)", prog, state.Time, state.Velocity)
	}
}

func TestHeadingDrivenCandidatesGenerateAndSelectValidPaths(t *testing.T) {
	bounds := &cursorRect{X: 0, Y: 0, Width: 1920, Height: 1080}
	start := cursorPoint{X: 120, Y: 140}
	end := cursorPoint{X: 820, Y: 540}
	fwd := cursorVec{DX: math.Cos(cursorNeutralHeading), DY: math.Sin(cursorNeutralHeading)}

	cands := headingDrivenCandidates(start, end, bounds, fwd, fwd)
	if len(cands) != 10 {
		t.Fatalf("got %d candidates, want 10", len(cands))
	}
	best, ok := chooseBestCursorCandidate(cands)
	if !ok {
		t.Fatal("expected best candidate")
	}
	if !best.Measurement.StaysInBounds {
		t.Fatalf("expected in-bounds winner, got %+v", best.Measurement)
	}
	p0 := best.Path.point(0)
	p1 := best.Path.point(1)
	if p0.dist(start) > 1e-6 || p1.dist(end) > 1e-6 {
		t.Fatalf("path endpoints mismatch: start=%v end=%v", p0, p1)
	}
}

func TestVisualDynamicsConvergesAndRotatesIntoHeading(t *testing.T) {
	start := cursorPoint{X: 100, Y: 100}
	target := cursorPoint{X: 600, Y: 100}
	st := newVisualDynamicsState(start, 0)

	// Advance briefly during travel: tip moves right and rotation turns away from 0.
	var mid cursorVisualRenderState
	st, mid = advanceVisualDynamics(st, target, 0.12, 0, cursorNeutralHeading, officialVisualDynamics)
	if mid.TipPosition.X <= start.X+20 {
		t.Fatalf("tip did not move toward target: %+v", mid.TipPosition)
	}
	if math.Abs(mid.Rotation) < 0.05 {
		t.Fatalf("expected pointer to rotate into travel heading, got rotation=%v", mid.Rotation)
	}

	// Settle at rest (stepping at 60 Hz like the live animation loop): tip lands on target and rotation returns near neutral (0).
	var end cursorVisualRenderState
	for step := 1; step <= 120; step++ {
		st, end = advanceVisualDynamics(st, target, 0.12+float64(step)/60.0, 0, cursorNeutralHeading, officialVisualDynamics)
	}
	if end.TipPosition.dist(target) > 0.5 {
		t.Fatalf("tip did not settle on target: %+v vs %+v", end.TipPosition, target)
	}
	if math.Abs(end.Rotation) > 0.05 {
		t.Fatalf("rotation did not return to neutral: %v", end.Rotation)
	}
}

func TestAdaptiveCursorTempoAndEnvParsing(t *testing.T) {
	burst := adaptiveCursorTempo(1.0, 0, 2, 0.15)
	if burst >= 1.0 || burst < 0.15 {
		t.Fatalf("unexpected burst tempo: %v", burst)
	}
	// Repeated rapid actions converge toward floor.
	tempo := 1.0
	for i := 0; i < 10; i++ {
		tempo = adaptiveCursorTempo(tempo, 0.01, 2, 0.15)
	}
	if math.Abs(tempo-0.15) > 0.02 {
		t.Fatalf("tempo did not reach floor 0.15: %v", tempo)
	}
	// After relaxedGap seconds of idle, tempo recovers to 1.
	relaxed := adaptiveCursorTempo(tempo, 3.0, 2, 0.15)
	if math.Abs(relaxed-1.0) > 1e-6 {
		t.Fatalf("relaxed tempo = %v, want 1.0", relaxed)
	}

	if visualCursorEnabledFromEnv("0") || visualCursorEnabledFromEnv("false") || visualCursorEnabledFromEnv("off") {
		t.Fatal("expected disabled cursor for falsey env values")
	}
	if !visualCursorEnabledFromEnv("") || !visualCursorEnabledFromEnv("1") {
		t.Fatal("expected enabled cursor by default and for 1")
	}
	if got := visualCursorBurstFloorFromEnv("0.25"); got != 0.25 {
		t.Fatalf("burst floor = %v, want 0.25", got)
	}
	if got := visualCursorDurationScaleFromEnv("0.2"); got != 0.2 {
		t.Fatalf("duration scale = %v, want 0.2", got)
	}
}

func TestOfficialCursorSpriteDecodeAndRasterize(t *testing.T) {
	sprite := officialCursorSprite()
	if sprite == nil || sprite.width != 252 || sprite.height != 252 {
		t.Fatalf("unexpected sprite dimensions: %+v", sprite)
	}
	tip := sprite.measureTip()
	if math.Abs(tip.X-cursorTipAnchorX) > 1 || math.Abs(tip.Y-cursorTipAnchorY) > 1 {
		t.Fatalf("measured tip %+v differs from cursorTipAnchor (%v, %v)", tip, cursorTipAnchorX, cursorTipAnchorY)
	}

	buf := make([]byte, cursorWindowSize*cursorWindowSize*4)
	rasterizeCursorFrame(buf, cursorGlyphRenderState{
		Rotation:      0.35,
		ClickProgress: 0.6,
		Opacity:       1,
	}, true)

	nonZeroAlpha := 0
	for i := 3; i < len(buf); i += 4 {
		if buf[i] > 0 {
			nonZeroAlpha++
		}
	}
	if nonZeroAlpha < 150 {
		t.Fatalf("expected non-empty rasterized cursor, got only %d opaque pixels", nonZeroAlpha)
	}

	mask := buildPaddedX11BitmapMask(buf, 28, 4, false)
	rowBytes := ((cursorWindowSize+7)/8 + 3) &^ 3
	if len(mask) != rowBytes*cursorWindowSize {
		t.Fatalf("mask len = %d, want %d", len(mask), rowBytes*cursorWindowSize)
	}
	setBits := 0
	for _, b := range mask {
		for bit := 0; bit < 8; bit++ {
			if (b>>uint(bit))&1 != 0 {
				setBits++
			}
		}
	}
	if setBits < 50 {
		t.Fatalf("expected visible shape mask bits, got %d", setBits)
	}
}

type recordedCursorFrame struct {
	originX int
	originY int
	raise   bool
}

type fakeCursorSurface struct {
	mu     sync.Mutex
	frames []recordedCursorFrame
	hides  int
	closed bool
}

func (f *fakeCursorSurface) ScreenSize() (int, int)       { return 1920, 1080 }
func (f *fakeCursorSurface) UsesPremultipliedAlpha() bool { return true }
func (f *fakeCursorSurface) Present(originX, originY int, _ []byte, raise bool) error {
	f.mu.Lock()
	f.frames = append(f.frames, recordedCursorFrame{originX: originX, originY: originY, raise: raise})
	f.mu.Unlock()
	return nil
}
func (f *fakeCursorSurface) Hide() {
	f.mu.Lock()
	f.hides++
	f.mu.Unlock()
}
func (f *fakeCursorSurface) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}
func (f *fakeCursorSurface) snapshot() ([]recordedCursorFrame, int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]recordedCursorFrame, len(f.frames))
	copy(cp, f.frames)
	return cp, f.hides, f.closed
}

func TestVisualCursorControllerGlidesPulsesIdlesAndResets(t *testing.T) {
	t.Setenv("OPEN_COMPUTER_USE_VISUAL_CURSOR", "1")
	t.Setenv("OPEN_COMPUTER_USE_CURSOR_DURATION_SCALE", "0.05")
	obsPath := filepath.Join(t.TempDir(), "cursor-obs.json")
	t.Setenv("OPEN_COMPUTER_USE_VISUAL_CURSOR_OBSERVATION_FILE", obsPath)

	surf := &fakeCursorSurface{}
	ctrl := newVisualCursorController(func() (cursorSurface, error) { return surf, nil })
	ctrl.frameStep = 5 * time.Millisecond
	ctrl.idleHideWait = 5 * time.Second
	ctrl.Enable()
	defer ctrl.Shutdown()

	start := time.Now()
	ctrl.MoveAndClick(500, 350, 1, "left", &frame{X: 100, Y: 100, Width: 800, Height: 600})
	// Enqueue must be non-blocking (well under animation duration).
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("MoveAndClick blocked caller for %v", time.Since(start))
	}

	// Wait for glide + click pulse + at least a couple of idle frames.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(obsPath)
		if err == nil {
			var snap cursorObservationSnapshot
			if json.Unmarshal(data, &snap) == nil && snap.Phase == "idle" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	frames, _, _ := surf.snapshot()
	if len(frames) < 5 {
		t.Fatalf("expected smooth multi-frame glide and click pulse, got %d frames", len(frames))
	}
	last := frames[len(frames)-1]
	wantOX := int(math.Round(500 - cursorTipAnchorX))
	wantOY := int(math.Round(350 - cursorTipAnchorY))
	if math.Abs(float64(last.originX-wantOX)) > 4 || math.Abs(float64(last.originY-wantOY)) > 4 {
		t.Fatalf("final cursor origin (%d,%d) did not converge near (%d,%d)", last.originX, last.originY, wantOX, wantOY)
	}

	// Reset hides the overlay and clears observation to hidden.
	ctrl.Reset()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		_, hides, _ := surf.snapshot()
		if hides > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, hides, _ := surf.snapshot()
	if hides == 0 {
		t.Fatal("expected Reset() to hide cursor surface")
	}
}

func TestHandleMCPTurnEndedResetsVisualCursor(t *testing.T) {
	surf := &fakeCursorSurface{}
	ctrl := newVisualCursorController(func() (cursorSurface, error) { return surf, nil })
	ctrl.frameStep = 5 * time.Millisecond
	prev := defaultVisualCursor
	defaultVisualCursor = ctrl
	defer func() {
		ctrl.Shutdown()
		defaultVisualCursor = prev
	}()
	t.Setenv("OPEN_COMPUTER_USE_VISUAL_CURSOR", "1")
	t.Setenv("OPEN_COMPUTER_USE_CURSOR_DURATION_SCALE", "0")
	ctrl.Enable()
	ctrl.MoveAndSettle(200, 200, nil)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		frames, _, _ := surf.snapshot()
		if len(frames) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if resp := handleMCPRequest(map[string]any{"jsonrpc": "2.0", "method": "notifications/turn-ended"}, newService()); resp != nil {
		t.Fatalf("turn-ended notification should not produce a response: %#v", resp)
	}

	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		_, hides, _ := surf.snapshot()
		if hides > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("expected notifications/turn-ended to reset and hide visual cursor")
}

func TestCursorOverlayXIDExclusion(t *testing.T) {
	prev := activeCursorOverlayXID.Swap(0x123456)
	defer activeCursorOverlayXID.Store(prev)

	if !isCursorOverlayWindow(0x123456) {
		t.Fatal("expected registered cursor XID to match")
	}
	if isCursorOverlayWindow(0x999999) {
		t.Fatal("unexpected match for unrelated XID")
	}
}
