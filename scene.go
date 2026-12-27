package saltimbanque

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"html"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/bridge"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// scene is what lies over a page for those who watch it, see Screencast.
type scene struct {
	turn turn // to draw

	// Guarded by browserState.mu.
	layers []*injected.Layer // oldest first
	hidden bool
	plain  bool           // without cursor and mark for a moment, see withoutMarks
	styles []*ActionStyle // the last one counts
	cursor *injected.Point
	mark   *injected.Mark
	marks  int64 // counts them
	drawn  bool  // the document has something of it
	stale  bool  // there is a new document, or a try has failed
	busy   bool  // redraw runs
}

// ActionStyle says how ShowActions and VideoActions show an action. The zero value is that of
// Playwright: a cursor that moves to the element, and the action in words.
type ActionStyle struct {
	NoCursor bool

	// Duration is how long each action is shown before it happens, 500 ms by default.
	Duration time.Duration

	// Position is where the words stand: "top-left", "top", "top-right" (the default),
	// "bottom-left", "bottom" or "bottom-right".
	Position string

	// CSS for the words, for a box around the element, and for a point where the mouse acts. The
	// last two are not shown without it.
	Title, Highlight, Point string
}

const (
	actionShown  = 500 * time.Millisecond
	chapterShown = 2 * time.Second
	chapterFade  = 300 * time.Millisecond
	sceneLimit   = 2 * time.Second  // a page that hangs does not hold an action up for longer
	redrawLimit  = 30 * time.Second // of a new document
)

var titlePositions = []string{"", "top-left", "top", "top-right", "bottom-left", "bottom", "bottom-right"}

func (s *ActionStyle) check() error {
	if s.Duration < 0 {
		return fmt.Errorf("%w: a Duration of %v", ErrInvalid, s.Duration)
	}
	if !slices.Contains(titlePositions, s.Position) {
		return fmt.Errorf("%w: Position %q: use one of %s", ErrInvalid, s.Position, strings.Join(titlePositions[1:], ", "))
	}
	return nil
}

// ShowActions shows each action on the page before it happens, until Stop: what it is, and a
// cursor on its way to the element. Every action takes longer by the Duration of the style. It
// works for people who look at the browser too, not only for a recording.
//
//	marks, err := page.Screencast().ShowActions(ctx, saltimbanque.ActionStyle{Highlight: "outline: 3px solid orange"})
//	if err != nil {
//		return err
//	}
//	defer marks.Stop()
//
// The words are the name of the action and its locator, never what it types.
func (s *Screencast) ShowActions(ctx context.Context, style ActionStyle) (*Listener, error) {
	const op = "show actions"
	p := s.page
	var stop func()
	err := p.around(ctx, op, "", func(context.Context) error {
		if err := style.check(); err != nil {
			return p.fail(op, "", nil, "", err)
		}
		p.browser.mu.Lock()
		stop = p.markActions(&style)
		p.browser.mu.Unlock()
		p.context.watchMarks()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Listener{of: p, over: p.goneCh, stop: stop}, nil
}

// markActions runs with browserState.mu held. The context needs watchMarks too.
func (p *Page) markActions(style *ActionStyle) (stop func()) {
	p.scene.styles = append(p.scene.styles, style)
	return sync.OnceFunc(func() {
		p.changeScene(func(s *scene) {
			s.styles = without(s.styles, style)
			if len(s.styles) == 0 {
				s.cursor, s.mark = nil, nil
			}
		})
	})
}

// watchMarks shows the actions of the pages that have a style, from now on.
func (c *BrowserContext) watchMarks() {
	c.markOnce.Do(func() {
		c.observe(&observer{
			aimed: func(ctx context.Context, a *action, t *aimed, at point) {
				if a.shown != t.id { // or the mouse has missed it, and this is another try
					a.shown = t.id
					_ = a.page.showAction(ctx, a, t.spot, &at) // the mouse finds out what is wrong
				}
			},
			input: func(ctx context.Context, a *action, at *point) { _ = a.page.showAction(ctx, a, nil, at) },
			typing: func(ctx context.Context, a *action, s *spot) error {
				if a.shown != 0 {
					return nil
				}
				return a.page.showAction(ctx, a, s, nil)
			},
		})
	})
}

// showAction shows the action for as long as the style says. s is nil when it is not about an
// element. It fails only when the element is not there.
func (p *Page) showAction(ctx context.Context, a *action, s *spot, at *point) error {
	mu := &p.browser.mu
	mu.Lock()
	var style *ActionStyle
	if n := len(p.scene.styles); n > 0 {
		style = p.scene.styles[n-1]
	}
	mu.Unlock()
	if style == nil {
		return nil
	}
	title := strings.TrimSpace(a.op + " " + a.target)
	label, isLabelled := ctx.Value(bridge.ActionLabel{}).(*bridge.Label)
	if isLabelled {
		if label == nil {
			return nil
		}
		title = label.Title
	}
	shown := cmp.Or(style.Duration, actionShown)
	mark := &injected.Mark{
		Title: p.context.hide(title), Position: style.Position, DurationMS: shown.Milliseconds(),
		TitleCSS: style.Title, PointCSS: style.Point, HighlightCSS: style.Highlight, Moves: !style.NoCursor,
	}
	if at != nil {
		mark.Point = &injected.Point{X: at.X, Y: at.Y}
	}
	if s != nil {
		var err error
		if mark.Box, err = s.box(ctx); err != nil {
			return err
		}
		a.shown = max(a.shown, 1)
	}
	// The time counts for the limit of the action. So a click with 300 ms would fail in a file of
	// steps, but its limits stand still meanwhile. The search for the element above does count: it
	// ends with the limit, or never.
	if isLabelled {
		defer holdLimits(ctx, label, s)()
	}
	mu.Lock()
	p.scene.marks++
	mark.ID = p.scene.marks
	p.scene.mark = mark
	mu.Unlock()
	draw := func() {
		ctx, cancel := context.WithTimeout(ctx, sceneLimit)
		defer cancel()
		_ = p.drawScene(ctx)
	}
	draw()
	_ = p.rest(ctx, shown)
	mu.Lock()
	if p.scene.mark == mark {
		p.scene.mark = nil
		if mark.Point != nil && mark.Moves {
			p.scene.cursor = mark.Point
		}
	}
	mu.Unlock()
	draw()
	return nil
}

// holdLimits stops the limits of a step until release, which gives the try the time back too.
func holdLimits(ctx context.Context, label *bridge.Label, s *spot) (release func()) {
	before, _ := ctx.Deadline()
	goOn := label.Hold()
	return func() {
		goOn()
		if after, ok := ctx.Deadline(); ok && s != nil {
			s.deadline = s.deadline.Add(after.Sub(before))
		}
	}
}

// box waits for the element and returns its box in the main viewport, or nil when it has none.
func (s *spot) box(ctx context.Context) (*injected.Rect, error) {
	el, err := s.reach(ctx)
	if err != nil {
		return nil, err
	}
	defer el.release()
	q, err := el.box(ctx)
	switch {
	case errors.Is(err, errNoLayout):
		return nil, nil
	case err != nil:
		return nil, err
	}
	box := injected.Rect(q.bounds())
	return &box, nil
}

// ShowOverlay puts HTML over the page, such as a hint for who sees the recording. It fills the
// viewport, lets the mouse through and has its own styles. It is also there in the next
// documents, until Stop, or for the time d when that is not 0. Scripts in it do not run.
//
//	_, err := page.Screencast().ShowOverlay(ctx, `<p style="position: absolute; bottom: 2em; width: 100%; text-align: center">Now we pay</p>`, 3*time.Second)
func (s *Screencast) ShowOverlay(ctx context.Context, html string, d time.Duration) (*Listener, error) {
	const op = "show overlay"
	p := s.page
	var stop func()
	err := p.around(ctx, op, "", func(ctx context.Context) (err error) {
		if d < 0 {
			err = fmt.Errorf("%w: a time of %v", ErrInvalid, d)
		} else {
			stop, err = p.addLayer(ctx, html)
		}
		if err != nil {
			return p.fail(op, "", nil, "", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	l := &Listener{of: p, over: p.goneCh, stop: stop}
	if d > 0 {
		timer := time.AfterFunc(d, stop)
		l.stop = func() { timer.Stop(); stop() }
	}
	return l, nil
}

func (p *Page) addLayer(ctx context.Context, html string) (remove func(), err error) {
	layer := &injected.Layer{ID: rand.Text(), HTML: html}
	p.browser.mu.Lock()
	p.scene.layers = append(p.scene.layers, layer)
	p.browser.mu.Unlock()
	remove = sync.OnceFunc(func() {
		p.changeScene(func(s *scene) { s.layers = without(s.layers, layer) })
	})
	if err := p.drawScene(ctx); err != nil {
		remove()
		return nil, err
	}
	return remove, nil
}

// HideOverlays hides what ShowOverlay and ShowChapter show, also what is still to come, until
// ShowOverlays.
func (s *Screencast) HideOverlays(ctx context.Context) error {
	return s.setHidden(ctx, "hide overlays", true)
}

// ShowOverlays ends HideOverlays.
func (s *Screencast) ShowOverlays(ctx context.Context) error {
	return s.setHidden(ctx, "show overlays", false)
}

func (s *Screencast) setHidden(ctx context.Context, op string, hidden bool) error {
	p := s.page
	return p.around(ctx, op, "", func(ctx context.Context) error {
		p.browser.mu.Lock()
		p.scene.hidden = hidden
		p.browser.mu.Unlock()
		if err := p.drawScene(ctx); err != nil {
			return p.fail(op, "", nil, "", err)
		}
		return nil
	})
}

// ShowChapter shows a title in the middle of the page, with the page behind it out of focus, and
// returns when it is gone again. description can be empty. A d of 0 means 2 seconds.
//
//	err := page.Screencast().ShowChapter(ctx, "Sign in", "with a code from the mail", 0)
func (s *Screencast) ShowChapter(ctx context.Context, title, description string, d time.Duration) error {
	const op = "show chapter"
	p := s.page
	return p.perform(ctx, op, title, func(ctx context.Context) error {
		if d < 0 {
			return p.fail(op, title, nil, "", fmt.Errorf("%w: a time of %v", ErrInvalid, d))
		}
		d := cmp.Or(d, chapterShown)
		short, cancel := p.actionContext(ctx)
		remove, err := p.addLayer(short, chapterHTML(title, description, d))
		cancel()
		if err == nil {
			err = p.rest(ctx, d+chapterFade)
			remove()
		}
		if err != nil {
			return p.fail(op, title, nil, "", err)
		}
		return nil
	})
}

// rest is pause, but it ends with the page.
func (p *Page) rest(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.goneCh:
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return p.gone
	}
}

// chapterHTML looks like the chapters of Playwright.
func chapterHTML(title, description string, d time.Duration) string {
	if description != "" {
		description = `<div class="chapter-more">` + html.EscapeString(description) + `</div>`
	}
	return fmt.Sprintf(`<style>
@keyframes chapter-in { from { opacity: 0 } }
@keyframes chapter-out { to { opacity: 0 } }
.chapter {
  position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; backdrop-filter: blur(2px);
  animation: chapter-in %[1]dms ease-out, chapter-out %[1]dms ease-in %[2]dms forwards;
}
.chapter-box {
  max-width: 560px; padding: 40px 56px; border: 1px solid rgba(255, 255, 255, 0.15); border-radius: 16px;
  background: rgba(0, 0, 0, 0.7); box-shadow: 0 8px 32px rgba(0, 0, 0, 0.4);
  font-family: system-ui, -apple-system, sans-serif; text-align: center;
}
.chapter-title { color: white; font-size: 28px; font-weight: 600; line-height: 1.3; letter-spacing: -0.01em }
.chapter-more { margin-top: 12px; color: rgba(255, 255, 255, 0.7); font-size: 15px; line-height: 1.5 }
</style><div class="chapter"><div class="chapter-box"><div class="chapter-title">%[3]s</div>%[4]s</div></div>`,
		chapterFade.Milliseconds(), d.Milliseconds(), html.EscapeString(title), description)
}

// changeScene changes it and shows that. What goes wrong is tried again.
func (p *Page) changeScene(change func(*scene)) {
	p.browser.mu.Lock()
	change(&p.scene)
	p.browser.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), lookGrace)
	defer cancel()
	if p.drawScene(ctx) != nil {
		p.browser.mu.Lock()
		p.redrawScene()
		p.browser.mu.Unlock()
	}
}

// drawScene tells the document what to show.
func (p *Page) drawScene(ctx context.Context) error {
	s, mu := &p.scene, &p.browser.mu
	if err := s.turn.take(ctx); err != nil {
		return err
	}
	defer s.turn.give()
	mu.Lock()
	args := injected.DecorateArgs{Overlays: []injected.Layer{}, Hidden: s.hidden, Cursor: s.cursor, Mark: s.mark}
	if s.plain {
		args.Cursor, args.Mark = nil, nil
	}
	for _, l := range s.layers {
		args.Overlays = append(args.Overlays, *l)
	}
	isEmpty := len(args.Overlays) == 0 && args.Cursor == nil && args.Mark == nil
	if isEmpty && !s.drawn {
		mu.Unlock()
		return nil
	}
	s.drawn = true
	main := p.main
	mu.Unlock()
	var r injected.Result
	if err := main.ask(ctx, injected.Decorate, args, &r); err != nil {
		if retriable(err) { // another document comes, and redrawScene with it
			return nil
		}
		return err
	}
	if r.Status != injected.OK {
		return errors.New(r.Reason)
	}
	if isEmpty {
		mu.Lock()
		s.drawn = false // or the next document has set it already
		mu.Unlock()
	}
	return nil
}

// redrawScene shows it in a new document. browserState.mu is held.
func (p *Page) redrawScene() {
	s := &p.scene
	if len(s.layers) == 0 && s.cursor == nil && s.mark == nil && !s.drawn {
		return
	}
	if s.stale = true; s.busy {
		return
	}
	s.busy = true
	go func() {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		for s.stale && p.gone == nil {
			s.stale = false
			p.browser.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), redrawLimit)
			_ = p.drawScene(ctx)
			cancel()
			p.browser.mu.Lock()
		}
		s.busy = false
	}()
}
