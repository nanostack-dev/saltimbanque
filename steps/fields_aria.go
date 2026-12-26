package steps

import "github.com/nanostack-dev/saltimbanque/internal/aria"

// The option aria of expect: what assistive technology gets, as a list.

var ariaFields = []field[Step]{ariaField()}

func ariaField() field[Step] {
	f := str("aria", "What must be there for a screen reader: a list of roles, names and texts, as YAML in a block after |.", func(s *Step) *string { return &s.Aria })
	f.templates = true
	f.rewrite = func(r *rewriter, s *Step) {
		if s.Aria == "" || r.err != nil {
			return
		}
		template, err := aria.Parse(s.Aria)
		if err != nil {
			return // the validator tells
		}
		// Each text by itself, or a quote or a line break in a value would change the list.
		s.Aria, r.err = template.Expand(func(text string, isPattern bool) (string, error) {
			r.apply(&text, isPattern)
			return text, r.err
		})
	}
	f.check = func(v *validator, path string, s *Step) {
		template, err := aria.Parse(s.Aria)
		if err != nil {
			v.report(path, "in the list: %s", err)
			return
		}
		for _, pattern := range template.Patterns {
			v.pattern(path, pattern)
		}
	}
	return f
}
