package saltimbanque

import (
	"context"
	"math"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// point is a position in CSS pixels.
type point struct{ X, Y float64 }

// quad is a box after transforms: top left, top right, bottom right, bottom left.
type quad [4]point

// bounds returns the smallest upright box around the quad.
func (q quad) bounds() Rect {
	left, top, right, bottom := q[0].X, q[0].Y, q[0].X, q[0].Y
	for _, c := range q[1:] {
		left, right = min(left, c.X), max(right, c.X)
		top, bottom = min(top, c.Y), max(bottom, c.Y)
	}
	return Rect{left, top, right - left, bottom - top}
}

func (q quad) area() float64 {
	sum := 0.0
	for i, a := range q {
		b := q[(i+1)%len(q)]
		sum += a.X*b.Y - b.X*a.Y
	}
	return math.Abs(sum) / 2
}

func quadOf(q driver.Quad) quad {
	return quad{point(q[0]), point(q[1]), point(q[2]), point(q[3])}
}

// affine is a linear map with a shift: move, scale, rotate and skew.
type affine struct{ xx, xy, yx, yy, dx, dy float64 }

var identity = affine{xx: 1, yy: 1}

func (m affine) apply(p point) point {
	return point{m.xx*p.X + m.xy*p.Y + m.dx, m.yx*p.X + m.yy*p.Y + m.dy}
}

func (m affine) applyQuad(q quad) quad {
	for i := range q {
		q[i] = m.apply(q[i])
	}
	return q
}

// after returns the map that applies first and then m.
func (m affine) after(first affine) affine {
	o := m.apply(point{first.dx, first.dy})
	return affine{
		xx: m.xx*first.xx + m.xy*first.yx, xy: m.xx*first.xy + m.xy*first.yy,
		yx: m.yx*first.xx + m.yy*first.yx, yy: m.yx*first.xy + m.yy*first.yy,
		dx: o.X, dy: o.Y,
	}
}

// inverse undoes m. ok is false when m flattens everything to a line.
func (m affine) inverse() (inv affine, ok bool) {
	det := m.xx*m.yy - m.xy*m.yx
	if math.Abs(det) < 1e-9 {
		return affine{}, false
	}
	inv = affine{xx: m.yy / det, xy: -m.xy / det, yx: -m.yx / det, yy: m.xx / det}
	o := inv.apply(point{m.dx, m.dy})
	inv.dx, inv.dy = -o.X, -o.Y
	return inv, true
}

// frameMapping converts between the viewport of a frame, which is what scripts and
// events in it use, and the viewport of the main frame, which is what input uses.
// Scrolling makes it wrong: compute it after the scroll.
type frameMapping struct{ forward, back affine }

func (m frameMapping) toMain(p point) point   { return m.forward.apply(p) }
func (m frameMapping) fromMain(p point) point { return m.back.apply(p) }

// mapping returns the frameMapping of the frame, through every iframe around it,
// with borders, padding and transforms, in the same process or not. It fails with
// errPerspective when an iframe is shown in 3D perspective, and with errNoLayout
// when an iframe is not rendered.
func (f *Frame) mapping(ctx context.Context) (frameMapping, error) {
	m, err := f.toMain(ctx)
	if err != nil {
		return frameMapping{}, err
	}
	back, ok := m.inverse()
	if !ok {
		return frameMapping{}, errNoLayout
	}
	return frameMapping{m, back}, nil
}

func (f *Frame) toMain(ctx context.Context) (affine, error) {
	if f.parentFrame() == nil {
		return f.page.screenToMain(ctx)
	}
	place, err := f.placement(ctx)
	if err != nil {
		return affine{}, err
	}
	// The protocol gives positions relative to the topmost frame of a process.
	outer, err := f.parentFrame().processToMain(ctx)
	if err != nil {
		return affine{}, err
	}
	return outer.after(place), nil
}

// screenToMain maps the coordinates of events in the main frame. Input counts from the corner
// of the screen, and that of a phone can be smaller than the page and move over it.
func (p *Page) screenToMain(ctx context.Context) (affine, error) {
	if !p.config().page.Mobile {
		return identity, nil
	}
	var corner point
	err := p.mainFrame().eval(ctx, utilityWorld, "({X: visualViewport.offsetLeft, Y: visualViewport.offsetTop})", &corner)
	return affine{xx: 1, yy: 1, dx: -corner.X, dy: -corner.Y}, err
}

// processToMain maps the positions that the protocol reports for elements of this
// frame to the main viewport.
func (f *Frame) processToMain(ctx context.Context) (affine, error) {
	mu := &f.page.browser.mu
	mu.Lock()
	root := f.viewportRoot()
	mu.Unlock()
	if root == nil {
		return affine{}, f.page.goneOr(errFrameGone)
	}
	if root == f.page.mainFrame() {
		return identity, nil // the browser counts from the corner of the screen too
	}
	return root.toMain(ctx)
}

// placement maps the viewport of the frame through the content box of its iframe
// element. Playwright adds only the corner of the border box (crPage.ts), so it
// misses borders, padding and transforms of iframes in other processes.
func (f *Frame) placement(ctx context.Context) (affine, error) {
	el, err := f.owner(ctx)
	if err != nil {
		return affine{}, err
	}
	defer el.release()
	var size struct{ W, H float64 }
	if err := f.eval(ctx, utilityWorld, "({W: innerWidth, H: innerHeight})", &size); err != nil {
		return affine{}, err
	}
	box, err := f.page.driver.Box(ctx, el.object)
	if err != nil {
		return affine{}, f.page.driverError(err)
	}
	return placeOn(quadOf(box.Content), size.W, size.H)
}

// placeOn maps a width by height viewport onto a quad.
func placeOn(q quad, width, height float64) (affine, error) {
	if width <= 0 || height <= 0 || q.area() < 1e-3 {
		return affine{}, errNoLayout
	}
	const slack = 0.5
	if math.Abs(q[0].X+q[2].X-q[1].X-q[3].X) > slack || math.Abs(q[0].Y+q[2].Y-q[1].Y-q[3].Y) > slack {
		return affine{}, errPerspective
	}
	m := affine{
		xx: (q[1].X - q[0].X) / width, yx: (q[1].Y - q[0].Y) / width,
		xy: (q[3].X - q[0].X) / height, yy: (q[3].Y - q[0].Y) / height,
		dx: q[0].X, dy: q[0].Y,
	}
	// The viewport of a frame has whole pixels and its box need not. That is not a scale.
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1 }
	if near(q[1].X-q[0].X, width) && near(q[3].Y-q[0].Y, height) && math.Abs(q[1].Y-q[0].Y) < 1e-3 && math.Abs(q[3].X-q[0].X) < 1e-3 {
		m.xx, m.yx, m.xy, m.yy = 1, 0, 0, 1
	}
	return m, nil
}

// box returns the border box of the element in main viewport coordinates, or errNoLayout.
func (h *handle) box(ctx context.Context) (quad, error) {
	p := h.frame().page
	box, err := p.driver.Box(ctx, h.object)
	if err != nil {
		return quad{}, p.driverError(err)
	}
	m, err := h.frame().processToMain(ctx)
	if err != nil {
		return quad{}, err
	}
	return m.applyQuad(quadOf(box.Border)), nil
}

// viewport returns the size of what the device shows of the page, in pixels of the page, read
// where the page cannot lie.
func (p *Page) viewport(ctx context.Context) (width, height float64, err error) {
	var size struct{ W, H float64 }
	expression := "({W: innerWidth, H: innerHeight})"
	if p.config().page.Mobile {
		expression = "({W: visualViewport.width, H: visualViewport.height})"
	}
	err = p.mainFrame().eval(ctx, utilityWorld, expression, &size)
	return size.W, size.H, err
}

// scrollIntoView lets the browser scroll the element into view, through all
// iframes, if it is outside. The position is final when it returns.
func (h *handle) scrollIntoView(ctx context.Context) error {
	p := h.frame().page
	return p.driverError(p.driver.ScrollIntoView(ctx, h.object))
}
