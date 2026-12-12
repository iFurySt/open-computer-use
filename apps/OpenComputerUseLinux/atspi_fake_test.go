package main

// What a failed or late AT-SPI answer proves, checked against the fake app (fakepeer_test.go).

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func delivery(err error) string { return kindOf(err)["delivery"] }

func TestOffscreenFieldRefusesInputBeforeFocusOrWrite(t *testing.T) {
	bus := startFakeBus(t, "")
	app, field := fakeField(t, bus, "GTK")
	field.offMark = true
	field.text = "original"
	client := bus.client(t)
	window, node := client.node(app.name, "/f/window"), client.node(app.name, "/f/field")
	target := actionTarget{window: window, element: node, bounds: &frame{Width: 500, Height: 400}}
	for _, tool := range []string{"click", "set_value", "type_text"} {
		request := linuxRequest{Tool: tool, Element: &elementRecord{ControlType: "entry"}, Text: "probe", Value: "probe"}
		if tool == "type_text" {
			target.element, request.Element = nil, nil
		}
		_, err := performResolved(target, request)
		if err == nil || delivery(err) != deliveryNotDelivered || !strings.Contains(err.Error(), "offscreen") {
			t.Fatalf("%s: expected offscreen refusal, got %v", tool, err)
		}
	}
	if field.text != "original" || app.called("EditableText.InsertText") || app.called("EditableText.SetTextContents") || app.called("Component.GrabFocus") {
		t.Fatal("the hidden field was focused or written to")
	}
	field.offMark, field.noFrame = false, true
	if offscreenField(node) {
		t.Fatal("missing geometry alone is not an offscreen mark")
	}
}

// B2: an insert the app leaves unanswered is uncertain, so the caller types nothing after it.
func TestUnansweredInsertIsUncertainNeverRetyped(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "GTK")
	app.delay["EditableText.InsertText"] = atspiCallTimeout + 500*time.Millisecond
	client := bus.client(t)
	way, err := insertAtCaret(client.node(app.name, "/f/field"), "abc")
	if way.took() || err == nil || delivery(err) != deliveryUncertain || kindOf(err)["delivery"] != deliveryUncertain {
		t.Fatalf("insertAtCaret = %v, %v (%v); want an uncertain, unsafe-to-retry error", way, err, kindOf(err))
	}
	// The app's queue lands later, once: the text is in once and nothing else was written.
	time.Sleep(700 * time.Millisecond)
	if got := app.nodes["/f/field"].text; got != "abc" {
		t.Fatalf("field = %q, want the one late insert", got)
	}
}

// B5: an insert the app accepted that does not read back is final, not followed by keys.
func TestAcceptedInsertThatDoesNotReadBackIsFinal(t *testing.T) {
	bus := startFakeBus(t, "")
	app, field := fakeField(t, bus, "GTK")
	field.insert = func(*fakeNode, int32, string, int32) bool { return true }
	way, err := insertAtCaret(bus.client(t).node(app.name, "/f/field"), "abc")
	if way.took() || err == nil || delivery(err) != deliveryUncertain {
		t.Fatalf("insertAtCaret = %v, %v; want an uncertain error", way, err)
	}
}

// Finding 3 (Roundcube's search box read back ""): Firefox answers SetTextContents and InsertText on a page's field
// true and changes nothing, so a Gecko field is asked neither and is left to keys; another toolkit's field takes them.
func TestGeckoFieldIsLeftToKeys(t *testing.T) {
	bus := startFakeBus(t, "")
	for _, toolkit := range []string{"Gecko", "GTK"} {
		app, _ := fakeField(t, bus, toolkit)
		element := bus.client(t).node(app.name, "/f/field")
		// Where it is taken and reads back, the write says so: delivered_verified through editable_text.
		want := delivered{}
		if toolkit != "Gecko" {
			want = verifiedVia("editable_text")
		}
		way, err := writeText(element, element.Interfaces(), "abc")
		asked := app.called("EditableText.SetTextContents")
		if err != nil || way != want || asked != way.took() {
			t.Errorf("%s: writeText = %v, %v; asked SetTextContents %v", toolkit, way, err, asked)
		}
		way, err = insertAtCaret(element, "d")
		asked = app.called("EditableText.InsertText")
		if err != nil || way != want || asked != way.took() {
			t.Errorf("%s: insertAtCaret = %v, %v; asked InsertText %v", toolkit, way, err, asked)
		}
	}
}

// A field whose text can't be read leaves the toolkit's own answer standing (the write went out; nothing read it
// back), where a field that reads, and reads otherwise, is uncertain (TestAcceptedInsertThatDoesNotReadBackIsFinal):
// a read that failed said "" and the write was refused as taken and not shown.
func TestUnreadableFieldLeavesTheWriteStanding(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "GTK")
	app.errors["Text.GetText"] = "org.freedesktop.DBus.Error.Failed"
	element := bus.client(t).node(app.name, "/f/field")
	if way, err := insertAtCaret(element, "abc"); way != unverifiedVia("editable_text") || err != nil {
		t.Errorf("insertAtCaret into a field that can't be read = %v, %v; want the insert's own yes, unverified", way, err)
	}
	if way, err := writeText(element, element.Interfaces(), "xyz"); way != unverifiedVia("editable_text") || err != nil {
		t.Errorf("writeText into a field that can't be read = %v, %v; want the write's own yes, unverified", way, err)
	}
	if text, ok := readText(element, element.Interfaces(), "text"); ok {
		t.Errorf("a failed read read %q", text)
	}
	delete(app.errors, "Text.GetText")
	if text, ok := readText(element, element.Interfaces(), "text"); !ok || text != "xyz" {
		t.Errorf("readText = %q, %v", text, ok)
	}
	if text, ok := readText(element, element.Interfaces(), passwordRole); ok {
		t.Errorf("a password field was read: %q", text)
	}
}

// A window with a size that comes back as itself alone is a tree that did not come back, not an empty window: the
// read marks it to be read again (Firefox was read root-only while its page showed).
func TestWindowAloneIsATreeThatDidNotComeBack(t *testing.T) {
	bus := startFakeBus(t, "")
	alone := newFakeApp(t, bus, "GTK")
	alone.add(t, &fakeNode{path: atspiRootPath, role: 75, name: "fake", children: []dbus.ObjectPath{"/f/window"}})
	alone.add(t, &fakeNode{path: "/f/window", role: 23, name: "Fake window", parent: atspiRootPath,
		interfaces: []string{atspiPrefix + "Accessible", atspiPrefix + "Component"}, states: states(stateActive, stateShowing, stateVisible)})
	full, _ := fakeField(t, bus, "GTK")
	client := bus.client(t)
	for _, tc := range []struct {
		app   *fakeApp
		alone bool
	}{{alone, true}, {full, false}} {
		window := client.node(tc.app.name, "/f/window")
		root, _ := readWindow(window, &frame{Width: 800, Height: 600}, axReadOptions{})
		if root.cut != tc.alone {
			t.Errorf("window alone %v: read cut %v", tc.alone, root.cut)
		}
	}
}

// A late answer from the registry silences it for nothing after: no probe brings the registry back, so silencing it
// emptied every later list of apps (the end-to-end suite: one late answer, then every test found no app).
func TestRegistryIsNeverSilenced(t *testing.T) {
	bus := startFakeBus(t, "")
	registry := newFakeApp(t, bus, "at-spi")
	if _, err := registry.conn.RequestName(atspiRegistry, 0); err != nil {
		t.Fatal(err)
	}
	registry.add(t, &fakeNode{path: atspiRootPath, role: 75, name: "main"})
	client := bus.client(t)
	registry.delay["Properties.Get Accessible.ChildCount"] = 300 * time.Millisecond
	_ = client.desktop().callWithin(50*time.Millisecond, "org.freedesktop.DBus.Properties.Get", atspiPrefix+"Accessible", "ChildCount").Err
	if client.isSilent(atspiRegistry) {
		t.Fatal("one late answer silenced the registry")
	}
	delete(registry.delay, "Properties.Get Accessible.ChildCount")
	if _, _, unanswered := client.desktop().childList(); unanswered {
		t.Fatal("the registry's list of apps went unasked after one late answer")
	}
}

// A registry that stalls (at-spi2-registryd waits on a stopped app's reply) leaves the apps listed all the same, read
// off the bus, within about the registry's short wait: every app lookup found none for 11 s before.
func TestStalledRegistryStillListsTheApps(t *testing.T) {
	bus := startFakeBus(t, "")
	registry := newFakeApp(t, bus, "at-spi")
	if _, err := registry.conn.RequestName(atspiRegistry, 0); err != nil {
		t.Fatal(err)
	}
	registry.add(t, &fakeNode{path: atspiRootPath, role: 75, name: "main"})
	registry.delay["Accessible.GetChildren"] = 2 * time.Second
	first, _ := fakeField(t, bus, "GTK")
	second, _ := fakeField(t, bus, "Qt")
	bus.conn(t) // a connection that is no app
	client := bus.client(t)
	start := time.Now()
	apps := listApps(client)
	took := time.Since(start)
	listed := map[string]bool{}
	for _, app := range apps {
		listed[app.node.Dest] = true
	}
	if len(apps) != 2 || !listed[first.name] || !listed[second.name] || took > registryWait+time.Second {
		t.Fatalf("with the registry stalled, listApps = %d apps %v in %v", len(apps), listed, took)
	}
}

// A toolkit that declines the insert (false, or no such method) lets the text go in as keys.
func TestDeclinedInsertFallsBackToKeys(t *testing.T) {
	bus := startFakeBus(t, "")
	app, field := fakeField(t, bus, "GTK")
	field.insert = func(*fakeNode, int32, string, int32) bool { return false }
	way, err := insertAtCaret(bus.client(t).node(app.name, "/f/field"), "abc")
	if way.took() || err != nil {
		t.Fatalf("declined: %v, %v; want not done, no error", way, err)
	}
	app.errors["EditableText.InsertText"] = "org.freedesktop.DBus.Error.UnknownMethod"
	if way, err := insertAtCaret(bus.client(t).node(app.name, "/f/field"), "abc"); way.took() || err != nil {
		t.Fatalf("unsupported: %v, %v; want not done, no error", way, err)
	}
}

// B20: Qt's bridge cuts the inserted string by UTF-16 units, GTK's by UTF-8 bytes.
func TestInsertLengthIsTheToolkitsUnit(t *testing.T) {
	for _, tc := range []struct {
		toolkit string
		want    int32
	}{{"Qt", 5}, {"GTK", 12}} {
		bus := startFakeBus(t, "")
		app, field := fakeField(t, bus, tc.toolkit)
		var length int32
		field.insert = func(n *fakeNode, offset int32, text string, l int32) bool {
			length = l
			n.text = text
			return true
		}
		if _, err := insertAtCaret(bus.client(t).node(app.name, "/f/field"), "é✓中🙂"); err != nil {
			t.Fatal(err)
		}
		if length != tc.want {
			t.Fatalf("%s length = %d, want %d", tc.toolkit, length, tc.want)
		}
	}
}

// B24, T22: a child listing left unanswered is a truncated list, and the silent app gets nothing more until a probe.
func TestUnansweredChildListIsTruncatedAndSilencesTheApp(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "GTK")
	app.delay["Accessible.GetChildren"] = atspiCallTimeout + 200*time.Millisecond
	client := bus.client(t)
	children, _, truncated := client.node(app.name, "/f/window").childList()
	if len(children) != 0 || !truncated {
		t.Fatalf("childList = %d children, truncated %v; want none, truncated", len(children), truncated)
	}
	start := time.Now()
	if _, err := client.node(app.name, "/f/field").statesRead(); !unanswered(err) || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("a read after the silence: %v in %v; want not sent, at once", err, time.Since(start))
	}
	if _, why := client.probeApp(client.node(app.name, atspiRootPath), os.Getpid()); why != "" {
		t.Fatalf("probe of an answering app = %q", why)
	}
	if _, err := client.node(app.name, "/f/field").statesRead(); err != nil {
		t.Fatalf("after an answered probe: %v", err)
	}
}

// T10: two probe reads left unanswered mark an app as not answering, in about two probe waits.
func TestBlockedAppIsFoundByTwoShortProbes(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "GTK")
	app.delay["Properties.Get Accessible.Name"] = time.Second
	client := bus.client(t)
	start := time.Now()
	_, why := client.probeApp(client.node(app.name, atspiRootPath), os.Getpid())
	if why != "not answering" || time.Since(start) > 3*appProbeWait {
		t.Fatalf("probe = %q after %v; want not answering within %v", why, time.Since(start), 3*appProbeWait)
	}
}

// B7, T2: an object that still answers but that its parent no longer lists is gone.
func TestPresenceIsTheParentsListing(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "GTK")
	client := bus.client(t)
	field := client.node(app.name, "/f/field")
	if ok, err := field.present(); !ok || err != nil {
		t.Fatalf("listed field: %v, %v", ok, err)
	}
	app.nodes["/f/window"].children = nil
	if ok, err := field.present(); ok || err != nil {
		t.Fatalf("unlisted field: %v, %v; want gone", ok, err)
	}
	app.errors["Accessible.GetState"] = "org.freedesktop.DBus.Error.UnknownObject"
	if ok, err := field.present(); ok || err != nil {
		t.Fatalf("UnknownObject: %v, %v; want gone", ok, err)
	}
}

// T23: every D-Bus failure maps to one code and delivery at the one place that grades them.
func TestBusFailuresMapToTheContract(t *testing.T) {
	for _, tc := range []struct {
		err            error
		write          bool
		code, delivery string
	}{
		{dbus.NewError("org.freedesktop.DBus.Error.ServiceUnknown", nil), true, codeAppNotFound, deliveryNotDelivered},
		{dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", nil), true, codeStale, deliveryNotDelivered},
		{dbus.NewError("org.freedesktop.DBus.Error.UnknownMethod", nil), true, codeNotSupported, deliveryNotDelivered},
		{dbus.NewError("org.freedesktop.DBus.Error.NoReply", nil), true, codeActionFailed, deliveryUncertain},
		{dbus.NewError("org.freedesktop.DBus.Error.NoReply", nil), false, codeAppUnresponsive, deliveryNotDelivered},
		{dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", nil), true, codePermDenied, deliveryNotDelivered},
		{dbus.NewError("org.freedesktop.DBus.Error.Failed", nil), true, codeActionFailed, deliveryUncertain},
		{errNotSent, true, codeAppUnresponsive, deliveryNotDelivered},
		{dbus.ErrClosed, true, codeStateUnavailable, deliveryNotDelivered},
	} {
		var err error
		if tc.write {
			err = writeError("x", tc.err)
		} else {
			err = readError("x", tc.err)
		}
		got := kindOf(err)
		if got["code"] != tc.code || got["delivery"] != tc.delivery {
			t.Errorf("%v (write %v) = %v; want %s/%s", tc.err, tc.write, got, tc.code, tc.delivery)
		}
	}
}

// T41: no read sends Properties.GetAll, and no node is asked about an interface it does not list.
func TestScanSendsNoGetAllAndOnlyListedInterfaces(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "Qt")
	client := bus.client(t)
	fetchDetails(client.node(app.name, atspiRootPath), 500, nil)
	fetchDetails(client.node(app.name, "/f/field"), 500, nil)
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, call := range app.calls {
		if strings.Contains(call, "GetAll") {
			t.Fatalf("sent %s", call)
		}
	}
	for _, call := range app.calls {
		// the root lists no interfaces: no Text or Component read may have gone to it before the field's
		if strings.HasPrefix(call, "Text.") || strings.HasPrefix(call, "Properties.Get Text.") || strings.HasPrefix(call, "Component.") {
			return
		}
	}
	t.Fatal("the field's Text and Component were never read")
}

// B16: a bus that accepts the connection and never answers is refused within the connect bound.
func TestSilentBusIsRefusedInTime(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "silent")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
		}
	}()
	t.Setenv("AT_SPI_BUS_ADDRESS", "unix:path="+socket)
	start := time.Now()
	if _, err := connectATSPI(); err == nil || time.Since(start) > connectTimeout+time.Second {
		t.Fatalf("connectATSPI = %v after %v; want an error within %v", err, time.Since(start), connectTimeout)
	}
}

// B15, T9, B23: a bus that went away is connected to again by the next request, and the listener is registered on
// the new connection at once.
func TestSharedClientReconnectsAndRegistersTheListener(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "a11y")
	first := startFakeBus(t, socket)
	t.Setenv("AT_SPI_BUS_ADDRESS", first.address)
	atspiShared.Lock()
	atspiShared.client = nil
	atspiShared.Unlock()
	before, err := sharedATSPI()
	if err != nil {
		t.Fatal(err)
	}
	if changes.conn != before.conn {
		t.Fatal("the listener was not registered when the client connected")
	}
	first.stop()
	os.Remove(socket)
	for deadline := time.Now().Add(2 * time.Second); before.conn.Connected() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	startFakeBus(t, socket)
	after, err := sharedATSPI()
	if err != nil || after == before || !after.conn.Connected() || changes.conn != after.conn {
		t.Fatalf("after the bus came back: %v, same client %v", err, after == before)
	}
}

// T39: a stream that ended moves every token, so a waiter reads again rather than taking silence for no change.
func TestLostStreamMovesTokens(t *testing.T) {
	hub := &changeHub{tokens: map[int]int{42: 3}, last: map[int]time.Time{}, pids: map[string]int{}, wake: make(chan struct{})}
	signals := make(chan *dbus.Signal)
	close(signals)
	hub.count(nil, signals)
	if hub.tokens[42] != 4 {
		t.Fatalf("token = %d, want it moved to 4", hub.tokens[42])
	}
}

// T34: a session without org.a11y.Bus says at-spi2-core is missing.
func TestMissingAccessibilityServiceIsNamed(t *testing.T) {
	bus := startFakeBus(t, "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", bus.address)
	_, err := sessionAccessibilityBus()
	if err == nil || kindOf(err)["code"] != codeNotSupported || !strings.Contains(err.Error(), "at-spi2-core is not installed") {
		t.Fatalf("sessionAccessibilityBus = %v (%v)", err, kindOf(err))
	}
}

// T27: a node that is not shown and has no frame is dropped by every tree read, so beyond its first round only its
// frame is read: not its children, text or actions.
func TestHiddenNodeReadsOnlyItsFrame(t *testing.T) {
	bus := startFakeBus(t, "")
	app, field := fakeField(t, bus, "GTK")
	field.states, field.noFrame = states(stateEditable), true
	field.children = []dbus.ObjectPath{"/f/window"}
	client := bus.client(t)
	shown := func(s stateSet) bool { return asIfShown(s, true).has(stateShowing) }
	if d := fetchDetails(client.node(app.name, "/f/field"), 500, shown); d.extents != nil || len(d.children) != 0 {
		t.Fatalf("hidden node details = %+v", d)
	}
	for _, method := range []string{"Accessible.GetChildren", "Text.GetText", "Properties.Get Action.NActions"} {
		if app.called(method) {
			t.Errorf("a hidden node was asked %s", method)
		}
	}
	field.states = states(stateEditable, stateShowing, stateVisible)
	if d := fetchDetails(client.node(app.name, "/f/field"), 500, shown); len(d.children) != 1 || d.value != "" && !app.called("Text.GetText") {
		t.Fatalf("shown node details = %+v", d)
	}
}

// T42: a node meant to be shown that the toolkit put at its off-screen mark (a GTK3 row scrolled out of its list) is
// kept and marked offscreen; one with neither VISIBLE nor SHOWING at the same mark is hidden and left out.
func TestOffscreenRowIsKeptAndHiddenWidgetIsNot(t *testing.T) {
	bus := startFakeBus(t, "")
	app, field := fakeField(t, bus, "GTK")
	field.offMark = true
	client := bus.client(t)
	shown := func(s stateSet) bool { return asIfShown(s, true).has(stateShowing) }
	field.states = states(stateVisible, stateSelectable)
	row := fetchDetails(client.node(app.name, "/f/field"), 500, shown)
	if !row.offscreen || !row.keptUnshown() {
		t.Fatalf("off-screen row = %+v", row)
	}
	field.states = states(stateEnabled)
	if hidden := fetchDetails(client.node(app.name, "/f/field"), 500, shown); hidden.keptUnshown() {
		t.Fatalf("hidden widget kept: %+v", hidden)
	}
}

// T21, T26: a showing modal node inside the element's window (a GTK4 in-window dialog) blocks an action on an element
// outside it, and not one inside it.
func TestInWindowModalBlocksElementsOutsideIt(t *testing.T) {
	bus := startFakeBus(t, "")
	app, _ := fakeField(t, bus, "GTK")
	app.nodes["/f/window"].children = []dbus.ObjectPath{"/f/field", "/f/dialog"}
	app.add(t, &fakeNode{path: "/f/dialog", role: 16, name: "Discard?", parent: "/f/window", index: 1,
		children: []dbus.ObjectPath{"/f/inside"}, states: states(stateModal, stateShowing, stateVisible)})
	app.add(t, &fakeNode{path: "/f/inside", role: 43, name: "Discard", parent: "/f/dialog",
		states: states(stateShowing, stateVisible, stateSensitive)})
	client := bus.client(t)
	window := client.node(app.name, "/f/window")
	if dialog := modalInside(window, client.node(app.name, "/f/field")); dialog == nil || dialog.Path != "/f/dialog" {
		t.Fatalf("the field outside the dialog: blocked by %v", dialog)
	}
	if dialog := modalInside(window, client.node(app.name, "/f/inside")); dialog != nil {
		t.Fatalf("the button inside the dialog was blocked by %v", dialog.Path)
	}
}
