package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

var originalID = schemeID{1}
var tempID = schemeID{2}
var otherID = schemeID{3}
var denied = errors.New("injected plan failure")

type fakePlans struct {
	current          schemeID
	original         [2]uint32
	temp             [2]uint32
	label            string
	copies, removals int
	fail             string
	journal          string
	t                *testing.T
}

func fakeSession(t *testing.T) (lidSession, *fakePlans) {
	f := &fakePlans{current: originalID, original: [2]uint32{1, 2}, journal: filepath.Join(t.TempDir(), "session.json"), t: t}
	return lidSession{f, f.journal}, f
}
func (f *fakePlans) active() (schemeID, error) { return f.current, nil }
func (f *fakePlans) actions(id schemeID) ([2]uint32, error) {
	if f.fail == "read" {
		return [2]uint32{}, denied
	}
	if id == tempID {
		return f.temp, nil
	}
	return f.original, nil
}
func (f *fakePlans) duplicate(id schemeID) (schemeID, error) {
	if id != originalID {
		f.t.Fatalf("duplicated unexpected plan %x", id)
	}
	if f.fail == "copy" {
		return schemeID{}, denied
	}
	f.copies++
	f.temp = f.original
	return tempID, nil
}
func (f *fakePlans) name(id schemeID) (string, error) {
	if id != tempID || f.removals == f.copies {
		return "", os.ErrNotExist
	}
	return f.label, nil
}
func (f *fakePlans) rename(id schemeID, name string) error {
	if id != tempID {
		f.t.Fatal("renaming original")
	}
	if f.fail == "rename" {
		return denied
	}
	if f.fail != "ignored name" {
		f.label = name
	}
	return nil
}
func (f *fakePlans) disableLid(id schemeID) error {
	if id != tempID {
		f.t.Fatal("modifying original")
	}
	if f.fail == "write" {
		return denied
	}
	if f.fail == "switch during setup" {
		f.current = otherID
	}
	if f.fail != "policy" {
		f.temp = [2]uint32{}
	}
	return nil
}
func (f *fakePlans) activate(id schemeID) error {
	if _, err := os.Stat(f.journal); err != nil {
		f.t.Fatal("activation before recovery record")
	}
	if (id == tempID && f.fail == "activate") || (id == originalID && f.fail == "restore") {
		return denied
	}
	f.current = id
	if id == tempID && f.fail == "late switch" {
		f.current = otherID
	}
	return nil
}
func (f *fakePlans) remove(id schemeID) error {
	if id != tempID || f.current == tempID {
		f.t.Fatal("removing active or unrelated plan")
	}
	if f.fail == "remove" {
		return denied
	}
	f.removals++
	return nil
}

func TestLidPlanSharedAndRestored(t *testing.T) {
	s, f := fakeSession(t)
	if err := s.begin(false); err != nil {
		t.Fatal(err)
	}
	if err := s.begin(true); err != nil {
		t.Fatal(err)
	}
	if f.copies != 1 || f.current != tempID || f.temp != ([2]uint32{}) {
		t.Fatal("did not share one active copy")
	}
	if err := s.restore(); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(); err != nil {
		t.Fatal(err)
	}
	if f.current != originalID || f.removals != 1 {
		t.Fatal("original not restored")
	}
}

func TestLidExistingPolicyNeedsNoCopy(t *testing.T) {
	s, f := fakeSession(t)
	f.original = [2]uint32{}
	for _, join := range []bool{false, true} {
		if err := s.begin(join); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.restore(); err != nil || f.copies != 0 {
		t.Fatal("modified compatible plan")
	}
}

func TestLidSetupRollback(t *testing.T) {
	for _, stage := range []string{"read", "copy", "rename", "ignored name", "write", "activate", "policy", "switch during setup", "late switch"} {
		t.Run(stage, func(t *testing.T) {
			s, f := fakeSession(t)
			f.fail = stage
			if err := s.begin(false); err == nil {
				t.Fatal("accepted failed setup")
			}
			want := originalID
			if stage == "switch during setup" || stage == "late switch" {
				want = otherID
			}
			if f.current != want || f.removals != f.copies {
				t.Fatalf("rollback failed: %+v", f)
			}
			if r, err := s.load(); err != nil || r != nil {
				t.Fatal("journal leaked")
			}
		})
	}
}

func TestLidRecoveryRespectsManualSwitch(t *testing.T) {
	s, f := fakeSession(t)
	if err := s.begin(false); err != nil {
		t.Fatal(err)
	}
	f.current = otherID
	if err := s.begin(true); err == nil {
		t.Fatal("joined after manual switch")
	}
	if err := s.restore(); err != nil {
		t.Fatal(err)
	}
	if f.current != otherID || f.removals != 1 {
		t.Fatal("manual switch overwritten")
	}
}

func TestLidRecoveryRetriesInterruptedCleanup(t *testing.T) {
	for _, stage := range []string{"restore", "remove"} {
		s, f := fakeSession(t)
		if err := s.begin(false); err != nil {
			t.Fatal(err)
		}
		f.fail = stage
		if err := s.restore(); !errors.Is(err, denied) {
			t.Fatal(err)
		}
		if r, err := s.load(); err != nil || r == nil {
			t.Fatal("lost recovery journal")
		}
		f.fail = ""
		restarted := lidSession{f, s.journal}
		if err := restarted.restore(); err != nil {
			t.Fatal(err)
		}
		if f.current != originalID || f.removals != 1 {
			t.Fatal("recovery incomplete")
		}
	}
}

func TestLidRecoveryRefusesUnknownPlan(t *testing.T) {
	s, f := fakeSession(t)
	if err := s.begin(false); err != nil {
		t.Fatal(err)
	}
	f.label = "User owned"
	if err := s.restore(); err == nil {
		t.Fatal("unrecognized copy accepted")
	}
	if err := os.WriteFile(s.journal, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(); err == nil {
		t.Fatal("bad journal accepted")
	}
	if f.current != tempID || f.removals != 0 {
		t.Fatal("unverified plan changed")
	}
}
