package saltimbanque

import (
	"context"
	"errors"
)

// CloseOption changes Page.Close.
type CloseOption interface{ applyClose(*closeConfig) }

type closeConfig struct{ ask bool }

type closeOption func(*closeConfig)

func (o closeOption) applyClose(c *closeConfig) { o(c) }

// RunBeforeUnload runs the beforeunload handlers of the page before it closes. Their dialog goes
// to the functions of OnDialog, and the page stays open when one of them dismisses it. Close does
// not wait for that:
//
//	_, err := saltimbanque.Next(ctx, page.OnClose, func(context.Context) error {
//		return page.Close(saltimbanque.RunBeforeUnload())
//	}, nil)
//
// Browsers run these handlers only when somebody has clicked or typed in the page before. A
// video of the page ends here, also when the page stays.
func RunBeforeUnload() CloseOption { return closeOption(func(c *closeConfig) { c.ask = true }) }

// Close closes the page, without asking its beforeunload handlers. It waits until the page is gone
// and its video is complete. A context that Browser.NewPage has made goes away with its page.
func (p *Page) Close(opts ...CloseOption) error {
	const op = "close page"
	var cfg closeConfig
	for _, o := range opts {
		o.applyClose(&cfg)
	}
	return p.perform(context.Background(), op, "", func(context.Context) error {
		var err error
		if cfg.ask {
			err = p.askToClose()
		} else if err = p.close(); p.context.ownedByPage && p.opener == nil {
			err = errors.Join(err, p.context.Close())
		}
		if err != nil {
			return p.fail(op, "", nil, "", err)
		}
		return nil
	})
}

func (p *Page) close() error {
	p.browser.mu.Lock()
	p.closing = true
	p.browser.mu.Unlock()
	p.finishCopies()
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	return p.driver.Close(ctx)
}

func (p *Page) askToClose() error {
	p.browser.mu.Lock()
	p.asked = true
	gone := p.gone
	p.browser.mu.Unlock()
	if gone != nil {
		return nil // as for a page that is closed twice
	}
	p.finishCopies()
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	err := p.awaitRefusal(ctx)
	if err == nil {
		err = p.driverError(p.driver.AskToClose(ctx))
	}
	if errors.Is(err, errPageClosed) {
		return nil // before the browser has answered
	}
	return err
}

// finishCopies gets out of the browser what goes away with the page.
func (p *Page) finishCopies() {
	ctx, cancel := context.WithTimeout(context.Background(), copyLimit)
	defer cancel()
	p.awaitCopies(ctx)
	p.endVideos()
}

// BringToFront activates the tab in the window of a headed browser. Pages that are behind it
// work all the same.
func (p *Page) BringToFront(ctx context.Context) error {
	return p.do(ctx, "bring to front", "", func(ctx context.Context) error { return p.driverError(p.driver.Activate(ctx)) })
}
