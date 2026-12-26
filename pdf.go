package saltimbanque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// PDFOptions says how PDF prints. The zero value is a page of the format Letter without
// margins and without backgrounds. A length has a unit: "10mm", "1.5cm", "1in" or "96px",
// and a number alone counts pixels.
type PDFOptions struct {
	// Format is "Letter", "Legal", "Tabloid", "Ledger" or "A0" to "A6", in any case. It wins over
	// Width and Height.
	Format        string
	Width, Height string

	MarginTop, MarginRight, MarginBottom, MarginLeft string

	Landscape         bool
	PrintBackground   bool    // colors and pictures behind the text
	PreferCSSPageSize bool    // the @page rule of the document wins over all sizes here
	Scale             float64 // from 0.1 to 2; 0 is 1
	PageRanges        string  // such as "1-5, 8"; empty for all

	Tagged  bool // readable for assistive technology
	Outline bool // with the headings as bookmarks; the file is tagged too

	// DisplayHeaderFooter prints the templates into the margins, which need the space. They are
	// HTML; an element with the class date, title, url, pageNumber or totalPages gets that text.
	// In place of an empty one, the browser prints the date and the title above, and the address
	// and the page number below.
	DisplayHeaderFooter            bool
	HeaderTemplate, FooterTemplate string
}

// paper has the formats in inches.
var paper = map[string]driver.PaperSize{
	"letter": {Width: 8.5, Height: 11}, "legal": {Width: 8.5, Height: 14}, "tabloid": {Width: 11, Height: 17}, "ledger": {Width: 17, Height: 11},
	"a0": metric(841, 1189), "a1": metric(594, 841), "a2": metric(420, 594), "a3": metric(297, 420), "a4": metric(210, 297), "a5": metric(148, 210), "a6": metric(105, 148),
}

func metric(width, height float64) driver.PaperSize {
	return driver.PaperSize{Width: width / 25.4, Height: height / 25.4}
}

// unitsPerInch are those of a length.
var unitsPerInch = map[string]float64{"px": 96, "in": 1, "cm": 2.54, "mm": 25.4}

// PDF prints the page. Browsers print with the styles of the medium "print"; EmulateMedia with
// MediaType("screen") prints what the screen shows.
//
//	invoice, err := page.PDF(ctx, saltimbanque.PDFOptions{Format: "A4", MarginTop: "15mm", PrintBackground: true})
//	if err != nil {
//		return err
//	}
//	return os.WriteFile("invoice.pdf", invoice, 0o600)
//
// A PDF keeps a text also under a cover. So when the page has a secret of AddSecrets as text,
// visible or not, PDF fails with ErrInvalid and says where it is. A password field is fine: it
// prints as dots.
func (p *Page) PDF(ctx context.Context, o PDFOptions) ([]byte, error) {
	var file []byte
	err := p.do(ctx, "pdf", "", func(ctx context.Context) error {
		settings, err := o.settings()
		if err != nil {
			return err
		}
		file, err = p.print(ctx, settings)
		return err
	})
	return file, err
}

func (o *PDFOptions) settings() (driver.PDF, error) {
	s := driver.PDF{
		Scale: o.Scale, Landscape: o.Landscape, Background: o.PrintBackground, PreferCSS: o.PreferCSSPageSize,
		Ranges: o.PageRanges, Tagged: o.Tagged || o.Outline, Outline: o.Outline,
		HeaderFooter: o.DisplayHeaderFooter, Header: o.HeaderTemplate, Footer: o.FooterTemplate,
	}
	if s.Scale == 0 {
		s.Scale = 1
	}
	if s.Scale < 0.1 || s.Scale > 2 {
		return s, fmt.Errorf("%w: Scale of %v: use 0.1 to 2", ErrInvalid, o.Scale)
	}
	size := paper["letter"]
	if o.Format != "" {
		var known bool
		if size, known = paper[strings.ToLower(o.Format)]; !known {
			return s, fmt.Errorf("%w: Format %q: use Letter, Legal, Tabloid, Ledger or A0 to A6, or Width and Height", ErrInvalid, o.Format)
		}
		o.Width, o.Height = "", ""
	}
	for _, length := range []struct {
		name, text string
		to         *float64
	}{
		{"Width", o.Width, &size.Width}, {"Height", o.Height, &size.Height},
		{"MarginTop", o.MarginTop, &s.Top}, {"MarginRight", o.MarginRight, &s.Right},
		{"MarginBottom", o.MarginBottom, &s.Bottom}, {"MarginLeft", o.MarginLeft, &s.Left},
	} {
		if length.text == "" {
			continue
		}
		inches, ok := parseLength(length.text)
		if !ok {
			return s, fmt.Errorf("%w: %s %q: write a length such as 10mm, 1.5cm, 1in or 96px", ErrInvalid, length.name, length.text)
		}
		*length.to = inches
	}
	s.Paper = size
	if size.Width <= 0 || size.Height <= 0 {
		return s, fmt.Errorf("%w: a page of %s by %s has no space", ErrInvalid, o.Width, o.Height)
	}
	return s, nil
}

func parseLength(text string) (inches float64, ok bool) {
	number, per := strings.TrimSpace(text), unitsPerInch["px"]
	for unit, n := range unitsPerInch {
		if before, found := strings.CutSuffix(strings.ToLower(number), unit); found {
			number, per = strings.TrimSpace(before), n
			break
		}
	}
	n, err := strconv.ParseFloat(number, 64)
	return n / per, err == nil && n >= 0 && n < 1e6 // which NaN is not
}

func (p *Page) print(ctx context.Context, o driver.PDF) ([]byte, error) {
	printer, able := p.driver.(driver.Printer)
	if !able {
		return nil, fmt.Errorf("%w: this browser makes no PDF", ErrUnsupported)
	}
	secrets := p.context.secrets.Secrets()
	if len(secrets) == 0 {
		return p.printed(ctx, printer, o)
	}
	if set := &p.context.secrets; set.Holds(ctx, o.Header) || set.Holds(ctx, o.Footer) {
		return nil, fmt.Errorf("%w: HeaderTemplate or FooterTemplate holds a secret, and a PDF would keep it as text", ErrInvalid)
	}
	texts := slices.DeleteFunc(slices.Clone(secrets), func(v string) bool { return len(v) < shortSecret })
	expression := redact.Expression(texts)
	if len(expression) > maxExpression {
		return nil, fmt.Errorf("%w: the texts of AddSecrets are too many or too long to look for them in the page", ErrInvalid)
	}
	// The page can bring a text back right before it prints. A listener that was added last sees
	// what the page has then.
	if err := p.searchPrint(ctx, true, secrets, expression); err != nil {
		return nil, err
	}
	file, err := p.printed(ctx, printer, o)
	if err := errors.Join(err, p.searchPrint(ctx, false, secrets, expression)); err != nil {
		return nil, err
	}
	return file, nil
}

func (p *Page) printed(ctx context.Context, printer driver.Printer, o driver.PDF) ([]byte, error) {
	var file bytes.Buffer
	err := p.driverError(printer.PDF(ctx, o, &file))
	if _, refused := errors.AsType[*driver.Refused](err); refused {
		err = fmt.Errorf("%w: the browser does not print with these options: %w", ErrInvalid, err)
	}
	if err != nil {
		return nil, err
	}
	return file.Bytes(), nil
}

// searchPrint looks for secrets in all frames, before and after they print. It fails when a
// frame has one or cannot be searched.
func (p *Page) searchPrint(ctx context.Context, before bool, secrets []string, expression string) error {
	closed := p.closedRoots(ctx)
	type answer struct {
		Place string
		Knows bool // the document is still the one from before
	}
	answers := map[*Frame]answer{}
	for _, r := range p.inFrames(ctx, true, func(ctx context.Context, x *execContext) (driver.Value, error) {
		roots, searched := closed[x.js]
		if !searched {
			return driver.Value{}, errNotCovered
		}
		defer x.js.Release(roots...)
		args := []any{map[string]any{"before": before, "values": secrets, "expression": expression}}
		for _, root := range roots {
			args = append(args, &handle{ctx: x, object: root})
		}
		return x.callFunction(ctx, nil, searchPrintJS, false, args)
	}) {
		var a answer
		if err := json.Unmarshal(r.value, &a); err != nil {
			return err
		}
		answers[r.frame] = a
	}
	for _, f := range p.frames() {
		a, searched := answers[f]
		where := "the page"
		if f.parent != nil {
			where = "the iframe " + f.URL()
		}
		switch {
		case a.Place != "":
			return fmt.Errorf("%w: %s has a secret in %s, and a PDF would keep it as text: take it away before, or use Screenshot, which covers it", ErrInvalid, where, a.Place)
		case !searched:
			return fmt.Errorf("%w: %s does not answer, so it cannot be searched for secrets, and a PDF would keep them as text", ErrInvalid, where)
		case !a.Knows:
			return fmt.Errorf("%w: %s has got another document while it was printed, so it cannot be searched for secrets: wait until it has loaded", ErrInvalid, where)
		}
	}
	return nil
}

// searchPrintJS returns the first element that would bring a secret into a PDF. What a page
// hides counts too, because its styles for the printer can show it.
const searchPrintJS = `function({ before, values, expression }, ...closedRoots) {
	const squeeze = s => s.replace(/[\s\x85\p{Cf}]+/gu, '').toLowerCase();
	const secret = expression && new RegExp(expression.toLowerCase());
	const shows = s => {
		try {
			return !!secret && typeof s === 'string' && secret.test(squeeze(s));
		} catch {
			throw new Error('there are too many secrets to look for'); // the message of the browser shows them
		}
	};
	const call = (e, method, ...args) => Element.prototype[method].call(e, ...args);
	const named = e => {
		const id = call(e, 'getAttribute', 'id'), classes = call(e, 'getAttribute', 'class');
		return '<' + e.localName + (id ? ' id="' + id + '"' : '') + (classes ? ' class="' + classes + '"' : '') + '>';
	};
	const attributes = e => call(e, 'getAttributeNames').filter(name => /^(alt|title|placeholder|label|href|xlink:href|summary|aria-.*)$/.test(name));
	const generated = e => ['::before', '::after', '::marker'].some(pseudo => {
		const { content } = getComputedStyle(e, pseudo);
		return content !== 'none' && content !== 'normal' && (shows(content.replace(/" "/g, '').replace(/\\(.)/g, '$1')) ||
			content.includes('attr(') && call(e, 'getAttributeNames').some(name => shows(call(e, 'getAttribute', name))));
	});
	const find = () => {
		if (shows(document.title))
			return 'its title';
		if (shows(document.URL))
			return 'its address';
		const roots = [document, ...closedRoots];
		for (const root of roots) { // it grows
			const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
			const parts = [];
			let whole = '';
			while (walker.nextNode()) {
				const n = walker.currentNode;
				if (n instanceof Text) {
					if (/^(script|style|noscript)$/.test(n.parentNode?.localName))
						continue;
					parts.push({ n, start: whole.length });
					whole += secret ? squeeze(n.data) : '';
					continue;
				}
				if (n.shadowRoot instanceof ShadowRoot)
					roots.push(n.shadowRoot);
				const value = n instanceof HTMLInputElement && n.type === 'password' ? '' : n.value; // which prints as dots
				if (typeof value === 'string' && values.some(v => value.includes(v)) || shows(value) ||
					attributes(n).some(name => shows(call(n, 'getAttribute', name))) || secret && generated(n))
					return named(n);
			}
			const at = secret ? whole.search(secret) : -1;
			if (at >= 0)
				return named(parts.findLast(p => p.start <= at).n.parentElement ?? root.host ?? document.documentElement);
		}
		return '';
	};
	const known = globalThis.__saltimbanquePrint;
	if (before) {
		known?.end();
		const print = globalThis.__saltimbanquePrint = { place: '', end: () => removeEventListener('beforeprint', listener) };
		const listener = () => { print.place ||= find(); };
		addEventListener('beforeprint', listener);
		return { Place: find(), Knows: true };
	}
	known?.end();
	delete globalThis.__saltimbanquePrint;
	return { Place: known?.place || find(), Knows: !!known };
}`
