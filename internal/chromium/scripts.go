package chromium

import (
	"cmp"
	"encoding/json"
	"slices"
	"sync/atomic"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// SetScripts reaches the pages that are there, before it returns: a navigation that follows
// must not overtake it. Pages that open later take the list when they start.
func (c *Context) SetScripts(list []driver.InitScript, done func()) {
	b := c.browser
	b.mu.Lock()
	c.scripts = list
	var pages []*Page
	for _, p := range b.pages {
		if p.context == c {
			pages = append(pages, p)
		}
	}
	b.mu.Unlock()
	var missing atomic.Int64
	missing.Store(int64(len(pages)) + 1)
	answered := func() {
		if missing.Add(-1) == 0 && done != nil {
			done()
		}
	}
	for _, p := range pages {
		p.sendScripts(answered)
	}
	b.conn.Post(answered)
}

// SetScripts sends each process what changes for it.
func (p *Page) SetScripts(list []driver.InitScript, done func()) {
	p.mu.Lock()
	p.scripts = list
	p.mu.Unlock()
	p.sendScripts(done)
}

func (p *Page) sendScripts(done func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if done != nil {
		p.applied = append(p.applied, done)
	}
	for _, s := range p.sessions {
		if s.sentAll {
			s.sendScripts(func(method string, args any, then func(json.RawMessage, error)) { p.ask(s.cdp, method, args, then) })
		}
	}
	p.awaitAnswers()
}

// allScripts returns the scripts of the page and its context, in their order.
func (p *Page) allScripts() []driver.InitScript {
	if p.hidden {
		return nil
	}
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return slices.SortedFunc(slices.Values(slices.Concat(p.context.scripts, p.scripts)), func(a, b driver.InitScript) int {
		return cmp.Compare(a.Number, b.Number)
	})
}

// sendScripts tells a process which scripts are gone and which are new. Page.mu is held.
func (s *session) sendScripts(ask func(method string, args any, then func(json.RawMessage, error))) {
	remove := func(id string) {
		ask("Page.removeScriptToEvaluateOnNewDocument", params{"identifier": id}, nil)
	}
	list := s.page.allScripts()
	for number, id := range s.scripts {
		if slices.ContainsFunc(list, func(o driver.InitScript) bool { return o.Number == number }) {
			continue
		}
		delete(s.scripts, number)
		if id != "" {
			remove(id)
		}
	}
	for _, script := range list {
		if _, known := s.scripts[script.Number]; known {
			continue
		}
		if name := script.Binding; name != "" && !s.bindings[name] {
			s.bindings[name] = true
			ask("Runtime.addBinding", params{"name": name}, nil)
		}
		s.scripts[script.Number] = ""
		ask("Page.addScriptToEvaluateOnNewDocument", params{"source": script.Source, "runImmediately": script.Now || !s.sentAll}, func(raw json.RawMessage, _ error) {
			id := decode[struct {
				Identifier string `json:"identifier"`
			}](raw).Identifier
			if _, wanted := s.scripts[script.Number]; wanted {
				s.scripts[script.Number] = id
			} else if id != "" {
				remove(id) // before the answer it had no name
			}
		})
	}
}

func (s *session) onBindingCalled(raw json.RawMessage) {
	e := decode[struct {
		Payload string `json:"payload"`
		World   int    `json:"executionContextId"`
	}](raw)
	if w := s.contexts[e.World]; w != nil {
		s.page.tell(driver.BindingCalled{Frame: w.frameID, World: w, Text: e.Payload})
	}
}
