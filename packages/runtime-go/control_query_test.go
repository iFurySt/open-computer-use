package sdkruntime

import (
	"context"
	"strings"
	"testing"
)

type queryFixture struct {
	windowFixture
	reads     int
	truncated bool
	delivery  string
}

func (f *queryFixture) Observe(ctx context.Context, t Target, o ObserveOptions) (Observation, error) {
	state, err := f.windowFixture.Observe(ctx, t, o)
	if err != nil {
		return state, err
	}
	f.reads++
	button := state.Tree.Elements[0]
	button.ParentID = "group"
	second := button
	second.ID, second.ParentID = "other", "root"
	state.Tree.Elements = []Element{{ID: "root", Role: "window"}, {ID: "group", Role: "group", ParentID: "root"}, button, second}
	if f.truncated {
		state.Tree.Truncated = []string{"depth"}
	}
	return state, nil
}

func (f *queryFixture) ActWithDelivery(ctx context.Context, t Target, o Observation, e *Element, a Action) (string, error) {
	return f.delivery, f.Click(ctx, t, o, *e)
}

func TestControlQueryKeepsOneFrameAndRefusesAmbiguousOrExpiredActions(t *testing.T) {
	f := &queryFixture{}
	d := NewDesktop(f)
	first := observed(t, d)
	q := map[string]any{"appSessionId": first.AppSessionID, "windowId": "first", "selector": map[string]string{"action": "click"}, "limit": 1}
	run := func() map[string]any {
		t.Helper()
		v, err := desktopCall(t, d, "queryControls", q)
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)
	}
	page := run()
	if page["matchCount"] != 2 || len(page["matches"].([]Element)) != 1 {
		t.Fatal(page)
	}
	action := map[string]any{"appSessionId": first.AppSessionID, "snapshotId": page["snapshotId"], "elementId": page["matches"].([]Element)[0].ID, "type": "click"}
	_, err := desktopCall(t, d, "perform", action)
	expectCode(t, err, "STALE_SNAPSHOT")
	q["cursor"] = page["nextCursor"]
	q["limit"] = 2
	_, err = desktopCall(t, d, "queryControls", q)
	expectCode(t, err, "STALE_SNAPSHOT")
	q["limit"] = 1
	next := run()
	if next["nextCursor"] != nil || next["matches"].([]Element)[0].ID == action["elementId"] || f.reads != 2 {
		t.Fatal(next, f.reads)
	}
	_, err = desktopCall(t, d, "queryControls", q)
	expectCode(t, err, "STALE_SNAPSHOT")
	delete(q, "cursor")
	q["cursor"] = run()["nextCursor"]
	f.firstClosed = true
	_, err = desktopCall(t, d, "queryControls", q)
	expectCode(t, err, "TARGET_UNAVAILABLE")
	if f.count != 0 {
		t.Fatal("dispatched ambiguous input")
	}
}

func TestControlQueryRelationsDeliveryAndBounds(t *testing.T) {
	f := &queryFixture{delivery: "accessibility"}
	d := NewDesktop(f)
	first := observed(t, d)
	q := map[string]any{"appSessionId": first.AppSessionID, "windowId": "first"}
	for _, selector := range []any{map[string]any{}, map[string]any{"name": nil}, map[string]any{"hasAncestor": map[string]any{"role": nil}}, map[string]string{"action": "unknown"}} {
		q["selector"] = selector
		_, err := desktopCall(t, d, "queryControls", q)
		expectCode(t, err, "INVALID_ARGUMENT")
	}
	q["selector"] = map[string]any{"role": "group", "hasDescendant": map[string]string{"action": "click"}, "hasAncestor": map[string]string{"role": "window"}}
	v, err := desktopCall(t, d, "queryControls", q)
	if err != nil || v.(map[string]any)["matchCount"] != 1 {
		t.Fatal(v, err)
	}
	q["selector"] = map[string]any{"name": "Increment", "hasAncestor": map[string]string{"role": "group"}}
	for _, incomplete := range []bool{true, false} {
		f.truncated = incomplete
		v, err = desktopCall(t, d, "queryControls", q)
		if err != nil {
			t.Fatal(err)
		}
		page := v.(map[string]any)
		action := map[string]any{"appSessionId": first.AppSessionID, "snapshotId": page["snapshotId"], "elementId": page["matches"].([]Element)[0].ID, "type": "click"}
		receipt, err := desktopCall(t, d, "actWithDelivery", action)
		if incomplete {
			expectCode(t, err, "STALE_SNAPSHOT")
			continue
		}
		if err != nil || receipt.(map[string]any)["delivery"] != "accessibility" || f.count != 1 {
			t.Fatal(receipt, err)
		}
		_, err = desktopCall(t, d, "actWithDelivery", action)
		expectCode(t, err, "STALE_SNAPSHOT")
	}
	for reason, e := range map[string]Element{"bytes": {ID: "1", Name: strings.Repeat("x", pageBytes)}, "hierarchy": {ID: "2", ParentID: "missing"}} {
		p := matchControls(Tree{Status: "available", Elements: []Element{e}}, controlQuery{Selector: &controlSelector{}})
		if p.uniqueID != "" || len(p.incomplete) != 1 || p.incomplete[0] != reason {
			t.Fatal(reason, p.incomplete)
		}
	}
}

func TestCompactSlotsExpireAndUnconfirmedDeliveryStopsReplay(t *testing.T) {
	f := &queryFixture{}
	d := NewDesktop(f)
	initial := observed(t, d)
	read := func() Snapshot {
		v, err := desktopCall(t, d, "getAXState", map[string]any{"appSessionId": initial.AppSessionID, "windowId": "first", "includeScreenshot": false})
		if err != nil {
			t.Fatal(err)
		}
		return v.(Snapshot)
	}
	a, b := read(), read()
	if a.ID == b.ID || a.Tree.Elements[2].ID != b.Tree.Elements[2].ID {
		t.Fatal("snapshot and slot identities are not independent")
	}
	action := clickParams(a)
	action["elementId"] = a.Tree.Elements[2].ID
	_, err := desktopCall(t, d, "performWithDelivery", action)
	expectCode(t, err, "STALE_SNAPSHOT")
	action["snapshotId"] = b.ID
	_, err = desktopCall(t, d, "performWithDelivery", action)
	expectCode(t, err, "PROTOCOL_ERROR")
	_, err = desktopCall(t, d, "performWithDelivery", action)
	expectCode(t, err, "CLOSED")
	if f.count != 1 {
		t.Fatal(f.count)
	}
}
