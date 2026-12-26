package steps

import (
	"context"

	"gopkg.in/yaml.v3"
)

// The verb drag.

var dragFields = []field[Step]{
	target("drag", "Drag an element, with to or by.", func(s *Step) **Target { return &s.Drag }),
	target("to", "Element to drop on.", func(s *Step) **Target { return &s.To }),
	{
		name: "by", doc: "How far to drag, in pixels to the right and down. Negative numbers go to the left and up.",
		schema: pointSchema,
		set:    func(d *decoder, n *yaml.Node, path string, s *Step) { s.By = d.position(n, path) },
		get:    func(s *Step) any { return deref(s.By) },
		check: func(v *validator, path string, s *Step) {
			v.pixels(path, *s.By)
			if *s.By == (Position{}) {
				v.report(path, "a drag by 0, 0 goes nowhere")
			}
		},
	},
}

var dragOptions = []string{"to", "by"}

var dragVerbs = []verbSpec{
	{name: Drag, options: join([]string{"to", "by", "dialog", "responds"}, elementOptions), oneOf: dragOptions, do: (*runner).drag},
}

// drag looks for the element to drop on in the same iframe, but not within the same element:
// a handle is within the row that moves, and the target is another row.
func (r *runner) drag(ctx context.Context, p page, a *action) error {
	element := p.find(pathTo(&a.Step))
	return r.expecting(p, a, r.withDialog(a, func(ctx context.Context) error {
		if a.By != nil {
			return element.dragBy(ctx, *a.By)
		}
		return element.dragTo(ctx, p.find(append(framesOf(a.Frame), lookup{target: *a.To})))
	}))(ctx)
}

func (e engineElement) dragTo(ctx context.Context, to element) error {
	return e.l.DragTo(ctx, to.(engineElement).l)
}

func (e engineElement) dragBy(ctx context.Context, way Position) error {
	return e.l.DragBy(ctx, way.X, way.Y)
}
