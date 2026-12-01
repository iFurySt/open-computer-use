package main

import (
	"errors"
	"math"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// T10, T32: a stopped process is told by the kernel, and pid + start time names one process.
func TestProcStatTellsStoppedAndIdentity(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer cmd.Process.Kill()
	state, start, ok := procStat(cmd.Process.Pid)
	if !ok {
		t.Skip("no /proc here")
	}
	if state == 'T' || start == 0 || !sameProcess(cmd.Process.Pid, start) || sameProcess(cmd.Process.Pid, start+1) {
		t.Fatalf("running sleep: state %c start %d", state, start)
	}
	_ = cmd.Process.Signal(syscall.SIGSTOP)
	time.Sleep(50 * time.Millisecond)
	if state, _, _ := procStat(cmd.Process.Pid); state != 'T' {
		t.Fatalf("stopped sleep reads %c", state)
	}
	client := &atspiClient{names: map[string]string{}}
	if name, why := client.probeApp(&accessible{c: client, Dest: ":1.1", Path: atspiRootPath}, cmd.Process.Pid); why != "stopped" || name != "sleep" {
		t.Fatalf("probe of a stopped app = %q, %q", name, why)
	}
	if err := requireAnswering(appInfo{name: "sleep", pid: cmd.Process.Pid, unresponsive: "stopped"}); kindOf(err)["code"] != codeAppUnresponsive || kindOf(err)["delivery"] != deliveryNotDelivered {
		t.Fatalf("requireAnswering = %v", err)
	}
}

// B22, T8: a text field's "activate" is no click; clickAncestor and check are.
func TestClickVerbs(t *testing.T) {
	if i := preferredActionIndex([]atspiAction{{Name: "activate"}}, "entry"); i != -1 {
		t.Fatalf("entry activate = %d", i)
	}
	if i := preferredActionIndex([]atspiAction{{Name: "activate"}, {Name: "click"}}, "text"); i != 1 {
		t.Fatalf("text click = %d", i)
	}
	if i := preferredActionIndex([]atspiAction{{Name: "activate"}}, "push button"); i != 0 {
		t.Fatalf("button activate = %d", i)
	}
	if i := preferredActionIndex([]atspiAction{{Name: "showContextMenu"}, {Name: "clickAncestor"}}, "section"); i != 1 {
		t.Fatalf("clickAncestor = %d", i)
	}
}

// A wrapper's press goes to the one child that fills it (Roundcube's menu item li and its a); a row's subject link,
// a tenth of the row, does not take the row's press.
func TestFills(t *testing.T) {
	item, inner := &frame{X: 963, Y: 222, Width: 180, Height: 36}, &frame{X: 963, Y: 222, Width: 180, Height: 35}
	if !fills(inner, item) {
		t.Fatal("the menu item's own link does not fill it")
	}
	row, link := &frame{X: 298, Y: 179, Width: 315, Height: 54}, &frame{X: 326, Y: 210, Width: 105, Height: 17}
	if fills(link, row) || fills(nil, row) || fills(inner, &frame{}) {
		t.Fatal("a small, missing or empty frame fills")
	}
}

// B27: the defunct state, the one event a window close sends, counts as a change.
func TestDefunctCounts(t *testing.T) {
	signal := &dbus.Signal{Name: "org.a11y.atspi.Event.Object.StateChanged", Body: []any{"defunct", int32(1)}}
	if !changes.counts(signal) {
		t.Fatal("defunct does not count")
	}
}

// B4: a set value is a finite decimal number.
func TestFiniteNumber(t *testing.T) {
	for _, bad := range []string{"NaN", "Inf", "-Inf", "0x10", "1e999", "", "1,5"} {
		if _, err := finiteNumber(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if v, err := finiteNumber(" 7.5 "); err != nil || v != 7.5 {
		t.Fatalf("7.5 = %v %v", v, err)
	}
	if v, _ := finiteNumber("-1e3"); v != -1000 || math.IsNaN(v) {
		t.Fatal("-1e3")
	}
}

// T40: Qt's class-name tail identifies nothing.
func TestDeveloperID(t *testing.T) {
	for id, want := range map[string]string{"MainWindow.centralwidget.QPushButton": "", "QLineEdit": "",
		"MainWindow.plain": "MainWindow.plain", "save-button": "save-button", "Q": "Q", "": ""} {
		if got := developerID(id); got != want {
			t.Errorf("developerID(%q) = %q, want %q", id, got, want)
		}
	}
}

// T45: caret offsets are counted in the toolkit's unit, UTF-16 for Qt.
func TestTextUnitsFollowTheToolkit(t *testing.T) {
	client := &atspiClient{serial: map[string]*sync.Mutex{":qt": nil, ":gtk": nil}, toolkits: map[string]string{":qt": "Qt", ":gtk": "GTK"}}
	if n := client.node(":qt", "/a").textUnits("a🙂"); n != 3 {
		t.Fatalf("Qt units = %d, want 3", n)
	}
	if n := client.node(":gtk", "/a").textUnits("a🙂"); n != 2 {
		t.Fatalf("GTK units = %d, want 2", n)
	}
}

// kindOf is the code and the delivery an error carries; one that doesn't say is ACTION_FAILED, delivery unknown.
func kindOf(err error) map[string]string {
	code, delivery := codeActionFailed, deliveryUnknown
	var typed *toolError
	if errors.As(err, &typed) {
		code, delivery = typed.code, typed.delivery
	}
	return map[string]string{"code": code, "delivery": delivery}
}
