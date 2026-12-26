// Package devices holds the phones, tablets and desktops of Playwright's list, which
// internal/injected/gen copies.
package devices

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/typo"
)

//go:embed devices.json
var list []byte

// Device is what a page can tell of a device.
type Device struct {
	UserAgent string  `json:"userAgent"`
	Viewport  Size    `json:"viewport"`
	Screen    *Size   `json:"screen"` // nil when nobody knows that it differs from Viewport
	Scale     float64 `json:"deviceScaleFactor"`
	Mobile    bool    `json:"isMobile"`
	Touch     bool    `json:"hasTouch"`
}

// Size is in CSS pixels.
type Size struct{ Width, Height int }

// Find returns a device by its name. The list is read each time: few programs need it, and
// they need it once.
func Find(name string) (Device, error) {
	var all map[string]Device
	if err := json.Unmarshal(list, &all); err != nil {
		return Device{}, fmt.Errorf("the list of devices: %w", err)
	}
	if d, ok := all[name]; ok {
		return d, nil
	}
	reason := fmt.Sprintf("there is no device %q", name)
	if best := typo.Nearest(name, slices.Sorted(maps.Keys(all)), bare); best != "" {
		return Device{}, fmt.Errorf("%s, did you mean %q?", reason, best)
	}
	return Device{}, errors.New(reason + ": use a name of Playwright's list, such as \"iPhone 15\" or \"Pixel 7 landscape\"")
}

var separators = strings.NewReplacer(" ", "", "-", "", "_", "")

func bare(name string) string { return separators.Replace(strings.ToLower(name)) }
