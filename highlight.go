package saltimbanque

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// highlight is a locator whose elements are shown in the page.
type highlight struct {
	locator *Locator
	css     string
}

// highlights are those of a page.
type highlights struct {
	turn turn // to draw

	// Guarded by browserState.mu.
	list  []*highlight
	drawn map[*Frame]bool // the frames that may have boxes
	kept  bool            // keepHighlights runs
}

const highlightOp = "highlight"

// Highlight draws a box with the text of the locator around each element that it finds, until
// Stop, to see what that is. The boxes follow the elements, also into a new document. css
// changes how they look. An action goes through them, but a picture shows them.
//
//	mark, err := page.GetByRole("button").Highlight(ctx, "outline: 3px solid red")
//	if err != nil {
//		return err
//	}
//	defer mark.Stop()
func (l *Locator) Highlight(ctx context.Context, css ...string) (*Listener, error) {
	p, mu := l.page, &l.page.browser.mu
	h := &highlight{locator: l, css: strings.Join(css, "; ")}
	remove := func() {
		mu.Lock()
		p.highlights.list = without(p.highlights.list, h)
		mu.Unlock()
		short, cancel := context.WithTimeout(context.Background(), lookGrace)
		defer cancel()
		_ = p.drawHighlights(short, nil) // keepHighlights tries again
	}
	err := l.perform(ctx, highlightOp, func(ctx context.Context) error {
		ctx, cancel := p.actionContext(ctx)
		defer cancel()
		mu.Lock()
		p.highlights.list = append(p.highlights.list, h)
		if !p.highlights.kept {
			p.highlights.kept = true
			go p.keepHighlights()
		}
		mu.Unlock()
		err := p.drawHighlights(ctx, h)
		if err != nil {
			remove()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Listener{of: p, over: p.goneCh, stop: remove}, nil
}

// HideHighlights takes away all boxes of Highlight.
func (p *Page) HideHighlights(ctx context.Context) error {
	const op = "hide highlights"
	return p.perform(ctx, op, "", func(ctx context.Context) error {
		ctx, cancel := p.actionContext(ctx)
		defer cancel()
		p.browser.mu.Lock()
		p.highlights.list = nil
		p.browser.mu.Unlock()
		if err := p.drawHighlights(ctx, nil); err != nil {
			return p.fail(op, "", nil, "", err)
		}
		return nil
	})
}

// highlightPause is the time between two looks for the frames of the locators. No event tells
// that a locator means another iframe now. Inside a frame, the page itself follows its elements.
const highlightPause = time.Second

func (p *Page) keepHighlights() {
	ticker := time.NewTicker(highlightPause)
	defer ticker.Stop()
	for {
		select {
		case <-p.goneCh:
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*highlightPause)
		err := p.drawHighlights(ctx, nil)
		cancel()
		p.browser.mu.Lock()
		if err == nil && len(p.highlights.list) == 0 {
			p.highlights.kept = false
			p.browser.mu.Unlock()
			return
		}
		p.browser.mu.Unlock()
	}
}

// drawHighlights tells each frame what to show. The error of a locator counts only for the new
// one: the others can come back.
func (p *Page) drawHighlights(ctx context.Context, added *highlight) error {
	if err := p.highlights.turn.take(ctx); err != nil {
		return err
	}
	defer p.highlights.turn.give()
	mu := &p.browser.mu
	mu.Lock()
	list := p.highlights.list
	mu.Unlock()
	wanted := map[*Frame][]injected.Highlighted{}
	for _, h := range list {
		err := attempts{op: highlightOp, locator: h.locator, instant: true}.run(ctx, func(ctx context.Context, s *spot) error {
			entry := injected.Highlighted{Selector: s.selector, CSS: h.css, Text: p.context.hide(h.locator.String())}
			if h == added {
				// A selector that nobody can read must not take the others away.
				if err := s.check(ctx); err != nil {
					return err
				}
			}
			wanted[s.frame] = append(wanted[s.frame], entry)
			return nil
		})
		if err != nil && h == added && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	mu.Lock()
	if p.highlights.drawn == nil {
		p.highlights.drawn = map[*Frame]bool{}
	}
	for f := range wanted {
		p.highlights.drawn[f] = true
	}
	var frames []*Frame
	for f := range p.highlights.drawn {
		if f.detached {
			delete(p.highlights.drawn, f)
			continue
		}
		frames = append(frames, f)
	}
	mu.Unlock()
	var failed error
	for _, f := range frames {
		var r injected.Result
		err := f.ask(ctx, injected.Highlight, injected.HighlightArgs{List: wanted[f]}, &r)
		if err != nil && !retriable(err) {
			failed = err
			continue
		}
		if len(wanted[f]) == 0 {
			mu.Lock()
			delete(p.highlights.drawn, f)
			mu.Unlock()
		}
	}
	return failed
}

// check fails when the page cannot read the selector.
func (s *spot) check(ctx context.Context) error {
	var r injected.ReadResult
	q := s.query()
	q.Strict = false
	if err := s.frame.ask(ctx, injected.Read, injected.ReadArgs{Query: q, What: injected.ReadCount}, &r); err != nil {
		return err
	}
	return s.verdict(r.Result)
}
