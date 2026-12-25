package steps

import (
	"context"
	"slices"

	"github.com/nanostack-dev/saltimbanque"
	"gopkg.in/yaml.v3"
)

// The tables are the single description of the format. The parser, the validator, Marshal,
// the JSON Schema and the runner all read them. A key that belongs to a feature is in the
// file of the feature: fields_context.go, fields_expect.go.

var (
	scriptFields []field[Script]
	stepFields   []field[Step]
	verbs        []verbSpec

	keyByName       map[string]*field[Step]
	targetKeyByName map[string]*field[Target]
	scriptKeyByName map[string]*field[Script]
)

// init puts the tables together, in the order of Marshal. They are not initialised where they
// are declared, because the functions in them read the tables.
func init() {
	scriptFields = slices.Concat(
		scriptNameFields,
		contextFields,
		scriptLimitFields,
	)
	stepFields = slices.Concat(
		actionFields,
		expectFields,
		readFields,
		placeFields,
	)
	verbs = slices.Concat(
		actionVerbs,
		expectVerbs,
		readVerbs,
	)
	keyByName, targetKeyByName, scriptKeyByName = index(stepFields), index(targetFields), index(scriptFields)
}

type object = map[string]any

// field describes one key of an object of type T.
type field[T any] struct {
	name, doc string
	schema    object
	enum      []string
	ident     bool   // a name made of letters, digits, _ and -
	min, max  int    // limits of a number; no limit when both are 0
	example   string // a name, for the message about a missing one
	templates bool   // {{name}} is allowed
	// expression marks a regular expression.
	expression bool
	// comparison marks a text that is compared with the page, so that contains
	// has a meaning.
	comparison bool

	set func(d *decoder, n *yaml.Node, path string, v *T)
	get func(v *T) any // nil when the key is not set
	// rewrite passes the texts to r. It is needed for a key with templates.
	rewrite func(r *rewriter, v *T)
	// check reports what the shape of the value does not say. It can be nil.
	check func(v *validator, path string, from *T)
}

func names[T any](fields []field[T]) []string {
	var out []string
	for _, f := range fields {
		out = append(out, f.name)
	}
	return out
}

func index[T any](fields []field[T]) map[string]*field[T] {
	m := make(map[string]*field[T], len(fields))
	for i := range fields {
		m[fields[i].name] = &fields[i]
	}
	return m
}

func (f field[T]) withEnum(values ...string) field[T] {
	f.enum = values
	f.schema = object{"enum": values}
	return f
}

func (f field[T]) withIdent(example string) field[T] {
	f.ident, f.example = true, example
	f.schema = object{"type": "string", "pattern": identifierPattern}
	return f
}

func (f field[T]) withPattern(pattern string) field[T] {
	f.schema = object{"type": "string", "pattern": pattern}
	return f
}

func (f field[T]) withRange(low, high int) field[T] {
	f.min, f.max = low, high
	f.schema = object{"type": "integer", "minimum": low, "maximum": high}
	return f
}

func (f field[T]) withItems(item object) field[T] {
	f.schema["items"] = item
	return f
}

func (f field[T]) withTemplates() field[T] {
	f.templates = true
	return f
}

func (f field[T]) withCheck(check func(v *validator, path string, from *T)) field[T] {
	f.check = check
	return f
}

// anyScalar accepts what a person writes without quotes: 007, true, 2026-12-24.
var anyScalar = object{"type": []string{"string", "number", "boolean"}}

func str[T any](name, doc string, at func(*T) *string) field[T] {
	return field[T]{
		name: name, doc: doc, schema: anyScalar,
		set:     func(d *decoder, n *yaml.Node, path string, v *T) { *at(v) = d.nonEmpty(n, path) },
		get:     func(v *T) any { return unlessZero(*at(v)) },
		rewrite: func(r *rewriter, v *T) { r.plain(at(v)) },
	}
}

func expression[T any](name, doc string, at func(*T) *string) field[T] {
	f := str(name, doc, at).withTemplates()
	f.expression = true
	f.rewrite = func(r *rewriter, v *T) { r.pattern(at(v)) }
	return f
}

func optionalStr[T any](name, doc string, at func(*T) **string) field[T] {
	return field[T]{
		name: name, doc: doc, schema: anyScalar,
		set: func(d *decoder, n *yaml.Node, path string, v *T) {
			s, _ := d.text(n, path)
			*at(v) = &s
		},
		get:     func(v *T) any { return deref(*at(v)) },
		rewrite: func(r *rewriter, v *T) { r.pointer(at(v)) },
	}
}

func number[T any](name, doc string, at func(*T) *int) field[T] {
	return field[T]{
		name: name, doc: doc, schema: object{"type": "integer"},
		set: func(d *decoder, n *yaml.Node, path string, v *T) { *at(v) = d.integer(n, path) },
		get: func(v *T) any { return unlessZero(*at(v)) },
	}
}

func optionalNumber[T any](name, doc string, at func(*T) **int) field[T] {
	return field[T]{
		name: name, doc: doc, schema: object{"type": "integer"},
		set: func(d *decoder, n *yaml.Node, path string, v *T) {
			i := d.integer(n, path)
			*at(v) = &i
		},
		get: func(v *T) any { return deref(*at(v)) },
	}
}

func flag[T any](name, doc string, at func(*T) *bool) field[T] {
	return field[T]{
		name: name, doc: doc, schema: object{"type": "boolean"},
		set: func(d *decoder, n *yaml.Node, path string, v *T) { *at(v) = d.boolean(n, path) },
		get: func(v *T) any { return unlessZero(*at(v)) },
	}
}

func list[T any](name, doc string, at func(*T) *[]string) field[T] {
	return field[T]{
		name: name, doc: doc, schema: object{"type": "array", "items": anyScalar, "minItems": 1, "maxItems": maxItems},
		set: func(d *decoder, n *yaml.Node, path string, v *T) { *at(v) = d.strings(n, path) },
		get: func(v *T) any {
			if len(*at(v)) == 0 {
				return nil
			}
			return *at(v)
		},
	}
}

func target[T any](name, doc string, at func(*T) **Target) field[T] {
	return field[T]{
		name: name, doc: doc, schema: ref("target"), templates: true,
		set:     func(d *decoder, n *yaml.Node, path string, v *T) { *at(v) = d.target(n, path) },
		get:     func(v *T) any { return unlessNil(*at(v)) },
		rewrite: func(r *rewriter, v *T) { r.target(at(v)) },
	}
}

func text[T any](name, doc, shape string, at func(*T) **Text) field[T] {
	return field[T]{
		name: name, doc: doc, schema: ref(shape), templates: true, comparison: shape == "comparison",
		set:     func(d *decoder, n *yaml.Node, path string, v *T) { *at(v) = d.comparison(n, path) },
		get:     func(v *T) any { return unlessNil(*at(v)) },
		rewrite: func(r *rewriter, v *T) { r.text(at(v)) },
	}
}

func ref(definition string) object { return object{"$ref": "#/definitions/" + definition} }

func unlessZero[V comparable](v V) any {
	var zero V
	if v == zero {
		return nil
	}
	return v
}

func deref[V any](p *V) any {
	if p == nil {
		return nil
	}
	return *p
}

func unlessNil[V any](p *V) any {
	if p == nil {
		return nil
	}
	return p
}

const maxTimeoutMS = 24 * 60 * 60 * 1000

var scriptNameFields = []field[Script]{
	str("name", "Name of the script, for reports.", func(s *Script) *string { return &s.Name }),
	str("base_url", "Scheme and host of the addresses in goto and url that start with /.", func(s *Script) *string { return &s.BaseURL }).withTemplates().withCheck((*validator).baseURL),
	str("browser", "Browser that the script is for. Without it, the script runs in every one.", func(s *Script) *string { return &s.Browser }).withEnum(string(saltimbanque.Chromium), "firefox", "webkit"),
}

var scriptLimitFields = []field[Script]{
	number("timeout_ms", "Time limit of the whole script, in milliseconds.", func(s *Script) *int { return &s.TimeoutMS }).withRange(1, maxTimeoutMS),
	list("inputs", "Names that the script may use as {{name}}.", func(s *Script) *[]string { return &s.Inputs }).withItems(object{"type": "string", "pattern": identifierPattern}),
}

var targetFields = []field[Target]{
	str("role", "ARIA role, such as button.", func(t *Target) *string { return &t.Role }).withEnum(roles...),
	text("name", "Accessible name, with role.", "pattern", func(t *Target) **Text { return &t.Name }),
	text("label", "Label of a form field.", "pattern", func(t *Target) **Text { return &t.Label }),
	text("placeholder", "Placeholder of a form field.", "pattern", func(t *Target) **Text { return &t.Placeholder }),
	text("text", "Text of the element.", "pattern", func(t *Target) **Text { return &t.Text }),
	str("testid", "Value of the data-testid attribute.", func(t *Target) *string { return &t.TestID }).withTemplates(),
	text("alt", "Alternative text of an image.", "pattern", func(t *Target) **Text { return &t.Alt }),
	text("title", "Value of the title attribute.", "pattern", func(t *Target) **Text { return &t.Title }),
	str("css", "CSS selector.", func(t *Target) *string { return &t.CSS }),
	{
		name: "exact", doc: "False accepts a part of the text, in any case. The default is true.",
		schema: object{"type": "boolean"},
		set: func(d *decoder, n *yaml.Node, path string, t *Target) {
			b := d.boolean(n, path)
			t.Exact = &b
		},
		get: func(t *Target) any { return deref(t.Exact) },
	},
	text("has_text", "Keep only elements that contain this text, in any case.", "pattern", func(t *Target) **Text { return &t.HasText }),
	optionalNumber("nth", "Pick one of several matches: 0 is the first, -1 the last.", func(t *Target) **int { return &t.Nth }).withRange(-1, 100000),
}

// finders are the target keys of which exactly one is set.
var finders = []string{"role", "label", "placeholder", "text", "testid", "alt", "title", "css"}

var actionFields = []field[Step]{
	str("goto", "Open an address and wait for the load event.", func(s *Step) *string { return &s.Goto }).withTemplates(),
	target("click", "Click an element.", func(s *Step) **Target { return &s.Click }),
	target("fill", "Replace the value of a field.", func(s *Step) **Target { return &s.Fill }),
	str("press", "Press a key or a chord, such as Enter or Control+A.", func(s *Step) *string { return &s.Press }),
	target("select", "Choose an option of a select element.", func(s *Step) **Target { return &s.Select }),
	target("check", "Turn a checkbox, radio button or switch on.", func(s *Step) **Target { return &s.Check }),
	target("uncheck", "Turn a checkbox or switch off.", func(s *Step) **Target { return &s.Uncheck }),
	target("hover", "Move the mouse over an element.", func(s *Step) **Target { return &s.Hover }),
	target("upload", "Choose files in a file field.", func(s *Step) **Target { return &s.Upload }),

	optionalStr("value", "Text to type, option value to select, or field value to expect.", func(s *Step) **string { return &s.Value }).withTemplates(),
	target("on", "Element that gets the key. The default is the focused element.", func(s *Step) **Target { return &s.On }),
	str("option", "Visible label of the option.", func(s *Step) *string { return &s.Option }).withTemplates(),
	optionalNumber("index", "Position of the option, from 0.", func(s *Step) **int { return &s.Index }).withRange(0, 100000),
	list("files", "Names of declared files, never paths.", func(s *Step) *[]string { return &s.Files }),

	str("button", "Mouse button. The default is left.", func(s *Step) *string { return &s.Button }).withEnum("left", "right", "middle"),
	optionalNumber("count", "Number of clicks, or number of elements to expect.", func(s *Step) **int { return &s.Count }).withRange(0, 100000),
	list("modifiers", "Keys to hold during the click.", func(s *Step) *[]string { return &s.Modifiers }).withItems(object{"enum": modifiers}),
	{
		name: "position", doc: "Point to click, from the top left corner of the element.",
		schema: object{
			"type": "object", "additionalProperties": false, "required": []string{"x", "y"},
			"properties": object{"x": object{"type": "number"}, "y": object{"type": "number"}},
		},
		set: func(d *decoder, n *yaml.Node, path string, s *Step) { s.Position = d.position(n, path) },
		get: func(s *Step) any { return deref(s.Position) },
		check: func(v *validator, path string, s *Step) {
			if !isPixels(s.Position.X) || !isPixels(s.Position.Y) {
				v.report(path, "x and y go from -%d to %d", maxPixels, maxPixels)
			}
		},
	},
	{
		name: "dialog", doc: "The click opens a dialog: accept it, dismiss it, or accept a prompt with a text.",
		schema: object{"oneOf": []object{
			{"enum": []string{"accept", "dismiss"}},
			{
				"type": "object", "additionalProperties": false, "required": []string{"accept"},
				"properties": object{"accept": object{"type": []string{"string", "number"}}},
			},
		}},
		templates: true,
		set:       func(d *decoder, n *yaml.Node, path string, s *Step) { s.Dialog = d.answer(n, path) },
		get:       func(s *Step) any { return deref(s.Dialog) },
		rewrite: func(r *rewriter, s *Step) {
			if s.Dialog != nil {
				answer := *s.Dialog
				r.pointer(&answer.Text)
				s.Dialog = &answer
			}
		},
	},
	str("opens", "The click opens a page: the name that later steps use as page.", func(s *Step) *string { return &s.Opens }).withIdent("receipt"),
	str("downloads", "The click downloads a file: its name in the result.", func(s *Step) *string { return &s.Downloads }).withIdent("report"),
	flag("optional", "Skip the click when it is not possible in time: the element is not there, disabled or covered.", func(s *Step) *bool { return &s.Optional }),
}

var readFields = []field[Step]{
	target("read", "Save the text of an element, or the value of a field.", func(s *Step) **Target { return &s.Read }),
	str("screenshot", "Take a picture of the page and give it this name.", func(s *Step) *string { return &s.Screenshot }).withIdent("paid"),

	str("save_as", "Name of the saved value, for {{steps.<name>}}.", func(s *Step) *string { return &s.SaveAs }).withIdent("orderId"),
	str("attribute", "Read this attribute, not the text.", func(s *Step) *string { return &s.Attribute }),
	flag("secret", "Hide the value in every report.", func(s *Step) *bool { return &s.Secret }),
}

// placeFields are for the steps of every feature.
var placeFields = []field[Step]{
	target("within", "Search only inside this element.", func(s *Step) **Target { return &s.Within }),
	{
		name: "frame", doc: "The iframe that holds the element, or a list from the outside in.",
		schema: object{"oneOf": []object{
			ref("target"),
			{"type": "array", "minItems": 1, "maxItems": maxItems, "items": ref("target")},
		}},
		templates: true,
		set:       func(d *decoder, n *yaml.Node, path string, s *Step) { s.Frame = d.frames(n, path) },
		get: func(s *Step) any {
			if len(s.Frame) == 0 {
				return nil
			}
			return s.Frame
		},
		rewrite: func(r *rewriter, s *Step) {
			s.Frame = slices.Clone(s.Frame)
			for i := range s.Frame {
				t := &s.Frame[i]
				r.target(&t)
				s.Frame[i] = *t
			}
		},
	},
	str("page", "Name of the page to use, given earlier by opens.", func(s *Step) *string { return &s.Page }).withIdent("receipt"),
	number("timeout_ms", "Time limit of the step, in milliseconds. The default is 30000, for expect 5000.", func(s *Step) *int { return &s.TimeoutMS }).withRange(1, maxTimeoutMS),
	str("name", "Label of the step in reports.", func(s *Step) *string { return &s.Name }).withTemplates(),
}

var modifiers = []string{"Alt", "Control", "ControlOrMeta", "Meta", "Shift"}

// verbSpec describes a verb, or a second form of it.
type verbSpec struct {
	name     Verb
	form     string // the value that makes it this form: "page" in "expect: page"
	options  []string
	required []string
	oneOf    []string // exactly one of these options
	atMost   []string // at most one of these options

	// looks marks a verb that only looks at the page, so no dialog and no page comes of it.
	looks bool
	// check reports what the tables do not say. It can be nil.
	check func(v *validator, s *Step, path string)
	do    func(r *runner, ctx context.Context, p page, a *action) error
}

func (v verbSpec) String() string {
	if v.form != "" {
		return string(v.name) + ": " + v.form
	}
	return string(v.name)
}

var (
	pageOptions    = []string{"page", "timeout_ms", "name"}
	elementOptions = append([]string{"within", "frame"}, pageOptions...)
	selectOptions  = []string{"option", "value", "index"}
)

var actionVerbs = []verbSpec{
	{name: Goto, options: pageOptions, check: (*validator).goTo, do: (*runner).open},
	{
		name: Click, options: join([]string{"button", "count", "modifiers", "position", "dialog", "opens", "downloads", "optional"}, elementOptions),
		check: (*validator).click, do: (*runner).click,
	},
	{name: Fill, options: join([]string{"value"}, elementOptions), required: []string{"value"}, do: (*runner).fill},
	{name: Press, options: join([]string{"on"}, elementOptions), check: (*validator).press, do: (*runner).press},
	{name: Select, options: join(selectOptions, elementOptions), oneOf: selectOptions, do: (*runner).choose},
	{name: Check, options: elementOptions, do: (*runner).setChecked},
	{name: Uncheck, options: elementOptions, do: (*runner).setChecked},
	{name: Hover, options: elementOptions, do: (*runner).hover},
	{name: Upload, options: join([]string{"files"}, elementOptions), required: []string{"files"}, check: (*validator).upload, do: (*runner).upload},
}

var readVerbs = []verbSpec{
	{
		name: Read, options: join([]string{"save_as", "attribute", "matches", "secret"}, elementOptions), required: []string{"save_as"},
		looks: true, check: (*validator).read, do: (*runner).read,
	},
	{name: Screenshot, options: pageOptions, looks: true, do: (*runner).screenshot},
}

func join(a, b []string) []string { return slices.Concat(a, b) }

func verbNames() []string {
	var out []string
	for _, v := range verbs {
		if v.form == "" {
			out = append(out, string(v.name))
		}
	}
	return out
}

func isVerb(key string) bool { return slices.Contains(verbNames(), key) }

// specOf returns the description of a verb with this value.
func specOf(verb Verb, value string) verbSpec {
	var found verbSpec
	for _, v := range verbs {
		if v.name == verb && (v.form == "" || v.form == value) {
			found = v // the form comes after the usual one
		}
	}
	return found
}

func (s *Step) spec() verbSpec {
	value := ""
	if s.Expect != nil && s.Expect.Page {
		value = "page"
	}
	return specOf(s.Verb(), value)
}
