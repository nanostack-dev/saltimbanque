package steps

import "fmt"

// Warnings finds what a script may do and what is probably not meant. The Line of each is 0. See
// the function Warnings for a file.
//
// Today it knows one: a check for "nothing there" right after goto or go, which passes while the
// page is still empty.
func (s *Script) Warnings() Problems { return s.warnings(newDecoder()) }

// Warnings is Script.Warnings for a file in YAML or JSON, with lines and columns. For one that
// Parse refuses it returns nil.
func Warnings(data []byte) Problems {
	if script, d, err := parseFile(data); err == nil {
		return script.warnings(d)
	}
	return nil
}

func (s *Script) warnings(d *decoder) (found Problems) {
	empty := map[string]Verb{} // pages that nobody has seen anything of since goto or go, by name
	for i := range s.Steps {
		step := &s.Steps[i]
		switch verb := step.Verb(); {
		case verb == Goto, verb == Go:
			empty[step.Page] = verb
		case step.expectsNothing():
			came := empty[step.Page]
			if came == "" {
				continue
			}
			delete(empty, step.Page) // one warning is enough
			key := "count"
			if step.State == Hidden {
				key = "state"
			}
			path := fmt.Sprintf("steps[%d].%s", i, key)
			at := d.values[path]
			found = append(found, Problem{Path: path, Line: at.line, Column: at.column, Message: fmt.Sprintf("this also passes while the page is still empty after %s: ", came) +
				"first expect something that the page shows when it is ready"})
		case step.seesNothing():
		default:
			delete(empty, step.Page)
		}
	}
	return found
}

func (s *Step) expectsNothing() bool {
	return s.Expect != nil && !s.Expect.Page && (s.State == Hidden || s.Count != nil && *s.Count == 0)
}

// seesNothing reports whether the step passes on an empty page too.
func (s *Step) seesNothing() bool {
	switch s.Verb() {
	case Screenshot, Clock, SetMock:
		return true
	case Expect:
		return s.Expect.Page && s.Aria == ""
	}
	return s.Optional
}
