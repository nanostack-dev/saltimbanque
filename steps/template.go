package steps

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const identifierPattern = `^[A-Za-z_][A-Za-z0-9_-]*$`

var identifier = regexp.MustCompile(identifierPattern)

// savedPrefix marks a value that an earlier read step saved.
const savedPrefix = "steps."

// maxText is the size in bytes of the longest text that a step may read or use. The
// page writes the values, and a script can use one of them thousands of times.
const maxText = 1 << 20

// maxStep is the same for all texts of a step, because a list of frames has no end.
const maxStep = 4 << 20

// expand replaces each {{name}} of s. It calls value with the name, without
// spaces around it.
func expand(s string, value func(name string) (string, error)) (string, error) {
	var b strings.Builder
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		end := strings.Index(s[start:], "}}")
		if end < 0 {
			return "", errors.New("{{ has no closing }}")
		}
		name := strings.TrimSpace(s[start+2 : start+end])
		if name == "" || strings.ContainsAny(name, "{}\n") {
			return "", fmt.Errorf("%s is not a name: write {{name}}", quote(s[start:start+end+2]))
		}
		text, err := value(name)
		if err != nil {
			return "", err
		}
		if b.Len()+start+len(text) > maxText {
			return "", fmt.Errorf("the text is longer than 1 MiB once {{%s}} has its value", name)
		}
		b.WriteString(s[:start])
		b.WriteString(text)
		s = s[start+end+2:]
	}
}

func hasTemplate(s string) bool { return strings.Contains(s, "{{") }

// rewrite returns a copy of the step in which fn has replaced every text that
// may hold templates. pattern is true for a regular expression.
func rewrite(s Step, fn func(text string, pattern bool) (string, error)) (Step, error) {
	r := &rewriter{fn: fn}
	for _, f := range stepFields {
		if f.templates {
			f.rewrite(r, &s)
		}
	}
	return s, r.err
}

type rewriter struct {
	fn  func(text string, pattern bool) (string, error)
	err error
}

func (r *rewriter) apply(s *string, pattern bool) {
	if r.err != nil || *s == "" {
		return
	}
	text, err := r.fn(*s, pattern)
	if err == nil && (text == "" || !pattern && strings.TrimFunc(text, isBlank) == "") {
		// An empty name would match any element, and so would one of white space, which
		// the browser leaves out.
		err = fmt.Errorf("%s is empty once the names have values", quote(*s))
	}
	if err != nil {
		r.err = err
		return
	}
	*s = text
}

// isBlank reports whether a person sees nothing of the character.
func isBlank(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\u00ad\u200b\ufeff", r) }

func (r *rewriter) plain(s *string)   { r.apply(s, false) }
func (r *rewriter) pattern(s *string) { r.apply(s, true) }

func (r *rewriter) pointer(s **string) {
	if *s == nil || r.err != nil {
		return
	}
	text, err := r.fn(**s, false) // an empty value is allowed here
	*s, r.err = &text, err
}

func (r *rewriter) text(t **Text) {
	if *t != nil {
		c := **t
		r.plain(&c.Is)
		r.plain(&c.Contains)
		r.pattern(&c.Matches)
		*t = &c
	}
}

func (r *rewriter) target(t **Target) {
	if *t == nil {
		return
	}
	c := **t
	r.plain(&c.TestID)
	for _, text := range []**Text{&c.Name, &c.Label, &c.Placeholder, &c.Text, &c.Alt, &c.Title, &c.HasText} {
		r.text(text)
	}
	*t = &c
}

// References lists the names that the script asks Options.Resolve for, in order,
// each once. Names that start with "steps." are values that the script reads.
func (s *Script) References() []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) (string, error) { //nolint:unparam // the signature that expand asks for
		if !strings.HasPrefix(name, savedPrefix) && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		return "", nil
	}
	look := func(text string, _ bool) (string, error) {
		_, _ = expand(text, add)
		return text, nil
	}
	top := *s
	for _, f := range scriptFields {
		if f.templates {
			f.rewrite(&rewriter{fn: look}, &top)
		}
	}
	for _, step := range s.Steps {
		_, _ = rewrite(step, look)
	}
	return out
}
