package main

import "testing"

func TestParseKeySpec(t *testing.T) {
	cases := []struct {
		spec      string
		keysym    uint32
		modifiers []string
	}{
		{"Return", 0xff0d, nil},
		{"return", 0xff0d, nil},
		{"enter", 0xff0d, nil},
		{"BackSpace", 0xff08, nil},
		{"delete", 0xff08, nil},
		{"del", 0xffff, nil},
		{"Escape", 0xff1b, nil},
		{"ctrl+a", 'a', []string{"ctrl"}},
		{"Control_L+a", 'a', []string{"ctrl"}},
		{"cmd+shift+t", 't', []string{"ctrl", "shift"}},
		{"super+a", 'a', []string{"ctrl"}},
		{"win+a", 'a', []string{"super"}},
		{"shift+super+g", 'g', []string{"shift", "ctrl"}},
		{"shift+Tab", 0xff09, []string{"shift"}},
		{"F5", 0xffc2, nil},
		{"f12", 0xffc9, nil},
		{"Page_Down", 0xff56, nil},
		{"ctrl++", '+', []string{"ctrl"}},
		{"é", 0xe9, nil},
		{"✓", 0x01002713, nil},
		{"space", 0x20, nil},
		{"shift", 0xffe1, nil},
	}
	for _, c := range cases {
		got, err := parseKeySpec(c.spec)
		if err != nil {
			t.Fatalf("parseKeySpec(%q): %v", c.spec, err)
		}
		if got.Keysym != c.keysym {
			t.Fatalf("parseKeySpec(%q).Keysym = %#x, want %#x", c.spec, got.Keysym, c.keysym)
		}
		if len(got.Modifiers) != len(c.modifiers) {
			t.Fatalf("parseKeySpec(%q).Modifiers = %+v, want %v", c.spec, got.Modifiers, c.modifiers)
		}
		for i, name := range c.modifiers {
			if got.Modifiers[i].Name != name {
				t.Fatalf("parseKeySpec(%q) modifier %d = %s, want %s", c.spec, i, got.Modifiers[i].Name, name)
			}
		}
	}
	for _, bad := range []string{"", "NotARealKey", "hyper+a", "ctrl+NotAKey"} {
		if _, err := parseKeySpec(bad); err == nil {
			t.Fatalf("parseKeySpec(%q) should fail", bad)
		}
	}
}

func TestKeysymForRune(t *testing.T) {
	for r, want := range map[rune]uint32{'a': 'a', ' ': 0x20, 'é': 0xe9, '中': 0x01004e2d, '\n': 0xff0d, '\t': 0xff09} {
		if got := keysymForRune(r); got != want {
			t.Fatalf("keysymForRune(%q) = %#x, want %#x", r, got, want)
		}
	}
}

func TestCommandKeysInTerminal(t *testing.T) {
	paste, _ := parseKeySpec("super+v")
	if !paste.Command || len(paste.inTerminal().Modifiers) != 2 {
		t.Fatalf("⌘V in a terminal is ctrl+shift+v: %+v", paste.inTerminal())
	}
	interrupt, _ := parseKeySpec("ctrl+c")
	if interrupt.Command || len(interrupt.inTerminal().Modifiers) != 1 {
		t.Fatalf("ctrl+c stays ctrl+c: %+v", interrupt.inTerminal())
	}
}
