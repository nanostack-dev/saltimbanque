// Package saltimbanque is a small library with every kind of signature that the rules of
// the generator speak of.
package saltimbanque

import (
	"context"
	"io"
)

type (
	//saltimbanquetest:wrap nil
	Page struct{}
	//saltimbanquetest:wrap
	Locator struct{}
	//saltimbanquetest:wrap
	Route struct{}
	//saltimbanquetest:wrap
	Call struct{}
	//saltimbanquetest:wrap nil
	Dialog   struct{}
	Listener struct{}
	//saltimbanquetest:plain
	State struct{ Name string }

	Finder        interface{ find() }
	HandlerOption interface{ handler() }
	refusal       struct{} // not exported, so its methods are not either
	Reply         struct{ Body io.Reader }
)

// RouteHandler gets a type with a wrapper.
type RouteHandler func(ctx context.Context, r *Route) error

// Match gets none.
type Match func(url string) bool

func Has(l *Locator) HandlerOption          { return nil }
func Mask(l ...*Locator) HandlerOption      { return nil }
func Times(n int) HandlerOption             { return nil }
func (l *Listener) Stop()                   {}
func (p *Page) URL() string                 { return "" }
func (p *Page) Close() error                { return nil }
func (p *Page) All() []*Locator             { return nil }
func (p *Page) ByName() map[string]*Locator { return nil }
func (p *Page) Within(f Finder) *Locator    { return nil }

// Popup runs an action.
func (p *Page) Popup(ctx context.Context, action func(context.Context) error) (*Page, error) {
	return nil, nil
}

func (p *Page) Dialog(ctx context.Context, action func(context.Context) error, answer func(*Dialog) error) (*Dialog, error) {
	return nil, nil
}
func (p *Page) OnDialog(fn func(*Dialog) error) *Listener           { return nil }
func (p *Page) OnPopup(fn func(*Page)) *Listener                    { return nil }
func (p *Page) OnError(fn func(name, url string)) *Listener         { return nil }
func (p *Page) WaitForURL(ctx context.Context, m Match) error       { return nil }
func (p *Page) Filter(keep func(l *Locator, i int) bool) []*Locator { return nil }
func (p *Page) Route(ctx context.Context, pattern any, handler RouteHandler, opts ...HandlerOption) (*Listener, error) {
	return nil, nil
}
func (p *Page) Expose(ctx context.Context, name string, fn func(ctx context.Context, call *Call) (any, error)) (*Listener, error) {
	return nil, nil
}
func (p *Page) AddLocatorHandler(l *Locator, handler func(ctx context.Context, l *Locator) error, opts ...HandlerOption) *Listener {
	return nil
}
func (l *Locator) Texts(ctx context.Context) ([]string, error)  { return nil, nil }
func (r *Route) Fulfill(ctx context.Context, reply Reply) error { return nil }
func (c *Call) Page() *Page                                     { return nil }

//saltimbanquetest:plain
func Load(path string) (*State, error) { return nil, nil }

func (e refusal) Unwrap() error               { return nil }
func (p *Page) Opener() *Dialog               { return nil }
func (s *State) Save(path string) error       { return nil }
func (d *Dialog) Accept(text ...string) error { return nil }
