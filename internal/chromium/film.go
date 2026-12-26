package chromium

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// SetFilm starts and stops the screencast of the browser, which has nothing but the page in it.
func (p *Page) SetFilm(f *driver.Film) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.film != nil && p.top.net.on {
		p.top.cdp.Send("Page.stopScreencast", nil, nil)
	}
	p.film = f
	if f != nil && p.top.net.on { // or the set-up has it
		p.startFilm()
	}
}

func (p *Page) startFilm() { p.top.cdp.Send("Page.startScreencast", filmParams(p.film), nil) }

func filmParams(f *driver.Film) params {
	return params{"format": "jpeg", "quality": f.Quality, "maxWidth": f.Size.Width, "maxHeight": f.Size.Height}
}

func (s *session) onFilmFrame(raw json.RawMessage) {
	if s.page.film != nil { // or it was on its way at the end
		s.page.tell(filmFrame(s.cdp, raw))
	}
}

// Watch is a part of driver.Watchable. One session can have only one screencast.
func (p *Page) Watch(ctx context.Context, f driver.Film, receive func(driver.FilmFrame)) (stop func(), err error) {
	var own *remote
	own, err = p.browser.attachTo(ctx, string(p.id), func(method string, raw json.RawMessage) {
		if method == "Page.screencastFrame" {
			receive(filmFrame(own.cdp, raw))
		}
	})
	if err != nil {
		return nil, err
	}
	if err := own.cdp.Call(ctx, "Page.startScreencast", filmParams(&f), nil); err != nil {
		own.drop()
		return nil, own.failure(err)
	}
	return own.drop, nil
}

func filmFrame(from *cdp.Session, raw json.RawMessage) driver.FilmFrame {
	e := decode[struct {
		Data      []byte `json:"data"`
		SessionID int    `json:"sessionId"`
		Metadata  struct {
			Width     float64 `json:"deviceWidth"`
			Height    float64 `json:"deviceHeight"`
			Timestamp float64 `json:"timestamp"` // seconds
		} `json:"metadata"`
	}](raw)
	drawn := time.Now()
	if at := e.Metadata.Timestamp; at > 0 {
		drawn = time.UnixMicro(int64(at * 1e6))
	}
	return driver.FilmFrame{
		JPEG: e.Data, Drawn: drawn,
		Size: driver.Size{Width: int(math.Round(e.Metadata.Width)), Height: int(math.Round(e.Metadata.Height))},
		Next: func() { from.Send("Page.screencastFrameAck", params{"sessionId": e.SessionID}, nil) },
	}
}
