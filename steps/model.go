package steps

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Script is a list of steps and the browser settings they need.
type Script struct {
	Name    string `json:"name,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
	Browser string `json:"browser,omitempty"` // chromium, firefox or webkit; empty for any
	// Device is a phone, a tablet or a desktop, such as Pixel 7. Viewport wins over its size.
	Device      string    `json:"device,omitempty"`
	Viewport    *Viewport `json:"viewport,omitempty"`
	Locale      string    `json:"locale,omitempty"`
	Timezone    string    `json:"timezone,omitempty"`
	ColorScheme string    `json:"color_scheme,omitempty"` // light, dark or no-preference
	// Geolocation is where the device is. Pages may ask for it without a grant.
	Geolocation *Geolocation `json:"geolocation,omitempty"`
	Permissions []string     `json:"permissions,omitempty"` // that pages have, such as clipboard-write
	// Clock is the time that pages see at the first step, such as 2026-12-24T09:00:00Z. From
	// there it runs on. It stays in the pages after Run.
	Clock string `json:"clock,omitempty"`
	// HTTPCredentials are in force from the first step to the end.
	HTTPCredentials *HTTPCredentials `json:"http_credentials,omitempty"`
	// Mocks are in force from the first step to the end.
	Mocks []Mock `json:"mocks,omitempty"`
	// Video asks for a recording of the run.
	Video *Video `json:"video,omitempty"`
	// FailOnPageErrors makes the errors of the pages count. When nil, nothing tells of them.
	FailOnPageErrors *FailOnPageErrors `json:"fail_on_page_errors,omitempty"`
	// TimeoutMS bounds the whole script.
	TimeoutMS int `json:"timeout_ms,omitempty"`
	// Inputs declares the names that {{name}} may use. Without it, any name is
	// passed to Options.Resolve.
	Inputs []string `json:"inputs,omitempty"`
	// Overlays are closed when they come over a page, before any action or check.
	Overlays []Overlay `json:"overlays,omitempty"`
	Steps    []Step    `json:"steps"`
}

// Overlay is something that can come over the page at any time, such as a cookie banner.
type Overlay struct {
	When  *Target `json:"when"`  // the element that shows that it is there
	Click *Target `json:"click"` // what closes it
	Frame Frames  `json:"frame,omitempty"`
}

// Step is one action or check. Exactly one verb field is set; the other fields
// are options, and each verb accepts only some of them.
type Step struct {
	// Verbs.
	Goto       string   `json:"goto,omitempty"`
	Click      *Target  `json:"click,omitempty"`
	Fill       *Target  `json:"fill,omitempty"`
	Press      string   `json:"press,omitempty"`
	Select     *Target  `json:"select,omitempty"`
	Check      *Target  `json:"check,omitempty"`
	Uncheck    *Target  `json:"uncheck,omitempty"`
	Hover      *Target  `json:"hover,omitempty"`
	Drag       *Target  `json:"drag,omitempty"`
	Upload     *Target  `json:"upload,omitempty"`
	Expect     *Subject `json:"expect,omitempty"`
	Read       *Target  `json:"read,omitempty"`
	Screenshot string   `json:"screenshot,omitempty"`
	Mock       *Mock    `json:"mock,omitempty"`

	Clock *ClockChange `json:"clock,omitempty"`
	Go    Direction    `json:"go,omitempty"` // Back or Forward in the history of the page

	// Value is the text of fill, the option value of select, or the field value
	// that expect wants. An empty string clears a field.
	Value  *string  `json:"value,omitempty"`
	On     *Target  `json:"on,omitempty"`     // press: the element to focus first
	Option string   `json:"option,omitempty"` // select: the visible label
	Index  *int     `json:"index,omitempty"`  // select: position, from 0
	Files  []string `json:"files,omitempty"`  // upload: names given to Options.OpenFile

	To *Target   `json:"to,omitempty"` // drag: the element to drop on
	By *Position `json:"by,omitempty"` // drag: how far, in pixels

	Button    string    `json:"button,omitempty"` // click: left, right or middle
	Count     *int      `json:"count,omitempty"`  // click: number of clicks; expect: number of elements
	Modifiers []string  `json:"modifiers,omitempty"`
	Position  *Position `json:"position,omitempty"`
	Dialog    *Answer   `json:"dialog,omitempty"`    // click opens a dialog: how to answer it
	Opens     string    `json:"opens,omitempty"`     // click opens a page: the name later steps use
	Downloads string    `json:"downloads,omitempty"` // click downloads a file: its name in the result
	Optional  bool      `json:"optional,omitempty"`

	// Responds is an answer of the server that click, press, drag, goto or go causes.
	Responds *Response `json:"responds,omitempty"`

	State    State   `json:"state,omitempty"`
	Text     *string `json:"text,omitempty"`     // expect: the whole text
	Contains string  `json:"contains,omitempty"` // expect: a part of the text
	Matches  string  `json:"matches,omitempty"`  // expect, read: a regular expression
	URL      *Text   `json:"url,omitempty"`      // expect page
	Title    *Text   `json:"title,omitempty"`    // expect page
	Aria     string  `json:"aria,omitempty"`     // expect: the accessible content, as in ToMatchAriaSnapshot

	SaveAs    string `json:"save_as,omitempty"`   // read: later steps use {{steps.<name>}}
	Attribute string `json:"attribute,omitempty"` // read: an attribute, not the text
	Secret    bool   `json:"secret,omitempty"`    // read: hide the value in every report

	Within    *Target `json:"within,omitempty"`
	Frame     Frames  `json:"frame,omitempty"`
	Page      string  `json:"page,omitempty"` // a name that an earlier step gave with opens
	TimeoutMS int     `json:"timeout_ms,omitempty"`
	Name      string  `json:"name,omitempty"` // label in reports
}

// Target finds one element. Exactly one of Role, Label, Placeholder, Text,
// TestID, Alt, Title and CSS is set.
type Target struct {
	Role        string `json:"role,omitempty"`
	Name        *Text  `json:"name,omitempty"` // accessible name, with Role
	Label       *Text  `json:"label,omitempty"`
	Placeholder *Text  `json:"placeholder,omitempty"`
	Text        *Text  `json:"text,omitempty"`
	TestID      string `json:"testid,omitempty"`
	Alt         *Text  `json:"alt,omitempty"`
	Title       *Text  `json:"title,omitempty"`
	CSS         string `json:"css,omitempty"`

	// Exact is true when nil: the whole text, with case. False accepts a part
	// of the text in any case.
	Exact   *bool `json:"exact,omitempty"`
	HasText *Text `json:"has_text,omitempty"` // keep elements that contain this text
	Nth     *int  `json:"nth,omitempty"`      // 0 is the first match, -1 the last
}

// Text is a plain text, or a pattern when Matches or Contains is set. In JSON
// and YAML a plain text is a string, a pattern an object.
type Text struct {
	Is       string
	Contains string
	Matches  string // JavaScript regular expression
}

// Subject is what expect checks: the page or an element.
type Subject struct {
	Page   bool
	Target *Target
}

// Frames is the path of iframes to an element, outermost first.
type Frames []Target

// Answer says how to answer a dialog.
type Answer struct {
	Accept bool
	Text   *string // answer to a prompt, only with Accept
}

// Position is a point relative to the padding box of an element, or the way of a drag.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// State is a condition of an element.
type State string

// States that expect accepts. Visible is the default.
const (
	Visible   State = "visible"
	Hidden    State = "hidden"
	Enabled   State = "enabled"
	Disabled  State = "disabled"
	Checked   State = "checked"
	Unchecked State = "unchecked"
	Focused   State = "focused"
)

// Verb names the action of a step.
type Verb string

// The verbs.
const (
	Goto       Verb = "goto"
	Click      Verb = "click"
	Fill       Verb = "fill"
	Press      Verb = "press"
	Select     Verb = "select"
	Check      Verb = "check"
	Uncheck    Verb = "uncheck"
	Hover      Verb = "hover"
	Drag       Verb = "drag"
	Upload     Verb = "upload"
	Expect     Verb = "expect"
	Read       Verb = "read"
	Screenshot Verb = "screenshot"
	Clock      Verb = "clock"
	SetMock    Verb = "mock"
	Go         Verb = "go"
)

// Is builds a plain text.
func Is(s string) *Text { return &Text{Is: s} }

// Verb returns the verb of the step, or "" when none is set.
func (s *Step) Verb() Verb {
	for _, v := range verbs {
		if keyByName[string(v.name)].get(s) != nil {
			return v.name
		}
	}
	return ""
}

// target returns the element of the step, or nil.
func (s *Step) target() *Target {
	if f := keyByName[string(s.Verb())]; f != nil {
		switch value := f.get(s).(type) {
		case *Target:
			return value
		case *Subject:
			return value.Target
		}
	}
	return s.On
}

// Subject returns what the step acts on, as it is written in YAML, with the row,
// iframe and page that hold it.
func (s *Step) Subject() string {
	var b strings.Builder
	if f := keyByName[string(s.Verb())]; f != nil {
		switch value := f.get(s).(type) {
		case string:
			b.WriteString(value)
		case fmt.Stringer:
			b.WriteString(value.String())
		}
	}
	if s.On != nil {
		b.WriteString(" on " + s.On.String())
	}
	if s.To != nil {
		b.WriteString(" to " + s.To.String())
	}
	if s.By != nil {
		fmt.Fprintf(&b, " by %g, %g", s.By.X, s.By.Y)
	}
	if s.URL != nil {
		b.WriteString(" url " + flowValue(s.URL))
	}
	if s.Title != nil {
		b.WriteString(" title " + flowValue(s.Title))
	}
	if s.Within != nil {
		b.WriteString(" within " + s.Within.String())
	}
	for i := len(s.Frame) - 1; i >= 0; i-- {
		b.WriteString(" in frame " + s.Frame[i].String())
	}
	if s.Page != "" {
		b.WriteString(" on page " + s.Page)
	}
	return b.String()
}

// MarshalJSON writes a plain text as a string.
func (t Text) MarshalJSON() ([]byte, error) {
	switch {
	case t.Matches != "":
		return json.Marshal(map[string]string{"matches": t.Matches})
	case t.Contains != "":
		return json.Marshal(map[string]string{"contains": t.Contains})
	}
	return json.Marshal(t.Is)
}

// The UnmarshalJSON methods use the decoder of Parse, so that a mistake in JSON
// is refused as it is in YAML. The type of the error is Problems.

// UnmarshalJSON refuses unknown keys, empty texts and null. Call Validate for
// everything else that Parse checks.
func (s *Script) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *s = *d.script(n) })
}

// UnmarshalJSON reads one step.
func (s *Step) UnmarshalJSON(data []byte) error {
	*s = Step{}
	return readJSON(data, func(d *decoder, n *yaml.Node) { d.step(n, "", s) })
}

// UnmarshalJSON reads a string, {"matches": ...} or {"contains": ...}.
func (t *Text) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *t = *d.comparison(n, "") })
}

// UnmarshalJSON reads the object form or the short form, such as
// "button \"Save\"".
func (t *Target) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *t = *d.target(n, "") })
}

func (s *Subject) String() string {
	if s.Page {
		return "page"
	}
	return s.Target.String()
}

// MarshalJSON writes "page" or the target.
func (s Subject) MarshalJSON() ([]byte, error) {
	if s.Page {
		return []byte(`"page"`), nil
	}
	return json.Marshal(s.Target)
}

// UnmarshalJSON reads "page" or a target.
func (s *Subject) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *s = *d.subject(n, "") })
}

// MarshalJSON writes a single frame without a list.
func (f Frames) MarshalJSON() ([]byte, error) {
	if len(f) == 1 {
		return json.Marshal(f[0])
	}
	return json.Marshal([]Target(f))
}

// UnmarshalJSON reads one target or a list of targets.
func (f *Frames) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *f = d.frames(n, "") })
}

// MarshalJSON writes "accept", "dismiss" or {"accept": "text"}.
func (a Answer) MarshalJSON() ([]byte, error) {
	switch {
	case a.Accept && a.Text != nil:
		return json.Marshal(map[string]string{"accept": *a.Text})
	case a.Accept:
		return []byte(`"accept"`), nil
	}
	return []byte(`"dismiss"`), nil
}

// UnmarshalJSON reads "accept", "dismiss" or {"accept": "text"}.
func (a *Answer) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *a = *d.answer(n, "") })
}
