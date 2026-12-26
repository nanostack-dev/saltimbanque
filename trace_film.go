package saltimbanque

import (
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/trace"
)

// The film strip of a trace, as Playwright makes it.
const (
	filmSize    = 800 // pixels, the longer side
	filmQuality = 90
	filmPause   = 200 * time.Millisecond // between two pictures
	filmHurry   = 500 * time.Millisecond // after an action, when the page changes most
)

// film takes the pictures of one page. browserState.mu guards it.
type film struct {
	next   func()      // asks for the next picture, which waits for pause
	pause  *time.Timer // nil without one
	hurry  time.Time   // until then there is no pause
	secret bool        // the context knows one: the pictures come from pictureAfter
}

// startFilm runs with browserState.mu held.
func (r *traceRecording) startFilm(p *Page) {
	if r.cfg.noFilm || p.hidden || p.gone != nil {
		return
	}
	f := &film{secret: len(r.context.secrets.Secrets()) > 0}
	r.films[p] = f
	if !f.secret {
		p.driver.SetFilm(&driver.Film{Size: driver.Size{Width: filmSize, Height: filmSize}, Quality: filmQuality})
	}
}

// stopFilms runs with browserState.mu held.
func (r *traceRecording) stopFilms() {
	for p, f := range r.films {
		f.stop(p)
	}
	clear(r.films)
}

func (f *film) stop(p *Page) {
	if f.pause != nil {
		f.pause.Stop()
	}
	if f.next = nil; !f.secret && p.gone == nil {
		p.driver.SetFilm(nil)
	}
}

func (p *Page) onFilmFrame(e driver.FilmFrame) {
	r := p.context.traced.Load()
	if r == nil || r.films[p] == nil || r.films[p].secret {
		return
	}
	f := r.films[p]
	if len(p.context.secrets.Secrets()) > 0 {
		f.stop(p)
		f.secret = true
		return
	}
	r.keepPicture(p, e.JPEG, e.Size, e.Drawn, 0)
	f.next = e.Next
	if time.Now().Before(f.hurry) {
		f.ask()
		return
	}
	f.pause = time.AfterFunc(filmPause, func() {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		f.ask()
	})
}

// ask asks for the next picture, once.
func (f *film) ask() {
	if f.pause != nil {
		f.pause.Stop()
		f.pause = nil
	}
	if f.next != nil {
		f.next()
		f.next = nil
	}
}

// hurryFilm shows what an action does to the page.
func (r *traceRecording) hurryFilm(p *Page) {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if f := r.films[p]; f != nil && !f.secret {
		f.hurry = time.Now().Add(filmHurry)
		f.ask()
	}
}

func (r *traceRecording) keepPicture(p *Page, jpeg []byte, size driver.Size, drawn time.Time, drops int) {
	r.queue.mustRun(func() {
		r.file.Film(trace.Frame{
			Page: r.page(p), Width: size.Width, Height: size.Height, Time: r.file.At(time.Now()), Drawn: float64(drawn.UnixMicro()) / 1000,
		}, jpeg, drops)
	})
}
