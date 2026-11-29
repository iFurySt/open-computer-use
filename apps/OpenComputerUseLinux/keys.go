package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// X keysym values for named keys. Names follow the macOS key parser
// , plus the X keysym spellings agents also send.
var namedKeysyms = map[string]uint32{
	"return": 0xff0d, "enter": 0xff0d, "tab": 0xff09, "space": 0x20, "spacebar": 0x20,
	"escape": 0xff1b, "esc": 0xff1b,
	// "delete" is Backspace on macOS keyboards; the macOS parser maps it the same way.
	"backspace": 0xff08, "back_space": 0xff08, "delete": 0xff08,
	"del": 0xffff, "forwarddelete": 0xffff, "forward_delete": 0xffff, "insert": 0xff63,
	"up": 0xff52, "down": 0xff54, "left": 0xff51, "right": 0xff53,
	"arrowup": 0xff52, "arrowdown": 0xff54, "arrowleft": 0xff51, "arrowright": 0xff53, // Playwright's names
	"home": 0xff50, "end": 0xff57,
	"pageup": 0xff55, "page_up": 0xff55, "prior": 0xff55,
	"pagedown": 0xff56, "page_down": 0xff56, "next": 0xff56,
	"caps_lock": 0xffe5, "capslock": 0xffe5, "num_lock": 0xff7f, "scroll_lock": 0xff14,
	"print": 0xff61, "printscreen": 0xff61, "pause": 0xff13, "menu": 0xff67, "help": 0xff6a,
	"kp_0": 0xffb0, "kp_1": 0xffb1, "kp_2": 0xffb2, "kp_3": 0xffb3, "kp_4": 0xffb4,
	"kp_5": 0xffb5, "kp_6": 0xffb6, "kp_7": 0xffb7, "kp_8": 0xffb8, "kp_9": 0xffb9,
	"kp_enter": 0xff8d, "kp_equal": 0xffbd, "kp_multiply": 0xffaa, "kp_add": 0xffab,
	"kp_subtract": 0xffad, "kp_decimal": 0xffae, "kp_divide": 0xffaf, "kp_delete": 0xff9f,
	"kp_home": 0xff95, "kp_left": 0xff96, "kp_up": 0xff97, "kp_right": 0xff98, "kp_down": 0xff99,
	"kp_prior": 0xff9a, "kp_page_up": 0xff9a, "kp_next": 0xff9b, "kp_page_down": 0xff9b,
	"kp_end": 0xff9c, "kp_insert": 0xff9e,
	"minus": 0x2d, "equal": 0x3d, "plus": 0x2b, "comma": 0x2c, "period": 0x2e, "slash": 0x2f,
	"backslash": 0x5c, "semicolon": 0x3b, "apostrophe": 0x27, "grave": 0x60,
	"bracketleft": 0x5b, "bracketright": 0x5d,
	"volumeup": 0x1008ff13, "volumedown": 0x1008ff11, "mute": 0x1008ff12,
	"control_l": 0xffe3, "control_r": 0xffe4, "shift_l": 0xffe1, "shift_r": 0xffe2,
	"alt_l": 0xffe9, "alt_r": 0xffea, "super_l": 0xffeb, "super_r": 0xffec,
	"meta_l": 0xffe7, "meta_r": 0xffe8, "iso_level3_shift": 0xfe03,
}

func init() {
	for i := 1; i <= 35; i++ {
		namedKeysyms[fmt.Sprintf("f%d", i)] = uint32(0xffbe + i - 1)
	}
}

type keyModifier struct {
	Name   string
	Keysym uint32
}

var modifierKeysyms = map[string]keyModifier{
	"ctrl": {"ctrl", 0xffe3}, "control": {"ctrl", 0xffe3}, "control_l": {"ctrl", 0xffe3}, "control_r": {"ctrl", 0xffe4},
	// ⌘ shortcuts mean Control on Linux desktops. Key names are shared with macOS,
	// where "super" is ⌘, so super+c copies here too; the Super/Windows key itself
	// is "win", "meta" or "logo".
	"cmd": {"ctrl", 0xffe3}, "command": {"ctrl", 0xffe3}, "⌘": {"ctrl", 0xffe3}, "super": {"ctrl", 0xffe3},
	"controlormeta": {"ctrl", 0xffe3}, // Playwright's name for the platform's command key
	"shift":         {"shift", 0xffe1}, "shift_l": {"shift", 0xffe1}, "shift_r": {"shift", 0xffe2}, "⇧": {"shift", 0xffe1},
	"alt": {"alt", 0xffe9}, "option": {"alt", 0xffe9}, "opt": {"alt", 0xffe9}, "alt_l": {"alt", 0xffe9}, "alt_r": {"alt", 0xffea}, "⌥": {"alt", 0xffe9},
	"logo": {"super", 0xffeb}, "meta": {"super", 0xffeb}, "win": {"super", 0xffeb}, "windows": {"super", 0xffeb}, "super_l": {"super", 0xffeb}, "super_r": {"super", 0xffec},
	"⌃": {"ctrl", 0xffe3},
}

type parsedKey struct {
	Modifiers []keyModifier
	Keysym    uint32
	Display   string
	// Command: Control came from ⌘ (cmd, super), the macOS shortcut modifier.
	Command bool
}

// parseKeySpec parses "ctrl+shift+t", "Return", "cmd+a", "F5", "BackSpace", "a",
// "é". Unknown keys and modifiers are errors, as on macOS.
func parseKeySpec(spec string) (parsedKey, error) {
	raw := strings.TrimSpace(spec)
	if raw == "" {
		return parsedKey{}, fmt.Errorf("key specification is empty")
	}
	var tokens []string
	if raw == "+" {
		tokens = []string{"+"}
	} else {
		parts := strings.Split(raw, "+")
		for i, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				// "ctrl++" means ctrl and the plus key.
				if i == len(parts)-1 && i > 0 {
					tokens = append(tokens, "+")
				}
				continue
			}
			tokens = append(tokens, part)
		}
	}
	if len(tokens) == 0 {
		return parsedKey{}, fmt.Errorf("key specification is empty")
	}
	keyToken := tokens[len(tokens)-1]
	result := parsedKey{Display: keyToken}
	seen := map[string]bool{}
	for _, token := range tokens[:len(tokens)-1] {
		modifier, ok := modifierKeysyms[normalizeKeyToken(token)]
		if !ok {
			return parsedKey{}, fmt.Errorf("unsupported modifier '%s' in key '%s'", token, spec)
		}
		switch normalizeKeyToken(token) {
		case "cmd", "command", "⌘", "super", "controlormeta":
			result.Command = true
		}
		if !seen[modifier.Name] {
			seen[modifier.Name] = true
			result.Modifiers = append(result.Modifiers, modifier)
		}
	}
	keysym, ok := keysymForToken(keyToken)
	if !ok {
		return parsedKey{}, fmt.Errorf("unsupported key '%s'", spec)
	}
	result.Keysym = keysym
	return result, nil
}

func normalizeKeyToken(token string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(token)), " ", "")
}

func keysymForToken(token string) (uint32, bool) {
	if utf8.RuneCountInString(token) == 1 {
		r, _ := utf8.DecodeRuneInString(token)
		return keysymForRune(r), true
	}
	if value, ok := namedKeysyms[normalizeKeyToken(token)]; ok {
		return value, true
	}
	// A lone modifier ("shift", "ctrl") pressed by itself.
	if modifier, ok := modifierKeysyms[normalizeKeyToken(token)]; ok {
		return modifier.Keysym, true
	}
	return 0, false
}

// keysymForRune maps a character to its X keysym: Latin-1 maps to itself,
// everything else to the Unicode keysym range.
func keysymForRune(r rune) uint32 {
	switch r {
	case '\n', '\r':
		return 0xff0d
	case '\t':
		return 0xff09
	case '\b':
		return 0xff08
	}
	if (r >= 0x20 && r <= 0x7e) || (r >= 0xa0 && r <= 0xff) {
		return uint32(r)
	}
	return 0x01000000 + uint32(r)
}

// inTerminal is a ⌘ shortcut for a terminal: terminals keep Control+letter for
// the program in them (Control+C interrupts it) and take their own shortcuts
// with Shift added, as GNOME Terminal, Konsole and xterm-likes bind copy and
// paste. ⌘C and ⌘V there are Control+Shift+C and Control+Shift+V.
func (k parsedKey) inTerminal() parsedKey {
	if !k.Command || k.Keysym < 'a' || k.Keysym > 'z' {
		return k
	}
	for _, m := range k.Modifiers {
		if m.Name == "shift" {
			return k
		}
	}
	k.Modifiers = append(append([]keyModifier(nil), k.Modifiers...), modifierKeysyms["shift"])
	return k
}
