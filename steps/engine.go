package steps

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// LaunchOptions returns the browser that the script asks for, for saltimbanque.Launch.
func (s *Script) LaunchOptions() []saltimbanque.LaunchOption {
	if s.Browser == "" {
		return nil
	}
	return []saltimbanque.LaunchOption{saltimbanque.Use(saltimbanque.BrowserName(s.Browser))}
}

type enginePage struct{ p *saltimbanque.Page }

func (e enginePage) public() *saltimbanque.Page { return e.p }

func (e enginePage) open(ctx context.Context, address string) (int, error) {
	_, before, _ := strings.Cut(e.p.URL(), "#")
	response, err := e.p.Goto(ctx, address)
	if _, part, ok := strings.Cut(address, "#"); ok && part == before && response == nil && err == nil {
		// The page had this address already, so the browser did not load it.
		response, err = e.p.Reload(ctx)
	}
	if err != nil || response == nil {
		return 0, err
	}
	return response.Status(), nil
}

func (e enginePage) find(path []lookup) element {
	var in saltimbanque.Finder = e.p
	var found *saltimbanque.Locator
	for _, hop := range path {
		found = locate(in, &hop.target)
		in = found
		if hop.frame {
			in = found.ContentFrame()
		}
	}
	return engineElement{found}
}

func (e enginePage) press(ctx context.Context, key string) error {
	return e.p.Keyboard().Press(ctx, key)
}

func (e enginePage) expectURL(ctx context.Context, pattern string) error {
	return saltimbanque.ExpectPage(e.p).ToHaveURL(ctx, saltimbanque.Regex{Source: pattern})
}

func (e enginePage) expectTitle(ctx context.Context, want *Text) error {
	return saltimbanque.ExpectPage(e.p).ToHaveTitle(ctx, textPattern(want))
}

func (e enginePage) expectAria(ctx context.Context, template string) error {
	return saltimbanque.ExpectPage(e.p).ToMatchAriaSnapshot(ctx, template)
}

// popup also takes a tab without an opener: the browser does not say who opened the one of
// the middle button or of a click with Control.
func (e enginePage) popup(ctx context.Context, action func(context.Context) error) (page, error) {
	early := e.p.Context().OpeningPages()
	var tab atomic.Pointer[saltimbanque.Page]
	found, tell := context.WithCancel(context.Background())
	defer tell()
	pages := e.p.Context().OnPage(func(p *saltimbanque.Page) {
		if p.Opener() == nil && !slices.Contains(early, p) && tab.CompareAndSwap(nil, p) {
			tell()
		}
	})
	defer pages.Stop()
	waits, stop := context.WithCancel(ctx)
	defer stop()
	acted := false
	p, err := e.p.Popup(waits, func(ctx context.Context) error {
		err := action(ctx)
		if acted = err == nil; acted {
			context.AfterFunc(found, stop)
		}
		return err
	})
	if other := tab.Load(); err != nil && acted && other != nil && ctx.Err() == nil {
		return enginePage{other}, nil
	}
	if err != nil {
		return nil, err
	}
	return enginePage{p}, nil
}

func (e enginePage) download(ctx context.Context, action func(context.Context) error) (download, error) {
	d, err := e.p.Download(ctx, action)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (e enginePage) watch(answer func(dialog) error, refused func(name string)) (stop func()) {
	now, cancel := context.WithCancel(context.Background())
	cancel()
	dialogs := e.p.OnDialog(func(d *saltimbanque.Dialog) error { return answer(d) })
	downloads := e.p.OnDownload(func(d *saltimbanque.Download) {
		if errors.Is(d.Failure(now), saltimbanque.ErrInvalid) {
			refused(d.SuggestedName())
		}
	})
	return func() { dialogs.Stop(); downloads.Stop() }
}

func (e enginePage) siblings() []page { return enginePages(e.p.Context().Pages()) }
func (e enginePage) opening() []page  { return enginePages(e.p.Context().OpeningPages()) }

func enginePages(list []*saltimbanque.Page) []page {
	var out []page
	for _, p := range list {
		out = append(out, enginePage{p})
	}
	return out
}

func (e enginePage) authenticate(ctx context.Context, login saltimbanque.HTTPCredentials) (stop func(), err error) {
	c := e.p.Context()
	if err := c.SetCredentials(ctx, login); err != nil {
		return nil, err
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishLimit)
		defer cancel()
		_ = c.SetCredentials(ctx) // fails only when the context is gone
	}, nil
}

func (e enginePage) record(ctx context.Context, file recording) (stop func(context.Context) error, err error) {
	dir, remove, err := bridge.TempDir(e.p.Context())
	if err != nil {
		return nil, err
	}
	path, tracing := filepath.Join(dir, "file"), e.p.Context().Tracing()
	end := func(ctx context.Context) error { return tracing.StopHAR(ctx, path) }
	if file.what == recordTrace {
		end = func(ctx context.Context) error { return tracing.Stop(ctx, path) }
		if err = tracing.Start(ctx); err == nil {
			bridge.SaveTrace(tracing, path)
		}
	} else {
		err = tracing.StartHAR(ctx, path)
	}
	if err != nil {
		return nil, errors.Join(err, remove())
	}
	return func(ctx context.Context) error {
		err := end(ctx)
		if errors.Is(err, saltimbanque.ErrClosed) {
			err = nil // the script has closed the context, which has written the file
		}
		if err == nil {
			err = copyFile(file.to, path)
		}
		return errors.Join(err, remove())
	}, nil
}

func (e enginePage) film(ctx context.Context, v bridge.Video) (stop func(context.Context, io.Writer) (bridge.VideoFile, error), err error) {
	return bridge.RecordVideo(ctx, e.p, v)
}

func copyFile(to io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, f)
	return errors.Join(err, f.Close())
}

func (e enginePage) group(name string) (end func()) { return e.p.Context().Tracing().Group(name) }

func (e enginePage) hide(secret string) { e.p.Context().AddSecrets(secret) }

func (e enginePage) browser() string { return string(e.p.Context().Browser().Name()) }

func (e enginePage) address() string { return e.p.URL() }
func (e enginePage) closed() bool    { return e.p.Closed() }

// filledJS finds the fields whose dots a person can see. Sign-in pages keep one in reserve, empty
// or invisible, over the field that they show.
const filledJS = `fields => fields.flatMap((e, i) => {
	const value = Reflect.get(HTMLInputElement.prototype, 'value', e);
	const isVisible = Element.prototype.checkVisibility.call(e, { opacityProperty: true, visibilityProperty: true });
	return value !== '' && isVisible ? [i] : [];
})`

func (e enginePage) screenshot(ctx context.Context, cover []element) (picture []byte, err error) {
	passwords := e.p.Locator("css=input[type=password]")
	var filled []int
	if err := passwords.EvaluateAll(ctx, filledJS, &filled); err != nil {
		return nil, err
	}
	var masks []*saltimbanque.Locator
	for _, i := range filled {
		masks = append(masks, passwords.Nth(i))
	}
	for _, c := range cover {
		masks = append(masks, c.(engineElement).l)
	}
	err = bridge.WithoutMarks(ctx, e.p, func() (err error) {
		picture, err = e.p.Screenshot(ctx, saltimbanque.Mask(masks...))
		return err
	})
	return picture, err
}

// textPattern turns a text into an argument of the saltimbanque finders.
func textPattern(t *Text) any {
	switch {
	case t.Matches != "":
		return saltimbanque.Regex{Source: t.Matches}
	case t.Contains != "":
		return saltimbanque.Regex{Source: regexp.QuoteMeta(t.Contains)}
	}
	return t.Is
}

func locate(in saltimbanque.Finder, t *Target) *saltimbanque.Locator {
	var options []saltimbanque.LocatorOption
	if t.Exact == nil || *t.Exact {
		options = append(options, saltimbanque.Exact())
	}
	found := locateBy(in, t, options)
	if t.HasText != nil {
		found = found.Filter(saltimbanque.HasText(textPattern(t.HasText)))
	}
	switch {
	case t.Nth == nil:
		return found
	case *t.Nth < 0:
		return found.Last()
	}
	return found.Nth(*t.Nth)
}

func locateBy(in saltimbanque.Finder, t *Target, options []saltimbanque.LocatorOption) *saltimbanque.Locator {
	switch {
	case t.Role != "" && t.Name != nil:
		return in.GetByRole(t.Role, append(options, saltimbanque.Name(textPattern(t.Name)))...)
	case t.Role != "":
		return in.GetByRole(t.Role)
	case t.Label != nil:
		return in.GetByLabel(textPattern(t.Label), options...)
	case t.Placeholder != nil:
		return in.GetByPlaceholder(textPattern(t.Placeholder), options...)
	case t.Text != nil:
		return in.GetByText(textPattern(t.Text), options...)
	case t.Alt != nil:
		return in.GetByAltText(textPattern(t.Alt), options...)
	case t.Title != nil:
		return in.GetByTitle(textPattern(t.Title), options...)
	case t.TestID != "":
		return in.GetByTestID(t.TestID)
	}
	return in.Locator("css=" + t.CSS)
}

type engineElement struct{ l *saltimbanque.Locator }

func (e engineElement) click(ctx context.Context, how clickOptions) error {
	var options []saltimbanque.ActionOption
	if how.button != "" {
		options = append(options, saltimbanque.Button(how.button))
	}
	if how.count > 1 {
		options = append(options, saltimbanque.ClickCount(how.count))
	}
	if len(how.modifiers) > 0 {
		options = append(options, saltimbanque.Modifiers(how.modifiers...))
	}
	if how.position != nil {
		options = append(options, saltimbanque.At(how.position.X, how.position.Y))
	}
	return e.l.Click(ctx, options...)
}

func (e engineElement) fill(ctx context.Context, value string, secret bool) error {
	if secret {
		return e.l.Fill(ctx, value, saltimbanque.Secret())
	}
	return e.l.Fill(ctx, value)
}

func (e engineElement) press(ctx context.Context, key string) error { return e.l.Press(ctx, key) }
func (e engineElement) hover(ctx context.Context) error             { return e.l.Hover(ctx) }

func (e engineElement) setChecked(ctx context.Context, on bool) error {
	if on {
		return e.l.Check(ctx)
	}
	return e.l.Uncheck(ctx)
}

func (e engineElement) choose(ctx context.Context, choice saltimbanque.Choice) error {
	_, err := e.l.SelectOption(ctx, choice)
	return err
}

// upload also takes the button that a page shows in place of its file field.
func (e engineElement) upload(ctx context.Context, files []saltimbanque.File) error {
	if err := e.l.WaitFor(ctx, saltimbanque.StateAttached); err != nil {
		return err
	}
	isField := false
	if err := e.l.Evaluate(ctx, isFileField, &isField); err != nil {
		return err
	}
	if isField {
		return e.l.SetInputFiles(ctx, files...)
	}
	chooser, err := e.l.Page().FileChooser(ctx, func(ctx context.Context) error { return e.l.Click(ctx) })
	if err != nil {
		return err
	}
	return chooser.SetFiles(ctx, files...)
}

// isFileField also accepts the label of a file field.
const isFileField = `e => {
	const label = e.matches('a, button, input, select, textarea, [role=button], [role=link]') ? null : e.closest('label');
	const field = label && label.control || e;
	return field.localName === 'input' && field.type === 'file';
}`

func (e engineElement) expect(ctx context.Context, want assertion) error {
	x := saltimbanque.Expect(e.l)
	switch want.kind {
	case string(Visible):
		return x.ToBeVisible(ctx)
	case string(Hidden):
		return x.ToBeHidden(ctx)
	case string(Enabled):
		return x.ToBeEnabled(ctx)
	case string(Disabled):
		return x.ToBeDisabled(ctx)
	case string(Checked):
		return x.ToBeChecked(ctx)
	case string(Unchecked):
		return x.Not().ToBeChecked(ctx)
	case string(Focused):
		return x.ToBeFocused(ctx)
	case hasValue:
		return x.ToHaveValue(ctx, want.text)
	case hasAria:
		return x.ToMatchAriaSnapshot(ctx, want.text)
	}
	return x.ToHaveCount(ctx, want.n)
}

// shownJS finds the text that a person sees. innerText is no help: it leaves out what is
// in a shadow root and what is below the screen with content-visibility, and it has all
// entries of a list. An element that is itself hidden has the text that it would show.
const shownJS = `
	const shown = root => {
		// A form hides its own properties behind fields with the same names.
		const get = (node, key) => Reflect.get(Object.getPrototypeOf(node), key, node);
		let box = root; // display: contents has no box of its own
		while (getComputedStyle(box).display === 'contents')
			box = box.parentElement || box.parentNode.host;
		const hasBoxes = Element.prototype.checkVisibility.call(box) && getComputedStyle(box).contentVisibility !== 'hidden';
		const { visibility: ownVisibility } = getComputedStyle(root);

		const range = document.createRange();
		// What a video holds for old browsers has no box.
		const isDrawn = node => {
			range.selectNode(node);
			return range.getClientRects().length > 0;
		};
		let before = ' '; // the character in front of the next text
		const say = (node, text) => {
			const e = node.nodeType === Node.ELEMENT_NODE ? node : node.assignedSlot || node.parentElement || node.parentNode.host;
			const { visibility, webkitTextSecurity, textTransform } = getComputedStyle(e);
			if (visibility !== 'visible' && visibility !== ownVisibility || webkitTextSecurity !== 'none')
				return '';
			text = text.replace(/[ \t\r\n]+/g, ' ');
			if (hasBoxes && text !== ' ' && !isDrawn(node))
				return '';
			// These languages have capitals of their own.
			const language = () => ['az', 'el', 'lt', 'tr'].find(l => Element.prototype.matches.call(e, ':lang(' + l + ')')) || 'en';
			if (textTransform === 'uppercase')
				text = text.toLocaleUpperCase(language());
			if (textTransform === 'lowercase')
				text = text.toLocaleLowerCase(language());
			if (textTransform === 'capitalize') {
				const words = [...new Intl.Segmenter('en', { granularity: 'word' }).segment(before + text)];
				text = words.map(w => w.index ? w.segment.replace(/./su, c => c.toUpperCase()) : w.segment).join('').slice(1);
			}
			before = text.slice(-1) || before;
			return text;
		};
		const childrenOf = e => {
			const children = [...get(get(e, 'shadowRoot') || e, 'childNodes')];
			if (e.localName === 'slot' && e.assignedNodes().length)
				return e.assignedNodes();
			if (e.localName === 'details' && getComputedStyle(e, '::details-content').contentVisibility === 'hidden')
				return children.filter(c => c.localName === 'summary').slice(0, 1);
			return children;
		};
		const textIn = e => {
			switch (e.localName) {
			case 'textarea':
			case 'noscript':
				return '';
			case 'input':
				return /^(submit|button|reset)$/.test(e.type) ? say(e, e.value) : '';
			case 'option':
				return say(e, e.label);
			case 'select':
				if (e.size === 1 || e.size === 0 && !e.multiple) // closed
					return [...e.selectedOptions].map(o => say(e, o.label)).join(' ');
			}
			return childrenOf(e).map(walk).join('');
		};
		const walk = node => {
			const type = get(node, 'nodeType');
			if (type === Node.TEXT_NODE)
				return say(node, node.data);
			if (type !== Node.ELEMENT_NODE)
				return '';
			if (node.localName === 'br')
				return before = '\n';
			const { display, contentVisibility, textTransform } = getComputedStyle(node);
			const inline = /^(inline$|contents|ruby)/.test(display);
			if (node !== root && (display === 'none' || !inline && contentVisibility === 'hidden'))
				return '';
			if (inline)
				return textIn(node);
			before = ' ';
			let text = textIn(node);
			before = ' ';
			const first = /flex|grid/.test(display) ? 'none' : getComputedStyle(node, '::first-letter').textTransform;
			if (first !== textTransform && /^(uppercase|capitalize)$/.test(first))
				text = text.replace(/[\p{L}\p{N}]/u, c => c.toUpperCase());
			return display.startsWith('inline') ? text.replace(/^ +| +$/g, '') : '\n' + text + '\n';
		};
		return walk(root);
	};
	const normal = s => s.replace(/[\u200b\u00ad]/g, '').trim().replace(/\s+/g, ' ');
`

const lookJS = `(e, kind, want, longest) => {` + shownJS + `
	const text = normal(shown(e));
	const holds = kind === 'matches' ? new RegExp(want).test(text)
		: kind === 'text' ? text === normal(want) : text.includes(normal(want));
	return { holds, text: text.slice(0, longest) };
}`

func (e engineElement) look(ctx context.Context, want assertion) (holds bool, text string, err error) {
	var out struct {
		Holds bool
		Text  string
	}
	err = e.l.Evaluate(ctx, lookJS, &out, want.kind, want.text, maxShown)
	return out.Holds, out.Text, err
}

const readJS = `(e, attribute, pattern, longest) => {` + shownJS + `
	const field = /^(input|textarea|select)$/.test(e.localName);
	const text = attribute ? Element.prototype.getAttribute.call(e, attribute) : field ? e.value : normal(shown(e));
	if (text === null)
		return {};
	if (text.length > longest)
		return { found: true, tooLong: true };
	const match = pattern ? new RegExp(pattern).exec(text) : null;
	return {
		found: true, text,
		password: field && e.type === 'password' && (!attribute || attribute === 'value'),
		matched: match !== null && match[1] !== undefined, part: match && match[1] || '',
	};
}`

func (e engineElement) read(ctx context.Context, attribute, pattern string) (reading, error) {
	var out struct {
		Found, Password, Matched, TooLong bool
		Text, Part                        string
	}
	if err := e.l.Evaluate(ctx, readJS, &out, attribute, pattern, maxText); err != nil {
		return reading{}, err
	}
	return reading{
		text: out.Text, found: out.Found, password: out.Password,
		matched: out.Matched, part: out.Part, tooLong: out.TooLong || len(out.Text) > maxText,
	}, nil
}
