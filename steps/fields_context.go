package steps

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the same answer on a machine without a time zone database

	"github.com/nanostack-dev/saltimbanque"
	"gopkg.in/yaml.v3"
)

// The settings of the browser context.

var contextFields = []field[Script]{
	{
		name: "viewport", doc: "Page size, such as 1280x720, at most 25 million pixels.",
		schema: object{"type": "string", "pattern": "^[1-9][0-9]*x[1-9][0-9]*$"},
		set:    func(d *decoder, n *yaml.Node, path string, s *Script) { s.Viewport = d.viewport(n, path) },
		get:    func(s *Script) any { return deref(s.Viewport) },
		check:  checkViewport,
	},
	str("locale", "Browser language, such as fr-CA.", func(s *Script) *string { return &s.Locale }).withPattern(localePattern).withCheck(checkLocale),
	str("timezone", "Time zone, such as Europe/Paris.", func(s *Script) *string { return &s.Timezone }).withCheck(checkTimezone),
}

// ContextOptions returns the browser settings of the script, for
// Browser.NewPage or Browser.NewContext. Run itself cannot change them.
func (s *Script) ContextOptions() []saltimbanque.ContextOption {
	var out []saltimbanque.ContextOption
	if s.Viewport != nil {
		out = append(out, saltimbanque.Viewport(s.Viewport.Width, s.Viewport.Height))
	}
	if s.Locale != "" {
		out = append(out, saltimbanque.Locale(s.Locale))
	}
	if s.Timezone != "" {
		out = append(out, saltimbanque.Timezone(s.Timezone))
	}
	return out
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
	maxArea   = 25_000_000 // of a page, the limit of the engine
)

func checkViewport(v *validator, path string, s *Script) {
	size := *s.Viewport
	switch {
	case !within(size.Width, 1, maxPixels) || !within(size.Height, 1, maxPixels):
		v.report(path, "width and height go from 1 to %d", maxPixels)
	case size.Width*size.Height > maxArea:
		v.report(path, "%s has more than %d million pixels", size, maxArea/1_000_000)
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
