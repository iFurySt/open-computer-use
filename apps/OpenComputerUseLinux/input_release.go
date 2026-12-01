package main

// What this process holds pressed on each input backend, so neither an error nor a signal leaves a key or a button
// down: X keeps XTest input pressed after its client is gone, and a portal session keeps what
// it was told. SIGTERM, SIGINT and SIGHUP let go of everything, then end the process as the signal would have.

import (
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"
)

// heldButton offsets X pointer buttons from keycodes in an X backend's heldInput.
const heldButton = 256

// releaseBudget bounds the round trip that confirms the releases on a signal.
const releaseBudget = time.Second

type heldInput struct {
	mu      sync.Mutex
	down    map[int]bool
	touched map[int]bool // pressed during the current call
}

func (h *heldInput) set(code int, down bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !down {
		delete(h.down, code)
		return
	}
	if h.down == nil || h.touched == nil {
		h.down, h.touched = map[int]bool{}, map[int]bool{}
	}
	h.down[code], h.touched[code] = true, true
}

// pressed is what is down now.
func (h *heldInput) pressed() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return sortedCodes(h.down)
}

// endCall is what the call pressed, and starts the next call's list.
func (h *heldInput) endCall() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	codes := sortedCodes(h.touched)
	h.touched = map[int]bool{}
	return codes
}

func sortedCodes(set map[int]bool) []int {
	codes := make([]int, 0, len(set))
	for code := range set {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	return codes
}

var releaseOnce sync.Once

// releaseHeldOnSignal starts the signal watch, once, when an input backend first connects.
func releaseHeldOnSignal() {
	releaseOnce.Do(func() {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
		go func() {
			sig := <-signals
			releaseAllHeld()
			signal.Reset(sig)
			_ = syscall.Kill(os.Getpid(), sig.(syscall.Signal))
		}()
	})
}

// releaseAllHeld lets go of every key and button on every backend, without waiting for the call that holds the
// backend (it may be what the signal interrupts).
func releaseAllHeld() {
	if x11Shared.TryLock() {
		x := x11Shared.backend
		x11Shared.Unlock()
		if x != nil && !x.sock.closed.Load() {
			for _, code := range x.held.pressed() {
				x.release(code)
			}
			within(releaseBudget, func() { _ = x.sync() })
		}
	}
	if portalShared.TryLock() {
		p := portalShared.backend
		portalShared.Unlock()
		if p != nil {
			within(releaseBudget, p.releaseHeld)
		}
	}
}

// within runs step, giving up waiting for it after limit.
func within(limit time.Duration, step func()) {
	done := make(chan struct{})
	go func() {
		step()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}
