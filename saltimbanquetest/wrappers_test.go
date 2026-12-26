package saltimbanquetest

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestSameMethods compares the wrappers with package saltimbanque by reflection, so it
// also catches a mistake of the generator.
func TestSameMethods(t *testing.T) {
	own := map[string]bool{ // methods that only the wrapper has
		"Page.Expect": true, "Page.ExpectPage": true, "Page.ExpectResponse": true, "Page.Fatalf": true, "Page.Timeout": true, "Page.With": true,
		"Page.Eventually": true, "Page.ExpectPageSoft": true, "Page.ExpectSoft": true, "Page.Step": true,
		"Expectation.ToMatchAriaSnapshotFile": true, "PageExpectation.ToMatchAriaSnapshotFile": true,
	}
	other := map[string]bool{ // methods that take something else
		"Expectation.ToHaveScreenshot": true, "PageExpectation.ToHaveScreenshot": true, // the name of a file
		"Locator.Within": true, // a wrapper of each
	}
	for rawType, wrapper := range wrapped {
		for i := range rawType.NumMethod() {
			raw := rawType.Method(i)
			got, ok := wrapper.MethodByName(raw.Name)
			if !ok {
				t.Errorf("%v has no %s", wrapper, raw.Name)
				continue
			}
			if rawType.Implements(reflect.TypeFor[json.Marshaler]()) && raw.Name == "MarshalJSON" {
				continue // its shape is that of package json
			}
			if has, want := write(got.Type, 1, nil), write(raw.Type, 1, wrapped); has != want && !other[wrapper.Elem().Name()+"."+raw.Name] {
				t.Errorf("%v.%s is %s, want %s", wrapper, raw.Name, has, want)
			}
		}
		for i := range wrapper.NumMethod() {
			name := wrapper.Method(i).Name
			if _, ok := rawType.MethodByName(name); !ok && name != "Unwrap" && !own[wrapper.Elem().Name()+"."+name] {
				t.Errorf("%v.%s is not in package saltimbanque", wrapper, name)
			}
		}
	}
}

// write writes a type. With wrappers, it writes what the rules make of the type: no
// context, no error, and wrappers for the types that have one, inside functions too.
// A named function type stays, unless it takes something that has a wrapper. skip is 1 for a
// method, to leave out its receiver.
func write(t reflect.Type, skip int, wrappers map[reflect.Type]reflect.Type) string {
	if w := wrappers[t]; w != nil {
		return w.String()
	}
	switch {
	case t.Kind() == reflect.Slice:
		return "[]" + write(t.Elem(), 0, wrappers)
	case t.Kind() == reflect.Map && t.Name() == "":
		return "map[" + t.Key().String() + "]" + write(t.Elem(), 0, wrappers)
	case t.Kind() != reflect.Func || t.Name() != "" && !slices.ContainsFunc(slices.Collect(t.Ins()), func(in reflect.Type) bool { return wrappers[in] != nil }):
		return t.String()
	}
	var in, out []string
	for i := skip; i < t.NumIn(); i++ {
		switch {
		case wrappers != nil && i == skip && t.In(i) == reflect.TypeFor[context.Context]():
		case t.IsVariadic() && i == t.NumIn()-1:
			in = append(in, "..."+write(t.In(i).Elem(), 0, wrappers))
		default:
			in = append(in, write(t.In(i), 0, wrappers))
		}
	}
	for i := range t.NumOut() {
		if wrappers == nil || i < t.NumOut()-1 || t.Out(i) != reflect.TypeFor[error]() {
			out = append(out, write(t.Out(i), 0, wrappers))
		}
	}
	return "func(" + strings.Join(in, ", ") + ") (" + strings.Join(out, ", ") + ")"
}
