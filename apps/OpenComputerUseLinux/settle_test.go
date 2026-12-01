package main

import (
	"strconv"
	"testing"
	"time"
)

// fakeWait is an effect wait on a fake clock: the app's events land at the given offsets from the start (in order), a
// wake ends at the first event inside it or at the cancel, as the live wait does, and the window is busy until
// busyUntil.
func fakeWait(busyUntil, cancelAt time.Duration, events ...time.Duration) effectWait {
	start, clock := time.Unix(1000, 0), time.Duration(0)
	token := func() int {
		n := 0
		for _, e := range events {
			if e <= clock {
				n++
			}
		}
		return n
	}
	return effectWait{
		now: func() time.Time { return start.Add(clock) },
		wake: func(seen int, timeout time.Duration) (int, string) {
			if token() <= seen {
				until := min(clock+timeout, max(cancelAt, clock))
				for _, e := range events {
					if e > clock && e < until {
						until = e
						break
					}
				}
				clock = until
			}
			if n := token(); n > 0 {
				return n, "Event" + strconv.Itoa(n)
			}
			return 0, ""
		},
		busy: func() bool { return clock < busyUntil },
	}
}

// The act contract's effect wait, as macOS's EffectWaitTests drive it: the first event with the window clear ends it,
// one that came during the send at once; a busy window is looked at again on its next event or every settleLook; with
// nothing, it runs to the cap.
func TestTheEffectWaitEndsOnTheAppsSignal(t *testing.T) {
	never := time.Hour
	for _, tc := range []struct {
		name          string
		busy, cancel  time.Duration
		events        []time.Duration
		ended, signal string
		waited        int64
	}{
		{"an event with the window clear", 0, never, []time.Duration{30 * time.Millisecond}, "signal", "Event1", 30},
		{"an event during the send", 0, never, []time.Duration{0}, "signal", "Event1", 0},
		{"busy until 120 ms", 120 * time.Millisecond, never, []time.Duration{20 * time.Millisecond}, "signal", "Event1", 120},
		{"nothing by the cap", 0, never, nil, "cap", "", 500},
		{"busy past the cap", never, never, []time.Duration{10 * time.Millisecond}, "cap", "Event1", 500},
	} {
		got := fakeWait(tc.busy, tc.cancel, tc.events...).run(0)
		if got.ended != tc.ended || got.signal != tc.signal || got.waitedMs != tc.waited {
			t.Errorf("%s: ended %q by %q after %d ms; want %q by %q after %d ms", tc.name, got.ended, got.signal, got.waitedMs, tc.ended, tc.signal, tc.waited)
		}
	}
	if got := effectAfter(appInfo{}, 0, false); got.ended != "unwatched" || got.waitedMs != 0 {
		t.Errorf("an app the bus doesn't watch: %+v; want unwatched at once", got)
	}
}
