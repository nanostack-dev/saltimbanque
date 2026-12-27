package steps

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// The key fail_on_page_errors: what a page did wrong by itself.

// FailOnPageErrors makes a step fail when a page has an error during it that no script has
// caught. A promise that was rejected, and that nobody handles, is one too. The zero value allows
// none.
type FailOnPageErrors struct {
	// Allow names errors that are expected. A plain text is the whole error, as the report shows
	// it: "TypeError: x is null".
	Allow []Text `json:"allow,omitempty"`
}

// UnmarshalJSON reads an object with the keys of fail_on_page_errors, or true.
func (f *FailOnPageErrors) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) {
		read := d.pageErrors(n, "")
		if read == nil {
			d.fail(n, "", "to accept all errors of pages, leave the key out")
			return
		}
		*f = *read
	})
}

// maxAllowed keeps the time short that each error costs.
const maxAllowed = 100

const pageErrorsUsage = `write true, or {allow: ["the text of an error"]}, not %s`

var pageErrorKeys = []field[FailOnPageErrors]{{
	name: "allow", doc: "Errors that are expected: the whole text, a part of it with contains, or a pattern with matches.",
	schema:    object{"type": "array", "minItems": 1, "maxItems": maxAllowed, "items": ref("comparison")},
	templates: true,
	set:       func(d *decoder, n *yaml.Node, path string, f *FailOnPageErrors) { f.Allow = d.comparisons(n, path) },
	get: func(f *FailOnPageErrors) any {
		if len(f.Allow) == 0 {
			return nil
		}
		return allowed(f.Allow)
	},
	rewrite: func(r *rewriter, f *FailOnPageErrors) {
		list := make([]Text, len(f.Allow))
		for i := range list {
			t := &f.Allow[i]
			r.text(&t)
			list[i] = *t
		}
		f.Allow = list
	},
	check: func(v *validator, path string, f *FailOnPageErrors) {
		if len(f.Allow) > maxAllowed {
			v.report(path, "the list has %d entries, the limit is %d: use a pattern for errors that are alike", len(f.Allow), maxAllowed)
			return
		}
		for i := range f.Allow {
			if child := fmt.Sprintf("%s[%d]", path, i); !v.partial[child] {
				v.text(child, &f.Allow[i], true)
			}
		}
	},
}}

// comparisons reads a list of texts and patterns.
func (d *decoder) comparisons(n *yaml.Node, path string) []Text {
	switch {
	case n.Kind != yaml.SequenceNode:
		d.fail(n, path, `want a list, such as ["TypeError: x is null", {contains: a part of the text}]`)
		return nil
	case len(n.Content) == 0:
		d.fail(n, path, "the list is empty")
		return nil
	}
	out := make([]Text, min(len(n.Content), maxAllowed+1)) // the validator refuses one more
	for i := range out {
		child := fmt.Sprintf("%s[%d]", path, i)
		d.at(n.Content[i], child)
		out[i] = *d.comparison(n.Content[i], child)
	}
	return out
}

var pageErrorWords = map[string]string{
	"ignore": "allow", "ignored": "allow", "except": "allow", "exclude": "allow", "expected": "allow", "skip": "allow", "allowed": "allow", "allowlist": "allow",
	"text": "allow", "contains": "allow", "matches": "allow", "pattern": "allow", "message": "allow",
}

// pageErrors reads true, false or the settings. It returns nil for false.
func (d *decoder) pageErrors(n *yaml.Node, path string) *FailOnPageErrors {
	f := &FailOnPageErrors{}
	switch {
	case n.Kind == yaml.MappingNode:
		d.mapping(n, path, vocabulary{what: "key", known: names(pageErrorKeys), words: pageErrorWords}, func(_ string, value *yaml.Node, path string) {
			pageErrorKeys[0].set(d, value, path, f)
		})
	case n.Kind != yaml.ScalarNode || isEmpty(n):
		d.fail(n, path, pageErrorsUsage, describe(n))
	case n.Value == "false":
		return nil
	case n.Value != "true":
		d.fail(n, path, pageErrorsUsage, quote(n.Value))
	}
	return f
}

var pageErrorFields = []field[Script]{{
	name: "fail_on_page_errors", doc: "Fail a step when a page has an error during it that no script has caught: true, or the errors to allow.",
	schema: object{"oneOf": []object{
		{"type": "boolean"},
		{"type": "object", "additionalProperties": false, "properties": properties(pageErrorKeys)},
	}},
	templates: true,
	set:       func(d *decoder, n *yaml.Node, path string, s *Script) { s.FailOnPageErrors = d.pageErrors(n, path) },
	get:       func(s *Script) any { return unlessNil(s.FailOnPageErrors) },
	rewrite: func(r *rewriter, s *Script) {
		if s.FailOnPageErrors != nil {
			f := *s.FailOnPageErrors
			pageErrorKeys[0].rewrite(r, &f)
			s.FailOnPageErrors = &f
		}
	},
	check: func(v *validator, path string, s *Script) {
		v.fields(setFields(pageErrorKeys, s.FailOnPageErrors), path)
	},
}}

func (f *FailOnPageErrors) flow() string {
	if len(f.Allow) == 0 {
		return "true"
	}
	return flowFields(pageErrorKeys, f)
}

// allowed is a list that writes itself in one line.
type allowed []Text

func (a allowed) flow() string {
	text := "["
	for i := range a {
		if i > 0 {
			text += ", "
		}
		text += flowValue(&a[i])
	}
	return text + "]"
}
