package steps

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// Validate checks a script that was built in Go or read with json.Unmarshal. The
// error is of type Problems. Parse has already done this.
func (s *Script) Validate() error {
	v := &validator{decoder: newDecoder()}
	v.script(s)
	if len(v.problems) == 0 {
		return nil
	}
	for i := range v.problems {
		v.problems[i].Line, v.problems[i].Column = 0, 0
	}
	return v.problems
}

// validator checks values. It takes positions from the decoder that read them,
// and stays silent about values that the decoder has refused.
type validator struct {
	*decoder

	inputs map[string]bool
	asked  map[string]bool // names of values that the program gives
	base   string
	pages  map[string]bool // names given by opens so far
	saved  map[string]bool // names given by save_as so far
	images map[string]bool
}

// nearest is closest for a set of names. In a long list the search is too slow.
func nearest(got string, known map[string]bool) string {
	if len(known) > 100 {
		return ""
	}
	return closest(got, slices.Sorted(maps.Keys(known)))
}

func (v *validator) report(path, format string, args ...any) {
	v.reportAt(v.values, path, format, args...)
}

// reportKey points at the key, not at its value.
func (v *validator) reportKey(path, format string, args ...any) {
	v.reportAt(v.keys, path, format, args...)
}

func (v *validator) reportAt(positions map[string]position, path, format string, args ...any) {
	for p := path; p != ""; p = parentPath(p) {
		if v.failed[p] {
			return
		}
	}
	for p := path; ; p = parentPath(p) {
		if at, ok := positions[p]; ok {
			v.add(at, path, fmt.Sprintf(format, args...))
			return
		}
		if p == "" {
			v.add(position{1, 1}, path, fmt.Sprintf(format, args...))
			return
		}
		positions = v.values
	}
}

func parentPath(path string) string { return path[:max(0, strings.LastIndexAny(path, ".["))] }

func (v *validator) script(s *Script) {
	v.base = s.BaseURL
	v.inputs, v.pages, v.saved, v.images = map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	v.asked = map[string]bool{}
	v.fields(setFields(scriptFields, s), "")
	if len(s.Inputs) > maxItems {
		return // reported, and the names in the steps depend on it
	}
	for i, name := range s.Inputs {
		path := fmt.Sprintf("inputs[%d]", i)
		v.identifier(path, name)
		if v.inputs[name] {
			v.report(path, "input %s is declared twice", quote(name))
		}
		v.inputs[name] = true
	}
	if len(s.Steps) == 0 && !v.partial[""] {
		v.report("steps", `the script has no steps: write "steps:" and a list`)
	}
	if len(s.Steps) > maxItems {
		v.report("steps", "%s", tooMany(len(s.Steps)))
		return
	}
	for i := range s.Steps {
		if v.full() {
			return
		}
		v.step(&s.Steps[i], fmt.Sprintf("steps[%d]", i))
	}
}

func (v *validator) baseURL(path string, s *Script) {
	if !hasTemplate(s.BaseURL) {
		if err := checkBase(s.BaseURL); err != nil {
			v.report(path, "%s", asWritten(err, s.BaseURL))
		}
	}
}

func checkBase(base string) error {
	u, err := parseAddress("", base)
	if err != nil {
		return err
	}
	if u.Host == "" {
		return fmt.Errorf("%s has no host", quote(base))
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.RawFragment != "" {
		return errors.New("base_url ends with the host, as in https://shop.example: write the path in each address")
	}
	return nil
}

func within(n, low, high int) bool { return n >= low && n <= high }

// setField is a key that has a value, without the type that holds it.
type setField struct {
	name       string
	value      any
	enum       []string
	ident      bool
	min, max   int
	templates  bool
	comparison bool
	expression bool
	check      func(v *validator, path string) // can be nil
}

func setFields[T any](fields []field[T], from *T) []setField {
	var out []setField
	for _, f := range fields {
		if value := f.get(from); value != nil {
			set := setField{f.name, value, f.enum, f.ident, f.min, f.max, f.templates, f.comparison, f.expression, nil}
			if f.check != nil {
				set.check = func(v *validator, path string) { f.check(v, path, from) }
			}
			out = append(out, set)
		}
	}
	return out
}

// fields checks what the tables say about each key.
func (v *validator) fields(fields []setField, path string) {
	for _, f := range fields {
		child := strings.TrimPrefix(path+"."+f.name, ".")
		if f.check != nil {
			f.check(v, child)
		}
		switch value := f.value.(type) {
		case string:
			v.str(f, child, value)
		case int:
			if f.max != 0 && !within(value, f.min, f.max) {
				v.report(child, "%s goes from %d to %d, not %d", f.name, f.min, f.max, value)
			}
		case []string:
			if len(value) > maxItems {
				v.report(child, "%s", tooMany(len(value)))
				continue
			}
			for i, item := range value {
				if item == "" {
					v.report(fmt.Sprintf("%s[%d]", child, i), "the text is empty")
				}
				v.noTemplate(fmt.Sprintf("%s[%d]", child, i), f.name, item)
			}
		case *Text:
			v.text(child, value, f.comparison)
		case *Target:
			v.target(child, value)
		}
	}
}

func (v *validator) str(f setField, path, value string) {
	switch {
	case len(f.enum) > 0 && !slices.Contains(f.enum, value):
		v.report(path, "%s", unknownError(f.name, value, f.enum, wordsOf[f.name]))
	case f.expression:
		v.pattern(path, value)
	case f.templates:
		v.templates(path, value)
	case hasTemplate(value):
		v.noTemplate(path, f.name, value)
	case f.ident:
		v.identifier(path, value)
	default:
		v.utf8(path, value)
	}
}

func (v *validator) utf8(path, value string) {
	if !utf8.ValidString(value) {
		v.report(path, "the text is not valid UTF-8")
	}
}

func (v *validator) identifier(path, name string) {
	if !identifier.MatchString(name) {
		v.report(path, "%s is not a name: use letters, digits, _ and -, and start with a letter", quote(name))
	}
}

func (v *validator) noTemplate(path, what, value string) {
	v.utf8(path, value)
	if hasTemplate(value) {
		v.report(path, "%s cannot hold a {{template}}", what)
	}
}

func (v *validator) templates(path, value string) {
	v.utf8(path, value)
	_, err := expand(value, func(name string) (string, error) {
		return "", v.reference(name)
	})
	if err != nil {
		v.report(path, "%s", err)
	}
}

func (v *validator) reference(name string) error {
	if saved, ok := strings.CutPrefix(name, savedPrefix); ok {
		if !v.saved[saved] {
			if best := nearest(saved, v.saved); best != "" {
				return fmt.Errorf("no earlier step saves %s, did you mean {{steps.%s}}?", quote(saved), best)
			}
			return fmt.Errorf("no earlier step saves %s: a read step needs save_as: %s", quote(saved), saved)
		}
		return nil
	}
	if v.saved[name] && !v.inputs[name] {
		return fmt.Errorf("write {{steps.%s}} for the value that an earlier step saved, not {{%s}}", name, name)
	}
	if !v.asked[name] {
		v.asked[name] = true
		if len(v.asked) == maxItems+1 { // told once
			return fmt.Errorf("the file has more than %d different names in {{ }}", maxItems)
		}
	}
	// Names with a dot or a $ belong to the host program.
	if len(v.inputs) > 0 && identifier.MatchString(name) && !v.inputs[name] {
		if best := nearest(name, v.inputs); best != "" {
			return fmt.Errorf("{{%s}} is not in inputs, did you mean {{%s}}?", name, best)
		}
		return fmt.Errorf("{{%s}} is not in inputs: add it to the list", name)
	}
	return nil
}

func (v *validator) pattern(path, source string) {
	v.templates(path, source)
	plain, err := expand(source, func(string) (string, error) { return "x", nil })
	if err != nil {
		return
	}
	if err := checkPattern(plain); err != nil {
		v.report(path, "%s", err)
	}
}

func (v *validator) text(path string, t *Text, comparison bool) {
	set := 0
	for _, s := range []string{t.Is, t.Contains, t.Matches} {
		if s != "" {
			set++
		}
	}
	switch {
	case set == 0:
		v.report(path, "the text is empty")
	case set > 1:
		v.report(path, "set one of a text, contains and matches")
	case t.Contains != "" && !comparison:
		v.report(path, `contains is not for targets: write the text and add "exact: false"`)
	case t.Matches != "":
		v.pattern(path, t.Matches)
	default:
		v.templates(path, t.Is+t.Contains)
	}
}

func (v *validator) target(path string, t *Target) {
	if t.CSS != "" && strings.Contains(t.CSS, ">>") {
		v.report(path+".css", ">> is not CSS: use within to search inside an element")
	}
	v.fields(setFields(targetFields, t), path)
	var found []string
	for _, name := range finders {
		if targetKeyByName[name].get(t) != nil {
			found = append(found, name)
		}
	}
	switch {
	case len(found) == 0 && !v.partial[path]:
		v.report(path, "a target needs one of %s", strings.Join(finders, ", "))
	case len(found) > 1:
		v.reportKey(path+"."+found[1], "a target has one of %s, not both: use within or has_text to narrow it", strings.Join(found, " and "))
	}
	if t.Name != nil && t.Role == "" && !v.partial[path] {
		v.reportKey(path+".name", "name needs role, such as {role: button, name: Save}")
	}
	if t.Exact != nil && len(found) == 1 {
		v.exact(path, t, found[0])
	}
}

func (v *validator) exact(path string, t *Target, finder string) {
	matched := map[string]*Text{
		"role": t.Name, "label": t.Label, "placeholder": t.Placeholder, "text": t.Text, "alt": t.Alt, "title": t.Title,
	}[finder]
	if matched == nil {
		v.reportKey(path+".exact", "exact has no text to apply to")
	} else if matched.Matches != "" {
		v.reportKey(path+".exact", "exact is not for a pattern")
	}
}

func (v *validator) step(s *Step, path string) {
	if v.failed[path] {
		return
	}
	fields := setFields(stepFields, s)
	var found []string
	for _, f := range fields {
		if isVerb(f.name) {
			found = append(found, f.name)
		}
	}
	switch {
	case len(found) == 0:
		if !v.partial[path] {
			v.report(path, "a step needs a verb: %s", strings.Join(verbNames(), ", "))
		}
		return
	case len(found) > 1:
		v.reportKey(path+"."+found[1], "a step has one verb, this one has %s: start a new step with \"- \"", strings.Join(found, " and "))
		return
	}
	spec := s.spec()
	v.options(spec, fields, path)
	v.fields(fields, path)
	if spec.check != nil {
		spec.check(v, s, path)
	}
	v.names(s, path)
}

func (v *validator) options(spec verbSpec, fields []setField, path string) {
	var set []string
	wrong := false
	for _, f := range fields {
		if f.name == string(spec.name) {
			continue
		}
		set = append(set, f.name)
		if !slices.Contains(spec.options, f.name) {
			v.reportKey(path+"."+f.name, "%s", wrongOption(spec, f.name))
			wrong = true
		}
	}
	// What is missing was probably written as the wrong key.
	wrong = wrong || v.partial[path]
	verb := string(spec.name)
	for _, name := range spec.required {
		if !slices.Contains(set, name) && !wrong {
			v.report(path, "%s needs %s", verb, name)
		}
	}
	both := func(group []string) []string {
		return slices.DeleteFunc(slices.Clone(group), func(name string) bool { return !slices.Contains(set, name) })
	}
	if got := both(spec.oneOf); len(spec.oneOf) > 0 && len(got) != 1 && (len(got) > 0 || !wrong) {
		v.report(path, "%s needs one of %s", spec, strings.Join(spec.oneOf, ", "))
	}
	if got := both(spec.atMost); len(got) > 1 {
		v.reportKey(path+"."+got[1], "%s checks one thing, not %s: write two steps", verb, strings.Join(got, " and "))
	}
}

func wrongOption(spec verbSpec, option string) string {
	if spec.form != "" && slices.Contains(expectOptions, option) {
		return "expect: page checks url or title: for a text on the page write expect: {text: Welcome, exact: false}"
	}
	if advice := translate(option, spec.options, optionWords); advice != "" {
		return fmt.Sprintf("%s has no option %s%s", spec, option, advice)
	}
	var others []string
	for _, v := range verbs {
		if slices.Contains(v.options, option) {
			others = append(others, v.String())
		}
	}
	return fmt.Sprintf("%s has no option %s, it belongs to %s: %s accepts %s",
		spec, option, strings.Join(others, ", "), spec, strings.Join(spec.options, ", "))
}

func (v *validator) goTo(s *Step, path string) { v.address(path+".goto", s.Goto, false) }

func (v *validator) press(s *Step, path string) {
	if err := checkKey(s.Press); err != nil {
		v.report(path+".press", "%s", err)
	}
	if s.On == nil && (s.Within != nil || len(s.Frame) > 0) {
		v.report(path, "press uses within and frame only together with on")
	}
}

func (v *validator) upload(s *Step, path string) {
	for i, name := range s.Files {
		if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			v.report(fmt.Sprintf("%s.files[%d]", path, i), "%s is a path: files are names that the program running the script knows", quote(name))
		}
	}
}

// address checks what is known of an address before its templates have values.
// compared is true when the page address must be equal to it.
func (v *validator) address(path, address string, compared bool) {
	if strings.HasPrefix(address, "{{") {
		return
	}
	plain := func(s string) string {
		out, _ := expand(s, func(string) (string, error) { return "x", nil })
		return out
	}
	base := v.base
	if hasTemplate(base) || checkBase(base) != nil && base != "" {
		base = "http://base.example" // reported on its own, or known only later
	}
	u, err := parseAddress(base, plain(address))
	if err == nil && compared {
		err = checkHost(u)
	}
	if err != nil {
		v.report(path, "%s", asWritten(err, address))
	}
}

// asWritten adds the reason to the error of an address. It is only for an
// address from the file: see addressError.
func asWritten(err error, address string) string {
	if bad, ok := errors.AsType[*addressError](err); ok {
		return fmt.Sprintf("%s is not an address: %s", quote(address), bad.reason)
	}
	return err.Error()
}

func (v *validator) click(s *Step, path string) {
	if s.Count != nil && !within(*s.Count, 1, 3) {
		v.report(path+".count", "click takes a count from 1 to 3")
	}
	for i, m := range s.Modifiers {
		if !slices.Contains(modifiers, m) {
			v.report(fmt.Sprintf("%s.modifiers[%d]", path, i), "%s", unknownError("modifier", m, modifiers, keyWords))
		}
	}
	if s.Dialog != nil && s.Dialog.Text != nil {
		if !s.Dialog.Accept {
			v.report(path+".dialog", "only accept takes a text")
		}
		v.templates(path+".dialog", *s.Dialog.Text)
	}
	if s.Opens != "" && s.Downloads != "" {
		v.reportKey(path+".downloads", "a click opens a page or downloads a file, not both")
	}
	if !s.Optional {
		return
	}
	if s.TimeoutMS == 0 {
		v.reportKey(path+".optional", "optional needs timeout_ms: how long to look for the element")
	}
	if s.Dialog != nil || s.Opens != "" || s.Downloads != "" {
		v.reportKey(path+".optional", "a click with dialog, opens or downloads cannot be optional")
	}
}

func (v *validator) read(s *Step, path string) {
	if s.Matches == "" {
		return
	}
	plain, err := expand(s.Matches, func(string) (string, error) { return "x", nil })
	if err != nil || checkPattern(plain) != nil {
		return // reported with the field
	}
	if err := checkCapture(plain); err != nil {
		v.report(path+".matches", "%s", err)
	}
}

// names checks the names that steps give to each other, in order.
func (v *validator) names(s *Step, path string) {
	if len(s.Frame) > maxItems {
		v.report(path+".frame", "%s", tooMany(len(s.Frame)))
		return
	}
	for i := range s.Frame {
		if v.full() {
			return
		}
		child := path + ".frame"
		if _, isList := v.values[child+"[0]"]; isList || len(s.Frame) > 1 {
			child = fmt.Sprintf("%s[%d]", child, i)
		}
		v.target(child, &s.Frame[i])
	}
	if s.Page != "" && !v.pages[s.Page] {
		if best := nearest(s.Page, v.pages); best != "" {
			v.report(path+".page", "no earlier step opens page %s, did you mean %s?", quote(s.Page), best)
		} else {
			v.report(path+".page", "no earlier step opens page %s: the click that opens it needs opens: %s", quote(s.Page), s.Page)
		}
	}
	v.declare(v.pages, path+".opens", s.Opens)
	v.declare(v.saved, path+".save_as", s.SaveAs)
	v.declare(v.images, path+".screenshot", s.Screenshot)
	if s.Screenshot == failureImage {
		v.report(path+".screenshot", "%s is the name of the picture taken when a step fails: choose another one", failureImage)
	}
}

func (v *validator) declare(names map[string]bool, path, name string) {
	if name == "" {
		return
	}
	if names[name] {
		v.report(path, "%s is used twice: each name is given once", quote(name))
	}
	names[name] = true
}
