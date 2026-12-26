package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/aria"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// AriaOption changes what AriaSnapshot and AriaTree return.
type AriaOption interface{ applyAria(*ariaConfig) }

type ariaConfig struct {
	ai, boxes bool
	depth     *int
}

type ariaOption func(*ariaConfig)

func (o ariaOption) applyAria(c *ariaConfig) { o(c) }

// AriaBoxes adds where each element is on the screen: [box=x,y,width,height], in CSS pixels
// from the corner of its frame.
func AriaBoxes() AriaOption { return ariaOption(func(c *ariaConfig) { c.boxes = true }) }

// AriaDepth limits the depth. With 1, only the elements at the top show what is in them.
func AriaDepth(n int) AriaOption { return ariaOption(func(c *ariaConfig) { c.depth = &n }) }

// AriaForAI adds what a program needs that reads the page to act on it: every element that
// takes a click has a ref, such as [ref=e2], for GetByRef. What is in iframes is there too,
// and elements without a role are called generic. An iframe that does not answer is empty.
//
//	snapshot, err := page.AriaSnapshot(ctx, saltimbanque.AriaForAI())
//	// - button "Pay" [ref=e2]
//	err = page.GetByRef("e2").Click(ctx)
func AriaForAI() AriaOption { return ariaOption(func(c *ariaConfig) { c.ai = true }) }

// AriaSnapshot returns the accessible content of the element as YAML. ToMatchAriaSnapshot
// compares with a text in this form.
func (l *Locator) AriaSnapshot(ctx context.Context, opts ...AriaOption) (string, error) {
	tree, err := l.aria(ctx, opts)
	return tree.YAML(), err
}

// AriaSnapshot returns the accessible content of the page as YAML.
//
//	snapshot, err := page.AriaSnapshot(ctx)
//	// - heading "Your cart" [level=1]
//	// - button "Pay"
func (p *Page) AriaSnapshot(ctx context.Context, opts ...AriaOption) (string, error) {
	snapshot, err := p.documentRoot().AriaSnapshot(ctx, opts...)
	return snapshot, ofPage(err)
}

// AriaTree returns the same as AriaSnapshot, as a JSON list of objects with the key role, and
// name, text, children, url, level and so on where the element has them.
func (l *Locator) AriaTree(ctx context.Context, opts ...AriaOption) (json.RawMessage, error) {
	tree, err := l.aria(ctx, opts)
	if err != nil {
		return nil, err
	}
	return json.Marshal(tree)
}

// AriaTree returns the accessible content of the page as JSON.
func (p *Page) AriaTree(ctx context.Context, opts ...AriaOption) (json.RawMessage, error) {
	tree, err := p.documentRoot().AriaTree(ctx, opts...)
	return tree, ofPage(err)
}

var refPattern = regexp.MustCompile(`^(?:f[1-9]\d*)?e[1-9]\d*$`)

// GetByRef finds an element by its ref in the last snapshot of its frame that AriaForAI took.
// A ref stays the same while the element does. When it is not in that snapshot, an action
// fails at once with ErrNotFound.
func (p *Page) GetByRef(ref string) *Locator {
	number := 0
	if f, _, ok := strings.Cut(strings.TrimPrefix(ref, "f"), "e"); ok && f != "" {
		_, _ = fmt.Sscan(f, &number) // the pattern checks it
	}
	l := p.Locator("aria-ref=" + ref)
	for _, f := range p.frames() {
		if f.parent != nil && f.refs() == number && number != 0 {
			l = f.Locator("aria-ref=" + ref)
		}
	}
	if !refPattern.MatchString(ref) {
		return l.failed(fmt.Errorf("%q is not a ref: write one of a snapshot with AriaForAI, such as e2 or f1e2", ref))
	}
	return l
}

// refs is the number in the refs of the frame, 0 without one.
func (f *Frame) refs() int {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	return f.ariaNumber
}

// ariaFrameLimit is how long an iframe can take to answer. The others matter more.
const ariaFrameLimit = 3 * time.Second

func (l *Locator) aria(ctx context.Context, opts []AriaOption) (tree aria.Tree, err error) {
	const op = "read accessibility tree"
	var cfg ariaConfig
	for _, o := range opts {
		o.applyAria(&cfg)
	}
	depth := -1
	if cfg.depth != nil {
		if depth = *cfg.depth; depth < 1 {
			return nil, l.invalidOption(op, fmt.Errorf("%w: AriaDepth takes 1 or more, not %d", ErrInvalid, depth))
		}
	}
	err = l.act(ctx, op, func(ctx context.Context, s *spot) error {
		part, err := s.aria(ctx, &cfg, depth)
		if err != nil {
			return err
		}
		tree = part.tree
		return part.addFrames(ctx, op, &cfg)
	})
	if err != nil {
		return nil, err
	}
	return tree, nil
}

// ariaPart is the content of one document.
type ariaPart struct {
	tree    aria.Tree
	baseURI string
	frame   *Frame
	iframes []injected.AriaIFrame
	depth   int
}

func (s *spot) aria(ctx context.Context, cfg *ariaConfig, depth int) (*ariaPart, error) {
	args := injected.AriaArgs{Query: s.query(), ForAI: cfg.ai, Boxes: cfg.boxes, Depth: depth}
	if cfg.ai {
		args.Number = s.frame.proposeNumber()
	}
	var r injected.AriaResult
	if err := s.frame.ask(ctx, injected.Aria, args, &r); err != nil {
		return nil, err
	}
	if err := s.verdict(r.Result); err != nil {
		return nil, err
	}
	if cfg.ai {
		s.frame.keepNumber(args.Number, r.Number)
	}
	tree, err := aria.ReadTree(r.Tree)
	return &ariaPart{tree: tree, baseURI: r.BaseURI, frame: s.frame, iframes: r.IFrames, depth: depth}, err
}

// The refs of a document begin with a number, so that those of one that went away find
// nothing in the next. The document keeps it. The first one of the main frame has 0, which
// is not written.
func (f *Frame) proposeNumber() int {
	p := f.page
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if f.parent == nil && !p.ariaMain {
		return 0
	}
	p.ariaCount++
	return p.ariaCount
}

func (f *Frame) keepNumber(proposed, kept int) {
	p := f.page
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	f.ariaNumber = kept
	p.ariaMain = p.ariaMain || f.parent == nil
	if kept != proposed && proposed == p.ariaCount {
		p.ariaCount-- // the document had one
	}
}

// addFrames puts what is in the iframes below their elements.
func (a *ariaPart) addFrames(ctx context.Context, op string, cfg *ariaConfig) error {
	for next := []*ariaPart{a}; len(next) > 0; next = next[1:] {
		part := next[0]
		for _, in := range part.iframes {
			inner, err := part.enter(ctx, op, in, cfg)
			if err != nil {
				return err
			}
			if inner != nil {
				next = append(next, inner)
			}
		}
	}
	return nil
}

func (a *ariaPart) enter(ctx context.Context, op string, in injected.AriaIFrame, cfg *ariaConfig) (inner *ariaPart, err error) {
	depth := -1
	if a.depth >= 0 {
		depth = a.depth - in.Depth - 1
	}
	p := a.frame.page
	root := p.documentRoot()
	root.root, root.frames = a.frame, []string{"aria-ref=" + in.Ref}
	limited, cancel := context.WithTimeout(ctx, ariaFrameLimit)
	defer cancel()
	err = attempts{op: op, locator: root}.run(limited, func(ctx context.Context, s *spot) error {
		inner, err = s.aria(ctx, cfg, depth)
		return err
	})
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, ErrClosed) || errors.Is(err, ErrCrashed):
		return nil, err
	case err != nil:
		return nil, nil
	}
	a.tree.Visit(func(element map[string]any) {
		if element["ref"] == in.Ref {
			delete(element, "text")
			element["baseURI"], element["children"] = inner.baseURI, []any(inner.tree)
		}
	})
	return inner, nil
}
