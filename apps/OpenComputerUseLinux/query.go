package main

// Targeted accessibility lookup (parity with macOS `query`): finds controls in
// an app's current window using bounded AX traversal without a
// full snapshot or screenshot, reusing readWindow/walkAX/translateRole.

import (
	"encoding/json"
	"strconv"
	"strings"
)

const (
	defaultQueryLimit    = 20
	maxQueryLimit        = 100
	defaultQueryMaxNodes = 500
	maxQueryMaxNodes     = 5000
	maxQueryFieldLen     = 1000
)

type queryMatch struct {
	Index       string `json:"index"`
	Role        string `json:"role"`
	Subrole     string `json:"subrole,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Value       string `json:"value,omitempty"`
	Frame       *frame `json:"frame,omitempty"`
	Actions     []string `json:"actions,omitempty"`
}

func runQuery(client *atspiClient, request linuxRequest) (string, *appSnapshot, error) {
	text := strings.TrimSpace(request.QueryText)
	role := strings.TrimSpace(request.QueryRole)
	if text == "" && role == "" {
		return "", nil, refusal(codeInvalidArgs, "query requires text and/or role")
	}
	if len([]rune(text)) > maxQueryFieldLen || len([]rune(role)) > maxQueryFieldLen {
		return "", nil, refusal(codeInvalidArgs, "query text and role must be at most 1000 characters")
	}
	limit := request.QueryLimit
	if limit <= 0 {
		limit = defaultQueryLimit
	}
	if limit > maxQueryLimit {
		limit = maxQueryLimit
	}
	maxNodes := request.MaxTreeNodes
	if maxNodes <= 0 {
		maxNodes = defaultQueryMaxNodes
	}
	if maxNodes > maxQueryMaxNodes {
		maxNodes = maxQueryMaxNodes
	}

	app, err := resolveApp(client, request.App)
	if err != nil {
		return "", nil, err
	}
	window, err := mainWindowOf(app)
	if err != nil {
		return "", nil, err
	}
	bounds := windowScreenFrame(window, app.pid)
	windowID := windows.idFor(window, app.pid)

	root, _ := readWindow(window, bounds, axReadOptions{
		maxDepth:  defaultMaxTreeDepth,
		maxNodes:  maxNodes,
		maxReads:  maxNodes * 2,
		textLimit: defaultTextLimit,
	})

	normRole := normalizeQueryRole(role)
	needle := strings.ToLower(text)

	matches := []queryMatch{}
	elements := []elementRecord{}
	visited := 0
	truncated := false
	stopReason := "complete"

	walkAX(root, func(n *axNode, _ int) bool {
		visited++
		if visited > maxNodes {
			truncated = true
			stopReason = "max_nodes"
			return false
		}
		if !queryNodeMatches(n, needle, request.QueryExact, normRole) {
			return true
		}
		if len(matches) >= limit {
			truncated = true
			stopReason = "limit"
			return false
		}
		idx := len(elements) + 1
		rec := elementRecord{
			Index:       idx,
			Name:        n.title,
			ControlType: n.atspiRole,
			Value:       n.value,
			Frame:       n.frame,
			Actions:     shownActions(n),
			ref:         n.elem.ref(),
			window:      window.ref(),
		}
		elements = append(elements, rec)
		matches = append(matches, queryMatch{
			Index:       strconv.Itoa(idx),
			Role:        n.role,
			Subrole:     n.subrole,
			Title:       n.title,
			Description: n.description,
			Value:       n.value,
			Frame:       n.frame,
			Actions:     rec.Actions,
		})
		return true
	})

	payload := map[string]any{
		"matches":       matches,
		"truncated":     truncated,
		"stop_reason":   stopReason,
		"visited_nodes": visited,
		"window_id":     windowID,
		"max_nodes":     maxNodes,
		"limit":         limit,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", nil, err
	}

	lite := &appSnapshot{
		ScreenshotOmitted: true,
		App:               appDescriptor{Name: app.name, BundleIdentifier: app.name, PID: app.pid},
		WindowTitle:       window.Name(),
		WindowBounds:      bounds,
		Elements:          elements,
	}
	return string(encoded), lite, nil
}

func normalizeQueryRole(role string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	r = strings.TrimPrefix(r, "ax")
	return strings.ReplaceAll(strings.ReplaceAll(r, "_", ""), " ", "")
}

func queryNodeMatches(n *axNode, needle string, exact bool, normRole string) bool {
	if n == nil || n.elem == nil {
		return false
	}
	if normRole != "" {
		if normalizeQueryRole(n.role) != normRole && normalizeQueryRole(n.atspiRole) != normRole {
			return false
		}
	}
	if needle == "" {
		return true
	}
	fields := []string{n.title, n.description, n.value}
	for _, f := range fields {
		v := strings.ToLower(strings.TrimSpace(f))
		if v == "" {
			continue
		}
		if exact {
			if v == needle {
				return true
			}
		} else if strings.Contains(v, needle) {
			return true
		}
	}
	return false
}
