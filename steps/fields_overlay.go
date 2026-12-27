package steps

import (
	"context"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/nanostack-dev/saltimbanque"
)

// The key overlays: what can come over the page at any time, and how to close it.

var overlayFields = []field[Overlay]{
	target("when", "Element that shows that the overlay is there.", func(o *Overlay) **Target { return &o.When }),
	target("click", "Element that closes it.", func(o *Overlay) **Target { return &o.Click }),
	frames("frame", "The iframe that holds both, or a list from the outside in.", func(o *Overlay) *Frames { return &o.Frame }),
}

var scriptOverlayFields = []field[Script]{{
	name: "overlays", doc: "What can come over the page at any time, such as a cookie banner, and what to click then.",
	schema: object{
		"type": "array", "minItems": 1, "maxItems": maxOverlays,
		"items": object{
			"type": "object", "additionalProperties": false, "required": []string{"when", "click"},
			"properties": properties(overlayFields),
		},
	},
	templates: true,
	set:       func(d *decoder, n *yaml.Node, path string, s *Script) { s.Overlays = d.overlays(n, path) },
	get: func(s *Script) any {
		if len(s.Overlays) == 0 {
			return nil
		}
		return s.Overlays
	},
	rewrite: func(r *rewriter, s *Script) {
		list := make([]Overlay, len(s.Overlays))
		for i, o := range s.Overlays {
			for _, f := range overlayFields {
				f.rewrite(r, &o)
			}
			list[i] = o
		}
		s.Overlays = list
	},
	check: func(v *validator, path string, s *Script) { v.overlays(path, s.Overlays) },
}}

// maxOverlays keeps the look for them short: every action and check asks for each.
const maxOverlays = 20

func (d *decoder) overlays(n *yaml.Node, path string) []Overlay {
	switch {
	case n.Kind != yaml.SequenceNode:
		d.fail(n, path, `overlays is a list: start each one with "- when: ..."`)
		return nil
	case len(n.Content) == 0:
		d.fail(n, path, "the list is empty")
		return nil
	}
	byName := index(overlayFields)
	out := make([]Overlay, min(len(n.Content), maxOverlays+1)) // the validator refuses one more
	for i := range out {
		child := fmt.Sprintf("%s[%d]", path, i)
		d.at(n.Content[i], child)
		d.mapping(n.Content[i], child, vocabulary{what: "key", known: names(overlayFields), words: overlayWords}, func(key string, value *yaml.Node, path string) {
			byName[key].set(d, value, path, &out[i])
		})
	}
	return out
}

func (v *validator) overlays(path string, list []Overlay) {
	if len(list) > maxOverlays {
		v.report(path, "the list has more than %d entries: name only what comes at any time, and write a step for the rest", maxOverlays)
		return
	}
	for i := range list {
		o, child := &list[i], fmt.Sprintf("%s[%d]", path, i)
		if v.failed[child] {
			continue
		}
		v.fields(setFields(overlayFields, o), child)
		var missing []string
		if o.When == nil {
			missing = append(missing, "when")
		}
		if o.Click == nil {
			missing = append(missing, "click")
		}
		if len(missing) > 0 && !v.partial[child] {
			v.report(child, "an overlay needs %s, such as {when: dialog \"Cookies\", click: button \"Reject all\"}", strings.Join(missing, " and "))
		}
	}
}

func (o *Overlay) pathTo(t *Target) []lookup { return append(framesOf(o.Frame), lookup{target: *t}) }

func (e enginePage) closeOverlay(when, click []lookup) (stop func()) {
	button := e.find(click).(engineElement).l
	return e.p.AddLocatorHandler(e.find(when).(engineElement).l, func(ctx context.Context, _ *saltimbanque.Locator) error {
		return button.Click(unlabelled(ctx))
	}).Stop
}
