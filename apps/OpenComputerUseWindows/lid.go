package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Opaque native GUID bytes. Never accept a scheme ID on the command line.
type schemeID [16]byte

type lidPlans interface {
	active() (schemeID, error)
	actions(schemeID) ([2]uint32, error)
	duplicate(schemeID) (schemeID, error)
	name(schemeID) (string, error)
	rename(schemeID, string) error
	disableLid(schemeID) error
	activate(schemeID) error
	remove(schemeID) error
}

type lidRecord struct {
	Original  schemeID
	Temporary schemeID
}

func (r lidRecord) marker() string {
	return fmt.Sprintf("Open Computer Use (temporary %x-%x)", r.Original, r.Temporary)
}

type lidSession struct {
	plans   lidPlans
	journal string
}

// Publish the complete recovery record before changing the active scheme.
func (s lidSession) save(r lidRecord) error {
	f, err := os.CreateTemp(filepath.Dir(s.journal), "lid-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.journal)
}

func (s lidSession) load() (*lidRecord, error) {
	data, err := os.ReadFile(s.journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r lidRecord
	if json.Unmarshal(data, &r) != nil || r.Original == (schemeID{}) || r.Temporary == (schemeID{}) || r.Original == r.Temporary {
		return nil, fmt.Errorf("invalid OCU power recovery record %s", s.journal)
	}
	return &r, nil
}

func (s lidSession) checkActive(id schemeID) error {
	current, err := s.plans.active()
	if err != nil {
		return err
	}
	if current != id {
		return errors.New("active power plan changed; leaving the user's selection in place")
	}
	return nil
}

func (s lidSession) verify(id schemeID) error {
	if err := s.checkActive(id); err != nil {
		return err
	}
	actions, err := s.plans.actions(id)
	if err != nil {
		return err
	}
	if actions != ([2]uint32{}) {
		return fmt.Errorf("Windows did not accept both lid actions (AC %d, DC %d)", actions[0], actions[1])
	}
	return nil
}

// Called under the transition lock. Never silently take back control if the
// user selected a different plan during an existing session.
func (s lidSession) begin(join bool) (err error) {
	if join {
		r, err := s.load()
		if err != nil {
			return err
		}
		if r != nil {
			return s.verify(r.Temporary)
		}
		current, err := s.plans.active()
		if err != nil {
			return err
		}
		return s.verify(current)
	}
	if err := s.restore(); err != nil {
		return err
	}
	original, err := s.plans.active()
	if err != nil {
		return err
	}
	actions, err := s.plans.actions(original)
	if err != nil {
		return err
	}
	if actions == ([2]uint32{}) {
		return nil
	}
	temp, err := s.plans.duplicate(original)
	if err != nil {
		return err
	}
	if temp == original || temp == (schemeID{}) {
		return errors.New("invalid duplicate power plan ID")
	}
	r := lidRecord{Original: original, Temporary: temp}
	if err = s.plans.rename(temp, r.marker()); err != nil {
		return errors.Join(err, s.plans.remove(temp))
	}
	// Do not activate a copy we cannot identify during crash recovery.
	name, err := s.plans.name(temp)
	if err != nil || name != r.marker() {
		return errors.Join(errors.New("could not verify temporary plan name"), err, s.plans.remove(temp))
	}
	if err = s.save(r); err != nil {
		return errors.Join(err, s.plans.remove(temp))
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.restore())
		}
	}()
	if err = s.plans.disableLid(temp); err != nil {
		return err
	}
	if err = s.checkActive(original); err != nil {
		return err
	}
	if err = s.plans.activate(temp); err != nil {
		return err
	}
	return s.verify(temp)
}

// Restore only our own active copy. Keep the journal for a later retry if the
// original cannot be restored or Windows refuses to remove the copy.
func (s lidSession) restore() error {
	r, err := s.load()
	if err != nil || r == nil {
		return err
	}
	current, err := s.plans.active()
	if err != nil {
		return err
	}
	name, err := s.plans.name(r.Temporary)
	if errors.Is(err, os.ErrNotExist) && current != r.Temporary {
		return os.Remove(s.journal)
	}
	if err != nil {
		return err
	}
	if name != r.marker() {
		return fmt.Errorf("refusing to modify an unrecognized power plan; check %s", s.journal)
	}
	if current == r.Temporary {
		if err := s.checkActive(r.Temporary); err != nil {
			return err
		}
		if err := s.plans.activate(r.Original); err != nil {
			return fmt.Errorf("restore original plan: %w", err)
		}
	}
	current, err = s.plans.active()
	if err != nil {
		return err
	}
	if current == r.Temporary {
		return errors.New("temporary plan still active; retaining recovery record")
	}
	if err := s.plans.remove(r.Temporary); err != nil {
		return err
	}
	return os.Remove(s.journal)
}
