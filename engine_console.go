package saltimbanque

import (
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

func (p *Page) owner() *Browser { return p.browser }

// watch tells the driver what somebody wants to know, and askAbout who listens now.
// browserState.mu is held.
func (p *Page) watch() {
	p.notify()
	if !p.hidden {
		p.driver.SetWatch(p.wanted(), nil)
	}
}

func (p *Page) wanted() driver.Watch {
	own, all := &p.on, &p.context.on
	always := p.held || p.config().history
	return driver.Watch{
		Console: always || len(p.contentTags) > 0 ||
			own.console.heard() || all.console.heard() || own.pageError.heard() || all.pageError.heard(),
		Requests: always || own.trafficHeard() || p.context.requestsWanted() || len(p.requestLookouts)+len(p.responseLookouts) > 0,
		Bodies:   p.context.bodies(p.held || p.leases > 0 || len(p.responseLookouts) > 0, &own.traffic, &all.traffic),
	}
}

func (c *BrowserContext) owner() *Browser { return c.browser }

func (c *BrowserContext) config() *contextConfig { return &c.cfg }

func (c *BrowserContext) watch() {
	for _, p := range c.pages {
		p.watch()
	}
	var wanted driver.Watch
	if c.requestsWanted() {
		wanted = driver.Watch{Requests: true, Bodies: c.bodies(false, &c.on.traffic)}
	}
	if wanted != c.watched {
		c.watched = wanted
		told := make(chan struct{})
		c.telling.Store(&told)
		c.driver.SetWatch(wanted, func() {
			close(told)
			c.telling.CompareAndSwap(&told, nil)
		})
	}
}

// historyLimit is how many messages, and how many errors, a page keeps. As in Playwright.
const historyLimit = 200

func (p *Page) onConsoleMessage(e driver.Console) {
	if e.Lost {
		publish(p, &p.on.console, &p.context.on.console, messageCalls, tooManyBytes, ConsoleMessage{})
		return
	}
	if fn := p.contentTags[e.Text]; fn != nil && e.Type == "debug" {
		fn()
		return
	}
	m := ConsoleMessage{Type: e.Type, Text: cutText(e.Text), URL: cutText(e.URL), Line: e.Line, Column: e.Column, Time: e.Time, Page: p}
	if p.config().history {
		p.memory.console.add(m, historyLimit)
	}
	publish(p, &p.on.console, &p.context.on.console, messageCalls, len(m.Text)+len(m.URL), m)
}

func (p *Page) onException(e driver.Exception) {
	if e.Lost {
		publish(p, &p.on.pageError, &p.context.on.pageError, errorCalls, tooManyBytes, PageError{})
		return
	}
	m := PageError{Name: cutText(e.Name), Message: cutText(e.Message), Stack: cutText(e.Stack), URL: cutText(e.URL), Line: e.Line, Column: e.Column, Page: p}
	if p.config().history {
		p.memory.errors.add(m, historyLimit)
	}
	publish(p, &p.on.pageError, &p.context.on.pageError, errorCalls, len(m.Name)+len(m.Message)+len(m.Stack)+len(m.URL), m)
}

// cutText shortens a text of the page. It copies, so that the whole text can go.
func cutText(s string) string {
	if len(s) <= maxCallbackText {
		return s
	}
	return strings.ToValidUTF8(strings.Clone(s[:maxCallbackText]), "")
}
