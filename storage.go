package saltimbanque

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// StateOption says what StorageState reads besides cookies and local storage.
type StateOption interface{ applyState(*stateConfig) }

type stateConfig struct {
	IndexedDB bool `json:"indexedDB"`
	OPFS      bool `json:"opfs"`
	passkeys  bool
}

type stateOption func(*stateConfig)

func (o stateOption) applyState(c *stateConfig) { o(c) }

// IncludeIndexedDB reads the databases too. Some sites keep their session there.
func IncludeIndexedDB() StateOption {
	return stateOption(func(c *stateConfig) { c.IndexedDB = true })
}

// IncludeOPFS reads the private files of the origins too, those of
// navigator.storage.getDirectory.
func IncludeOPFS() StateOption { return stateOption(func(c *stateConfig) { c.OPFS = true }) }

// IncludePasskeys reads the passkeys too, see BrowserContext.Passkeys, with their private keys.
func IncludePasskeys() StateOption { return stateOption(func(c *stateConfig) { c.passkeys = true }) }

// StorageState reads the cookies, and the local storage of every origin visited. Options add
// databases, files and passkeys.
//
//	state, err := page.Context().StorageState(ctx, saltimbanque.IncludeIndexedDB())
//	if err != nil {
//		return err
//	}
//	return state.Save("testdata/.auth/user.json")
func (c *BrowserContext) StorageState(ctx context.Context, opts ...StateOption) (s *StorageState, err error) {
	var cfg stateConfig
	for _, o := range opts {
		o.applyState(&cfg)
	}
	err = c.do(ctx, "storage state", "", func(ctx context.Context) error {
		s, err = c.save(ctx, cfg)
		if err != nil {
			return c.closedOr(c.browser.rootError(err))
		}
		return nil
	})
	return s, err
}

// SetStorageState removes what the context keeps, with databases, files, caches, passkeys and
// service workers, and puts state in its place. A nil state only removes. Open pages stay as they are,
// with their session storage: load them again.
//
//	err := page.Context().SetStorageState(ctx, admin)
func (c *BrowserContext) SetStorageState(ctx context.Context, state *StorageState) error {
	return c.do(ctx, "set the storage state", "", func(ctx context.Context) error {
		if state == nil {
			state = &StorageState{}
		}
		if err := state.check(); err != nil {
			return err
		}
		if err := c.contextError(c.driver.ClearCookies(ctx)); err != nil {
			return err
		}
		return c.closedOr(c.browser.rootError(c.restore(ctx, state, true)))
	})
}

// check refuses what no page can have.
func (s *StorageState) check() error {
	for _, o := range s.Origins {
		if u, err := url.Parse(o.Origin); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("%w: the origin %q of the storage state: write one such as https://shop.test", ErrInvalid, o.Origin)
		}
	}
	for _, k := range s.Passkeys {
		if _, err := k.read(); err != nil {
			return fmt.Errorf("the storage state: %w", err)
		}
	}
	return nil
}

// save reads the state of the context. Like Playwright's storageState it asks open
// pages first and visits the other origins in a hidden page without network.
func (c *BrowserContext) save(ctx context.Context, cfg stateConfig) (*StorageState, error) {
	b := c.browser
	jar, err := c.cookies(ctx)
	if err != nil {
		return nil, err
	}
	state := &StorageState{Cookies: jar, Origins: []OriginStorage{}}

	b.mu.Lock()
	origins := slices.Sorted(maps.Keys(c.origins))
	b.mu.Unlock()
	collect := injected.Storage(string(b.name), injected.CollectStorage)
	found := map[string]*OriginStorage{}
	for _, p := range c.Pages() {
		origin := originOf(p.URL())
		if found[origin] != nil || !slices.Contains(origins, origin) {
			continue
		}
		// A page that is busy is asked again below, through the hidden page.
		for _, r := range p.evalInFrames(ctx, collect, cfg) {
			if r.frame == p.mainFrame() {
				found[origin] = &OriginStorage{}
				if err := json.Unmarshal(r.value, found[origin]); err != nil {
					return nil, err
				}
			}
		}
	}
	err = c.visit(ctx, slices.DeleteFunc(slices.Clone(origins), func(o string) bool { return found[o] != nil }), func(f *Frame, origin string) error {
		found[origin] = &OriginStorage{}
		return f.evalFunc(ctx, utilityWorld, collect, found[origin], cfg)
	})
	if err != nil {
		return nil, err
	}
	for _, o := range origins {
		if !found[o].empty() {
			found[o].Origin = o
			state.Origins = append(state.Origins, *found[o])
		}
	}
	if cfg.passkeys {
		state.Passkeys = c.passkeysLike(nil)
	}
	return state, nil
}

// restore puts the state into the context. With clear, the origins lose first what they have.
func (c *BrowserContext) restore(ctx context.Context, state *StorageState, clear bool) error {
	cookies := make([]driver.Cookie, len(state.Cookies))
	for i, k := range state.Cookies {
		cookies[i] = k.wire()
	}
	if err := c.setCookies(ctx, cookies); err != nil {
		return err
	}
	if err := c.restorePasskeys(ctx, state.Passkeys, clear); err != nil {
		return err
	}
	origins := map[string]OriginStorage{}
	if clear {
		c.browser.mu.Lock()
		for origin := range c.origins {
			origins[origin] = OriginStorage{}
		}
		c.browser.mu.Unlock()
	}
	for _, o := range state.Origins {
		if clear || !o.empty() {
			origins[o.Origin] = o
		}
	}
	restore := injected.Storage(string(c.browser.name), injected.RestoreStorage)
	return c.visit(ctx, slices.Sorted(maps.Keys(origins)), func(f *Frame, origin string) error {
		return f.evalFunc(ctx, utilityWorld, restore, nil, origins[origin], clear)
	})
}

// visit opens each origin in a hidden page whose requests all get an empty answer
// from us, so that no server is contacted.
func (c *BrowserContext) visit(ctx context.Context, origins []string, fn func(f *Frame, origin string) error) error {
	if len(origins) == 0 {
		return nil
	}
	p, err := c.openPage(ctx, driver.NewPage{Hidden: true})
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
