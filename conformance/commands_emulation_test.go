package conformance

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	flag := func(option func() saltimbanque.ContextOption) func(string) saltimbanque.ContextOption {
		return func(string) saltimbanque.ContextOption { return option() }
	}
	media := func(option func(string) saltimbanque.MediaOption) func(string) saltimbanque.ContextOption {
		return func(v string) saltimbanque.ContextOption { return option(v) }
	}
	register(area{options: map[string]func(string) saltimbanque.ContextOption{
		"device":      saltimbanque.Device,
		"screen":      func(size string) saltimbanque.ContextOption { return saltimbanque.Screen(parseSize(size)) },
		"scale":       func(v string) saltimbanque.ContextOption { return saltimbanque.DeviceScaleFactor(atof(v)) },
		"mobile":      flag(saltimbanque.Mobile),
		"touch":       flag(saltimbanque.Touch),
		"noviewport":  flag(saltimbanque.NoViewport),
		"color":       media(saltimbanque.ColorScheme),
		"motion":      media(saltimbanque.ReducedMotion),
		"colors":      media(saltimbanque.ForcedColors),
		"contrast":    media(saltimbanque.Contrast),
		"locale":      saltimbanque.Locale,
		"timezone":    saltimbanque.Timezone,
		"agent":       func(v string) saltimbanque.ContextOption { return saltimbanque.UserAgent(v) },
		"headers":     func(v string) saltimbanque.ContextOption { return saltimbanque.Headers(readHeaders(v)) },
		"permissions": func(v string) saltimbanque.ContextOption { return saltimbanque.Permissions(strings.Split(v, ",")...) },
		"position":    func(v string) saltimbanque.ContextOption { return saltimbanque.WithGeolocation(readPosition(v)) },
		"offline":     flag(saltimbanque.Offline),
		"csp":         flag(saltimbanque.BypassCSP),
		"noscript":    flag(saltimbanque.NoJavaScript),
		"noworkers":   flag(saltimbanque.BlockServiceWorkers),
		"navigation": func(v string) saltimbanque.ContextOption {
			limit, err := time.ParseDuration(v)
			check(err)
			return saltimbanque.NavigationTimeout(limit)
		},
	}, commands: map[string]func(*runner, *args){
		// open OPTIONS: a new context with a page, in place of the one of the case
		"open": func(r *runner, a *args) { r.openContext(a.options()) },
		// viewport WIDTHxHEIGHT, and viewport-size, which compares; 0x0 is that of the window
		"viewport": func(r *runner, a *args) {
			width, height := parseSize(a.next())
			check(r.page.SetViewport(r.ctx, width, height))
		},
		"viewport-size": func(r *runner, a *args) {
			width, height := parseSize(a.next())
			w, h := r.page.ViewportSize()
			equal([]int{w, h}, []int{width, height})
		},
		// media [type=] [color=] [motion=] [colors=] [contrast=]; an empty value ends the emulation
		"media": func(r *runner, a *args) {
			o := a.options().only("type", "color", "motion", "colors", "contrast")
			var opts []saltimbanque.MediaOption
			for name, option := range map[string]func(string) saltimbanque.MediaOption{
				"type": saltimbanque.MediaType, "color": saltimbanque.ColorScheme, "motion": saltimbanque.ReducedMotion,
				"colors": saltimbanque.ForcedColors, "contrast": saltimbanque.Contrast,
			} {
				if o.has(name) {
					opts = append(opts, option(o.get(name)))
				}
			}
			check(r.page.EmulateMedia(r.ctx, opts...))
		},
		// matches true|false QUERY: a media query
		"matches": func(r *runner, a *args) {
			want := a.next()
			var got bool
			check(r.page.Evaluate(r.ctx, "q => matchMedia(q).matches", &got, a.rest()))
			equal(got, want == "true")
		},
		// set-headers page|context JSON
		"set-headers": func(r *runner, a *args) {
			if a.next() == "page" {
				check(r.page.SetHeaders(r.ctx, readHeaders(a.next())))
				return
			}
			check(r.context.SetHeaders(r.ctx, readHeaders(a.next())))
		},
		// grant NAME,... [ORIGIN], where "" is no name; and revoke, which takes back all
		"grant": func(r *runner, a *args) {
			names := strings.FieldsFunc(unquote(a.next()), func(c rune) bool { return c == ',' })
			var origins []string
			if !a.empty() {
				origins = []string{a.next()}
			}
			check(r.context.GrantPermissions(r.ctx, names, origins...))
		},
		"revoke": func(r *runner, _ *args) { check(r.context.ClearPermissions(r.ctx)) },
		// position LATITUDE,LONGITUDE | none
		"position": func(r *runner, a *args) {
			if where := a.next(); where != "none" {
				check(r.context.SetGeolocation(r.ctx, readPosition(where)))
				return
			}
			check(r.context.ClearGeolocation(r.ctx))
		},
		// offline true|false
		"offline": func(r *runner, a *args) { check(r.context.SetOffline(r.ctx, a.next() == "true")) },
		// wheel DX DY, where the mouse is
		"wheel": func(r *runner, a *args) {
			dx, dy := atof(a.next()), atof(a.next())
			check(r.page.Mouse().Wheel(r.ctx, dx, dy))
		},
		// sent PATH JSON: headers of the last request that the server got for the path
		"sent": func(r *runner, a *args) {
			path := a.next()
			want := parseJSON(a.next()).(map[string]any)
			check(r.server.WaitRequest(r.ctx, path))
			got := map[string]any{}
			for name := range want {
				got[name] = nil
				if values := r.server.Sent(path).Values(name); len(values) > 0 {
					got[name] = strings.Join(values, ", ")
				}
			}
			equal(got, want)
		},
	}, native: map[string]func(*testing.T){}})
}

func atof(s string) float64 {
	n, err := strconv.ParseFloat(s, 64)
	check(err)
	return n
}

func readPosition(text string) saltimbanque.Geolocation {
	latitude, longitude, _ := strings.Cut(text, ",")
	return saltimbanque.Geolocation{Latitude: atof(latitude), Longitude: atof(longitude)}
}

func readHeaders(text string) http.Header {
	var plain map[string]string
	check(json.Unmarshal([]byte(text), &plain))
	h := http.Header{}
	for name, value := range plain {
		h[name] = []string{value}
	}
	return h
}
