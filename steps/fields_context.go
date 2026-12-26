package steps

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the same answer on a machine without a time zone database

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/devices"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"gopkg.in/yaml.v3"
)

// The settings of the browser context.

var contextFields = []field[Script]{
	str("device", "Phone, tablet or desktop, such as Pixel 7 or iPhone 15 landscape.", func(s *Script) *string { return &s.Device }).withCheck(checkDevice),
	{
		name: "viewport", doc: "Page size, such as 1280x720, at most 25 million pixels.",
		schema: object{"type": "string", "pattern": "^[1-9][0-9]*x[1-9][0-9]*$"},
		set:    func(d *decoder, n *yaml.Node, path string, s *Script) { s.Viewport = d.viewport(n, path) },
		get:    func(s *Script) any { return deref(s.Viewport) },
		check:  checkViewport,
	},
	str("locale", "Browser language, such as fr-CA.", func(s *Script) *string { return &s.Locale }).withPattern(localePattern).withCheck(checkLocale),
	str("timezone", "Time zone, such as Europe/Paris.", func(s *Script) *string { return &s.Timezone }).withCheck(checkTimezone),
	str("color_scheme", "What prefers-color-scheme says, light without it.", func(s *Script) *string { return &s.ColorScheme }).
		withEnum("light", "dark", "no-preference"),
	{
		name: "geolocation", doc: "Where the device is, in degrees. It grants the permission to read it.",
		schema: object{
			"type": "object", "additionalProperties": false, "required": []string{"latitude", "longitude"},
			"properties": object{
				"latitude":  object{"type": "number", "minimum": -90, "maximum": 90},
				"longitude": object{"type": "number", "minimum": -180, "maximum": 180},
			},
		},
		set: func(d *decoder, n *yaml.Node, path string, s *Script) {
			latitude, longitude := d.pair(n, path, "latitude", "longitude", "write both numbers: {latitude: 48.85, longitude: 2.35}", "a number of degrees", isDegrees)
			s.Geolocation = &Geolocation{latitude, longitude}
		},
		get:   func(s *Script) any { return deref(s.Geolocation) },
		check: checkGeolocation,
	},
	list("permissions", "What pages may do without asking, such as notifications. A button that copies needs clipboard-write.", func(s *Script) *[]string { return &s.Permissions }).
		withItems(object{"enum": driver.Permissions}).withCheck(checkPermissions),
}

// ContextOptions returns the browser settings of the script, for
// Browser.NewPage or Browser.NewContext. Run itself cannot change them.
func (s *Script) ContextOptions() []saltimbanque.ContextOption {
	var out []saltimbanque.ContextOption
	if s.Device != "" {
		out = append(out, saltimbanque.Device(s.Device)) // first, because later options win
	}
	if s.Viewport != nil {
		out = append(out, saltimbanque.Viewport(s.Viewport.Width, s.Viewport.Height))
	}
	if s.Locale != "" {
		out = append(out, saltimbanque.Locale(s.Locale))
	}
	if s.Timezone != "" {
		out = append(out, saltimbanque.Timezone(s.Timezone))
	}
	if s.ColorScheme != "" {
		out = append(out, saltimbanque.ColorScheme(s.ColorScheme))
	}
	if s.Geolocation != nil {
		out = append(out, saltimbanque.WithGeolocation(saltimbanque.Geolocation{Latitude: s.Geolocation.Latitude, Longitude: s.Geolocation.Longitude}))
	}
	if len(s.Permissions) > 0 {
		out = append(out, saltimbanque.Permissions(s.Permissions...))
	}
	return out
}

// Geolocation is a position on earth, in degrees.
type Geolocation struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

func (g Geolocation) flow() string {
	return "{latitude: " + float(g.Latitude) + ", longitude: " + float(g.Longitude) + "}"
}

func isDegrees(f float64) bool { return f >= -180 && f <= 180 } // false for NaN

func checkGeolocation(v *validator, path string, s *Script) {
	switch g := s.Geolocation; {
	case !(g.Latitude >= -90 && g.Latitude <= 90):
		v.report(path, "a latitude goes from -90 to 90")
	case !isDegrees(g.Longitude):
		v.report(path, "a longitude goes from -180 to 180")
	}
}

func checkPermissions(v *validator, path string, s *Script) {
	for i, name := range s.Permissions {
		if !slices.Contains(driver.Permissions, name) {
			v.report(fmt.Sprintf("%s[%d]", path, i), "unknown permission %s, use one of %s", quote(name), strings.Join(driver.Permissions, ", "))
		}
	}
}

// Viewport is a page size, written 1280x720.
type Viewport struct{ Width, Height int }

func (v Viewport) String() string { return fmt.Sprintf("%dx%d", v.Width, v.Height) }

// MarshalJSON writes "1280x720".
func (v Viewport) MarshalJSON() ([]byte, error) { return json.Marshal(v.String()) }

// UnmarshalJSON reads "1280x720".
func (v *Viewport) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *v = *d.viewport(n, "") })
}

func parseViewport(s string) (Viewport, error) {
	w, h, ok := strings.Cut(s, "x")
	width, err1 := strconv.Atoi(w)
	height, err2 := strconv.Atoi(h)
	v := Viewport{width, height}
	// The comparison refuses forms such as +1280x0720.
	if !ok || err1 != nil || err2 != nil || v.String() != s {
		return Viewport{}, errors.New("write width x height, such as 1280x720")
	}
	return v, nil
}

const (
	maxPixels = 16384
	maxArea   = 25_000_000 // of a page on its screen, the limit of the engine
)

func checkViewport(v *validator, path string, s *Script) {
	size, scale := *s.Viewport, 1.0
	if d, err := devices.Find(s.Device); err == nil {
		scale = d.Scale
	}
	switch {
	case !within(size.Width, 1, maxPixels) || !within(size.Height, 1, maxPixels):
		v.report(path, "width and height go from 1 to %d", maxPixels)
	case float64(size.Width*size.Height)*scale*scale > maxArea:
		v.report(path, "%s has more than %d million pixels", size, maxArea/1_000_000)
	}
}

func checkDevice(v *validator, path string, s *Script) {
	if _, err := devices.Find(s.Device); err != nil {
		v.report(path, "%v", err)
	}
}

func checkLocale(v *validator, path string, s *Script) {
	if !locale.MatchString(s.Locale) {
		v.report(path, "%s is not a language: write a code such as fr or fr-CA", quote(s.Locale))
	}
}

func checkTimezone(v *validator, path string, s *Script) {
	if !isTimezone(s.Timezone) {
		v.report(path, "%s is not a time zone: write a region and a city, such as Europe/Paris", quote(s.Timezone))
	}
}

// localePattern is what Intl accepts in a page: language, script, region, variants
// and extensions. A language of 5 to 8 letters is allowed there, but none exists.
const localePattern = `^[A-Za-z]{2,3}(-[A-Za-z]{4})?(-([A-Za-z]{2}|[0-9]{3}))?` +
	`(-([A-Za-z0-9]{5,8}|[0-9][A-Za-z0-9]{3}))*(-[A-Za-z0-9](-[A-Za-z0-9]{2,8})+)*$`

var locale = regexp.MustCompile(localePattern)

// isTimezone also refuses files of the database of the machine that are not zones
// for the browser, such as posixrules. The name of a zone starts with a capital.
func isTimezone(name string) bool {
	_, err := time.LoadLocation(name)
	return err == nil && name != "Local" && name[0] >= 'A' && name[0] <= 'Z'
}
