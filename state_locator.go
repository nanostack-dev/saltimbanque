package saltimbanque

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// locatorState is never changed after the locator was made.
type locatorState struct {
	page     *Page
	root     *Frame   // where to start; nil is the main frame
	rootName string   // for errors
	frames   []string // selectors of the iframes to enter, outermost first
	selector string   // runs in the last of these frames; empty only for a scope
	err      error    // the first mistake in how it was built

	description string // of this locator, not of what is made of it
}

type frameLocatorState struct{ owner *Locator }

// hops is how an action finds the element: each of frames finds one iframe in
// the frame before it, the first one in root. selector then runs in
// the last frame.
func (l *Locator) hops() (frames []string, selector string) {
	if l.page == nil || !l.page.onlyVisible() {
		return l.frames, l.selector
	}
	for _, frame := range l.frames {
		frames = append(frames, onlyVisible(frame, false))
	}
	return frames, onlyVisible(l.selector, true)
}

func (p *Page) onlyVisible() bool { return p.context != nil && p.context.cfg.onlyVisible }

// invalid returns a mistake that was made while the locator was built, such as a
// Go regular expression. Every action and expectation has to return it first.
func (l *Locator) invalid(op string) error {
	if l.err == nil {
		return nil
	}
	return &Error{Op: op, Target: l.String(), Kind: ErrInvalid, Reason: l.err.Error()}
}

// fullSelector is the string that Playwright uses for the same locator.
func (l *Locator) fullSelector() string {
	return strings.Join(append(slices.Clone(l.frames), l.selector), " >> "+enterFrame+" >> ")
}

func (l *Locator) with(part string) *Locator {
	next := *l
	next.description = ""
	if next.selector == "" {
		next.selector = part
	} else {
		next.selector += " >> " + part
	}
	return &next
}

func (l *Locator) failed(err error) *Locator {
	next := *l
	if next.err == nil {
		next.err = err
	}
	return &next
}

// withSelector adds what the user wrote. It may enter frames too.
func (l *Locator) withSelector(selector string) *Locator {
	if strings.TrimSpace(selector) == "" {
		return l.failed(errors.New("the selector is empty"))
	}
	if !strings.Contains(selector, "internal:control=") {
		return l.with(selector)
	}
	next := l
	for _, part := range splitSelector(selector) {
		switch {
		case part == enterFrame && next.selector == "":
			return l.failed(errors.New("the selector enters a frame before it names the iframe"))
		case part == enterFrame:
			next = next.enter()
		case strings.HasPrefix(part, "internal:control="):
			return l.failed(fmt.Errorf("%s is not supported", part))
		default:
			next = next.with(part)
		}
	}
	if next.selector == "" {
		return l.failed(errors.New("the selector names only an iframe, not an element in it"))
	}
	return next
}

// enter returns the scope inside the iframe that the locator finds.
func (l *Locator) enter() *Locator {
	next := *l
	next.frames = append(slices.Clone(l.frames), l.selector)
	next.selector = ""
	return &next
}

// inner returns the selector of a locator that is used inside this one.
func (l *Locator) inner(option string, other *Locator) (string, error) {
	switch {
	case other == nil:
		return "", fmt.Errorf("%s needs a locator", option)
	case other.err != nil:
		return "", other.err
	case other.page != l.page:
		return "", fmt.Errorf("%s has a locator of another page", option)
	case (other.root != nil || len(other.frames) > 0) && (other.root != l.root || !slices.Equal(other.frames, l.frames)):
		// Without frames it was built on the page. It then means the same inside
		// the frame of l, as in Playwright.
		return "", fmt.Errorf("%s has a locator of another frame", option)
	}
	return jsonString(other.selector), nil
}

func (l *Locator) combine(option, engine string, other *Locator) *Locator {
	body, err := l.inner(option, other)
	if err != nil {
		return l.failed(err)
	}
	return l.with(engine + "=" + body)
}

// filter adds the options that work on every locator, in Playwright's order.
func (l *Locator) filter(c *locatorConfig) *Locator {
	next := l
	if c.err != nil {
		next = next.failed(c.err)
	}
	if c.hasText != nil && c.hasText != "" {
		next = next.with("internal:has-text=" + textBody(c.hasText, false))
	}
	if c.hasNotText != nil && c.hasNotText != "" {
		next = next.with("internal:has-not-text=" + textBody(c.hasNotText, false))
	}
	if c.has != nil {
		next = next.combine("Has", "internal:has", c.has)
	}
	if c.hasNot != nil {
		next = next.combine("HasNot", "internal:has-not", c.hasNot)
	}
	if c.visible != nil {
		next = next.with(fmt.Sprintf("visible=%t", *c.visible))
	}
	return next
}

// checkText accepts a string or a Regex for an option or a finder.
func checkText(where string, v any) error {
	switch v := v.(type) {
	case string:
		return nil
	case Regex:
		if err := v.validate(); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		return nil
	}
	return fmt.Errorf("%s needs a string or a saltimbanque.Regex, not %T", where, v)
}

func newLocatorConfig(opts []LocatorOption) *locatorConfig {
	c := &locatorConfig{}
	for _, opt := range opts {
		opt.applyLocator(c)
	}
	return c
}

func (c *locatorConfig) setText(field *any, option string, v any) {
	if err := checkText(option, v); err != nil {
		c.fail(err)
		return
	}
	*field = v
}

func (c *locatorConfig) setLocator(field **Locator, option string, l *Locator) {
	if l == nil {
		c.fail(fmt.Errorf("%s needs a locator", option))
		return
	}
	*field = l
}

func (c *locatorConfig) fail(err error) {
	if c.err == nil {
		c.err = err
	}
}

// refuseRoleOptions reports options that only mean something for GetByRole.
func (c *locatorConfig) refuseRoleOptions(finder string) {
	given := []struct {
		name string
		set  bool
	}{
		{"Name", c.name != nil}, {"Description", c.description != nil}, {"Checked", c.checked != nil},
		{"Disabled", c.disabled != nil}, {"Selected", c.selected != nil}, {"Expanded", c.expanded != nil},
		{"Pressed", c.pressed != nil}, {"IncludeHidden", c.includeHidden != nil}, {"Level", c.level != 0},
	}
	for _, option := range given {
		if option.set {
			c.fail(fmt.Errorf("%s works only with GetByRole, not with %s", option.name, finder))
		}
	}
}

func (l *Locator) findSelector(selector string, opts []LocatorOption) *Locator {
	c := newLocatorConfig(opts)
	c.refuseFinderOptions("Locator")
	return l.withSelector(selector).filter(c)
}

func (c *locatorConfig) refuseFinderOptions(finder string) {
	c.refuseRoleOptions(finder)
	if c.exact {
		c.fail(fmt.Errorf("Exact does not work with %s", finder))
	}
}

func (l *Locator) findRole(role string, opts []LocatorOption) *Locator {
	c := newLocatorConfig(opts)
	if role == "" || strings.ContainsAny(role, "[]=\"' >") {
		c.fail(fmt.Errorf("%q is not a role", role))
	}
	return l.with(rolePart(role, c)).filter(c)
}

func (l *Locator) findText(finder string, text any, opts []LocatorOption, part func(v any, exact bool) string) *Locator {
	c := newLocatorConfig(opts)
	c.refuseRoleOptions(finder)
	if err := checkText(finder, text); err != nil {
		return l.failed(err).with(part(fmt.Sprint(text), c.exact)).filter(c)
	}
	return l.with(part(text, c.exact)).filter(c)
}

func (l *Locator) findLabel(text any, opts []LocatorOption) *Locator {
	return l.findText("GetByLabel", text, opts, func(v any, exact bool) string { return "internal:label=" + textBody(v, exact) })
}

func (l *Locator) findByText(text any, opts []LocatorOption) *Locator {
	return l.findText("GetByText", text, opts, func(v any, exact bool) string { return "internal:text=" + textBody(v, exact) })
}

func (l *Locator) findAttribute(finder, name string, text any, opts []LocatorOption) *Locator {
	return l.findText(finder, text, opts, func(v any, exact bool) string { return attrPart(name, v, exact) })
}

func (l *Locator) findTestID(id any) *Locator {
	attribute := l.page.testIDAttribute()
	return l.findText("GetByTestID", id, nil, func(v any, _ bool) string { return testIDPart(attribute, v) })
}

func (l *Locator) findFrame(selector string) *FrameLocator {
	return l.withSelector(selector).ContentFrame()
}

// testIDAttribute works without a browser too, for locators in tests.
func (p *Page) testIDAttribute() string {
	if p == nil || p.context == nil || p.context.cfg.testIDAttribute == "" {
		return "data-testid"
	}
	return p.context.cfg.testIDAttribute
}
