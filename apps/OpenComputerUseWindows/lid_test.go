package main

import (
	"errors"
	"testing"
)

func TestVerifyLidActions(t *testing.T) {
	for _, tc := range []struct {
		ac, dc uint32
		ok     bool
	}{{0, 0, true}, {0, 1, false}, {2, 0, false}, {3, 3, false}} {
		err := verifyLidActions(func(source string) (uint32, error) {
			if source == "AC" {
				return tc.ac, nil
			}
			return tc.dc, nil
		})
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	denied := errors.New("access denied")
	if !errors.Is(verifyLidActions(func(string) (uint32, error) { return 0, denied }), denied) {
		t.Fatal("missing read error")
	}
}
