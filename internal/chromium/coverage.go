package chromium

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// counting is a driver.Counting. It follows Playwright's crCoverage.ts. The dispatcher alone uses
// the fields.
//
// Only the last document counts. The browser forgets the counts of one with the document, and
// nobody can ask in time: from the start of a navigation it holds commands back for the next
// document, also while the request is paused.
type counting struct {
	*remote
	world   string       // name of the one that our scripts run in
	ours    map[int]bool // its contexts
	what    driver.Coverage
	scripts map[string]*string // their texts, by id
	styles  map[string]*styleSheet
	listed  []*styleSheet // oldest first
	again   chan struct{} // of restartStyles; closed when the styles are counted again
}

type styleSheet struct {
	url, text string
	rules     []usage
}

// StartCoverage is a part of driver.Coverer.
func (p *Page) StartCoverage(ctx context.Context, what driver.Coverage) (driver.Counting, error) {
	c := &counting{world: p.world, ours: map[int]bool{}, what: what, scripts: map[string]*string{}, styles: map[string]*styleSheet{}}
	made, err := p.browser.attachTo(ctx, string(p.id), c.onEvent)
	if err != nil {
		return nil, err
	}
	c.remote = made
	commands := []order{{"Runtime.enable", nil}}
	if what.Scripts {
		commands = append(commands,
			order{"Profiler.enable", nil},
			order{"Profiler.startPreciseCoverage", params{"callCount": true, "detailed": true}},
			order{"Debugger.enable", nil},
			order{"Debugger.setSkipAllPauses", params{"skip": true}})
	}
	if what.Styles {
		commands = append(commands, order{"DOM.enable", nil})
		commands = append(commands, countStyles...)
	}
	for _, one := range commands[:len(commands)-1] {
		c.cdp.Send(one.method, one.args, nil)
	}
	last := commands[len(commands)-1]
	if err := c.cdp.Call(ctx, last.method, last.args, nil); err != nil {
		c.drop()
		return nil, c.failure(err)
	}
	return c, nil
}

var countStyles = []order{{"CSS.enable", nil}, {"CSS.startRuleUsageTracking", nil}}

// restartStyles helps when the browser says that a style sheet has no text. Under load it can lose
// the text of one that a page has just loaded, and then it tells of none of its rules. Counting from
// new finds the text, and the rules that apply. A sheet can be empty, so once in a document is
// enough.
func (c *counting) restartStyles() {
	if c.again != nil {
		return
	}
	again := make(chan struct{})
	c.again = again
	clear(c.styles)
	c.listed = nil
	c.cdp.Send("CSS.disable", nil, nil)
	c.cdp.Send(countStyles[0].method, nil, nil)
	c.cdp.Send(countStyles[1].method, nil, func(json.RawMessage, error) { close(again) })
}

// settle waits until all style sheets are here with their texts. The browser tells of new ones
// after it has answered a command, then we ask for their texts, and then restartStyles can begin.
func (c *counting) settle(ctx context.Context) error {
	var before chan struct{}
	for {
		for range 2 {
			if err := c.cdp.Call(ctx, "DOM.getDocument", params{"depth": 0}, nil); err != nil {
				return err
			}
		}
		now := make(chan chan struct{}, 1)
		c.cdp.Send("DOM.getDocument", params{"depth": 0}, func(json.RawMessage, error) { now <- c.again })
		var again chan struct{}
		select {
		case again = <-now:
		case <-ctx.Done():
			return ctx.Err()
		}
		if again == nil || again == before {
			return nil
		}
		before = again
		select {
		case <-again:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// onEvent runs on the dispatcher.
func (c *counting) onEvent(method string, raw json.RawMessage) {
	switch method {
	case "Runtime.executionContextCreated":
		if at := decode[struct {
			Context contextPayload `json:"context"`
		}](raw).Context; at.Name == c.world {
			c.ours[at.ID] = true
		}
	case "Runtime.executionContextsCleared":
		clear(c.ours)
		clear(c.scripts)
		clear(c.styles)
		c.listed, c.again = nil, nil
	case "Debugger.paused":
		c.cdp.Send("Debugger.resume", nil, nil)
	case "Debugger.scriptParsed":
		e := decode[struct {
			ID      string `json:"scriptId"`
			URL     string `json:"url"`
			Context int    `json:"executionContextId"`
		}](raw)
		if e.URL == "" && !c.what.Anonymous || c.ours[e.Context] {
			return
		}
		text := new(string)
		c.scripts[e.ID] = text
		c.cdp.Send("Debugger.getScriptSource", params{"scriptId": e.ID}, func(raw json.RawMessage, _ error) {
			*text = decode[struct {
				Source string `json:"scriptSource"`
			}](raw).Source
		})
	case "CSS.styleSheetAdded":
		e := decode[struct {
			Header struct {
				ID  string `json:"styleSheetId"`
				URL string `json:"sourceURL"`
			} `json:"header"`
		}](raw).Header
		if e.URL == "" {
			return // made by a script, or by us
		}
		sheet := &styleSheet{url: e.URL}
		c.styles[e.ID] = sheet
		c.listed = append(c.listed, sheet)
		c.cdp.Send("CSS.getStyleSheetText", params{"styleSheetId": e.ID}, func(raw json.RawMessage, err error) {
			sheet.text = decode[struct {
				Text string `json:"text"`
			}](raw).Text
			if err == nil && sheet.text == "" && c.styles[e.ID] == sheet {
				c.restartStyles()
			}
		})
	}
}

// Stop is a part of driver.Counting.
func (c *counting) Stop(ctx context.Context) (driver.Counted, error) {
	defer c.drop()
	var counted struct {
		Result []struct {
			ID        string          `json:"scriptId"`
			URL       string          `json:"url"`
			Functions json.RawMessage `json:"functions"`
		} `json:"result"`
	}
	if c.what.Scripts {
		if err := c.cdp.Call(ctx, "Profiler.takePreciseCoverage", nil, &counted); err != nil {
			return driver.Counted{}, c.failure(err)
		}
	}
	var used struct {
		RuleUsage []usage `json:"ruleUsage"`
	}
	if c.what.Styles {
		if err := c.settle(ctx); err != nil {
			return driver.Counted{}, c.failure(err)
		}
		if err := c.cdp.Call(ctx, "CSS.stopRuleUsageTracking", nil, &used); err != nil {
			return driver.Counted{}, c.failure(err)
		}
	}
	// The texts that we have asked for are here with this answer.
	done := make(chan driver.Counted, 1)
	c.cdp.Send("Runtime.disable", nil, func(json.RawMessage, error) {
		var all driver.Counted
		for _, s := range counted.Result {
			if text := c.scripts[s.ID]; text != nil {
				all.Scripts = append(all.Scripts, driver.Script{URL: s.URL, ID: s.ID, Source: *text, Functions: s.Functions})
			}
		}
		for _, rule := range used.RuleUsage {
			if sheet := c.styles[rule.ID]; sheet != nil {
				sheet.rules = append(sheet.rules, rule)
			}
		}
		for _, s := range c.listed {
			all.Styles = append(all.Styles, driver.Style{URL: s.url, Text: s.text, Used: usedParts(s.text, s.rules)})
		}
		done <- all
	})
	select {
	case all := <-done:
		return all, nil
	case <-ctx.Done():
		return driver.Counted{}, ctx.Err()
	}
}

// usage is a rule of a style sheet. Its offsets count UTF-16 units, as in JavaScript.
type usage struct {
	ID    string  `json:"styleSheetId"`
	Start float64 `json:"startOffset"`
	End   float64 `json:"endOffset"`
	Used  bool    `json:"used"`
}

// usedParts joins the rules that were used. One can stand in another, as in @media, and then the
// inner one counts.
func usedParts(text string, rules []usage) []driver.Range {
	type edge struct {
		at   float64
		rule usage
		end  bool
	}
	var edges []edge
	for _, r := range rules {
		if r.End > r.Start {
			edges = append(edges, edge{r.Start, r, false}, edge{r.End, r, true})
		}
	}
	slices.SortStableFunc(edges, func(a, b edge) int {
		// The outer one opens first and closes last.
		longer := cmp.Compare(b.rule.End-b.rule.Start, a.rule.End-a.rule.Start)
		switch {
		case a.at != b.at:
			return cmp.Compare(a.at, b.at)
		case a.end != b.end && a.end:
			return -1
		case a.end != b.end:
			return 1
		case a.end:
			return -longer
		}
		return longer
	})
	var open []bool
	var parts []driver.Range
	last := 0
	for _, e := range edges {
		at := int(e.at)
		if n := len(open); n > 0 && open[n-1] && last < at {
			if k := len(parts); k > 0 && parts[k-1].End == last {
				parts[k-1].End = at
			} else {
				parts = append(parts, driver.Range{Start: last, End: at})
			}
		}
		last = at
		if e.end {
			open = open[:len(open)-1]
		} else {
			open = append(open, e.rule.Used)
		}
	}
	parts = slices.DeleteFunc(parts, func(r driver.Range) bool { return r.End-r.Start <= 1 }) // a bracket between two
	return inBytes(text, parts)
}

// inBytes turns offsets of UTF-16 units into those of bytes.
func inBytes(text string, parts []driver.Range) []driver.Range {
	unit, at := 0, 0
	to := func(offset int) int {
		for at < len(text) && unit < offset {
			r, size := utf8.DecodeRuneInString(text[at:])
			at += size
			unit++
			if r > 0xFFFF {
				unit++
			}
		}
		return at
	}
	for i := range parts {
		parts[i].Start = to(parts[i].Start)
		parts[i].End = to(parts[i].End)
	}
	return slices.DeleteFunc(parts, func(r driver.Range) bool { return r.Start == r.End }) // the text did not come
}
