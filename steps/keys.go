package steps

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// namedKeys are the keys that are not a single character.
// Adapted from Playwright, packages/playwright-core/src/server/usKeyboardLayout.ts.
var namedKeys = strings.Fields(`Alt AltGraph AltLeft AltRight ArrowDown ArrowLeft ArrowRight ArrowUp
	Backquote Backslash Backspace BracketLeft BracketRight CapsLock Comma ContextMenu Control ControlLeft
	ControlOrMeta ControlRight Delete Digit0 Digit1 Digit2 Digit3 Digit4 Digit5 Digit6 Digit7 Digit8 Digit9
	End Enter Equal Escape F1 F2 F3 F4 F5 F6 F7 F8 F9 F10 F11 F12 Home Insert KeyA KeyB KeyC KeyD KeyE KeyF
	KeyG KeyH KeyI KeyJ KeyK KeyL KeyM KeyN KeyO KeyP KeyQ KeyR KeyS KeyT KeyU KeyV KeyW KeyX KeyY KeyZ
	Meta MetaLeft MetaRight Minus NumLock Numpad0 Numpad1 Numpad2 Numpad3 Numpad4 Numpad5 Numpad6 Numpad7
	Numpad8 Numpad9 NumpadAdd NumpadDecimal NumpadDivide NumpadEnter NumpadMultiply NumpadSubtract PageDown
	PageUp Pause Period PrintScreen Quote ScrollLock Semicolon Shift ShiftLeft ShiftRight Slash Space Tab`)

// checkKey checks a key or a chord such as Control+Shift+P.
func checkKey(chord string) error {
	if tight := strings.ReplaceAll(chord, " + ", "+"); tight != chord {
		return fmt.Errorf("write the keys without spaces: %s", tight)
	}
	parts := strings.Split(chord, "+")
	if strings.HasSuffix(chord, "+") { // "+" itself, alone or at the end of a chord
		parts = append(parts[:max(0, len(parts)-2)], "+")
	}
	for i, key := range parts {
		last := i == len(parts)-1
		if !last && !slices.Contains(modifiers, key) {
			return keyError("modifier", key, modifiers)
		}
		if last && utf8.RuneCountInString(key) != 1 && !slices.Contains(namedKeys, key) {
			return keyError("key", key, namedKeys)
		}
	}
	return nil
}

func keyError(what, key string, known []string) error {
	err := unknownError(what, key, known, keyWords)
	if what == "key" && strings.Contains(key, " ") {
		return errors.New(err.Error() + ": to type a text use fill")
	}
	return err
}
