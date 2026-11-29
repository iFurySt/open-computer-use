package main

// The effect wait: after an action is sent and before its read-back snapshot, it ends on the first change event the
// app posted since the token read before the send, once its window shows no busy sign; a busy window is looked at
// again on the app's next event, or settleLook after its last look. Nothing by effectCap: "cap". No quiet window: an
// action that changes nothing pays the whole cap, as silence proves nothing.

import (
	"sync"
	"time"
)

const (
	// effectCap is the most an action waits for its effect, from the send.
	effectCap = 500 * time.Millisecond
	// settleLook is how long a busy window waits for a change before it is looked at again: a busy sign can clear with
	// no event the watch hears.
	settleLook = 50 * time.Millisecond
	// busyNodes and busyDepth bound the busy scan, breadth first, so the toolbar and the page's top levels come first.
	busyNodes = 400
	busyDepth = 25
)

// settled is how one effect wait ended: "signal", "cap" or "unwatched", after waitedMs.
type settled struct {
	waitedMs int64
	ended    string
	signal   string
}

// effectWait is one wait. The clock, the wake and the busy look are passed in, so a test drives it with a fake clock. wake blocks until the app's token passes seen or timeout passes, and answers the token then and the
// newest event's name.
type effectWait struct {
	now  func() time.Time
	wake func(seen int, timeout time.Duration) (int, string)
	busy func() bool
}

// run waits from since, the app's token before the send.
func (w effectWait) run(since int) settled {
	start := w.now()
	seen, busy, last := since, false, ""
	ended := func(how string) settled {
		return settled{waitedMs: w.now().Sub(start).Round(time.Millisecond).Milliseconds(), ended: how, signal: last}
	}
	for {
		remaining := effectCap - w.now().Sub(start)
		if remaining <= 0 {
			return ended("cap")
		}
		if busy {
			remaining = min(settleLook, remaining)
		}
		token, name := w.wake(seen, remaining)
		if token <= seen && !busy {
			continue
		}
		if token > seen {
			seen, last = token, name
		}
		if busy = w.busy(); !busy {
			return ended("signal")
		}
	}
}

// effectAfter is the wait after a successful action in app, from since; an app the bus doesn't watch has nothing to
// end it, so "unwatched" at once.
func effectAfter(app appInfo, since int, watched bool) settled {
	if !watched {
		return settled{ended: "unwatched"}
	}
	return effectWait{
		now:  time.Now,
		wake: func(seen int, timeout time.Duration) (int, string) { return changes.await(app.pid, seen, timeout) },
		busy: func() bool {
			window, err := mainWindowOf(app)
			return err == nil && busy(window)
		},
	}.run(since)
}

// busy looks for a busy sign in the window: a BUSY state on the window or on a node within busyNodes and busyDepth (a
// page still loading). Each level is read in parallel: read one node at a time, the scan was most of a settle's cost.
func busy(window *accessible) bool {
	level := []*accessible{window}
	for depth, visited := 0, 0; len(level) > 0 && visited < busyNodes; depth++ {
		level = level[:min(len(level), busyNodes-visited)]
		visited += len(level)
		found := false
		kids := make([][]*accessible, len(level))
		var mu sync.Mutex
		var wg sync.WaitGroup
		slots := make(chan struct{}, readsInFlight)
		for i, node := range level {
			wg.Add(1)
			slots <- struct{}{}
			go func(i int, node *accessible) {
				defer func() { <-slots; wg.Done() }()
				states := node.States()
				if states.has(3) { // busy
					mu.Lock()
					found = true
					mu.Unlock()
					return
				}
				if depth < busyDepth && (depth == 0 || states.has(stateShowing) || states.has(stateVisible)) {
					kids[i] = node.Children()
				}
			}(i, node)
		}
		wg.Wait()
		if found {
			return true
		}
		level = level[:0:0]
		for _, k := range kids {
			level = append(level, k...)
		}
	}
	return false
}
