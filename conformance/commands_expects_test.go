package conformance

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// assert LOCATOR|page [not] CHECK [VALUE] [ignorecase] [innertext] [pseudo=] [ratio=] [timeout=]
		//
		// Checks with a name have it after a colon, as in css:color. In a list, "/a+/i" is a
		// pattern. The value of a property is JSON, with {"date": ms} for a date.
		"assert": func(r *runner, a *args) {
			target, name := a.next(), a.next()
			not := name == "not"
			if not {
				name = a.next()
			}
			name, arg, _ := strings.Cut(name, ":")
			var want any
			switch name {
			case "in-viewport", "indeterminate", "has-attribute":
			case "property":
				want = propertyValue(parseJSON(a.next()))
			default:
				want = wantedTexts(matcher(a.next()))
			}
			o := a.options().only("ignorecase", "innertext", "pseudo", "ratio", "timeout")
			ctx, cancel := r.limited(o)
			defer cancel()
			if target == "page" {
				e := saltimbanque.ExpectPage(r.page)
				if not {
					e = e.Not()
				}
				check(e.ToHaveURL(ctx, want, matchOptions(o)...))
				return
			}
			e := saltimbanque.Expect(locate(r.at(), target))
			if not {
				e = e.Not()
			}
			check(assertion(ctx, e, name, arg, want, o))
		},
	}})
}

func assertion(ctx context.Context, e *saltimbanque.Expectation, name, arg string, want any, o options) error {
	var text []saltimbanque.TextOption
	if o.has("ignorecase") {
		text = append(text, saltimbanque.IgnoreCase())
	}
	if o.has("innertext") {
		text = append(text, saltimbanque.InnerTextOnly())
	}
	switch name {
	case "text":
		return e.ToHaveText(ctx, want, text...)
	case "contains":
		return e.ToContainText(ctx, want, text...)
	case "class":
		return e.ToHaveClass(ctx, want)
	case "contains-class":
		return e.ToContainClass(ctx, want)
	case "id":
		return e.ToHaveID(ctx, want)
	case "role":
		return e.ToHaveRole(ctx, want.(string))
	case "values":
		return e.ToHaveValues(ctx, want)
	case "name":
		return e.ToHaveAccessibleName(ctx, want, matchOptions(o)...)
	case "description":
		return e.ToHaveAccessibleDescription(ctx, want, matchOptions(o)...)
	case "error-message":
		return e.ToHaveAccessibleErrorMessage(ctx, want, matchOptions(o)...)
	case "attribute":
		return e.ToHaveAttribute(ctx, arg, want, matchOptions(o)...)
	case "has-attribute":
		return e.ToHaveAttributeSet(ctx, arg)
	case "property":
		return e.ToHaveJSProperty(ctx, arg, want)
	case "css":
		if o.has("pseudo") {
			return e.ToHaveCSS(ctx, arg, want, saltimbanque.Pseudo(o.get("pseudo")))
		}
		return e.ToHaveCSS(ctx, arg, want)
	case "indeterminate":
		return e.ToBeIndeterminate(ctx)
	case "in-viewport":
		if o.has("ratio") {
			ratio, err := strconv.ParseFloat(o.get("ratio"), 64)
			check(err)
			return e.ToBeInViewport(ctx, saltimbanque.InViewportRatio(ratio))
		}
		return e.ToBeInViewport(ctx)
	}
	failf("unknown check %q", name)
	return nil
}

func matchOptions(o options) []saltimbanque.MatchOption {
	if o.has("ignorecase") {
		return []saltimbanque.MatchOption{saltimbanque.IgnoreCase()}
	}
	return nil
}

func wantedTexts(want any) any {
	list, ok := want.([]string)
	if !ok {
		return want
	}
	out := make([]any, len(list))
	for i, text := range list {
		out[i] = text
		if strings.HasPrefix(text, "/") {
			out[i] = parseRegex(text)
		}
	}
	return out
}

func propertyValue(v any) any {
	object, ok := v.(map[string]any)
	if !ok {
		return v
	}
	if ms, ok := object["date"].(float64); ok {
		return time.UnixMilli(int64(ms))
	}
	if ms, ok := object["date"].(json.Number); ok {
		n, err := ms.Int64()
		check(err)
		return time.UnixMilli(n)
	}
	for key, value := range object {
		object[key] = propertyValue(value)
	}
	return object
}
