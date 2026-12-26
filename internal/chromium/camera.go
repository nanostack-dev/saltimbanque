package chromium

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Screenshot takes a picture. Chromium counts from the corner of the document.
func (p *Page) Screenshot(ctx context.Context, s driver.Shot) ([]byte, error) {
	var layout struct {
		Visual struct {
			PageX float64 `json:"pageX"`
			PageY float64 `json:"pageY"`
		} `json:"cssVisualViewport"`
	}
	if err := p.call(ctx, "Page.getLayoutMetrics", nil, &layout); err != nil {
		return nil, err
	}
	args := params{"format": s.Format, "captureBeyondViewport": s.BeyondWindow, "clip": params{
		"x": s.Region.X + layout.Visual.PageX, "y": s.Region.Y + layout.Visual.PageY,
		"width": s.Region.Width, "height": s.Region.Height, "scale": cmp.Or(s.Zoom, 1),
	}}
	if s.Quality > 0 {
		args["quality"] = s.Quality
	}
	if s.Transparent {
		const method = "Emulation.setDefaultBackgroundColorOverride"
		defer p.top.cdp.Send(method, params{}, nil) // also when ctx ends before the answer
		if err := p.call(ctx, method, params{"color": params{"r": 0, "g": 0, "b": 0, "a": 0}}, nil); err != nil {
			return nil, err
		}
	}
	var res struct {
		Data []byte `json:"data"`
	}
	err := p.call(ctx, "Page.captureScreenshot", args, &res)
	// A busy machine sometimes has no frame for it. The next call draws one, or the one after.
	for limit := time.Now().Add(noFrameLimit); hasNoFrame(err) && time.Now().Before(limit) && pause(ctx, 20*time.Millisecond) == nil; {
		err = p.call(ctx, "Page.captureScreenshot", args, &res)
	}
	if s.BeyondWindow {
		p.restoreTouch()
	}
	return res.Data, err
}

// noFrameLimit is for a page that can never be drawn, such as one that is too large.
const noFrameLimit = 2 * time.Second

func hasNoFrame(err error) bool {
	refused, ok := errors.AsType[*driver.Refused](err)
	return ok && strings.Contains(refused.Text, "Unable to capture screenshot")
}

// restoreTouch turns touch events on again: Chromium forgets them with a picture of more than
// the window.
func (p *Page) restoreTouch() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.settings.Touch {
		p.top.cdp.Send("Emulation.setTouchEmulationEnabled", params{"enabled": true}, nil)
	}
}
