package chromium

import (
	"context"
	"errors"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

type params = map[string]any

// Context is a browser context.
type Context struct {
	browser *Browser
	id      driver.ContextID
	ofUser  bool // of the profile: commands do not name it

	// opening admits one Target.createTarget at a time, so that the target that attaches
	// without an opener is the one asked for.
	opening chan struct{}

	// Guarded by Browser.mu.
	settings driver.Settings // of new pages, and of service workers
	reaching bool            // the settings hold for workers without a page
	hiding   bool            // the next target is a hidden page
	allowing bool            // downloads are allowed
	watch    driver.Watch    // for service workers
	scripts  []driver.InitScript
	sweeping bool                       // sweep runs
	files    map[driver.DownloadID]bool // downloads that were announced and not cancelled

	// Only for the dispatcher, see ask.
	unanswered int
	applied    []func()
}

var _ driver.Context = (*Context)(nil)

// NewContext refuses downloads at once: Chromium allows them in a new context, and tells of
// those that it refuses too.
func (b *Browser) NewContext(ctx context.Context, s driver.Settings) (driver.Context, error) {
	type created struct {
		ID driver.ContextID `json:"browserContextId"`
	}
	args := params{"disposeOnDetach": true}
	if s.Proxy != "" {
		args["proxyServer"] = "http://" + s.Proxy
		args["proxyBypassList"] = "<-loopback>" // it does not inherit that of the browser
	}
	res, err := create(ctx, b, "Target.createBrowserContext", args, func(res created, late bool) {
		if late && res.ID != "" {
			b.root.Send("Target.disposeBrowserContext", params{"browserContextId": res.ID}, nil)
		}
	})
	if err != nil {
		return nil, err
	}
	c := b.context(res.ID, s)
	if err := c.open(ctx); err != nil {
		b.root.Send("Target.disposeBrowserContext", params{"browserContextId": c.id}, nil)
		return nil, err
	}
	return c, nil
}

func (b *Browser) context(id driver.ContextID, s driver.Settings) *Context {
	return &Context{browser: b, id: id, settings: s, reaching: reachesWorkers(&s), opening: make(chan struct{}, 1), files: map[driver.DownloadID]bool{}}
}

// open refuses downloads, and lets targets find the context.
func (c *Context) open(ctx context.Context) error {
	if !c.settings.Untouched {
		if err := c.browser.root.Call(ctx, "Browser.setDownloadBehavior", c.downloads(""), nil); err != nil {
			return translate(err)
		}
	}
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	c.browser.contexts[c.id] = c
	return nil
}

// DefaultContext finds the context that the browser has made for its profile.
func (b *Browser) DefaultContext(ctx context.Context, s driver.Settings, known func(driver.Context)) error {
	var res struct {
		ID driver.ContextID `json:"defaultBrowserContextId"`
	}
	if err := b.root.Call(ctx, "Target.getBrowserContexts", nil, &res); err != nil {
		return translate(err)
	}
	if res.ID == "" {
		return errors.New("this version of the browser does not name the context of its profile: use a newer one")
	}
	c := b.context(res.ID, s)
	c.ofUser = true
	if err := c.open(ctx); err != nil {
		return err
	}
	known(c)
	told := make(chan struct{})
	b.conn.Post(func() {
		defer close(told)
		early := b.early
		b.early, b.waits = nil, false
		for _, e := range early {
			b.onAttached(e)
		}
	})
	select { // the open pages are known
	case <-told:
		return nil
	case <-b.conn.Done():
		return translate(cdp.ErrDisconnected)
	}
}

// named adds the context to the parameters of a command.
func (c *Context) named(p params) params {
	if !c.ofUser {
		p["browserContextId"] = c.id
	}
	return p
}

// ID returns the number of the context.
func (c *Context) ID() driver.ContextID { return c.id }

// NewPage opens a page. Its target attaches before the answer to the command.
func (c *Context) NewPage(ctx context.Context, p driver.NewPage) (driver.PageID, error) {
	select {
	case c.opening <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	c.browser.mu.Lock()
	c.hiding = p.Hidden
	c.browser.mu.Unlock()
	type created struct {
		ID driver.PageID `json:"targetId"`
	}
	target, err := create(ctx, c.browser, "Target.createTarget", c.named(params{"url": "about:blank", "background": p.Background}), func(target created, late bool) {
		<-c.opening // not before: the target could pass for the one of the next call
		if late && target.ID != "" {
			c.browser.discard(target.ID)
		}
	})
	return target.ID, err
}

// Close disposes of the context. One that is gone is closed. That of the profile ends with
// the browser.
func (c *Context) Close(ctx context.Context) error {
	err := c.browser.root.Call(ctx, "Target.disposeBrowserContext", params{"browserContextId": c.id}, nil)
	c.browser.mu.Lock()
	delete(c.browser.contexts, c.id)
	c.browser.mu.Unlock()
	if isRefused(err) || errors.Is(err, cdp.ErrDisconnected) {
		return nil
	}
	return err
}

type cookie struct {
	Name      string     `json:"name"`
	Value     string     `json:"value"`
	Domain    string     `json:"domain"`
	Path      string     `json:"path"`
	Expires   *float64   `json:"expires,omitempty"`
	HTTPOnly  bool       `json:"httpOnly"`
	Secure    bool       `json:"secure"`
	SameSite  string     `json:"sameSite,omitempty"`
	Partition *partition `json:"partitionKey,omitempty"`
}

type partition struct {
	Site     string `json:"topLevelSite"`
	Ancestor bool   `json:"hasCrossSiteAncestor"`
}

// Cookies returns the cookies of all sites.
func (c *Context) Cookies(ctx context.Context) ([]driver.Cookie, error) {
	var jar struct {
		Cookies []cookie `json:"cookies"`
	}
	if err := c.browser.root.Call(ctx, "Storage.getCookies", c.named(params{}), &jar); err != nil {
		return nil, translate(err)
	}
	list := make([]driver.Cookie, len(jar.Cookies))
	for i, k := range jar.Cookies {
		list[i] = driver.Cookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path, SameSite: k.SameSite, Expires: -1, HTTPOnly: k.HTTPOnly, Secure: k.Secure}
		if k.Expires != nil {
			list[i].Expires = *k.Expires
		}
		if k.Partition != nil {
			list[i].PartitionKey, list[i].CrossSiteAncestor = k.Partition.Site, k.Partition.Ancestor
		}
	}
	return list, nil
}

// SetCookies adds cookies, or replaces them.
func (c *Context) SetCookies(ctx context.Context, list []driver.Cookie) error {
	cookies := make([]cookie, len(list))
	for i, k := range list {
		cookies[i] = cookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path, HTTPOnly: k.HTTPOnly, Secure: k.Secure, SameSite: k.SameSite}
		if k.Expires >= 0 {
			cookies[i].Expires = &k.Expires
		}
		if k.PartitionKey != "" {
			cookies[i].Partition = &partition{k.PartitionKey, k.CrossSiteAncestor}
		}
	}
	return translate(c.browser.root.Call(ctx, "Storage.setCookies", c.named(params{"cookies": cookies}), nil))
}

// ClearCookies removes all cookies.
func (c *Context) ClearCookies(ctx context.Context) error {
	return translate(c.browser.root.Call(ctx, "Storage.clearCookies", c.named(params{}), nil))
}
