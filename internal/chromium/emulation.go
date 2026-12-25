package chromium

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// emulate sends the settings to a new target.
func (s *session) emulate() {
	p, o, main := s.page, &s.page.context.settings, s.parent == nil
	if p.hidden {
		s.setUp("Network.setBypassServiceWorker", params{"bypass": true})
		s.setUp("Fetch.enable", params{"patterns": []params{{"urlPattern": "*"}}})
		return
	}
	if len(o.Headers) > 0 {
		s.setUp("Network.setExtraHTTPHeaders", params{"headers": o.Headers})
	}
	if main {
		// Without it only one page at a time has focus.
		s.setUp("Emulation.setFocusEmulationEnabled", params{"enabled": true})
	}
	if o.IgnoreHTTPSErrors {
		s.setUp("Security.setIgnoreCertificateErrors", params{"ignore": true})
	}
	if main {
		page := size{o.Width, o.Height}
		if p.asked.usable() {
			page = p.asked
		}
		s.setUp("Emulation.setDeviceMetricsOverride", params{
			"mobile": false, "width": page.width, "height": page.height,
			"screenWidth": page.width, "screenHeight": page.height, "deviceScaleFactor": 1,
			"screenOrientation": params{"angle": 0, "type": "landscapePrimary"},
		})
	}
	if ua := userAgentOverride(o); ua != nil {
		s.setUp("Emulation.setUserAgentOverride", ua)
	}
	if o.Locale != "" {
		s.setUp("Emulation.setLocaleOverride", params{"locale": o.Locale}, "Another locale override is already in effect")
	}
	if o.Timezone != "" {
		s.setUp("Emulation.setTimezoneOverride", params{"timezoneId": o.Timezone}, "Timezone override is already in effect")
	}
	s.setUp("Emulation.setEmulatedMedia", params{"media": "", "features": []params{
		{"name": "prefers-color-scheme", "value": o.ColorScheme},
		{"name": "prefers-reduced-motion", "value": "no-preference"},
		{"name": "forced-colors", "value": "none"},
		{"name": "prefers-contrast", "value": "no-preference"},
	}})
	if p.browser.options.Headed {
		// A native file chooser would wait for a person.
		s.setUp("Page.setInterceptFileChooserDialog", params{"enabled": true})
	}
}

type size struct{ width, height int }

// usable refuses a size that has no area, and one too large for a picture.
func (s size) usable() bool {
	return s.width > 0 && s.height > 0 && float64(s.width)*float64(s.height) <= driver.MaxPixels
}

// nextPopupSize takes the size that the page asked for its popup, zero without one. A page
// waits for each popup, so the last call of window.open was for this one. The calls before
// that brought none, as in a sandbox. p can be nil.
func (p *Page) nextPopupSize() size {
	if p == nil {
		return size{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.popupSize
	p.popupSize = size{}
	return next
}

// parseWindowSize reads the size from the features of window.open. A side that is missing
// stays zero.
func parseWindowSize(features []string) size {
	var s size
	for _, f := range features {
		name, value, _ := strings.Cut(f, "=")
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		switch name {
		case "width":
			s.width = n
		case "height":
			s.height = n
		}
	}
	return s
}

// userAgentOverride returns nil when the settings change neither agent nor languages.
func userAgentOverride(o *driver.Settings) params {
	if o.UserAgent == "" && o.Locale == "" {
		return nil
	}
	ua := params{"userAgent": o.UserAgent}
	if o.Locale != "" {
		ua["acceptLanguage"] = o.Locale
	}
	if o.UserAgent != "" {
		ua["userAgentMetadata"] = userAgentMetadata(o.UserAgent)
	}
	return ua
}

var userAgentPlatforms = []struct {
	pattern      *regexp.Regexp
	platform     string
	architecture string
}{
	{regexp.MustCompile(`Android (\d+(?:\.\d+)*)`), "Android", "arm"},
	{regexp.MustCompile(`iPhone OS (\d+(?:_\d+)*)`), "iOS", "arm"},
	{regexp.MustCompile(`iPad; CPU OS (\d+(?:_\d+)*)`), "iOS", "arm"},
	{regexp.MustCompile(`Mac OS X (\d+(?:_\d+)*)`), "macOS", "x86"},
	{regexp.MustCompile(`Windows\D+(\d+(?:\.\d+)*)`), "Windows", "x86"},
}

// userAgentMetadata derives client hints from a user agent, so that both tell the
// same story. Adapted from Playwright's calculateUserAgentMetadata (crPage.ts).
func userAgentMetadata(ua string) params {
	m := params{"mobile": strings.Contains(ua, "Mobile"), "model": "", "architecture": "x86", "platform": "Windows", "platformVersion": ""}
	found := false
	for _, k := range userAgentPlatforms {
		if v := k.pattern.FindStringSubmatch(ua); v != nil {
			m["platform"], m["platformVersion"], m["architecture"] = k.platform, v[1], k.architecture
			if k.platform == "macOS" && !strings.Contains(ua, "Intel") {
				m["architecture"] = "arm"
			}
			found = true
			break
		}
	}
	if !found && strings.Contains(strings.ToLower(ua), "linux") {
		m["platform"] = "Linux"
	}
	if strings.Contains(ua, "ARM") {
		m["architecture"] = "arm"
	}
	return m
}
