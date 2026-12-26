package saltimbanque

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// PersistentOption is a LaunchOption or a ContextOption.
type PersistentOption interface {
	applyPersistent(*launchConfig, *contextConfig)
}

// LaunchPersistent starts a browser whose profile stays in dir: cookies, storage and cache are
// there again the next time. It makes the directory if there is none, and an empty dir stands
// for a temporary one. One browser at a time can use a directory. Never take the profile of
// the browser of a person.
//
// The browser has one context with one empty page. Close of the context ends the browser.
//
//	bc, err := saltimbanque.LaunchPersistent(ctx, "testdata/profile", saltimbanque.Headed(), saltimbanque.Locale("fr-FR"))
//	if err != nil {
//		return err
//	}
//	defer bc.Close()
//	page := bc.Pages()[0]
//
//saltimbanquetest:plain
func LaunchPersistent(ctx context.Context, dir string, opts ...PersistentOption) (*BrowserContext, error) {
	cfg := launchConfig{persistent: true}
	inside := makeContextConfig(func(c *contextConfig) {
		for _, o := range opts {
			o.applyPersistent(&cfg, c)
		}
	})
	if err := inside.check(); err != nil {
		return nil, openError(err)
	}
	next, err := newLogins(inside.credentials)
	if err != nil {
		return nil, openError(err)
	}
	cfg.certificates, cfg.lax = inside.certificates, inside.page.IgnoreHTTPSErrors
	if dir != "" {
		if cfg.userData, err = filepath.Abs(dir); err != nil {
			return nil, launchError("launch", err)
		}
	}
	ctx, cancel := withDefaultTimeout(ctx, launchLimit)
	defer cancel()
	b, err := launchTwice(ctx, &cfg)
	if err != nil {
		return nil, err
	}
	c, err := b.openProfile(ctx, inside, next)
	if err == nil {
		_, err = c.openPage(ctx, driver.NewPage{})
	}
	if err != nil {
		return nil, errors.Join(launchError("launch", b.rootError(err)), b.Close())
	}
	return c, nil
}

func (b *Browser) openProfile(ctx context.Context, cfg contextConfig, next *logins) (c *BrowserContext, err error) {
	err = b.driver.DefaultContext(ctx, b.policy.settings(cfg.page), func(inBrowser driver.Context) {
		c = b.addContext(inBrowser, cfg, b.policy, next)
		c.persistent, c.shared, c.arriving = true, b.isShared(), b.isShared()
	})
	if err == nil {
		err = c.prepare(ctx)
	}
	return c, err
}
