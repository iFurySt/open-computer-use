package sdkruntime

import (
	"context"
	"encoding/json"
	"time"
)

// InputAgeDriver samples the current desktop without recording events or identifying users.
type InputAgeDriver interface {
	CheckInputSource(context.Context) error
	InputAge(context.Context) (time.Duration, error)
}

type inputGap struct {
	driver      InputAgeDriver
	quiet, wait time.Duration
}

func (d *Desktop) inputGapSupport(ctx context.Context) Availability {
	driver, ok := d.driver.(InputAgeDriver)
	if ok {
		err := driver.CheckInputSource(ctx)
		if err == nil {
			return Availability{Status: "available"}
		}
		if errorReason(err).Code != "UNSUPPORTED_CAPABILITY" {
			return Unavailable("INPUT_ACTIVITY_UNKNOWN", "Cannot establish a desktop input gap")
		}
	}
	return Availability{Status: "unsupported", Reason: &Reason{"UNSUPPORTED_CAPABILITY", "No reliable input activity source on this desktop"}}
}

func (g *inputGap) protects(method string, params json.RawMessage) bool {
	if g == nil {
		return false
	}
	switch method {
	case "act", "actWithDelivery", "perform", "performWithDelivery", "requestPermissions":
		return true
	case "resolveApp", "getAppState":
		var input struct {
			Launch                      *bool
			Activation, WindowPlacement string
		}
		if json.Unmarshal(params, &input) != nil {
			return false
		}
		if method == "resolveApp" {
			return input.Launch == nil || *input.Launch
		}
		return input.Activation == "allow" || input.WindowPlacement != "" && input.WindowPlacement != "keep"
	}
	return false
}

func (g *inputGap) delay(ctx context.Context, elapsed time.Duration) (time.Duration, error) {
	age, err := g.driver.InputAge(ctx)
	if ctx.Err() != nil {
		return 0, Error("CANCELLED", "Input wait cancelled")
	}
	if err != nil || age < 0 {
		return 0, Error("INPUT_ACTIVITY_UNKNOWN", "Cannot establish a desktop input gap")
	}
	// A delayed timer may only admit quiet that had already begun by the deadline.
	if age >= g.quiet+max(0, elapsed-g.wait) {
		return 0, nil
	}
	if elapsed >= g.wait {
		return 0, Error("USER_ACTIVE", "Recent desktop activity prevented dispatch")
	}
	return min(30*time.Millisecond, g.wait-elapsed, g.quiet-age), nil
}

func (g *inputGap) requireQuiet(ctx context.Context) error {
	if g == nil {
		return nil
	}
	_, err := g.delay(ctx, g.wait)
	return err
}

type gapKey struct{}

// QuietMilliseconds allows a driver to recheck after a slow native target lookup.
func QuietMilliseconds(ctx context.Context) int64 {
	gap, _ := ctx.Value(gapKey{}).(*inputGap)
	if gap == nil {
		return 0
	}
	return gap.quiet.Milliseconds()
}

// CheckInputGap repeats the configured guard after a driver resolves a native target.
func CheckInputGap(ctx context.Context) error {
	if ctx.Err() != nil {
		return Error("CANCELLED", "Request cancelled before dispatch")
	}
	gap, _ := ctx.Value(gapKey{}).(*inputGap)
	return gap.requireQuiet(ctx)
}

func (d *Desktop) waitDelay(job work, elapsed time.Duration) (time.Duration, error) {
	if job.ctx.Err() != nil {
		return 0, Error("CANCELLED", "Input wait cancelled")
	}
	var target struct{ AppSessionID string }
	if json.Unmarshal(job.Params, &target) == nil && target.AppSessionID != "" {
		d.mu.Lock()
		session := d.sessions[target.AppSessionID]
		stopped := session != nil && session.Status != "active"
		d.mu.Unlock()
		if session == nil {
			return 0, Error("APP_SESSION_NOT_FOUND", "Application session does not exist")
		}
		if stopped {
			return 0, Error("APP_SESSION_STOPPED", "Application control has stopped")
		}
	}
	return d.gap.delay(job.ctx, elapsed)
}

// Park at most one protected request while keeping all desktop calls serialized.
func (config Config) runWorker(ctx context.Context, jobs <-chan work, results chan<- response) {
	desktop, _ := config.Backend.(*Desktop)
	var waiting work
	var wake <-chan time.Time
	var cancelled <-chan struct{}
	var started time.Time
	for {
		var job work
		var result response
		var elapsed time.Duration
		select {
		case <-ctx.Done():
			return
		case next, ok := <-jobs:
			if !ok {
				return
			}
			job = next
		case <-wake:
			job = waiting
			elapsed = time.Since(started)
			wake, cancelled, waiting = nil, nil, work{}
		case <-cancelled:
			job = waiting
			wake, cancelled, waiting = nil, nil, work{}
		}
		if desktop != nil && desktop.gap.protects(job.Method, job.Params) && job.ctx.Err() == nil && !desktop.uncertain.Load() {
			if wake != nil {
				result = failure(*job.ID, "TARGET_UNAVAILABLE", "Another request is waiting for desktop input")
			} else {
				if elapsed == 0 {
					started = time.Now()
				}
				delay, err := desktop.waitDelay(job, elapsed)
				if err != nil {
					result = desktopResponse(*job.ID, nil, err)
				} else if delay > 0 {
					waiting, wake, cancelled = job, time.After(delay), job.ctx.Done()
					continue
				}
			}
		}
		if result.Error == nil {
			result = config.execute(job)
		}
		select {
		case results <- result:
		case <-ctx.Done():
			return
		}
	}
}
