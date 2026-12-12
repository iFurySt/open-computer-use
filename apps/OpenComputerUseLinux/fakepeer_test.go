package main

// A fake AT-SPI app on a private D-Bus daemon: objects a test describes, answering late, never, or with the error a
// test names, so a failure a real toolkit shows only by chance (a stopped app, a destroyed object, a dead bus) is
// shown every time. Needs dbus-daemon (testenv/Dockerfile has it); tests skip without it.

import (
	"bufio"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type fakeBus struct {
	address string
	cmd     *exec.Cmd
}

// startFakeBus starts a private bus daemon listening on socket (a path; "" picks one).
func startFakeBus(t *testing.T, socket string) *fakeBus {
	t.Helper()
	// The runtime speaks D-Bus the Linux way (EXTERNAL auth over a unix socket); a macOS dbus-daemon does not.
	if _, err := exec.LookPath("dbus-daemon"); err != nil || runtime.GOOS != "linux" {
		t.Skip("needs Linux and dbus-daemon: run testenv/run-tests.sh unit")
	}
	if socket == "" {
		socket = filepath.Join(t.TempDir(), "bus")
	}
	config := filepath.Join(t.TempDir(), "bus.conf")
	// The reply limit is the accessibility bus's (at-spi2 accessibility.conf): dbus-daemon's own default (128 pending)
	// fails some of a tree walk's parallel reads, which then read as empty.
	conf := `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd"><busconfig><type>session</type>
 <listen>unix:path=` + socket + `</listen><auth>EXTERNAL</auth>
 <policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/></policy>
 <limit name="max_replies_per_connection">50000</limit>
 </busconfig>`
	if err := os.WriteFile(config, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("dbus-daemon", "--config-file="+config, "--nofork", "--print-address=1")
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	bus := &fakeBus{address: strings.TrimSpace(line), cmd: cmd}
	t.Cleanup(bus.stop)
	return bus
}

func (b *fakeBus) stop() {
	if b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
		_, _ = b.cmd.Process.Wait()
	}
}

func (b *fakeBus) conn(t *testing.T) *dbus.Conn {
	t.Helper()
	conn, err := dbus.Dial(b.address)
	if err == nil {
		err = conn.Auth(nil)
	}
	if err == nil {
		err = conn.Hello()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// client is an atspiClient on the fake bus, as connectATSPI builds it.
func (b *fakeBus) client(t *testing.T) *atspiClient {
	return &atspiClient{conn: b.conn(t), pids: map[string]int{}, screenOK: map[string]bool{},
		serial: map[string]*sync.Mutex{}, toolkits: map[string]string{}, silent: map[string]time.Time{}, names: map[string]string{},
		read: map[atspiRef]bool{}, clean: map[atspiRef]int{}}
}

// fakeNode is one object of the fake app.
type fakeNode struct {
	app        *fakeApp
	path       dbus.ObjectPath
	role       uint32
	name       string
	states     [2]uint32
	interfaces []string
	children   []dbus.ObjectPath
	parent     dbus.ObjectPath
	index      int32
	text       string
	noFrame    bool // GetExtents answers an empty frame (a hidden widget)
	offMark    bool // GetExtents answers GTK3's off-screen mark: INT32_MIN with a real size
	// insert decides an InsertText: whether the bridge answers true and whether the text changes.
	insert func(n *fakeNode, offset int32, text string, length int32) bool
}

// fakeApp serves fakeNodes under one bus name and records every method it was asked for.
type fakeApp struct {
	conn    *dbus.Conn
	name    string
	toolkit string
	version string
	mu      sync.Mutex
	nodes   map[dbus.ObjectPath]*fakeNode
	calls   []string
	delay   map[string]time.Duration // "Interface.Method" -> how long before it answers
	errors  map[string]string        // "Interface.Method" -> the D-Bus error it answers with
}

func newFakeApp(t *testing.T, bus *fakeBus, toolkit string) *fakeApp {
	conn := bus.conn(t)
	return &fakeApp{conn: conn, name: conn.Names()[0], toolkit: toolkit, version: "3.24",
		nodes: map[dbus.ObjectPath]*fakeNode{}, delay: map[string]time.Duration{}, errors: map[string]string{}}
}

func (f *fakeApp) called(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		if call == method {
			return true
		}
	}
	return false
}

// answer records a call and makes it late or failed as the test asked.
func (f *fakeApp) answer(method string) *dbus.Error {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	delay, failure := f.delay[method], f.errors[method]
	f.mu.Unlock()
	time.Sleep(delay)
	if failure != "" {
		return dbus.NewError(failure, nil)
	}
	return nil
}

func (f *fakeApp) ref(path dbus.ObjectPath) atspiRef { return atspiRef{Dest: f.name, Path: path} }

// add serves a node; its interfaces are what GetInterfaces lists.
func (f *fakeApp) add(t *testing.T, n *fakeNode) *fakeNode {
	t.Helper()
	n.app = f
	f.nodes[n.path] = n
	tables := map[string]map[string]any{
		"org.freedesktop.DBus.Properties": {"Get": n.get},
		atspiPrefix + "Accessible": {
			"GetRole":       func() (uint32, *dbus.Error) { return n.role, f.answer("Accessible.GetRole") },
			"GetRoleName":   func() (string, *dbus.Error) { return "", f.answer("Accessible.GetRoleName") },
			"GetState":      func() ([]uint32, *dbus.Error) { return n.states[:], f.answer("Accessible.GetState") },
			"GetInterfaces": func() ([]string, *dbus.Error) { return n.interfaces, f.answer("Accessible.GetInterfaces") },
			"GetAttributes": func() (map[string]string, *dbus.Error) {
				return map[string]string{}, f.answer("Accessible.GetAttributes")
			},
			"GetIndexInParent": func() (int32, *dbus.Error) { return n.index, f.answer("Accessible.GetIndexInParent") },
			"GetRelationSet": func() ([]struct {
				Type    uint32
				Targets []atspiRef
			}, *dbus.Error) {
				return nil, f.answer("Accessible.GetRelationSet")
			},
			"GetChildren": func() ([]atspiRef, *dbus.Error) {
				refs := make([]atspiRef, len(n.children))
				for i, child := range n.children {
					refs[i] = f.ref(child)
				}
				return refs, f.answer("Accessible.GetChildren")
			},
			"GetChildAtIndex": func(i int32) (atspiRef, *dbus.Error) {
				if i < 0 || int(i) >= len(n.children) {
					return atspiRef{Dest: f.name, Path: atspiNullPath}, f.answer("Accessible.GetChildAtIndex")
				}
				return f.ref(n.children[i]), f.answer("Accessible.GetChildAtIndex")
			},
		},
		atspiPrefix + "Text": {
			"GetText": func(start, end int32) (string, *dbus.Error) {
				runes := []rune(n.text)
				if end < 0 || int(end) > len(runes) {
					end = int32(len(runes))
				}
				if start > end {
					start = end
				}
				return string(runes[start:end]), f.answer("Text.GetText")
			},
			"GetNSelections": func() (int32, *dbus.Error) { return 0, f.answer("Text.GetNSelections") },
			"SetCaretOffset": func(int32) (bool, *dbus.Error) { return true, f.answer("Text.SetCaretOffset") },
		},
		atspiPrefix + "EditableText": {
			"InsertText": func(offset int32, text string, length int32) (bool, *dbus.Error) {
				if err := f.answer("EditableText.InsertText"); err != nil {
					return false, err
				}
				return n.insert(n, offset, text, length), nil
			},
			"SetTextContents": func(text string) (bool, *dbus.Error) {
				if err := f.answer("EditableText.SetTextContents"); err != nil {
					return false, err
				}
				n.text = text
				return true, nil
			},
		},
		atspiPrefix + "Component": {
			"GrabFocus": func() (bool, *dbus.Error) { return false, f.answer("Component.GrabFocus") },
			"GetExtents": func(uint32) (struct{ X, Y, W, H int32 }, *dbus.Error) {
				if n.noFrame {
					return struct{ X, Y, W, H int32 }{0, 0, 0, 0}, f.answer("Component.GetExtents")
				}
				if n.offMark {
					return struct{ X, Y, W, H int32 }{math.MinInt32, math.MinInt32, 420, 22}, f.answer("Component.GetExtents")
				}
				return struct{ X, Y, W, H int32 }{0, 0, 100, 20}, f.answer("Component.GetExtents")
			},
		},
	}
	for iface, methods := range tables {
		if err := f.conn.ExportMethodTable(methods, n.path, iface); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

func (n *fakeNode) get(iface, name string) (dbus.Variant, *dbus.Error) {
	short := strings.TrimPrefix(iface, atspiPrefix)
	if err := n.app.answer("Properties.Get " + short + "." + name); err != nil {
		return dbus.MakeVariant(""), err
	}
	switch short + "." + name {
	case "Accessible.Name":
		return dbus.MakeVariant(n.name), nil
	case "Accessible.Description", "Accessible.AccessibleId", "Accessible.HelpText":
		return dbus.MakeVariant(""), nil
	case "Accessible.ChildCount":
		return dbus.MakeVariant(int32(len(n.children))), nil
	case "Accessible.Parent":
		if n.parent == "" {
			return dbus.MakeVariant(atspiRef{Path: atspiNullPath}), nil
		}
		return dbus.MakeVariant(n.app.ref(n.parent)), nil
	case "Application.ToolkitName":
		return dbus.MakeVariant(n.app.toolkit), nil
	case "Application.Version":
		return dbus.MakeVariant(n.app.version), nil
	case "Text.CharacterCount":
		return dbus.MakeVariant(int32(len([]rune(n.text)))), nil
	case "Text.CaretOffset":
		return dbus.MakeVariant(int32(len([]rune(n.text)))), nil
	}
	return dbus.MakeVariant(""), dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", nil)
}

// states builds a state set from bits.
func states(bits ...int) [2]uint32 {
	var set [2]uint32
	for _, bit := range bits {
		set[bit/32] |= 1 << (uint(bit) % 32)
	}
	return set
}

// fakeField is a fake app whose root holds one editable text field, the shape type_text writes to.
func fakeField(t *testing.T, bus *fakeBus, toolkit string) (*fakeApp, *fakeNode) {
	app := newFakeApp(t, bus, toolkit)
	app.add(t, &fakeNode{path: atspiRootPath, role: 75, name: "fake", children: []dbus.ObjectPath{"/f/window"}})
	app.add(t, &fakeNode{path: "/f/window", role: 23, name: "Fake window", parent: atspiRootPath,
		children: []dbus.ObjectPath{"/f/field"}, interfaces: []string{atspiPrefix + "Accessible", atspiPrefix + "Component"},
		states: states(stateActive, stateShowing, stateVisible)})
	field := app.add(t, &fakeNode{path: "/f/field", role: 79, name: "Field", parent: "/f/window",
		interfaces: []string{atspiPrefix + "Accessible", atspiPrefix + "Text", atspiPrefix + "EditableText", atspiPrefix + "Component"},
		states:     states(stateEditable, stateFocusable, stateFocused, stateShowing, stateVisible, stateSensitive, stateSingleLine),
		insert: func(n *fakeNode, offset int32, text string, length int32) bool {
			runes := []rune(n.text)
			n.text = string(runes[:offset]) + text + string(runes[offset:])
			return true
		}})
	return app, field
}
