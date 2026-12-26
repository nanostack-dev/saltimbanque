package devices

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/install"
)

var chrome = regexp.MustCompile(`Chrome/([0-9.]+)`)

func TestDevices(t *testing.T) {
	var all map[string]Device
	if err := json.Unmarshal(list, &all); err != nil {
		t.Fatal(err)
	}
	for name, d := range all {
		// A page that asks for the version must not find another one than that of the browser.
		if version := chrome.FindStringSubmatch(d.UserAgent); version != nil && version[1] != install.Version {
			t.Errorf("%s has Chrome %s, and the browser is %s: run go generate ./internal/injected", name, version[1], install.Version)
		}
		if d.Viewport.Width <= 0 || d.Viewport.Height <= 0 || d.Scale <= 0 || d.UserAgent == "" {
			t.Errorf("%s has not all values: %+v", name, d)
		}
		if strings.Contains(name, "landscape") && d.Viewport.Width <= d.Viewport.Height {
			t.Errorf("%s stands upright: %+v", name, d.Viewport)
		}
	}
}

func TestFind(t *testing.T) {
	if d, err := Find("Pixel 7"); err != nil || !d.Mobile || !d.Touch || d.Viewport != (Size{412, 839}) || *d.Screen != (Size{412, 915}) {
		t.Errorf("got %+v, %v", d, err)
	}
	for name, want := range map[string]string{
		"pixel7":    `there is no device "pixel7", did you mean "Pixel 7"?`,
		"iphone-15": `there is no device "iphone-15", did you mean "iPhone 15"?`,
		"toaster":   `there is no device "toaster": use a name of Playwright's list, such as "iPhone 15" or "Pixel 7 landscape"`,
	} {
		if _, err := Find(name); err == nil || err.Error() != want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
