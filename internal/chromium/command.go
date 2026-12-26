// Package chromium drives Chromium and its relatives over the Chrome DevTools Protocol.
package chromium

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Kind is the driver of Chromium.
type Kind struct{}

var _ driver.Kind = Kind{}

// Switches and features come from Playwright's chromiumSwitches.ts, without those
// for Edge and Android. Each one removes a source of noise or of random timing.
var baseSwitches = []string{
	"--disable-field-trial-config",
	"--disable-background-networking",
	"--disable-background-timer-throttling",
	"--disable-backgrounding-occluded-windows",
	"--disable-back-forward-cache", // a page restored from it would keep old handles
	"--disable-breakpad",
	"--disable-component-extensions-with-background-pages",
	"--disable-component-update",
	"--no-default-browser-check",
	"--disable-default-apps",
	"--disable-dev-shm-usage",
	"--disable-extensions",
	"--allow-pre-commit-input",
	"--disable-hang-monitor",
	"--disable-ipc-flooding-protection",
	"--disable-popup-blocking",
	"--disable-prompt-on-repost",
	"--disable-renderer-backgrounding",
	"--force-color-profile=srgb",
	"--metrics-recording-only",
	// Only warnings and errors. Below them the headless shell writes the console of every
	// page, which can hold a secret, into the output that our errors show. It reads the
	// level only when logging is on.
	"--enable-logging=stderr", "--log-level=1",
	"--optimization-guide-performance-class=8",
	"--no-first-run",
	"--password-store=basic",
	"--use-mock-keychain",
	"--no-service-autorun",
	"--disable-search-engine-choice-screen",
	"--unsafely-disable-devtools-self-xss-warnings",
	"--enable-unsafe-swiftshader",
	"--disable-stack-profiler",
	"--disable-infobars",
	"--disable-sync",
	"--disable-features=" + strings.Join([]string{
		// A process that waits for the next site: without it, 4 or 16 tests side by side
		// take 13 % less time and the browser 5 MB less, an iframe of a new site 6 ms more.
		"SpareRendererForSitePerProcess",
		"AvoidUnnecessaryBeforeUnloadCheckSync", "DestroyProfileOnBrowserClose",
		"HttpsUpgrades", "HttpsFirstBalancedModeAutoEnable", // keep http:// as it is
		"LensOverlay", "MediaRouter", "PaintHolding", "SuppressFullscreenFromUnfocusedView",
		"ThirdPartyStoragePartitioning", "AvoidCorsURLLoaderRestartOnRedirect", "TcpPortRandomizationWin",
		"OptimizationHints", "NetworkTimeServiceQuerying", "AimEnabled", "PreconnectToSearch",
		// These ask a person for permission to reach a private address.
		"LocalNetworkAccessChecks", "LocalNetworkAccessChecksWebRTC",
		"Translate",
		// The page follows no link that it has followed in the last three seconds, as long as it
		// does not know that the first navigation is over. After a download it learns that late,
		// and on a busy machine 57 of 3,200 clicks did nothing.
		"IgnoreDuplicateNavs",
	}, ","),
	"--enable-features=CDPScreenshotNewSurface,SkipListAccountsWithoutGaiaCookies",
}

var headlessSwitches = []string{
	"--headless", "--hide-scrollbars", "--mute-audio",
	// Report a mouse, so that hover styles apply.
	"--blink-settings=primaryHoverType=2,availableHoverTypes=2,primaryPointerType=4,availablePointerTypes=4",
}

// Chromium reads only the last of each of these, so lists must be joined.
var listSwitches = map[string]string{
	"--disable-features":                    ",",
	"--enable-features":                     ",",
	"--disable-blink-features":              ",",
	"--enable-blink-features":               ",",
	"--blink-settings":                      ",",
	"--proxy-bypass-list":                   ";",
	"--host-resolver-rules":                 ",",
	"--js-flags":                            " ",
	"--force-fieldtrials":                   "/",
	"--ignore-certificate-errors-spki-list": ",",
}

// proxySwitches send everything through our proxy.
func proxySwitches(address string) []string {
	return []string{
		"--proxy-server=http://" + address,
		"--proxy-bypass-list=<-loopback>", // or loopback would skip the proxy
		// WebRTC resolves names itself, which tells them to the DNS server. The rule gives
		// each name an address that nothing can connect to. With the usual ~NOTFOUND,
		// Chromium asked the local network for a host of that name.
		"--host-resolver-rules=MAP * 255.255.255.255 , EXCLUDE 127.0.0.1",
		"--disable-quic",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--webrtc-ip-handling-policy=disable_non_proxied_udp",
	}
}

// Command builds the switches of the browser.
func (Kind) Command(o driver.LaunchOptions) ([]string, error) {
	args := slices.Clone(baseSwitches)
	if !o.Headed {
		args = append(args, headlessSwitches...)
	}
	if !o.Sandbox {
		args = append(args, "--no-sandbox")
	}
	for _, name := range o.Drop {
		before := len(args)
		args = slices.DeleteFunc(args, func(a string) bool { return switchName(a) == switchName(name) })
		if len(args) == before {
			return nil, fmt.Errorf("cannot leave out %s: it is no default switch, or the browser cannot be driven without it", name)
		}
	}
	var guards []string // names of switches that keep the browser behind the proxy
	if o.Proxy != "" {
		for _, a := range proxySwitches(o.Proxy) {
			args = append(args, a)
			guards = append(guards, switchName(a))
		}
		// An extension can set another proxy.
		guards = append(guards, "--no-proxy-server", "--load-extension", "--disable-extensions-except")
	}
	for _, a := range o.Args {
		name := switchName(a)
		switch {
		case name == "":
			return nil, fmt.Errorf("browser argument %q is not a switch", a)
		case name == "--user-data-dir", strings.HasPrefix(name, "--remote-debugging-"):
			return nil, fmt.Errorf("%s is set by saltimbanque", name)
		case o.Proxy != "" && (strings.HasPrefix(name, "--proxy-") || slices.Contains(guards, name)):
			return nil, fmt.Errorf("%s does not go together with Dialer or Proxy, which get every connection", name)
		}
		_, value, hasValue := strings.Cut(a, "=")
		if hasValue {
			name += "=" + value
		}
		args = append(args, name)
	}
	return append(mergeSwitches(args), "--user-data-dir="+o.Profile, "--no-startup-window", "--remote-debugging-pipe"), nil
}

// switchName returns the name of a switch, and nothing for another argument. Chromium
// takes one dash for two, and on Windows capital letters too.
func switchName(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	bare := strings.TrimLeft(name, "-")
	if bare == "" || bare == name {
		return ""
	}
	return "--" + strings.ToLower(bare)
}

// mergeSwitches joins repeated switches that hold a list, in place of the first one.
func mergeSwitches(args []string) []string {
	var out []string
	at := map[string]int{}
	for _, a := range args {
		name, value, _ := strings.Cut(a, "=")
		sep, isList := listSwitches[name]
		if i, seen := at[name]; isList && seen {
			if value != "" {
				out[i] += sep + value
			}
			continue
		}
		if isList {
			at[name] = len(out)
		}
		out = append(out, a)
	}
	return out
}
