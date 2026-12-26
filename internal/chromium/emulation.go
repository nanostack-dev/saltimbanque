package chromium

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// target is what a process shows or runs, for the settings.
type target int

const (
	tabTarget target = iota
	iframeTarget
	workerTarget
	serviceWorkerTarget // or a shared worker: it belongs to no page
)

// emulation returns the commands that lead from the settings old to s. Without old, the
// target has just started.
func emulation(at target, old, s *driver.Settings) []order {
	var list []order
	send := func(method string, args params) { list = append(list, order{method, args}) }
	first := old == nil
	if first {
		old = &driver.Settings{}
	}
	document := at == tabTarget || at == iframeTarget
	if !maps.Equal(old.Headers, s.Headers) {
		headers := s.Headers
		if headers == nil {
			headers = map[string]string{}
		}
		send("Network.setExtraHTTPHeaders", params{"headers": headers})
	}
	if first && at == tabTarget {
		// Without it only one page at a time has focus.
		send("Emulation.setFocusEmulationEnabled", params{"enabled": true})
	}
	if first && document && s.IgnoreHTTPSErrors {
		send("Security.setIgnoreCertificateErrors", params{"ignore": true})
	}
	if at == tabTarget && (old.Size != s.Size || old.Screen != s.Screen || old.Scale != s.Scale || old.Mobile != s.Mobile) {
		send("Emulation.setDeviceMetricsOverride", metrics(s))
	}
	if at == tabTarget && s.Position != nil && (old.Position == nil || *old.Position != *s.Position) {
		position := params{} // unavailable
		if !s.Position.Unavailable {
			position = params{"latitude": s.Position.Latitude, "longitude": s.Position.Longitude, "accuracy": s.Position.Accuracy}
		}
		send("Emulation.setGeolocationOverride", position)
	}
	if first && document && s.NoJavaScript {
		send("Emulation.setScriptExecutionDisabled", params{"value": true})
	}
	if first && document && s.BypassCSP {
		send("Page.setBypassCSP", params{"enabled": true})
	}
	if old.Offline != s.Offline {
		conditions := params{"offline": s.Offline, "latency": 0, "downloadThroughput": -1, "uploadThroughput": -1}
		if at == workerTarget {
			conditions["urlPattern"] = "" // of all requests
			send("Network.emulateNetworkConditionsByRule", params{"matchedNetworkConditions": []params{conditions}})
		} else {
			send("Network.emulateNetworkConditions", conditions)
			if !first {
				// The browser answers before its network process knows. This answer comes from
				// there, so a request of the page after it finds the new state.
				send("Network.getCookies", params{"urls": []string{"http://localhost/"}})
			}
		}
	}
	if document && old.Touch != s.Touch {
		send("Emulation.setTouchEmulationEnabled", params{"enabled": s.Touch})
	}
	if old.UserAgent != s.UserAgent || old.Locale != s.Locale {
		send("Emulation.setUserAgentOverride", userAgentOverride(s))
	}
	if at == serviceWorkerTarget && old.UserAgent != s.UserAgent {
		send("Runtime.evaluate", params{"expression": workerAgent(s.UserAgent)})
	}
	if old.Locale != s.Locale && at != workerTarget { // it is that of the process
		send("Emulation.setLocaleOverride", params{"locale": s.Locale})
	}
	if old.Timezone != s.Timezone && at != workerTarget {
		send("Emulation.setTimezoneOverride", params{"timezoneId": s.Timezone})
	}
	if document && (first && !s.Untouched || old.Media != s.Media) {
		send("Emulation.setEmulatedMedia", params{"media": s.Media.Type, "features": []params{
			{"name": "prefers-color-scheme", "value": s.Media.ColorScheme},
			{"name": "prefers-reduced-motion", "value": s.Media.ReducedMotion},
			{"name": "forced-colors", "value": s.Media.ForcedColors},
			{"name": "prefers-contrast", "value": s.Media.Contrast},
		}})
	}
	return list
}

func metrics(s *driver.Settings) params {
	screen := cmp.Or(s.Screen, s.Size)
	orientation := params{"angle": 0, "type": "landscapePrimary"}
	switch {
	case !s.Mobile:
	case screen.Width > screen.Height:
		orientation["angle"] = 90
	default:
		orientation["type"] = "portraitPrimary"
	}
	return params{
		"mobile": s.Mobile, "width": s.Size.Width, "height": s.Size.Height,
		"screenWidth": screen.Width, "screenHeight": screen.Height, "deviceScaleFactor": cmp.Or(s.Scale, 1),
		"screenOrientation": orientation,
	}
}

// permissions has the names of the web and those of Chromium.
var permissions = map[string][]string{
	"accelerometer":        {"sensors"},
	"ambient-light-sensor": {"sensors"},
	"background-sync":      {"backgroundSync"},
	"camera":               {"videoCapture"},
	"clipboard-read":       {"clipboardReadWrite"},
	"clipboard-write":      {"clipboardSanitizedWrite"},
	"geolocation":          {"geolocation"},
	"gyroscope":            {"sensors"},
	"local-fonts":          {"localFonts"},
	"local-network-access": {"localNetworkAccess", "localNetwork", "loopbackNetwork"},
	"magnetometer":         {"sensors"},
	"microphone":           {"audioCapture"},
	"midi":                 {"midi"},
	"midi-sysex":           {"midiSysex"},
	"notifications":        {"notifications"},
	"payment-handler":      {"paymentHandler"},
	"screen-wake-lock":     {"wakeLockScreen"},
	"storage-access":       {"storageAccess"},
}

// Grant replaces the permissions of an origin, or of all origins.
func (c *Context) Grant(origin string, names []string, done func(error)) error {
	granted := []string{}
	for _, name := range names {
		if permissions[name] == nil {
			return &driver.SettingError{Reason: fmt.Sprintf("there is no permission %q, only %s",
				name, strings.Join(slices.Sorted(maps.Keys(permissions)), ", "))}
		}
		if name == "clipboard-read" && c.browser.hasWindow() {
			return &driver.SettingError{Reason: "clipboard-read lets a page read the clipboard of the machine, because this browser has a window: use one without a window. Copying works with clipboard-write alone"}
		}
		granted = append(granted, permissions[name]...)
	}
	args := c.named(params{"permissions": granted})
	if origin != "" {
		args["origin"] = origin
	}
	c.browser.root.Send("Browser.grantPermissions", args, func(_ json.RawMessage, err error) { done(translate(err)) })
	return nil
}

// ResetPermissions takes back what Grant did.
func (c *Context) ResetPermissions(done func(error)) {
	c.browser.root.Send("Browser.resetPermissions", c.named(params{}), func(_ json.RawMessage, err error) { done(translate(err)) })
}

// overridden are the answers to a setting that the process has already from another page.
var overridden = []string{"Another locale override is already in effect", "Timezone override is already in effect"}

// emulate sends the settings to a new target.
func (s *session) emulate() {
	p, at := s.page, iframeTarget
	if p.hidden {
		s.setUp("Network.setBypassServiceWorker", params{"bypass": true})
		s.setUp("Fetch.enable", params{"patterns": []params{{"urlPattern": "*"}}})
		return
	}
	if s.parent == nil {
		at = tabTarget
	}
	for _, o := range emulation(at, nil, &p.settings) {
		s.setUp(o.method, o.args, overridden...)
	}
	if p.choosers(p.watch) {
		s.setUp(interceptChoosers, params{"enabled": true})
	}
	if p.browser.options.Headed && at == tabTarget {
		s.fitWindow()
	}
}

// fitWindow gives the window of a page the size of the page.
func (s *session) fitWindow() {
	if s.page.settings.Size == (driver.Size{}) {
		return
	}
	s.ask("Browser.getWindowForTarget", nil, func(raw json.RawMessage, err error) {
		s.window = decode[struct {
			WindowID int `json:"windowId"`
		}](raw).WindowID
		if err == nil {
			for _, o := range resizing(s.window, &s.page.settings) {
				s.setUp(o.method, o.args)
			}
		}
		s.answered(nil) // a page without a window needs none
	})
}

// resizing returns the commands for a window around a page of this size. The frame of a
// window has the sizes that Playwright found. The metrics come after it: the window resizes
// the page too.
func resizing(window int, s *driver.Settings) []order {
	frame := driver.Size{Width: 2, Height: 80}
	switch runtime.GOOS {
	case "windows":
		frame = driver.Size{Width: 16, Height: 88}
	case "linux":
		frame = driver.Size{Width: 8, Height: 85}
	}
	return []order{
		{"Browser.setWindowBounds", params{"windowId": window, "bounds": params{"width": s.Size.Width + frame.Width, "height": s.Size.Height + frame.Height}}},
		{"Emulation.setDeviceMetricsOverride", metrics(s)},
	}
}

// Apply sends each process what changes for it.
func (p *Page) Apply(s driver.Settings, done func(error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := p.settings
	p.settings = s
	var refused error
	for _, session := range p.sessions {
		if !session.sentAll || p.hidden { // start takes them, or nobody needs them
			continue
		}
		at := iframeTarget
		if session.parent == nil {
			at = tabTarget
		}
		list := emulation(at, &old, &s)
		if session.window != 0 && old.Size != s.Size {
			list = append(resizing(session.window, &s), list...)
		}
		for _, o := range list {
			p.ask(session.cdp, o.method, o.args, func(_ json.RawMessage, err error) {
				if at == tabTarget && refused == nil && isRefused(err) {
					refused = translate(err)
				}
			})
		}
		for _, w := range session.workers {
			p.settle(w, &old)
		}
	}
	if done != nil {
		p.applied = append(p.applied, func() { done(refused) })
	}
	p.awaitAnswers()
}

// settle sends a worker what differs from the settings old, nil for a new one. Nobody waits
// for the answers: a worker that computes gives none.
func (p *Page) settle(w *source, old *driver.Settings) {
	list := emulation(workerTarget, old, &p.settings)
	if len(list) > 0 && !w.on {
		w.on = true // it holds the headers
		w.cdp.Send("Network.enable", networkParams(p.watch), nil)
	}
	for _, o := range list {
		w.cdp.Send(o.method, o.args, nil)
	}
}

// usable refuses a size that has no area, and one too large for a picture.
func usable(s driver.Size) bool {
	return s.Width > 0 && s.Height > 0 && float64(s.Width)*float64(s.Height) <= driver.MaxPixels
}

// nextPopupSize takes the size that the page asked for its popup, zero without one. A page
// waits for each popup, so the last call of window.open was for this one. The calls before
// that brought none, as in a sandbox. p can be nil.
func (p *Page) nextPopupSize() driver.Size {
	if p == nil {
		return driver.Size{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.popupSize
	p.popupSize = driver.Size{}
	if !usable(next) {
		return driver.Size{}
	}
	return next
}

// parseWindowSize reads the size from the features of window.open. A side that is missing
// stays zero.
func parseWindowSize(features []string) driver.Size {
	var s driver.Size
	for _, f := range features {
		name, value, _ := strings.Cut(f, "=")
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		switch name {
		case "width":
			s.Width = n
		case "height":
			s.Height = n
		}
	}
	return s
}

func userAgentOverride(o *driver.Settings) params {
	ua := params{"userAgent": o.UserAgent}
	if o.Locale != "" {
		ua["acceptLanguage"] = o.Locale
	}
	if o.UserAgent != "" {
		ua["userAgentMetadata"] = userAgentMetadata(o.UserAgent)
	}
	return ua
}

// workerAgent is a script that tells the user agent in a service worker or a shared worker:
// there, Chromium uses the one of the settings only for requests.
func workerAgent(ua string) string {
	metadata := userAgentMetadata(ua)
	values, _ := json.Marshal([]any{ua, metadata["mobile"], metadata["platform"]})
	return `(([userAgent, mobile, platform]) => {
	const define = (type, values) => {
		for (const name in values)
			Object.defineProperty(type.prototype, name, { get: () => values[name], configurable: true, enumerable: true });
	};
	define(WorkerNavigator, { userAgent, appVersion: userAgent.slice(userAgent.indexOf('/') + 1) });
	if (self.NavigatorUAData)
		define(NavigatorUAData, { mobile, platform });
})(` + string(values) + `)`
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
