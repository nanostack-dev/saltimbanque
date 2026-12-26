package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// Scope is a *Locator or a *FrameLocator, for Within.
type Scope interface{ scope() *Locator }

func (l *Locator) scope() *Locator { return l }

// Within finds the same elements, but only inside an element that outer finds, or inside its
// iframe when outer is a FrameLocator. First, Last and Nth then count inside each of them.
//
//	second := page.GetByRole("cell").Nth(1)
//	err := saltimbanque.Expect(second.Within(page.GetByRole("row"))).ToHaveText(ctx, []string{"Ada", "Bob"})
func (l *Locator) Within(outer Scope) *Locator {
	var o *Locator
	switch v := outer.(type) {
	case *Locator:
		o = v
	case *FrameLocator:
		if v != nil {
			o = v.scope()
		}
	}
	if o == nil {
		return l.failed(errors.New("Within needs a locator"))
	}
	frames := l.frames
	switch {
	case o.err != nil:
		return o
	case l.err != nil:
		return l
	case o.page != l.page:
		return l.failed(errors.New("Within has a locator of another page"))
	case l.root != nil && l.root != o.root:
		return l.failed(errors.New("Within has a locator of another frame"))
	case o.selector == "": // the whole of an iframe
	case len(frames) >= len(o.frames) && slices.Equal(frames[:len(o.frames)], o.frames):
		frames = frames[len(o.frames):]
	case len(frames) > 0:
		return l.failed(errors.New("Within has a locator of another frame"))
	}
	next := o
	for _, frame := range frames {
		next = next.chain(frame).enter()
	}
	return next.chain(l.selector)
}

// chain runs a selector in each element that l finds.
func (l *Locator) chain(selector string) *Locator {
	if l.selector == "" {
		return l.with(selector)
	}
	return l.with("internal:chain=" + jsonString(selector))
}

// Describe gives the locator a name, which comes first in errors, reports and traces. What
// is made of the locator, such as First, has no name.
//
//	err := page.Locator(".x-17 button").Describe("delete the order").Click(ctx)
func (l *Locator) Describe(text string) *Locator {
	next := *l
	next.description = text
	return &next
}

// Description returns the text of Describe, empty without one.
func (l *Locator) Description() string { return l.description }

// Normalize asks the page for the locator that people should use for this element: a role
// and a name before a test id, a test id before CSS. The element must be there, and
// be the only one.
//
//	better, err := page.Locator("form > div:nth-child(3) button").Normalize(ctx)
//	fmt.Println(better) // getByRole("button", Name("Pay"))
func (l *Locator) Normalize(ctx context.Context) (*Locator, error) {
	const op = "normalize"
	var frames []string
	var selector string
	err := l.act(ctx, op, func(ctx context.Context, s *spot) error {
		frames = nil
		var err error
		if selector, err = s.better(ctx, s.query()); err != nil {
			return err
		}
		for _, outer := range s.path {
			in := &spot{page: s.page, frame: outer.frame, visible: true, deadline: s.deadline, instant: true}
			better, err := in.better(ctx, in.held(outer.id, 0))
			if err != nil {
				return err
			}
			frames = append(frames, better)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	next := l.page.scope()
	for _, frame := range frames {
		next = next.with(frame).enter()
	}
	return next.with(selector), nil
}

// better asks for the selector that fits one element best.
func (s *spot) better(ctx context.Context, q injected.Query) (string, error) {
	var r injected.NormalizeResult
	if err := s.frame.ask(ctx, injected.Normalize, q, &r); err != nil {
		return "", err
	}
	return r.Selector, s.verdict(r.Result)
}

// OnlyVisible makes the locators of the context find visible elements only, also in First,
// Last, Nth and Count. The option Visible of one locator wins, and what Has, HasNot, And and
// Or look for may be hidden.
//
//	page, err := browser.NewPage(ctx, saltimbanque.OnlyVisible())
func OnlyVisible() ContextOption {
	return contextOption(func(c *contextConfig) { c.onlyVisible = true })
}

// nested are the engines whose body is a selector.
var nested = []string{"internal:has", "internal:has-not", "internal:and", "internal:or", "internal:chain"}

// onlyVisible adds the filter of OnlyVisible to a selector, as Playwright does: before each
// nth, and with result at the end.
func onlyVisible(selector string, result bool) string {
	var parts []string
	last := "" // what the part before finds with, without counting nth
	add := func() {
		// A ref and the owner of a frame name one element.
		if last != "" && last != "visible" && last != "aria-ref" && last != "internal:owner" {
			parts, last = append(parts, "visible=true"), "visible"
		}
	}
	for _, part := range splitSelector(selector) {
		engine, body := "css", part
		if m := enginePart.FindStringSubmatch(part); m != nil {
			engine, body = strings.TrimPrefix(m[1], "*"), part[len(m[0]):]
		}
		if engine == "nth" {
			add()
		} else {
			last = engine
		}
		if inner, ok := readQuoted(body); ok && slices.Contains(nested, engine) {
			if visible := onlyVisible(inner, false); visible != inner {
				part = part[:len(part)-len(body)] + jsonString(visible)
			}
		}
		parts = append(parts, part)
	}
	if result {
		add()
	}
	return strings.Join(parts, " >> ")
}

// EngineOption configures a SelectorEngine.
type EngineOption interface{ applyEngine(*selectorEngine) }

type engineOption func(*selectorEngine)

func (o engineOption) applyEngine(e *selectorEngine) { o(e) }

type selectorEngine = injected.Engine

// InPageWorld runs the engine beside the scripts of the page, so that it sees their
// variables. They can also break it.
func InPageWorld() EngineOption {
	return engineOption(func(e *selectorEngine) { e.InPage = true })
}

// SelectorEngine adds a way to find elements to the locators of the context, for the form
// Locator("name=body"). js is an object with the function queryAll(root, body), which returns
// the elements inside root, or a function that returns such an object.
//
//	saltimbanque.SelectorEngine("tag", `{ queryAll: (root, body) => root.querySelectorAll(body) }`)
//
//	page.Locator("tag=button >> nth=1").Click(ctx)
func SelectorEngine(name, js string, opts ...EngineOption) ContextOption {
	e := selectorEngine{Name: name, JS: js}
	for _, o := range opts {
		o.applyEngine(&e)
	}
	return contextOption(func(c *contextConfig) { c.engines = append(slices.Clip(c.engines), e) })
}

// ownEngines are the names that the injected script has, those without "internal:".
var ownEngines = []string{
	"css", "xpath", "text", "id", "data-testid", "data-test-id", "data-test", "nth", "visible", "role", "aria-ref",
	"aria-template", "_react", "_vue", "zs",
}

func checkEngines(engines []selectorEngine) error {
	seen := map[string]bool{}
	for _, e := range engines {
		var reason string
		switch {
		case !engineName.MatchString(e.Name):
			reason = "the name takes letters, digits, _ and -"
		case slices.Contains(ownEngines, e.Name):
			reason = "the name is taken: use another one"
		case seen[e.Name]:
			reason = "the context has two of that name"
		case strings.TrimSpace(e.JS) == "":
			reason = "it needs an object with the function queryAll"
		default:
			seen[e.Name] = true
			continue
		}
		return fmt.Errorf("%w: SelectorEngine %q: %s", ErrInvalid, e.Name, reason)
	}
	return nil
}
