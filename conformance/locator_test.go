package conformance

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

var chainStart = regexp.MustCompile(`^(getBy\w+|locator|frameLocator)\(`)

// locate turns a word of a script into a locator: a selector string, or a chain
// of calls written as in Playwright.
func locate(page saltimbanque.Finder, word string) *saltimbanque.Locator {
	if !chainStart.MatchString(word) {
		return page.Locator(unquote(word))
	}
	p := &chainParser{text: word, page: page}
	l, ok := p.chain().(*saltimbanque.Locator)
	if !ok {
		failf("%s is a frame, not an element", word)
	}
	if p.text != "" {
		failf("cannot read %q in %s", p.text, word)
	}
	return l
}

type chainParser struct {
	text string
	page saltimbanque.Finder
}

func (p *chainParser) skip() { p.text = strings.TrimLeft(p.text, " ") }

func (p *chainParser) take(prefix string) bool {
	p.skip()
	rest, ok := strings.CutPrefix(p.text, prefix)
	if ok {
		p.text = rest
	}
	return ok
}

func (p *chainParser) must(prefix string) {
	if !p.take(prefix) {
		failf("want %s at %q", prefix, p.text)
	}
}

func (p *chainParser) match(re *regexp.Regexp) string {
	p.skip()
	m := re.FindString(p.text)
	if m == "" {
		failf("cannot read %q", p.text)
	}
	p.text = p.text[len(m):]
	return m
}

var identifier = regexp.MustCompile(`^[a-zA-Z]+`)

// chain reads call.call.call and returns a Locator or a FrameLocator.
func (p *chainParser) chain() any {
	var at any = p.page
	for {
		method := p.match(identifier)
		p.must("(")
		var values []any
		for !p.take(")") {
			values = append(values, p.value())
			p.take(",")
		}
		at = call(at, method, values)
		if !p.take(".") {
			return at
		}
	}
}

var (
	stringLiteral = regexp.MustCompile(`^("(?:[^"\\]|\\.)*"|'[^'\\]*')`)
	regexLiteral  = regexp.MustCompile(`^/((?:[^/\\]|\\.)+)/([a-z]*)`)
	numberLiteral = regexp.MustCompile(`^-?\d+`)
)

func (p *chainParser) value() any {
	p.skip()
	switch {
	case p.text == "":
		failf("the locator ends too early")
	case p.text[0] == '"' || p.text[0] == '\'':
		return unquote(p.match(stringLiteral))
	case p.text[0] == '/':
		return parseRegex(p.match(regexLiteral))
	case p.text[0] == '{':
		return p.object()
	case numberLiteral.MatchString(p.text):
		n, err := strconv.Atoi(p.match(numberLiteral))
		check(err)
		return n
	case p.take("true"):
		return true
	case p.take("false"):
		return false
	}
	return p.chain()
}

func (p *chainParser) object() []saltimbanque.LocatorOption {
	var opts []saltimbanque.LocatorOption
	p.must("{")
	for !p.take("}") {
		key := p.match(identifier)
		p.must(":")
		if opt := locatorOption(key, p.value()); opt != nil {
			opts = append(opts, opt)
		}
		p.take(",")
	}
	return opts
}

// parseRegex reads /source/flags. It returns the word itself if it is no regex.
func parseRegex(word string) any {
	m := regexLiteral.FindStringSubmatch(word)
	if m == nil || len(m[0]) != len(word) {
		return word
	}
	if m[2] == "" {
		return saltimbanque.RE(m[1])
	}
	return saltimbanque.RE(m[1], m[2])
}

// matcher reads the wanted value of an expectation: a regex, a list or a text.
func matcher(word string) any {
	switch {
	case strings.HasPrefix(word, "/"):
		return parseRegex(word)
	case strings.HasPrefix(word, "["):
		var list []string
		check(json.Unmarshal([]byte(word), &list))
		return list
	}
	return unquote(word)
}

func locatorOption(key string, v any) saltimbanque.LocatorOption {
	switch key {
	case "name":
		return saltimbanque.Name(v)
	case "hasText":
		return saltimbanque.HasText(v)
	case "hasNotText":
		return saltimbanque.HasNotText(v)
	case "has":
		return saltimbanque.Has(v.(*saltimbanque.Locator))
	case "hasNot":
		return saltimbanque.HasNot(v.(*saltimbanque.Locator))
	case "level":
		return saltimbanque.Level(v.(int))
	case "visible":
		return saltimbanque.Visible(v.(bool))
	case "exact", "includeHidden":
		if !v.(bool) {
			return nil
		}
		if key == "exact" {
			return saltimbanque.Exact()
		}
		return saltimbanque.IncludeHidden()
	}
	failf("unknown locator option %q", key)
	return nil
}

// call applies one method of a chain.
func call(at any, method string, values []any) any {
	switch at := at.(type) {
	case *saltimbanque.Locator:
		if next := locatorCall(at, method, values); next != nil {
			return next
		}
	case *saltimbanque.FrameLocator:
		if next := frameCall(at, method, values); next != nil {
			return next
		}
	}
	finder := at.(saltimbanque.Finder)
	if method == "frameLocator" {
		return finder.FrameLocator(values[0].(string))
	}
	if method == "locator" {
		return finder.Locator(values[0].(string), optionsOf(values)...)
	}
	return findBy(finder, method, values[0], optionsOf(values))
}

func optionsOf(values []any) []saltimbanque.LocatorOption {
	if len(values) < 2 {
		return nil
	}
	return values[1].([]saltimbanque.LocatorOption)
}

func findBy(f saltimbanque.Finder, method string, v any, opts []saltimbanque.LocatorOption) *saltimbanque.Locator {
	switch method {
	case "getByRole":
		return f.GetByRole(v.(string), opts...)
	case "getByLabel":
		return f.GetByLabel(v, opts...)
	case "getByText":
		return f.GetByText(v, opts...)
	case "getByPlaceholder":
		return f.GetByPlaceholder(v, opts...)
	case "getByAltText":
		return f.GetByAltText(v, opts...)
	case "getByTitle":
		return f.GetByTitle(v, opts...)
	case "getByTestId":
		return f.GetByTestID(v)
	case "getByRef":
		return f.(*saltimbanque.Page).GetByRef(v.(string))
	}
	failf("unknown method %q", method)
	return nil
}

// locatorCall returns nil when the method is not one of Locator alone.
func locatorCall(l *saltimbanque.Locator, method string, values []any) any {
	switch method {
	case "first":
		return l.First()
	case "last":
		return l.Last()
	case "nth":
		return l.Nth(values[0].(int))
	case "filter":
		return l.Filter(values[0].([]saltimbanque.LocatorOption)...)
	case "and":
		return l.And(values[0].(*saltimbanque.Locator))
	case "or":
		return l.Or(values[0].(*saltimbanque.Locator))
	case "contentFrame":
		return l.ContentFrame()
	case "within":
		return l.Within(values[0].(saltimbanque.Scope))
	case "describe":
		return l.Describe(values[0].(string))
	}
	return nil
}

func frameCall(f *saltimbanque.FrameLocator, method string, values []any) any {
	switch method {
	case "first":
		return f.First()
	case "last":
		return f.Last()
	case "nth":
		return f.Nth(values[0].(int))
	case "owner":
		return f.Owner()
	}
	return nil
}

func TestChainStart(t *testing.T) {
	for word, want := range map[string]bool{
		`getByRole("button")`:       true,
		`locator("td").first()`:     true,
		`div[contenteditable]`:      false,
		`locator`:                   false,
		`:text-is("hello world")`:   false,
		`frameLocator("i").first()`: true,
	} {
		if got := chainStart.MatchString(word); got != want {
			t.Errorf("%s: %v", word, got)
		}
	}
}
