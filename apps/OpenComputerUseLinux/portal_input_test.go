package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// B19: keysyms mutter accepts and then drops are refused before anything is sent. The backend here has no
// connection, so any attempt to send would panic.
func TestPortalRefusesKeysMutterDrops(t *testing.T) {
	p := &portalBackend{}
	for _, text := range []string{"café", "€5", "日本"} {
		err := p.TypeText(text)
		var typed *toolError
		if !errors.As(err, &typed) || typed.code != codeNotSupported || typed.delivery != deliveryNotDelivered {
			t.Errorf("TypeText(%q) = %v, want a refusal before sending", text, err)
		}
	}
	if err := p.PressKey(parsedKey{Keysym: 0xe9}); err == nil {
		t.Error("PressKey(é) was not refused")
	}
	for _, keysym := range []uint32{'a', 'Z', '~', ' ', 0xff0d, 0xffe1, 0xffbe, 0x1008ff13} {
		if !portalReachable(keysym) {
			t.Errorf("keysym 0x%x should be sent", keysym)
		}
	}
}

// T11: response 2 is told apart by how long the request waited (the portal's own 25 s give-up against a refusal).
func TestPortalResponseCodes(t *testing.T) {
	if err := portalResponse("Screenshot", 0, time.Second); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		code   uint32
		waited time.Duration
	}{
		"declined":             {1, time.Second},
		"stopped waiting":      {2, 25 * time.Second},
		"one dialog at a time": {2, 50 * time.Millisecond},
	}
	for want, c := range cases {
		err := portalResponse("Screenshot", c.code, c.waited)
		var typed *toolError
		if !errors.As(err, &typed) || typed.code != codePermDenied || !strings.Contains(err.Error(), want) {
			t.Errorf("code %d after %v = %v, want PERM_DENIED naming %q", c.code, c.waited, err, want)
		}
	}
}
