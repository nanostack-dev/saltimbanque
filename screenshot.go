package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// What Chromium taught us about pictures, with the tests that prove it:
//
//   - `DOM.describeNode` fails when elements are nested more than some 150 deep,
//     and `DOMSnapshot` does not name shadow roots. `DOM.getFlattenedDocument`
//     finds closed roots at any depth. `TestMaskText`
//   - A picture takes the last frame that an iframe of another process has drawn.
//     After a change there, wait for a frame of the iframe. 1 of 20 pictures showed
//     a covered text. `TestMaskText`
//   - Boxes over a page meet a zoom on `html`, iframes that are SVG or XML and make
//     elements without `style`, and dialogs that open above them. `TestMaskText`
//   - Chromium may never answer `Page.captureScreenshot` when the document changes
//     meanwhile. `SHT-06`

// maxPixels is the size of the largest picture, and so of the largest page. The
// memory for it is taken from this process.
const maxPixels = driver.MaxPixels

func newScreenshotConfig(opts []ScreenshotOption) screenshotConfig {
	var cfg screenshotConfig
	for _, o := range opts {
		o.applyScreenshot(&cfg)
	}
	return cfg
}

func (c *screenshotConfig) check() error {
	if c.isJPEG && (c.jpeg < 1 || c.jpeg > 100) {
		return fmt.Errorf("%w: JPEG quality %d is not between 1 and 100", ErrInvalid, c.jpeg)
	}
	return nil
}

// The scripts of a screenshot run in the isolated world of every frame.
//
// Prepare hides the caret, which blinks, and finds what shows a secret: fields
// that contain one of the values, and everything with a text that the expression finds,
// see redact.Expression. It returns whether a font is loading. The style of a field
// belongs to the element, so it holds even if the element moves.
const (
	prepareCaptureJS = `function(values, expression, ...closedRoots) {
		globalThis.__saltimbanqueCapture?.();
		const undo = [];
		const findRoots = () => {
			const roots = [];
			const collect = root => {
				roots.push(root);
				const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
				for (let n = walker.currentNode; n; n = walker.nextNode()) {
					if (n.shadowRoot instanceof ShadowRoot)
						collect(n.shadowRoot);
				}
			};
			collect(document);
			closedRoots.forEach(collect);
			return roots;
		};
		const sheet = new CSSStyleSheet();
		// The ids in :not() win over a rule of the page that is !important too. A layer
		// would do this as well, but it costs a new style for every element.
		const hidden = '[saltimbanque-hidden]:not(#_#_#_#_)';
		sheet.replaceSync('input, textarea, [contenteditable] { caret-color: transparent !important; }' +
			hidden + '::before, ' + hidden + '::after { visibility: hidden !important; transition: none !important; }' +
			hidden + '::placeholder, ' + hidden + '::marker { color: transparent !important; }');
		for (const root of findRoots()) {
			root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet];
			undo.push(() => { root.adoptedStyleSheets = root.adoptedStyleSheets.filter(s => s !== sheet); });
		}

		// The page may break a text over lines and elements, so white space does not count.
		const squeeze = s => s.replace(/[\s\x85\p{Cf}]+/gu, '').toLowerCase();
		const secret = expression && new RegExp(expression.toLowerCase(), 'g');
		const next = (text, from) => {
			secret.lastIndex = from;
			try {
				return secret.exec(text);
			} catch {
				throw new Error('there are too many texts to cover'); // the message of the browser shows them
			}
		};
		const shows = s => secret && typeof s === 'string' && s !== '' && next(squeeze(s), 0) !== null;
		// A control of a form can have the name of a method and hide it.
		const call = (e, method, ...args) => Element.prototype[method].call(e, ...args);
		const generated = (e, pseudo) => {
			const { content, display, listStyleType } = getComputedStyle(e, pseudo);
			if (!pseudo)
				return display === 'list-item' && (shows(listStyleType) || generated(e, '::marker'));
			return content !== 'none' && content !== 'normal' &&
				(shows(content.replace(/" "/g, '').replace(/\\(.)/g, '$1')) || content.includes('attr(') && call(e, 'getAttributeNames').some(name => shows(call(e, 'getAttribute', name))));
		};
		// misplaced returns the block of a text whose rectangles can be too small: the
		// capitals of ::first-line can be more letters than the text has, as in SS for one ß, and
		// a letter with initial-letter is higher than its line.
		const misplaced = text => {
			const grows = text.data.toUpperCase().length !== text.data.length;
			let block = null, isWrong = false;
			for (let e = text.parentElement ?? text.getRootNode().host; e; e = e.parentElement ?? e.getRootNode().host) {
				const { display } = getComputedStyle(e);
				if (!block && !/^(inline|contents)$/.test(display))
					block = e;
				isWrong ||= grows && getComputedStyle(e, '::first-line').textTransform !== getComputedStyle(e).textTransform ||
					![undefined, 'normal'].includes(getComputedStyle(e, '::first-letter').initialLetter);
			}
			return isWrong ? block : null;
		};
		// find returns the elements to cover whole, those of them with generated text, and
		// the text nodes.
		const find = () => {
			const elements = new Set((globalThis.__saltimbanqueSecrets || []).map(r => r.deref()).filter(e => e && e.isConnected));
			const nodes = new Set(), pseudo = new Set();
			for (const root of values.length ? findRoots() : []) {
				const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
				const parts = []; // text nodes, with the place of their text in whole
				let whole = '';
				while (walker.nextNode()) {
					const n = walker.currentNode;
					if (n instanceof Text) {
						parts.push({ n, start: whole.length });
						whole += secret ? squeeze(n.data) : '';
						continue;
					}
					if (typeof n.value === 'string' && values.some(v => n.value.includes(v)) || [n.value, n.placeholder, n.alt, n.label].some(shows))
						elements.add(n.closest('select') ?? n);
					if (secret && (['::before', '::after', ''].some(pseudo => generated(n, pseudo))))
						elements.add(n) && pseudo.add(n);
				}
				let i = 0;
				for (let m = secret && next(whole, 0); m; m = next(whole, m.index + 1)) {
					while (i + 1 < parts.length && parts[i + 1].start <= m.index)
						i++;
					for (let j = i; j < parts.length && parts[j].start < m.index + m[0].length; j++) {
						nodes.add(parts[j].n);
						const block = misplaced(parts[j].n);
						if (block)
							elements.add(block) && pseudo.add(block);
						const list = parts[j].n.parentElement?.closest('select');
						if (list)
							elements.add(list);
					}
				}
			}
			return { elements, pseudo, nodes };
		};

		const cover = {
			'color': 'transparent', '-webkit-text-fill-color': 'transparent', '-webkit-text-security': 'disc',
			'text-shadow': 'none', 'background': '#f0f',
		};
		const setAttribute = (e, name, value) => {
			const before = call(e, 'getAttribute', name);
			if (value !== null)
				call(e, 'setAttribute', name, value);
			undo.push(() => before === null ? call(e, 'removeAttribute', name) : call(e, 'setAttribute', name, before));
		};
		const found = find();
		for (const e of found.elements) {
			if (found.pseudo.has(e) || e.placeholder)
				setAttribute(e, 'saltimbanque-hidden', '');
			if (found.pseudo.has(e) || !e.style || e.matches('img, area'))
				continue;
			setAttribute(e, 'style', null);
			for (const name in cover)
				e.style.setProperty(name, cover[name], 'important');
		}
		globalThis.__saltimbanqueCapture = () => {
			delete globalThis.__saltimbanqueCapture;
			for (const fn of undo.reverse())
				fn();
		};
		const measure = ({ elements, pseudo, nodes }) => {
			const rects = [...elements].map(e => {
				const r = call(e, 'getBoundingClientRect');
				// Generated text has no rectangles of its own, and it can be wider than its element.
				return !pseudo.has(e) ? r : new DOMRect(r.x, r.y, Math.max(r.width, +e.scrollWidth || 0), Math.max(r.height, +e.scrollHeight || 0));
			});
			const range = document.createRange();
			for (const n of nodes) {
				range.selectNodeContents(n);
				rects.push(...range.getClientRects());
			}
			return rects.filter(r => r.width && r.height);
		};
		let known = found, changed = false;
		const observer = new MutationObserver(() => { changed = true; });
		const watch = () => {
			for (const root of findRoots())
				observer.observe(root, { subtree: true, childList: true, characterData: true, attributes: true });
		};
		if (values.length)
			watch();
		undo.push(() => observer.disconnect());
		globalThis.__saltimbanqueCovered = {
			rects: () => {
				if (changed) {
					changed = false;
					known = find();
					watch();
				}
				return measure(known);
			},
			// unknown measures what came after the last search.
			unknown: () => {
				const now = find();
				return measure({ ...now, elements: [...now.elements].filter(e => !known.elements.has(e)), nodes: [...now.nodes].filter(n => !known.nodes.has(n)) });
			},
		};
		return document.fonts.status === 'loading';
	}`
	restoreCaptureJS = `function() { globalThis.__saltimbanqueCapture?.(); globalThis.__saltimbanqueMask?.(); delete globalThis.__saltimbanqueCovered; }`

	// maskJS draws a solid box over each element, and over all that prepare found, in
	// the top layer. It measures again before each frame, so that a box is where its
	// text is when the page moves it, or when a full page resizes the viewport.
	//
	// The picture of an iframe in another process is the last one that this process has
	// drawn, so there the answer comes only after a frame with the boxes. An iframe
	// outside of the viewport draws none, and has none that the picture could show.
	maskJS = `function(ownProcess, ...elements) {
		globalThis.__saltimbanqueMask?.();
		const covered = globalThis.__saltimbanqueCovered;
		// The document can be a picture or other XML.
		const create = name => document.createElementNS('http://www.w3.org/1999/xhtml', name);
		const host = create('saltimbanque-mask');
		host.style.cssText = 'all: initial !important; position: fixed !important; inset: 0 !important; width: 100% !important;' +
			'height: 100% !important; pointer-events: none !important; display: block !important; overflow: visible !important;';
		host.popover = 'manual';
		const shadow = host.attachShadow({ mode: 'closed' });
		const slack = 2; // letters reach a little out of their line
		let drawn = [], drawnText = '', frame = 0;
		const place = () => {
			frame = requestAnimationFrame(place);
			const rects = [...elements.map(e => Element.prototype.getBoundingClientRect.call(e)),
				...(covered?.rects() ?? []).map(r => new DOMRect(r.x - slack, r.y - slack, r.width + 2 * slack, r.height + 2 * slack))];
			const text = JSON.stringify(rects);
			if (!document.documentElement)
				return;
			if (text !== drawnText)
				draw(rects);
			drawnText = text;
			if (!drawn.length)
				return;
			if (!host.isConnected)
				document.documentElement.append(host);
			// The rectangles count the zoom of the page already.
			host.style.setProperty('zoom', 1 / (document.documentElement.currentCSSZoom ?? 1), 'important');
			// Again each time, or a dialog that the page has opened since would be above.
			host.hidePopover?.();
			host.showPopover?.();
		};
		const draw = rects => {
			drawn = rects;
			shadow.replaceChildren(...drawn.map(r => {
				const box = create('div');
				box.style.cssText = 'position: absolute; background: #f0f;';
				Object.assign(box.style, { left: r.left + 'px', top: r.top + 'px', width: r.width + 'px', height: r.height + 'px' });
				return box;
			}));
		};
		globalThis.__saltimbanqueMask = () => {
			delete globalThis.__saltimbanqueMask;
			delete globalThis.__saltimbanqueExposed;
			cancelAnimationFrame(frame);
			host.remove();
		};
		globalThis.__saltimbanqueExposed = () => covered?.unknown().some(r =>
			!drawn.some(d => d.left <= r.left && d.top <= r.top && d.right >= r.right && d.bottom >= r.bottom));
		place();
		if (ownProcess) {
			return Promise.race([
				new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => done())))),
				new Promise(done => setTimeout(done, 250)),
			]);
		}
	}`

	// exposedJS runs after the capture. A document that came meanwhile has no function.
	exposedJS = `function() { return globalThis.__saltimbanqueExposed ? globalThis.__saltimbanqueExposed() : true; }`

	pageSizeJS = `(() => {
		const { body: b, documentElement: d } = document;
		if (!d)
			return { W: innerWidth, H: innerHeight };
		return {
			W: Math.max(b?.scrollWidth ?? 0, d.scrollWidth, b?.offsetWidth ?? 0, d.offsetWidth ?? 0, b?.clientWidth ?? 0, d.clientWidth),
			H: Math.max(b?.scrollHeight ?? 0, d.scrollHeight, b?.offsetHeight ?? 0, d.offsetHeight ?? 0, b?.clientHeight ?? 0, d.clientHeight),
		};
	})()`
)

// markSecret keeps the field, and every field that shows the same value later, out
// of screenshots. h must be in the isolated world. Call it before the value is typed.
func (h *handle) markSecret(ctx context.Context, value string) error {
	p := h.frame().page
	p.context.AddSecrets(value)
	p.browser.mu.Lock()
	h.ctx.secret = true
	p.browser.mu.Unlock()
	return h.call(ctx, "function() { (globalThis.__saltimbanqueSecrets ??= []).push(new WeakRef(this)); }", nil)
}

func (p *Page) screenshotPage(ctx context.Context, cfg screenshotConfig) ([]byte, error) {
	return p.captureWith(ctx, cfg, func(ctx context.Context) (Rect, bool, error) {
		width, height, err := p.viewport(ctx)
		if err != nil {
			return Rect{}, false, err
		}
		if !cfg.fullPage {
			return Rect{Width: width, Height: height}, false, nil
		}
		var size struct{ W, H float64 }
		if err := p.mainFrame().eval(ctx, utilityWorld, pageSizeJS, &size); err != nil {
			return Rect{}, false, err
		}
		scroll, err := p.scrollOffset(ctx)
		if err != nil {
			return Rect{}, false, err
		}
		return Rect{-scroll.X, -scroll.Y, size.W, size.H}, size.W > width || size.H > height, nil
	})
}

// screenshot captures the element. Wait until it is visible first; screenshot
// scrolls it into view.
func (h *handle) screenshot(ctx context.Context, opts ...ScreenshotOption) ([]byte, error) {
	p := h.frame().page
	return p.captureWith(ctx, newScreenshotConfig(opts), func(ctx context.Context) (Rect, bool, error) {
		if err := h.scrollIntoView(ctx); err != nil {
			return Rect{}, false, err
		}
		box, err := h.box(ctx)
		if err != nil {
			return Rect{}, false, err
		}
		r := outward(box.bounds())
		if r.Width <= 0 || r.Height <= 0 {
			return Rect{}, false, errNoLayout
		}
		width, height, err := p.viewport(ctx)
		return r, r.Width > width || r.Height > height, err
	})
}

// outward rounds a box to whole pixels, as Playwright's enclosingIntRect does.
func outward(r Rect) Rect {
	const slack = 1e-3
	left, top := math.Floor(r.X+slack), math.Floor(r.Y+slack)
	right, bottom := math.Ceil(r.X+r.Width-slack), math.Ceil(r.Y+r.Height-slack)
	return Rect{left, top, right - left, bottom - top}
}

func (p *Page) scrollOffset(ctx context.Context) (point, error) {
	var at point
	err := p.mainFrame().eval(ctx, utilityWorld, "({X: scrollX, Y: scrollY})", &at)
	return at, err
}

// captureWith prepares the page, takes the region that locate returns, in main
// viewport coordinates, and puts everything back. A page that navigates in the
// middle is tried again.
func (p *Page) captureWith(ctx context.Context, cfg screenshotConfig, locate func(context.Context) (region Rect, beyond bool, err error)) ([]byte, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if err := p.capture.take(ctx); err != nil {
		return nil, err
	}
	defer p.capture.give()
	for {
		p.browser.mu.Lock()
		before := p.main.current
		p.browser.mu.Unlock()
		image, err := p.captureOnce(ctx, cfg, locate)
		if err == nil || !p.captureAgain(err, before) {
			return image, err
		}
		if gone := p.goneOr(nil); gone != nil {
			return nil, gone
		}
		if end := pause(ctx, retryPause); end != nil {
			return nil, fmt.Errorf("%w: %w", err, end)
		}
	}
}

// captureAgain reports whether a new try can succeed. What the browser refuses is
// final unless the document changed under it.
func (p *Page) captureAgain(err error, before *document) bool {
	if _, refused := errors.AsType[*driver.Refused](err); refused {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return p.main.current != before || p.main.pending != nil
	}
	return retriable(err) || errors.Is(err, errNotCovered) || errors.Is(err, errExposed)
}

func (p *Page) captureOnce(ctx context.Context, cfg screenshotConfig, locate func(context.Context) (Rect, bool, error)) ([]byte, error) {
	defer p.uncover()
	values := append(slices.Clone(cfg.texts), p.context.secrets.Secrets()...)
	found, err := p.cover(ctx, cfg, values)
	if err != nil {
		return nil, err
	}
	if err := p.awaitFonts(ctx, found.fontLoads); err != nil {
		return nil, err
	}
	region, beyond, err := locate(ctx)
	if err != nil {
		return nil, err
	}
	runHook(p.hooks.beforeScreenshot)
	image, err := p.grab(ctx, cfg, region, beyond)
	if err == nil && len(values) > 0 && p.exposed(ctx, found) {
		return nil, errExposed
	}
	return image, err
}

// uncover puts everything back. It does not wait for the page, which may be the
// reason why the capture has failed; the next command comes after it anyway.
func (p *Page) uncover() {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	for _, f := range p.main.subtree() {
		if x := f.worlds[utilityWorld]; x != nil {
			x.js.Post(driver.Call{Source: restoreCaptureJS, Function: true})
		}
	}
}

// Reasons to prepare the page again.
var (
	errNotCovered = errors.New("the page does not answer, so it cannot be searched for the texts to cover")
	errExposed    = errors.New("a text that must be covered appeared meanwhile")
)

// shortSecret is the length below which a value of AddSecrets is covered in
// fields only: the texts of a page are full of single letters and digits.
const shortSecret = 4

// maxExpression bounds what a page has to search for. 5 MB took its renderer more than
// 5 seconds, or all its memory.
const maxExpression = 4 << 20

// coverage is what the preparation of the page found.
type coverage struct {
	fontLoads bool
	whole     map[*Frame]bool // iframes that are covered whole, with those inside
}

// cover hides carets, values and masked elements. It fails rather than show one of
// the values. An iframe that cannot be searched is covered whole.
func (p *Page) cover(ctx context.Context, cfg screenshotConfig, values []string) (coverage, error) {
	c := coverage{whole: map[*Frame]bool{}}
	texts := slices.DeleteFunc(slices.Clone(values), func(v string) bool {
		return len(v) < shortSecret && !slices.Contains(cfg.texts, v)
	})
	expression := redact.Expression(texts)
	if len(expression) > maxExpression {
		return c, fmt.Errorf("%w: the texts to cover, with those of AddSecrets, are too many or too long", ErrInvalid)
	}
	secret := len(values) > 0
	var closed map[driver.World][]driver.Object
	if secret {
		closed = p.closedRoots(ctx)
	}
	masks := map[*Frame][]any{}
	for _, r := range p.inFrames(ctx, secret, func(ctx context.Context, x *execContext) (driver.Value, error) {
		roots, searched := closed[x.js]
		if secret && !searched {
			return driver.Value{}, errNotCovered
		}
		defer x.js.Release(roots...)
		args := []any{append([]string{}, values...), expression}
		for _, root := range roots {
			args = append(args, &handle{ctx: x, object: root})
		}
		return x.callFunction(ctx, nil, prepareCaptureJS, false, args)
	}) {
		if secret {
			masks[r.frame] = []any{}
		}
		if r.frame == p.mainFrame() {
			c.fontLoads = string(r.value) == "true"
		}
	}
	if secret {
		for _, f := range p.frames() { // parents first
			if masks[f] != nil && !c.whole[f.parent] {
				continue
			}
			if f.parent == nil {
				return c, errNotCovered
			}
			c.whole[f] = true
			if c.whole[f.parent] {
				continue
			}
			iframe, err := f.owner(ctx)
			if errors.Is(err, errFrameGone) {
				continue
			}
			if err != nil {
				return c, err
			}
			masks[f.parent] = append(masks[f.parent], iframe)
		}
	}
	for _, l := range cfg.masks {
		found, err := l.handles(ctx)
		if err != nil {
			return c, err
		}
		for _, h := range found {
			masks[h.frame()] = append(masks[h.frame()], h)
		}
	}
	for f, elements := range masks {
		p.browser.mu.Lock()
		ownProcess := f.viewportRoot() != p.main
		p.browser.mu.Unlock()
		if err := f.evalFunc(ctx, utilityWorld, maskJS, nil, append([]any{ownProcess}, elements...)...); err != nil {
			return c, err
		}
	}
	return c, nil
}

// exposed reports whether the picture can show a text that the boxes did not cover.
func (p *Page) exposed(ctx context.Context, c coverage) bool {
	results := p.inFrames(ctx, true, func(ctx context.Context, x *execContext) (driver.Value, error) {
		if c.whole[x.frame] {
			return driver.Value{JSON: json.RawMessage("false")}, nil
		}
		return x.callFunction(ctx, nil, exposedJS, false, nil)
	})
	// A frame that gives no answer is new, or a dialog stops it.
	safe := maps.Clone(c.whole)
	for _, r := range results {
		safe[r.frame] = string(r.value) == "false"
	}
	return slices.ContainsFunc(p.frames(), func(f *Frame) bool { return !safe[f] })
}

// closedRoots finds the shadow roots that a script cannot reach. A world that did not
// answer has no entry.
func (p *Page) closedRoots(ctx context.Context) map[driver.World][]driver.Object {
	ctx, cancel := context.WithTimeout(ctx, frameLimit)
	defer cancel()
	var worlds []driver.World
	for _, x := range p.utilityWorlds(true) {
		worlds = append(worlds, x.js)
	}
	return p.driver.ClosedRoots(ctx, worlds)
}

func (p *Page) awaitFonts(ctx context.Context, loading bool) error {
	p.browser.mu.Lock()
	x := p.main.worlds[utilityWorld]
	p.browser.mu.Unlock()
	if x == nil {
		return p.goneOr(errContextLost)
	}
	_, err := x.evaluate(ctx, "document.fonts.ready.then(() => true)", false)
	if !loading {
		return phase("the page did not answer", err)
	}
	return phase("a web font does not load", err)
}

func (p *Page) grab(ctx context.Context, cfg screenshotConfig, region Rect, beyond bool) ([]byte, error) {
	if pixels := region.Width * region.Height; pixels > maxPixels {
		return nil, fmt.Errorf("%w: a picture of %.0fx%.0f has %.0f million pixels, and the limit is %d million: take one of an element, or not of the full page",
			ErrInvalid, region.Width, region.Height, pixels/1e6, maxPixels/1_000_000)
	}
	shot := driver.Shot{Region: driver.Rect(region), BeyondWindow: beyond, Format: "png"}
	if cfg.jpeg > 0 {
		shot.Format, shot.Quality = "jpeg", cfg.jpeg
	}
	start := time.Now()
	ctx, cancel := p.untilReplaced(ctx)
	defer cancel()
	image, err := p.driver.Screenshot(ctx, shot)
	if err := p.driverError(err); err != nil {
		if errors.Is(context.Cause(ctx), errContextLost) {
			return nil, errContextLost
		}
		return nil, phase(fmt.Sprintf("the browser drew no image in %s", time.Since(start).Round(time.Millisecond)), err)
	}
	if len(image) == 0 {
		return nil, errors.New("the browser returned an empty image")
	}
	return image, nil
}

// drawLimit is how long a picture may take once its document is replaced.
const drawLimit = time.Second

// untilReplaced ends the context some time after the document of the page changes.
// Chromium can forget to answer a capture that runs while this happens.
func (p *Page) untilReplaced(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	p.browser.mu.Lock()
	before := p.main.current
	p.browser.mu.Unlock()
	go func() {
		if p.await(ctx, func() bool { return p.main.current != before }) == nil && pause(ctx, drawLimit) == nil {
			cancel(errContextLost)
		}
	}()
	return ctx, func() { cancel(nil) }
}
