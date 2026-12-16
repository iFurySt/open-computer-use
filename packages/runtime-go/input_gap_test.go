package sdkruntime

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type ageFixture struct {
	desktopFixture
	age atomic.Int64
}

func (f *ageFixture) CheckInputSource(context.Context) error { return nil }

func (f *ageFixture) InputAge(context.Context) (time.Duration, error) {
	return time.Duration(f.age.Load()), nil
}

func protected(t *testing.T, wait int) (*ageFixture, *Desktop, Snapshot) {
	t.Helper()
	f := &ageFixture{}
	d := NewDesktop(f)
	if _, err := desktopCall(t, d, "configureTask", map[string]any{"inputGap": map[string]int{"quietMs": 100, "maxWaitMs": wait}}); err != nil {
		t.Fatal(err)
	}
	return f, d, observed(t, d)
}

func TestInputGapFailClosedAndPreserveUnsentAction(t *testing.T) {
	f, d, s := protected(t, 0)
	_, err := desktopCall(t, d, "configureTask", map[string]any{})
	expectCode(t, err, "INVALID_ARGUMENT")
	for age, code := range map[int64]string{0: "USER_ACTIVE", -1: "INPUT_ACTIVITY_UNKNOWN"} {
		f.age.Store(age)
		_, err = desktopCall(t, d, "act", clickParams(s))
		expectCode(t, err, code)
	}
	f.age.Store(int64(time.Second))
	_, err = desktopCall(t, d, "act", clickParams(s))
	if err != nil || f.count != 1 {
		t.Fatal(err, f.count)
	}
}

func TestParkedInputAllowsReadsAndCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "stop", "quiet", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			wait := 5000
			if mode == "timeout" {
				wait = 60
			}
			f, d, s := protected(t, wait)
			h := start(t, d)
			h.initialize(t)
			h.send(t, "waiting", "perform", clickParams(s))
			h.send(t, "read", "getPermissionStatus", map[string]any{})
			if r := h.receive(t); r.ID != "read" || r.Error != nil {
				t.Fatal(r)
			}
			h.send(t, "conflict", "act", clickParams(s))
			if r := h.receive(t); r.ID != "conflict" || r.Error.Data["code"] != "TARGET_UNAVAILABLE" {
				t.Fatal(r)
			}
			expected := "USER_ACTIVE"
			switch mode {
			case "cancel":
				h.send(t, "", "$/cancelRequest", map[string]string{"id": "waiting"})
				expected = "CANCELLED"
			case "stop":
				h.send(t, "stop", "stopAppSession", map[string]string{"appSessionId": s.AppSessionID})
				expected = "APP_SESSION_STOPPED"
			case "quiet":
				f.age.Store(int64(time.Second))
				expected = ""
			}
			r := h.receive(t)
			if mode == "stop" {
				other := h.receive(t)
				if r.ID == "stop" {
					r, other = other, r
				}
				if other.ID != "stop" || other.Error != nil {
					t.Fatal(other)
				}
			}
			if r.ID != "waiting" || expected == "" && r.Error != nil || expected != "" && (r.Error == nil || r.Error.Data["code"] != expected) {
				t.Fatal(r.ID, r.Error)
			}
			h.send(t, "close", "shutdown", map[string]string{"sessionId": "test-session"})
			if h.receive(t).Error != nil {
				t.Fatal("shutdown failed")
			}
			finish(t, h, false)
			if expected != "" && f.count != 0 || expected == "" && f.count != 1 {
				t.Fatal(f.count)
			}
		})
	}
}
