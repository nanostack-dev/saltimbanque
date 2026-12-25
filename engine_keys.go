package saltimbanque

import "strings"

// The US keyboard. Adapted from Playwright's usKeyboardLayout.ts.

type keyDefinition struct {
	code, key string
	keyCode   int
	shiftKey  string // what the key types with Shift
	shiftCode int    // key code with Shift, when it differs
	plainCode int    // key code without left and right, when it differs
	text      string // when it is not the key itself
	location  int    // 1 left, 2 right, 3 number pad
}

var usKeyboard = []keyDefinition{
	{code: "Escape", key: "Escape", keyCode: 27},
	{code: "F1", key: "F1", keyCode: 112},
	{code: "F2", key: "F2", keyCode: 113},
	{code: "F3", key: "F3", keyCode: 114},
	{code: "F4", key: "F4", keyCode: 115},
	{code: "F5", key: "F5", keyCode: 116},
	{code: "F6", key: "F6", keyCode: 117},
	{code: "F7", key: "F7", keyCode: 118},
	{code: "F8", key: "F8", keyCode: 119},
	{code: "F9", key: "F9", keyCode: 120},
	{code: "F10", key: "F10", keyCode: 121},
	{code: "F11", key: "F11", keyCode: 122},
	{code: "F12", key: "F12", keyCode: 123},
	{code: "Backquote", key: "`", keyCode: 192, shiftKey: "~"},
	{code: "Digit1", key: "1", keyCode: 49, shiftKey: "!"},
	{code: "Digit2", key: "2", keyCode: 50, shiftKey: "@"},
	{code: "Digit3", key: "3", keyCode: 51, shiftKey: "#"},
	{code: "Digit4", key: "4", keyCode: 52, shiftKey: "$"},
	{code: "Digit5", key: "5", keyCode: 53, shiftKey: "%"},
	{code: "Digit6", key: "6", keyCode: 54, shiftKey: "^"},
	{code: "Digit7", key: "7", keyCode: 55, shiftKey: "&"},
	{code: "Digit8", key: "8", keyCode: 56, shiftKey: "*"},
	{code: "Digit9", key: "9", keyCode: 57, shiftKey: "("},
	{code: "Digit0", key: "0", keyCode: 48, shiftKey: ")"},
	{code: "Minus", key: "-", keyCode: 189, shiftKey: "_"},
	{code: "Equal", key: "=", keyCode: 187, shiftKey: "+"},
	{code: "Backslash", key: "\\", keyCode: 220, shiftKey: "|"},
	{code: "Backspace", key: "Backspace", keyCode: 8},
	{code: "Tab", key: "Tab", keyCode: 9},
	{code: "KeyQ", key: "q", keyCode: 81, shiftKey: "Q"},
	{code: "KeyW", key: "w", keyCode: 87, shiftKey: "W"},
	{code: "KeyE", key: "e", keyCode: 69, shiftKey: "E"},
	{code: "KeyR", key: "r", keyCode: 82, shiftKey: "R"},
	{code: "KeyT", key: "t", keyCode: 84, shiftKey: "T"},
	{code: "KeyY", key: "y", keyCode: 89, shiftKey: "Y"},
	{code: "KeyU", key: "u", keyCode: 85, shiftKey: "U"},
	{code: "KeyI", key: "i", keyCode: 73, shiftKey: "I"},
	{code: "KeyO", key: "o", keyCode: 79, shiftKey: "O"},
	{code: "KeyP", key: "p", keyCode: 80, shiftKey: "P"},
	{code: "BracketLeft", key: "[", keyCode: 219, shiftKey: "{"},
	{code: "BracketRight", key: "]", keyCode: 221, shiftKey: "}"},
	{code: "CapsLock", key: "CapsLock", keyCode: 20},
	{code: "KeyA", key: "a", keyCode: 65, shiftKey: "A"},
	{code: "KeyS", key: "s", keyCode: 83, shiftKey: "S"},
	{code: "KeyD", key: "d", keyCode: 68, shiftKey: "D"},
	{code: "KeyF", key: "f", keyCode: 70, shiftKey: "F"},
	{code: "KeyG", key: "g", keyCode: 71, shiftKey: "G"},
	{code: "KeyH", key: "h", keyCode: 72, shiftKey: "H"},
	{code: "KeyJ", key: "j", keyCode: 74, shiftKey: "J"},
	{code: "KeyK", key: "k", keyCode: 75, shiftKey: "K"},
	{code: "KeyL", key: "l", keyCode: 76, shiftKey: "L"},
	{code: "Semicolon", key: ";", keyCode: 186, shiftKey: ":"},
	{code: "Quote", key: "'", keyCode: 222, shiftKey: "\""},
	{code: "Enter", key: "Enter", keyCode: 13, text: "\r"},
	{code: "ShiftLeft", key: "Shift", keyCode: 160, plainCode: 16, location: 1},
	{code: "KeyZ", key: "z", keyCode: 90, shiftKey: "Z"},
	{code: "KeyX", key: "x", keyCode: 88, shiftKey: "X"},
	{code: "KeyC", key: "c", keyCode: 67, shiftKey: "C"},
	{code: "KeyV", key: "v", keyCode: 86, shiftKey: "V"},
	{code: "KeyB", key: "b", keyCode: 66, shiftKey: "B"},
	{code: "KeyN", key: "n", keyCode: 78, shiftKey: "N"},
	{code: "KeyM", key: "m", keyCode: 77, shiftKey: "M"},
	{code: "Comma", key: ",", keyCode: 188, shiftKey: "<"},
	{code: "Period", key: ".", keyCode: 190, shiftKey: ">"},
	{code: "Slash", key: "/", keyCode: 191, shiftKey: "?"},
	{code: "ShiftRight", key: "Shift", keyCode: 161, plainCode: 16, location: 2},
	{code: "ControlLeft", key: "Control", keyCode: 162, plainCode: 17, location: 1},
	{code: "MetaLeft", key: "Meta", keyCode: 91, location: 1},
	{code: "AltLeft", key: "Alt", keyCode: 164, plainCode: 18, location: 1},
	{code: "Space", key: " ", keyCode: 32},
	{code: "AltRight", key: "Alt", keyCode: 165, plainCode: 18, location: 2},
	{code: "AltGraph", key: "AltGraph", keyCode: 225},
	{code: "MetaRight", key: "Meta", keyCode: 92, location: 2},
	{code: "ContextMenu", key: "ContextMenu", keyCode: 93},
	{code: "ControlRight", key: "Control", keyCode: 163, plainCode: 17, location: 2},
	{code: "PrintScreen", key: "PrintScreen", keyCode: 44},
	{code: "ScrollLock", key: "ScrollLock", keyCode: 145},
	{code: "Pause", key: "Pause", keyCode: 19},
	{code: "PageUp", key: "PageUp", keyCode: 33},
	{code: "PageDown", key: "PageDown", keyCode: 34},
	{code: "Insert", key: "Insert", keyCode: 45},
	{code: "Delete", key: "Delete", keyCode: 46},
	{code: "Home", key: "Home", keyCode: 36},
	{code: "End", key: "End", keyCode: 35},
	{code: "ArrowLeft", key: "ArrowLeft", keyCode: 37},
	{code: "ArrowUp", key: "ArrowUp", keyCode: 38},
	{code: "ArrowRight", key: "ArrowRight", keyCode: 39},
	{code: "ArrowDown", key: "ArrowDown", keyCode: 40},
	{code: "AudioVolumeMute", key: "AudioVolumeMute", keyCode: 173},
	{code: "AudioVolumeDown", key: "AudioVolumeDown", keyCode: 174},
	{code: "AudioVolumeUp", key: "AudioVolumeUp", keyCode: 175},
	{code: "MediaTrackNext", key: "MediaTrackNext", keyCode: 176},
	{code: "MediaTrackPrevious", key: "MediaTrackPrevious", keyCode: 177},
	{code: "MediaPlayPause", key: "MediaPlayPause", keyCode: 179},
	{code: "NumLock", key: "NumLock", keyCode: 144},
	{code: "NumpadDivide", key: "/", keyCode: 111, location: 3},
	{code: "NumpadMultiply", key: "*", keyCode: 106, location: 3},
	{code: "NumpadSubtract", key: "-", keyCode: 109, location: 3},
	{code: "Numpad7", key: "Home", keyCode: 36, shiftKey: "7", shiftCode: 103, location: 3},
	{code: "Numpad8", key: "ArrowUp", keyCode: 38, shiftKey: "8", shiftCode: 104, location: 3},
	{code: "Numpad9", key: "PageUp", keyCode: 33, shiftKey: "9", shiftCode: 105, location: 3},
	{code: "Numpad4", key: "ArrowLeft", keyCode: 37, shiftKey: "4", shiftCode: 100, location: 3},
	{code: "Numpad5", key: "Clear", keyCode: 12, shiftKey: "5", shiftCode: 101, location: 3},
	{code: "Numpad6", key: "ArrowRight", keyCode: 39, shiftKey: "6", shiftCode: 102, location: 3},
	{code: "NumpadAdd", key: "+", keyCode: 107, location: 3},
	{code: "Numpad1", key: "End", keyCode: 35, shiftKey: "1", shiftCode: 97, location: 3},
	{code: "Numpad2", key: "ArrowDown", keyCode: 40, shiftKey: "2", shiftCode: 98, location: 3},
	{code: "Numpad3", key: "PageDown", keyCode: 34, shiftKey: "3", shiftCode: 99, location: 3},
	{code: "Numpad0", key: "Insert", keyCode: 45, shiftKey: "0", shiftCode: 96, location: 3},
	{code: "NumpadDecimal", key: "Delete", keyCode: 46, shiftKey: ".", shiftCode: 110, location: 3},
	{code: "NumpadEnter", key: "Enter", keyCode: 13, text: "\r", location: 3},
}

// key is one way to press a key.
type key struct {
	code, key, text    string
	keyCode, plainCode int
	location           int
	shifted            *key // with Shift down
}

var keyboardLayout = buildLayout()

func buildLayout() map[string]*key {
	aliases := map[string][]string{
		"ShiftLeft": {"Shift"}, "ControlLeft": {"Control"}, "AltLeft": {"Alt"}, "MetaLeft": {"Meta"}, "Enter": {"\n", "\r"},
	}
	layout := map[string]*key{}
	for _, d := range usKeyboard {
		k := key{code: d.code, key: d.key, text: d.text, keyCode: d.keyCode, plainCode: d.keyCode, location: d.location}
		if d.plainCode != 0 {
			k.plainCode = d.plainCode
		}
		if len(d.key) == 1 {
			k.text = d.key
		}
		withShift := k
		if d.shiftKey != "" {
			shifted := k
			shifted.key, shifted.text = d.shiftKey, d.shiftKey
			if d.shiftCode != 0 {
				shifted.keyCode, shifted.plainCode = d.shiftCode, d.shiftCode
			}
			withShift.shifted = &shifted
		}
		layout[d.code] = &withShift
		for _, a := range aliases[d.code] {
			layout[a] = &k
		}
		if d.location != 0 {
			continue // a character names the key of the main block, not of the number pad
		}
		// A character as a name types that character, whatever Shift does.
		if len(k.key) == 1 {
			layout[k.key] = &k
		}
		if withShift.shifted != nil {
			layout[withShift.shifted.key] = withShift.shifted
		}
	}
	return layout
}

// splitChord splits "Control+Shift+A". A plus sign with nothing before it is a key.
func splitChord(chord string) []string {
	var names []string
	var name strings.Builder
	for _, r := range chord {
		if r == '+' && name.Len() > 0 {
			names = append(names, name.String())
			name.Reset()
			continue
		}
		name.WriteRune(r)
	}
	return append(names, name.String())
}
