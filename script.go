package saltimbanque

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// AddInitScript runs js in every new document of the page, iframes included, before the
// scripts of the document. js is a script, or a function that gets args, which are JSON
// values. The documents that are there now do not run it.
//
// Scripts run in the order in which they were added, those of the context and of the page
// alike. Each has a scope of its own: what the page shall see goes to window. An exception
// comes to OnPageError. After Stop, new documents run it no more.
//
//	stop, err := page.AddInitScript(ctx, "n => { Math.random = () => n }", 0.5)
func (p *Page) AddInitScript(ctx context.Context, js string, args ...any) (*Listener, error) {
	return addInitScript(ctx, p, js, args)
}

// AddInitScript is that of Page for all pages of the context, also those that open later.
func (c *BrowserContext) AddInitScript(ctx context.Context, js string, args ...any) (*Listener, error) {
	return addInitScript(ctx, c, js, args)
}

// Expose makes fn a function of window in all documents of the page, iframes and open ones
// included. In JavaScript it returns a promise with the JSON value that fn returns; an error
// becomes an exception with its text.
//
// Each call has a goroutine of its own, so two can run at the same time, and may use the
// page. ctx ends when the page is gone.
// When the document that called is gone, nobody gets the answer. After Stop, window has the
// function no more.
//
//	page.Expose(ctx, "greet", func(ctx context.Context, call *saltimbanque.Call) (any, error) {
//		var name string
//		if err := call.Arg(0, &name); err != nil {
//			return nil, err
//		}
//		return "Hello " + name, nil
//	})
func (p *Page) Expose(ctx context.Context, name string, fn func(ctx context.Context, call *Call) (any, error)) (*Listener, error) {
	return expose(ctx, p, name, fn)
}

// Expose is that of Page for all pages of the context, also those that open later.
func (c *BrowserContext) Expose(ctx context.Context, name string, fn func(ctx context.Context, call *Call) (any, error)) (*Listener, error) {
	return expose(ctx, c, name, fn)
}

// Call is a call of a function of Expose.
//
//saltimbanquetest:wrap
type Call struct {
	page  *Page
	frame *Frame
	args  []json.RawMessage
}

// Page returns the page that calls.
func (c *Call) Page() *Page { return c.page }

// Frame returns the frame that calls.
func (c *Call) Frame() *Frame { return c.frame }

// Args returns the arguments as JSON. undefined is null.
func (c *Call) Args() []json.RawMessage { return c.args }

// Arg decodes argument i, counted from 0, into out.
func (c *Call) Arg(i int, out any) error {
	if i < 0 || i >= len(c.args) {
		return fmt.Errorf("%w: there is no argument %d, the page gave %d", ErrInvalid, i, len(c.args))
	}
	if err := json.Unmarshal(c.args[i], out); err != nil {
		return fmt.Errorf("%w: argument %d: %w", ErrInvalid, i, err)
	}
	return nil
}

// scripts are what a page or a context runs before the page, and what it exposes.
// browserState.mu guards them.
type scripts struct {
	list  []driver.InitScript
	bound map[string]boundFunction

	sockets      []*socketRule // oldest first
	socketScript int           // the number of the script that they share
}

type boundFunction func(ctx context.Context, call *Call) (any, error)

// scripted is a page or a context.
type scripted interface {
	listened
	ownScripts() *scripts
	sendScripts(done func())        // browserState.mu is held
	mainWorlds() []*execContext     // of the documents that are open; browserState.mu is held
	taken(name string) string       // who else has a function of this name, or nothing
	over() (<-chan struct{}, error) // the end, and what it is called

	// do runs an action with the default limit and builds its error.
	do(ctx context.Context, op, target string, run func(context.Context) error) error
}

func (p *Page) ownScripts() *scripts { return &p.scripts }

func (p *Page) sendScripts(done func()) { p.driver.SetScripts(p.scripts.list, done) }

func (p *Page) mainWorlds() []*execContext {
	var list []*execContext
	for _, f := range p.main.subtree() {
		if x := f.worlds[mainWorld]; x != nil {
			list = append(list, x)
		}
	}
	return list
}

func (p *Page) taken(name string) string {
	switch {
	case p.scripts.bound[name] != nil:
		return "page"
	case p.context.scripts.bound[name] != nil:
		return "context"
	}
	return ""
}

func (p *Page) over() (<-chan struct{}, error) { return p.goneCh, errPageClosed }

func (c *BrowserContext) ownScripts() *scripts { return &c.scripts }

func (c *BrowserContext) sendScripts(done func()) { c.driver.SetScripts(c.scripts.list, done) }

func (c *BrowserContext) mainWorlds() []*execContext {
	var list []*execContext
	for _, p := range c.pages {
		list = append(list, p.mainWorlds()...)
	}
	return list
}

func (c *BrowserContext) taken(name string) string {
	if c.scripts.bound[name] != nil {
		return "context"
	}
	for _, p := range c.pages {
		if p.scripts.bound[name] != nil {
			return "page of the context"
		}
	}
	return ""
}

func (c *BrowserContext) over() (<-chan struct{}, error) { return c.goneCh, errContextClosed }

// arrowFunction finds the start of a function without a name. As a script it does nothing.
var arrowFunction = regexp.MustCompile(`^(?:async\b\s*)?(?:function\s*\*?\s*\(|\([^()]*\)\s*=>|[\w$]+\s*=>)`)

func addInitScript(ctx context.Context, to scripted, js string, args []any) (*Listener, error) {
	return listener(ctx, to, "add init script", "", func(ctx context.Context) (func(), error) {
		source := js
		if text := strings.TrimSpace(js); len(args) > 0 || arrowFunction.MatchString(text) {
			list, err := literals(args)
			if err != nil {
				return nil, err
			}
			source = "(" + strings.TrimRight(text, "; \t\r\n") + "\n)(" + list + ")"
		}
		return install(ctx, to, driver.InitScript{Source: "(() => {\n" + source + "\n})();"}, nil)
	})
}

// listener runs an action that starts something, and returns how to stop it.
func listener(ctx context.Context, to scripted, op, target string, start func(context.Context) (stop func(), err error)) (*Listener, error) {
	var stop func()
	err := to.do(ctx, op, target, func(ctx context.Context) (err error) {
		stop, err = start(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Listener{of: to, stop: stop}, nil
}

// literals writes arguments as JavaScript.
func literals(args []any) (string, error) {
	list := make([]string, len(args))
	for i, a := range args {
		if v, ok := a.(float64); ok && (math.IsNaN(v) || math.IsInf(v, 0)) {
			list[i] = jsNumber(v)
			continue
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return "", fmt.Errorf("%w: script argument: %w", ErrInvalid, err)
		}
		list[i] = string(raw)
	}
	return strings.Join(list, ", "), nil
}

func expose(ctx context.Context, to scripted, name string, fn boundFunction) (*Listener, error) {
	return listener(ctx, to, "expose", name, func(ctx context.Context) (func(), error) {
		switch {
		case name == "" || name == injected.Binding:
			return nil, fmt.Errorf("%w: a function needs a name of its own, not %q", ErrInvalid, name)
		case fn == nil:
			return nil, fmt.Errorf("%w: the function is nil", ErrInvalid)
		}
		return bind(ctx, to, name, false, fn)
	})
}

// bind gives documents a function that calls fn. A hidden one is not on window: only our
// own scripts call it, see injected.Bind.
func bind(ctx context.Context, to scripted, name string, hidden bool, fn boundFunction) (stop func(), err error) {
	mu, own := &to.owner().mu, to.ownScripts()
	mu.Lock()
	if who := to.taken(name); who != "" {
		defer mu.Unlock()
		return nil, fmt.Errorf("%w: a %s has a function with this name already; call Stop of its Listener first", ErrInvalid, who)
	}
	if own.bound == nil {
		own.bound = map[string]boundFunction{}
	}
	own.bound[name] = fn
	mu.Unlock()
	script := driver.InitScript{Source: injected.Bind(name, hidden), Binding: injected.Binding, Now: true}
	return install(ctx, to, script, func() {
		delete(own.bound, name)
		for _, x := range to.mainWorlds() {
			x.js.Post(driver.Call{Source: injected.Unbind(name)})
		}
	})
}

// install adds a script and waits until all processes have it. stop takes it away; undo,
// which can be nil, then runs with browserState.mu held.
func install(ctx context.Context, to scripted, script driver.InitScript, undo func()) (stop func(), err error) {
	b, own, applied := to.owner(), to.ownScripts(), make(chan struct{})
	b.mu.Lock()
	number := own.add(b, script)
	to.sendScripts(func() { close(applied) })
	b.mu.Unlock()
	stop = func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if own.remove(number) {
			to.sendScripts(nil)
			if undo != nil {
				undo()
			}
		}
	}
	if err := inForce(ctx, to, applied); err != nil {
		stop()
		return nil, err
	}
	return stop, nil
}

// add returns the number of the script. browserState.mu is held, here and in remove.
func (s *scripts) add(b *Browser, script driver.InitScript) int {
	b.scripts++
	script.Number = b.scripts
	s.list = append(s.list[:len(s.list):len(s.list)], script) // the driver reads the old list
	return script.Number
}

func (s *scripts) remove(number int) bool {
	i := slices.IndexFunc(s.list, func(o driver.InitScript) bool { return o.Number == number })
	if i < 0 {
		return false
	}
	s.list = append(s.list[:i:i], s.list[i+1:]...)
	return true
}

// inForce waits until all processes have the scripts.
func inForce(ctx context.Context, to scripted, applied <-chan struct{}) error {
	gone, end := to.over()
	select {
	case <-gone:
		return end
	case <-ctx.Done():
		return ctx.Err()
	case <-applied:
		select {
		case <-gone: // the driver answers for a page that is gone too
			return end
		default:
			return nil
		}
	}
}

// maxCalls is how many functions of Expose can run for one page. A page can call faster
// than any function returns.
const maxCalls = 1000

func (p *Page) onBindingCalled(e driver.BindingCalled) {
	f := p.frameIDs[e.Frame]
	var bound injected.BoundCall
	if f == nil || json.Unmarshal([]byte(e.Text), &bound) != nil {
		return
	}
	if bound.Socket != nil {
		p.onSocketCall(f, e.World, bound.Socket)
		return
	}
	fn := p.scripts.bound[bound.Name]
	if fn == nil {
		fn = p.context.scripts.bound[bound.Name]
	}
	switch {
	case fn == nil:
		answerCall(e.World, bound.Number, nil, fmt.Errorf("%s is not there any more", bound.Name))
		return
	case p.running >= maxCalls:
		answerCall(e.World, bound.Number, nil, fmt.Errorf("%d calls of functions have not returned yet", maxCalls))
		return
	}
	p.running++
	go func() {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		go func() {
			select {
			case <-p.goneCh:
				cancel(p.goneOr(errPageClosed))
			case <-ctx.Done():
			}
		}()
		var value any
		err := errNoReturn
		defer func() {
			answerCall(e.World, bound.Number, value, err)
			p.browser.mu.Lock()
			defer p.browser.mu.Unlock()
			p.running--
		}()
		value, err = fn(ctx, &Call{p, f, bound.Args})
	}()
}

func answerCall(w driver.World, number int, value any, err error) {
	raw, failed := json.Marshal(value)
	if failed != nil {
		err = fmt.Errorf("the function returned no JSON value: %w", failed)
	}
	problem := json.RawMessage("null")
	if err != nil {
		problem, _ = json.Marshal(err.Error()) // a text always encodes
		raw = json.RawMessage("null")
	}
	w.Post(driver.Call{Source: injected.AnswerFunction(), Function: true, Args: []driver.Value{{JSON: json.RawMessage(fmt.Sprint(number))}, {JSON: problem}, {JSON: raw}}})
}
