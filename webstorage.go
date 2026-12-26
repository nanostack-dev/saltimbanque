package saltimbanque

import "context"

// WebStorage is the local storage or the session storage of the page, for the origin that it
// shows now. Scripts of the page see each change, but get no storage event for it.
//
//	if err := page.LocalStorage().Set(ctx, "theme", "dark"); err != nil {
//		return err
//	}
//	_, err := page.Reload(ctx)
//	return err
//
//saltimbanquetest:wrap
type WebStorage struct {
	page *Page
	name string // of the property of window
}

// LocalStorage gives access to window.localStorage. It works from the first Goto on.
func (p *Page) LocalStorage() *WebStorage { return &WebStorage{p, "localStorage"} }

// SessionStorage gives access to window.sessionStorage, which each page has for itself.
func (p *Page) SessionStorage() *WebStorage { return &WebStorage{p, "sessionStorage"} }

// Get returns the value of an entry, and false when there is none.
func (s *WebStorage) Get(ctx context.Context, name string) (value string, ok bool, err error) {
	var found *string
	err = s.call(ctx, "get", name, "(storage, name) => storage.getItem(name)", &found, name)
	if found == nil {
		return "", false, err
	}
	return *found, true, err
}

// Set adds an entry, or replaces its value.
func (s *WebStorage) Set(ctx context.Context, name, value string) error {
	return s.call(ctx, "set", name, "(storage, name, value) => { storage.setItem(name, value) }", nil, name, value)
}

// Remove takes an entry away, if it is there.
func (s *WebStorage) Remove(ctx context.Context, name string) error {
	return s.call(ctx, "remove", name, "(storage, name) => { storage.removeItem(name) }", nil, name)
}

// Items returns all entries, in no order that you can count on.
func (s *WebStorage) Items(ctx context.Context) (items []NameValue, err error) {
	const list = "storage => Array.from({ length: storage.length }, (_, i) => storage.key(i)).map(name => ({ name, value: storage.getItem(name) }))"
	err = s.call(ctx, "list", "", list, &items)
	return items, err
}

// Clear takes all entries away.
func (s *WebStorage) Clear(ctx context.Context) error {
	return s.call(ctx, "clear", "", "storage => { storage.clear() }", nil)
}

// call runs a function on the storage. A document without an origin has none.
func (s *WebStorage) call(ctx context.Context, op, name, fn string, out any, args ...any) error {
	return s.page.do(ctx, op+" "+s.name, name, func(ctx context.Context) error {
		source := `function(...args) {
			let storage;
			try {
				storage = window.` + s.name + `;
			} catch {
				throw new Error('a page like ' + location.protocol + ' has no storage: go to an address of a site first');
			}
			return (` + fn + `)(storage, ...args);
		}`
		return s.page.mainFrame().evalFunc(ctx, utilityWorld, source, out, args...)
	})
}
