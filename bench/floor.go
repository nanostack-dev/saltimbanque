package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium"
	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// The floor does the work of a measure with as few commands as the protocol allows, and
// it checks nothing: not that an element is visible, at rest or not covered, and not that
// a click arrived. What it takes is the part of Chromium. The rest of a time is ours.

// floorPage is one tab.
type floorPage struct {
	place string // the browser context
	page  *cdp.Session
	child *cdp.Session // of an iframe of another site
	loads chan struct{}
}

func floor(ctx context.Context, name string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second) // nothing here notices a lost click
	defer cancel()
	prefix := os.Getenv("BENCH_PREFIX")
	profile, err := os.MkdirTemp("", "floor-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(profile)
	args, err := chromium.Kind{}.Command(driver.LaunchOptions{Profile: profile, Args: switches()})
	if err != nil {
		return err
	}
	theirIn, commands, err := os.Pipe()
	if err != nil {
		return err
	}
	messages, theirOut, err := os.Pipe()
	if err != nil {
		return err
	}
	browser := exec.Command(os.Getenv("SALTIMBANQUE_CHROMIUM"), args...)
	browser.ExtraFiles = []*os.File{theirIn, theirOut}
	if err := browser.Start(); err != nil {
		return err
	}
	theirIn.Close()
	theirOut.Close()
	conn := cdp.NewConn(messages, commands, nil)
	defer func() {
		conn.Root().Send("Browser.close", nil, nil)
		err = errors.Join(err, browser.Wait())
	}()
	if err := conn.Root().Call(ctx, "Browser.getVersion", nil, nil); err != nil {
		return err
	}

	if n, ok := strings.CutPrefix(name, "tests-"); ok {
		return runTests(n, func(name string, shows bool) error {
			p, err := openFloor(ctx, conn)
			if err != nil {
				return err
			}
			if err := p.scenario(ctx, prefix, "form"); err != nil {
				return err
			}
			if shows {
				if err := p.outcome(ctx, name); err != nil {
					return err
				}
			}
			return conn.Root().Call(ctx, "Target.disposeBrowserContext", map[string]any{"browserContextId": p.place}, nil)
		})
	}
	if count, ok := strings.CutPrefix(name, "pages-"); ok {
		n, err := strconv.Atoi(count)
		if err != nil {
			return err
		}
		start := time.Now()
		var p *floorPage
		for range n {
			if p, err = openFloor(ctx, conn); err != nil {
				return err
			}
			if err := p.open(ctx, prefix+"/react"); err != nil {
				return err
			}
		}
		report(name, time.Since(start))
		time.Sleep(time.Second)
		return p.outcome(ctx, name)
	}

	p, err := openFloor(ctx, conn)
	if err != nil {
		return err
	}
	if name == "clicks" || name == "fills" {
		times, action := 1000, step{Do: "click", Selector: "#agree"}
		if name == "fills" {
			times, action = 200, step{Do: "fill", Selector: "#name"}
		}
		if err := p.open(ctx, prefix+"/form"); err != nil {
			return err
		}
		action.Value = "0"
		if err := p.run(ctx, action, prefix); err != nil {
			return err
		}
		if err := evaluate(ctx, p.page, "("+countJS+")(); 0", new(int)); err != nil {
			return err
		}
		start := time.Now()
		for i := range times {
			action.Value = strconv.Itoa(i)
			if err := p.run(ctx, action, prefix); err != nil {
				return err
			}
		}
		report(name, time.Since(start))
		return p.outcome(ctx, name)
	}
	start := time.Now()
	if err := p.scenario(ctx, prefix, name); err != nil {
		return err
	}
	report(name, time.Since(start))
	return p.outcome(ctx, name)
}

func (p *floorPage) scenario(ctx context.Context, prefix, name string) error {
	steps, err := stepsOf(name)
	if err != nil {
		return err
	}
	for i, s := range steps {
		if err := p.run(ctx, s, prefix); err != nil {
			return fmt.Errorf("%s, step %d: %w", name, i+1, err)
		}
	}
	return nil
}

func (p *floorPage) outcome(ctx context.Context, name string) error {
	in := p.page
	if name == "iframe" {
		in = p.child
	}
	var state string
	if err := evaluate(ctx, in, "("+outcomeJS+")()", &state); err != nil {
		return err
	}
	printState(name, state)
	return nil
}

func openFloor(ctx context.Context, conn *cdp.Conn) (*floorPage, error) {
	var made struct{ BrowserContextID, TargetID, SessionID string }
	if err := conn.Root().Call(ctx, "Target.createBrowserContext", nil, &made); err != nil {
		return nil, err
	}
	target := map[string]any{"url": "about:blank", "browserContextId": made.BrowserContextID}
	if err := conn.Root().Call(ctx, "Target.createTarget", target, &made); err != nil {
		return nil, err
	}
	if err := conn.Root().Call(ctx, "Target.attachToTarget", map[string]any{"targetId": made.TargetID, "flatten": true}, &made); err != nil {
		return nil, err
	}
	p := &floorPage{place: made.BrowserContextID, page: conn.Session(made.SessionID), loads: make(chan struct{}, 100)}
	p.page.Handle(func(method string, params json.RawMessage) {
		switch method {
		case "Page.loadEventFired":
			p.loads <- struct{}{}
		case "Target.attachedToTarget":
			var e struct{ SessionID string }
			_ = json.Unmarshal(params, &e)
			p.child = conn.Session(e.SessionID) // before the load of the page around it
		}
	})
	p.page.Send("Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, nil)
	p.page.Send("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, nil)
	return p, p.page.Call(ctx, "Page.enable", nil, nil)
}

func (p *floorPage) open(ctx context.Context, url string) error {
	if err := p.page.Call(ctx, "Page.navigate", map[string]any{"url": url}, nil); err != nil {
		return err
	}
	select {
	case <-p.loads:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// findJS knows only the selectors of the scenarios.
const findJS = `const find = s => {
	const role = /^role=button\[name="(.*)"\]/.exec(s), text = /^(?:li >> )?text=(.*)/.exec(s);
	if (role) { for (const b of document.getElementsByTagName('button')) if (b.textContent === role[1]) return b; return null; }
	if (text) {
		if (!document.body) return null;
		const nodes = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
		while (nodes.nextNode())
			if (nodes.currentNode.data.includes(text[1]) && nodes.currentNode.parentNode.localName !== 'script') return nodes.currentNode;
		return null;
	}
	return document.querySelector(s);
};`

func evaluate(ctx context.Context, s *cdp.Session, script string, out any) error {
	var r struct {
		Result struct{ Value json.RawMessage }
	}
	if err := s.Call(ctx, "Runtime.evaluate", map[string]any{"expression": "{" + findJS + script + "}", "returnByValue": true, "awaitPromise": true}, &r); err != nil {
		return err
	}
	return json.Unmarshal(r.Result.Value, out)
}

func (p *floorPage) run(ctx context.Context, s step, prefix string) error {
	in := p.page
	if s.Frame != "" {
		in = p.child
	}
	selector, _ := json.Marshal(s.Selector)
	switch s.Do {
	case "goto":
		if err := p.open(ctx, strings.ReplaceAll(s.URL, "{PREFIX}", prefix)); err != nil || p.child == nil {
			return err
		}
		// The browser sends input to an iframe of another process by the last picture.
		return evaluate(ctx, p.child, "new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done(1))))", new(int))
	case "fill":
		if err := evaluate(ctx, in, fmt.Sprintf("find(%s).select(); 0", selector), new(int)); err != nil {
			return err
		}
		return p.page.Call(ctx, "Input.insertText", map[string]any{"text": s.Value}, nil)
	case "click":
		var at, around [2]float64
		if s.Frame != "" {
			if err := evaluate(ctx, p.page, "const r = document.querySelector('iframe').getClientRects()[0]; [r.x + 2, r.y + 2]", &around); err != nil {
				return err
			}
		}
		if err := evaluate(ctx, in, fmt.Sprintf(`const e = find(%s); let r = e.getBoundingClientRect();
			if (r.top < 0 || r.bottom > innerHeight) { e.scrollIntoView({ block: 'center' }); r = e.getBoundingClientRect(); }
			[r.x + r.width / 2, r.y + r.height / 2]`, selector), &at); err != nil {
			return err
		}
		event := func(kind, button string, count int) *cdp.Call {
			return p.page.Start("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": at[0] + around[0], "y": at[1] + around[1], "button": button, "clickCount": count})
		}
		for _, call := range []*cdp.Call{event("mouseMoved", "none", 0), event("mousePressed", "left", 1), event("mouseReleased", "left", 1)} {
			select {
			case r := <-call.Reply():
				if r.Err != nil {
					return r.Err
				}
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	case "expect":
		for ctx.Err() == nil { // a document that is on its way out answers with an error
			var found bool
			if evaluate(ctx, in, fmt.Sprintf("!!find(%s)", selector), &found) == nil && found {
				return nil
			}
		}
		return ctx.Err()
	}
	return fmt.Errorf("unknown step %q", s.Do)
}
