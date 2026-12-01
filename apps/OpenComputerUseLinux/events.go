package main

// UI change notifications: AT-SPI events counted per app, so an act's effect wait (settle.go)
// ends on the app's own signal.

import (
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// The events that mean the screen changed, as macOS counts AX notifications:
// layout (children), titles, focus, windows, busy state and menus. Text edits
// alone are not counted there either.
var watchedEvents = []string{
	"object:children-changed",
	"object:property-change:accessible-name",
	"object:state-changed:focused",
	"object:state-changed:busy",
	"object:state-changed:showing",
	"object:state-changed:expanded",
	// A window's close sends nothing else: its objects go defunct.
	"object:state-changed:defunct",
	// Linux toolkits post no layout notification for an edit or a scroll: text
	// changes and value changes (a scroll bar moving) are what show them.
	"object:text-changed",
	"object:property-change:accessible-value",
	"object:visible-data-changed",
	"window:create",
	"window:destroy",
	"window:activate",
	"focus:",
}

type changeHub struct {
	mu     sync.Mutex
	conn   *dbus.Conn // the connection subscribed on: a new one (the bus came back) subscribes again
	ok     bool
	tokens map[int]int       // pid -> notifications seen
	last   map[int]time.Time // pid -> last notification
	names  map[int]string    // pid -> the last notification's name (eventName)
	pids   map[string]int    // bus name -> pid
	wake   chan struct{}     // closed and replaced on every counted event: a waiter wakes on it (await)
}

var changes = &changeHub{tokens: map[int]int{}, last: map[int]time.Time{}, names: map[int]string{}, pids: map[string]int{}, wake: make(chan struct{})}

// start subscribes on the current accessibility-bus connection, and again once that connection was replaced; false
// when there is no bus. sharedATSPI calls it as it connects, so the registry knows a listener is there before the
// first read.
func (h *changeHub) start() bool {
	client, err := atspiForRequest()
	if err != nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == client.conn {
		return h.ok
	}
	h.conn, h.ok = client.conn, h.subscribe(client)
	return h.ok
}

func (h *changeHub) subscribe(client *atspiClient) bool {
	conn := client.conn
	for _, iface := range []string{"org.a11y.atspi.Event.Object", "org.a11y.atspi.Event.Window", "org.a11y.atspi.Event.Focus"} {
		if err := conn.AddMatchSignal(dbus.WithMatchInterface(iface)); err != nil {
			return false
		}
	}
	registry := conn.Object(atspiRegistry, "/org/a11y/atspi/registry")
	for _, event := range watchedEvents {
		// The event and its properties, as libatspi sends them: at-spi2-core 2.44 (Ubuntu 22.04)
		// answers the newer form with an app name after them and registers nothing, so no app sent the hub an event.
		ctx, cancel := contextWithTimeout(atspiCallTimeout)
		if registry.CallWithContext(ctx, "org.a11y.atspi.Registry.RegisterEvent", 0, event, []string{}).Err != nil {
			// Older registries take the event name alone.
			_ = registry.CallWithContext(ctx, "org.a11y.atspi.Registry.RegisterEvent", 0, event).Err
		}
		cancel()
	}
	signals := make(chan *dbus.Signal, 512)
	conn.Signal(signals)
	go h.count(client, signals)
	return true
}

func (h *changeHub) count(client *atspiClient, signals chan *dbus.Signal) {
	for signal := range signals {
		if signal == nil || !strings.HasPrefix(signal.Name, "org.a11y.atspi.Event.") {
			continue
		}
		if !h.counts(signal) {
			continue
		}
		pid := h.pidOf(client, signal.Sender)
		if pid == 0 {
			continue
		}
		h.mu.Lock()
		h.tokens[pid]++
		h.last[pid] = time.Now()
		h.names[pid] = eventName(signal)
		close(h.wake)
		h.wake = make(chan struct{})
		h.mu.Unlock()
	}
	// The stream ended with its connection: what happened since is unknown, so every token moves and every waiter
	// wakes to read again, rather than a lost stream reading as nothing changed.
	h.mu.Lock()
	for pid := range h.tokens {
		h.tokens[pid]++
		h.last[pid] = time.Now()
	}
	close(h.wake)
	h.wake = make(chan struct{})
	h.mu.Unlock()
}

// counts filters a signal to the kinds watched (a state change carries its
// state name as the first body string).
func (h *changeHub) counts(signal *dbus.Signal) bool {
	member := signal.Name[strings.LastIndex(signal.Name, ".")+1:]
	detail := ""
	if len(signal.Body) > 0 {
		detail, _ = signal.Body[0].(string)
	}
	switch member {
	case "ChildrenChanged", "Create", "Destroy", "Activate", "Focus", "TextChanged", "VisibleDataChanged":
		return true
	case "PropertyChange":
		return detail == "accessible-name" || detail == "accessible-value"
	case "StateChanged":
		switch detail {
		case "focused", "busy", "showing", "expanded", "defunct":
			return true
		}
	}
	return false
}

// eventName is a counted event as an effect wait's signal names it: its member, with the state or property it is about
// ("StateChanged:busy", "PropertyChange:accessible-name", "ChildrenChanged:add").
func eventName(signal *dbus.Signal) string {
	member := signal.Name[strings.LastIndex(signal.Name, ".")+1:]
	if len(signal.Body) > 0 {
		if detail, _ := signal.Body[0].(string); detail != "" {
			return member + ":" + detail
		}
	}
	return member
}

func (h *changeHub) pidOf(client *atspiClient, sender string) int {
	h.mu.Lock()
	pid, ok := h.pids[sender]
	h.mu.Unlock()
	if ok {
		return pid
	}
	pid = client.node(sender, atspiRootPath).PID()
	h.mu.Lock()
	h.pids[sender] = pid
	h.mu.Unlock()
	return pid
}

// await blocks until pid's token passes since or timeout passes, woken by the event itself (ChangeObserver.await on
// macOS): the token then, and the newest event's name. The token and the channel are taken together, so an event
// between the check and the wait still wakes it.
func (h *changeHub) await(pid, since int, timeout time.Duration) (int, string) {
	deadline := time.Now().Add(timeout)
	for {
		h.mu.Lock()
		token, name, wake := h.tokens[pid], h.names[pid], h.wake
		h.mu.Unlock()
		left := time.Until(deadline)
		if token > since || left <= 0 {
			return token, name
		}
		timer := time.NewTimer(left)
		select {
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (h *changeHub) token(pid int) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tokens[pid]
}

func (h *changeHub) lastEvent(pid int) time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last[pid]
}
