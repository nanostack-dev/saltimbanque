package saltimbanque

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

const (
	readStorageJS = `(() => {
		const items = [];
		for (let i = 0; i < localStorage.length; i++) {
			const name = localStorage.key(i);
			items.push({ name, value: localStorage.getItem(name) });
		}
		return items;
	})()`
	writeStorageJS = `function(items) {
		for (const { name, value } of items)
			localStorage.setItem(name, value);
	}`
)

// save reads the state of the context. Like Playwright's storageState it asks open
// pages first and visits the other origins in a hidden page without network.
func (c *BrowserContext) save(ctx context.Context) (*StorageState, error) {
	b := c.browser
	jar, err := c.cookies(ctx)
	if err != nil {
		return nil, err
	}
	state := &StorageState{Cookies: jar, Origins: []OriginStorage{}}

	b.mu.Lock()
	origins := slices.Sorted(maps.Keys(c.origins))
	b.mu.Unlock()
	found := map[string][]NameValue{}
	for _, p := range c.Pages() {
		origin := originOf(p.URL())
		if _, done := found[origin]; done || !slices.Contains(origins, origin) {
			continue
		}
		// A page that is busy is asked again below, through the hidden page.
		for _, r := range p.evalInFrames(ctx, "function() { return self === top ? "+readStorageJS+" : null }") {
			if r.frame == p.mainFrame() {
				var items []NameValue
				if err := json.Unmarshal(r.value, &items); err != nil {
					return nil, err
				}
				found[origin] = items
			}
		}
	}
	err = c.visit(ctx, slices.DeleteFunc(slices.Clone(origins), func(o string) bool { _, done := found[o]; return done }), func(f *Frame, origin string) error {
		var items []NameValue
		err := f.eval(ctx, utilityWorld, readStorageJS, &items)
		found[origin] = items
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, o := range origins {
		if len(found[o]) > 0 {
			state.Origins = append(state.Origins, OriginStorage{Origin: o, LocalStorage: found[o]})
		}
	}
	return state, nil
}

// restore fills a new context.
func (c *BrowserContext) restore(ctx context.Context, state *StorageState) error {
	cookies := make([]driver.Cookie, len(state.Cookies))
	for i, k := range state.Cookies {
		cookies[i] = k.wire()
	}
	if err := c.setCookies(ctx, cookies); err != nil {
		return err
	}
	items := map[string][]NameValue{}
	for _, o := range state.Origins {
		if len(o.LocalStorage) > 0 {
			items[o.Origin] = o.LocalStorage
		}
	}
	return c.visit(ctx, slices.Sorted(maps.Keys(items)), func(f *Frame, origin string) error {
		return f.evalFunc(ctx, utilityWorld, writeStorageJS, nil, items[origin])
	})
}

// visit opens each origin in a hidden page whose requests all get an empty answer
// from us, so that no server is contacted.
func (c *BrowserContext) visit(ctx context.Context, origins []string, fn func(f *Frame, origin string) error) error {
	if len(origins) == 0 {
		return nil
	}
	p, err := c.openPage(ctx, true)
	if err != nil {
		return err
	}
	for _, origin := range origins {
		if _, err = p.mainFrame().goTo(ctx, origin, "", Load); err == nil {
			err = fn(p.mainFrame(), origin)
		}
		if err != nil {
			err = fmt.Errorf("storage of %s: %w", origin, err)
			break
		}
	}
	if closeErr := p.close(); err == nil {
		err = closeErr
	}
	return err
}

func originOf(address string) string {
	scheme, rest, ok := strings.Cut(address, "://")
	if !ok {
		return ""
	}
	host, _, _ := strings.Cut(rest, "/")
	host, _, _ = strings.Cut(host, "?")
	host, _, _ = strings.Cut(host, "#")
	return scheme + "://" + host
}
