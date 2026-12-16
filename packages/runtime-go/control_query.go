package sdkruntime

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
)

type controlMatch struct {
	Role   *string `json:"role"`
	Name   *string `json:"name"`
	Value  *string `json:"value"`
	Action *string `json:"action"`
}

func (m controlMatch) valid() bool {
	return m.Action == nil || slices.Contains([]string{"click", "performSecondaryAction", "scroll", "drag", "typeText", "pressKey", "setValue", "selectText"}, *m.Action)
}

func (m controlMatch) matches(e Element) bool {
	return (m.Role == nil || *m.Role == e.Role) && (m.Name == nil || *m.Name == e.Name) &&
		(m.Value == nil || e.Value != "" && *m.Value == e.Value) && (m.Action == nil || slices.Contains(e.Actions, *m.Action))
}

type controlSelector struct {
	controlMatch
	Ancestor   *controlMatch `json:"hasAncestor"`
	Descendant *controlMatch `json:"hasDescendant"`
}

func (s *controlSelector) UnmarshalJSON(data []byte) error {
	type plain controlSelector
	var raw map[string]json.RawMessage
	if decodeObject(data, &raw) != nil || len(raw) == 0 || decodeObject(data, (*plain)(s)) != nil || !s.valid() {
		return Error("INVALID_ARGUMENT", "Invalid control selector")
	}
	for key, match := range map[string]*controlMatch{"hasAncestor": s.Ancestor, "hasDescendant": s.Descendant} {
		if match != nil && (decodeObject(raw[key], match) != nil || *match == (controlMatch{}) || !match.valid()) {
			return Error("INVALID_ARGUMENT", "Invalid control relation")
		}
	}
	return nil
}

type controlCursor struct {
	SnapshotID string `json:"snapshotId"`
	Token      string `json:"token"`
}

type controlQuery struct {
	AppSessionID string           `json:"appSessionId"`
	WindowID     string           `json:"windowId"`
	MaxTreeNodes int              `json:"maxTreeNodes"`
	MaxTreeDepth int              `json:"maxTreeDepth"`
	TextLimit    any              `json:"textLimit"`
	Selector     *controlSelector `json:"selector"`
	Limit        int              `json:"limit"`
	Cursor       *controlCursor   `json:"cursor"`
}

type controlPages struct {
	query            controlQuery
	rows             []Element
	sizes            []int
	incomplete       []string
	count, inspected int
	uniqueID, token  string
}

const pageBytes = 64 * 1024

// Native trees are in preorder. Propagate ancestor and descendant matches in two linear passes.
func matchControls(tree Tree, query controlQuery) *controlPages {
	p := &controlPages{query: query, inspected: len(tree.Elements), rows: []Element{}, incomplete: append([]string{}, tree.Truncated...)}
	mark := func(reason string) {
		if !slices.Contains(p.incomplete, reason) {
			p.incomplete = append(p.incomplete, reason)
		}
	}
	if tree.Status != "available" {
		mark("unavailable")
		return p
	}
	nodes := tree.Elements
	index := make(map[string]int, len(nodes))
	ancestor, descendant := make([]bool, len(nodes)), make([]bool, len(nodes))
	filter := query.Selector
	for i, e := range nodes {
		if _, ok := index[e.ID]; ok || e.ID == "" {
			mark("hierarchy")
			return p
		}
		if e.ParentID != "" {
			parent, ok := index[e.ParentID]
			if !ok {
				mark("hierarchy")
				return p
			}
			if filter.Ancestor != nil {
				ancestor[i] = ancestor[parent] || filter.Ancestor.matches(nodes[parent])
			}
		}
		index[e.ID] = i
	}
	if filter.Descendant != nil {
		for i := len(nodes) - 1; i >= 0; i-- {
			e := nodes[i]
			if e.ParentID != "" && (descendant[i] || filter.Descendant.matches(e)) {
				descendant[index[e.ParentID]] = true
			}
		}
	}
	total := 0
	for i, e := range nodes {
		if !filter.matches(e) || filter.Ancestor != nil && !ancestor[i] || filter.Descendant != nil && !descendant[i] {
			continue
		}
		p.count++
		data, err := json.Marshal(e)
		size := len(data) + 1
		if err != nil || size >= pageBytes || total+size > 1<<20 {
			mark("bytes")
			continue
		}
		total += size
		p.rows = append(p.rows, e)
		p.sizes = append(p.sizes, size)
	}
	if p.count == 1 && len(p.incomplete) == 0 {
		p.uniqueID = p.rows[0].ID
	}
	return p
}

func (p *controlPages) next(snapshot desktopSnapshot) map[string]any {
	n, size := 0, 1
	for n < len(p.rows) && n < p.query.Limit && size+p.sizes[n] <= pageBytes {
		size += p.sizes[n]
		n++
	}
	result := map[string]any{"appSessionId": snapshot.AppSessionID, "snapshotId": snapshot.ID, "windowId": snapshot.Window.ID,
		"inspected": p.inspected, "matches": p.rows[:n], "matchCount": p.count, "incomplete": p.incomplete}
	if id := snapshot.Window.CoordinationID; id != "" {
		result["coordinationId"] = id
	}
	p.rows, p.sizes, p.token = p.rows[n:], p.sizes[n:], ""
	if len(p.rows) > 0 {
		p.token = NewID()
		result["nextCursor"] = controlCursor{snapshot.ID, p.token}
	}
	return result
}

func (d *Desktop) queryControls(ctx context.Context, params json.RawMessage) (any, error) {
	driver, ok := d.driver.(WindowDriver)
	if !ok {
		return nil, Error("UNSUPPORTED_CAPABILITY", "Window queries are unavailable")
	}
	q := controlQuery{MaxTreeNodes: 1200, MaxTreeDepth: 64, Limit: 20}
	if decodeObject(params, &q) != nil || q.AppSessionID == "" || q.WindowID == "" || q.Selector == nil || q.Limit < 1 || q.Limit > 100 ||
		q.MaxTreeNodes < 1 || q.MaxTreeNodes > 5000 || q.MaxTreeDepth < 1 || q.MaxTreeDepth > 256 || !validTextLimit(q.TextLimit) ||
		q.Cursor != nil && (q.Cursor.SnapshotID == "" || q.Cursor.Token == "") {
		return nil, Error("INVALID_ARGUMENT", "Invalid control query")
	}
	session, ctx, finish, err := d.beginAppRequest(ctx, q.AppSessionID)
	if err != nil {
		return nil, err
	}
	defer finish()
	if cursor := q.Cursor; cursor != nil {
		q.Cursor = nil
		s := session.snapshots[cursor.SnapshotID]
		if s.pages == nil || s.pages.token != cursor.Token || !reflect.DeepEqual(s.pages.query, q) {
			return nil, Error("STALE_SNAPSHOT", "Cursor expired or query changed")
		}
		windows, err := driver.ListWindows(ctx, session.target, session.ID)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, Error("CANCELLED", "Query cancelled")
		}
		found := 0
		for _, w := range windows {
			if w.ID == q.WindowID && w.CoordinationID == s.Window.CoordinationID {
				found++
			}
		}
		if found != 1 {
			clear(session.snapshots)
			return nil, Error("TARGET_UNAVAILABLE", "Query window is no longer available")
		}
		return s.pages.next(s), nil
	}
	screenshot := false
	snapshot, err := d.observe(ctx, session, ObserveOptions{AppSessionID: session.ID, WindowID: q.WindowID, Activation: "never", IncludeScreenshot: &screenshot,
		MaxTreeNodes: q.MaxTreeNodes, MaxTreeDepth: min(q.MaxTreeDepth, 128), TextLimit: q.TextLimit})
	if err != nil {
		return nil, err
	}
	s := session.snapshots[snapshot.ID]
	s.pages = matchControls(s.Tree, q)
	// Only a unique result needs a native action reference after filtering.
	s.Tree.Elements = nil
	if s.pages.uniqueID != "" {
		s.Tree.Elements = []Element{s.pages.rows[0]}
	} else {
		s.Native = nil
		for i := range s.pages.rows {
			s.pages.rows[i].Native = nil
		}
	}
	if ctx.Err() != nil {
		clear(session.snapshots)
		return nil, Error("CANCELLED", "Query cancelled")
	}
	session.snapshots[s.ID] = s
	return s.pages.next(s), nil
}
