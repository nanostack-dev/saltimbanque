package chromium

import (
	"context"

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
		"width": s.Region.Width, "height": s.Region.Height, "scale": 1,
	}}
	if s.Quality > 0 {
		args["quality"] = s.Quality
	}
	var res struct {
		Data []byte `json:"data"`
	}
	err := p.call(ctx, "Page.captureScreenshot", args, &res)
	return res.Data, err
}
