package saltimbanque

import (
	"bytes"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

var (
	pdfPage = regexp.MustCompile(`/Type /Page\b`)
	pdfBox  = regexp.MustCompile(`/MediaBox \[0 0 ([0-9.]+) ([0-9.]+)\]`)
)

// pdfOf prints, and returns the number of pages and the size of the first in inches.
func pdfOf(t *testing.T, p *Page, o PDFOptions) (pages int, width, height float64) {
	t.Helper()
	file, err := p.PDF(testContext(t), o)
	do(t, err)
	box := pdfBox.FindSubmatch(file)
	if !bytes.HasPrefix(file, []byte("%PDF-")) || box == nil {
		t.Fatalf("no PDF: %.100q", file)
	}
	width, _ = strconv.ParseFloat(string(box[1]), 64)
	height, _ = strconv.ParseFloat(string(box[2]), 64)
	return len(pdfPage.FindAll(file, -1)), width / 72, height / 72
}

func TestPDF(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<style>@page { size: 5in 6in } p { break-after: page }</style><p>One<p>Two<p>Three<h1>Four</h1>`)
	for name, c := range map[string]struct {
		o             PDFOptions
		pages         int
		width, height float64
	}{
		"default":        {PDFOptions{}, 4, 8.5, 11},
		"a format":       {PDFOptions{Format: "a4", Width: "1in"}, 4, 8.27, 11.69},
		"pixels":         {PDFOptions{Width: "480", Height: "960px"}, 4, 5, 10},
		"millimetres":    {PDFOptions{Width: "127mm", Height: "25.4 cm"}, 4, 5, 10},
		"of the page":    {PDFOptions{PreferCSSPageSize: true}, 4, 5, 6},
		"some pages":     {PDFOptions{PageRanges: "1, 3-4"}, 3, 8.5, 11},
		"all the others": {PDFOptions{Scale: 0.5, MarginTop: "1in", MarginLeft: "10mm", PrintBackground: true, Tagged: true, Outline: true, DisplayHeaderFooter: true, FooterTemplate: `<b class=pageNumber>`}, 4, 8.5, 11},
	} {
		pages, width, height := pdfOf(t, p, c.o)
		if pages != c.pages || math.Abs(width-c.width) > 0.02 || math.Abs(height-c.height) > 0.02 {
			t.Errorf("%s: %d pages of %.2f by %.2f, want %d of %v by %v", name, pages, width, height, c.pages, c.width, c.height)
		}
	}
	content(t, p, `<p>a`)
	if pages, width, height := pdfOf(t, p, PDFOptions{Format: "Legal", Landscape: true}); pages != 1 || width != 14 || height != 8.5 {
		t.Errorf("wide: %d pages of %v by %v", pages, width, height)
	}
	for want, o := range map[string]PDFOptions{
		`Format "A9"`: {Format: "A9"}, `Width "wide"`: {Width: "wide"}, `Height "-1in"`: {Height: "-1in"}, `MarginTop "1pt"`: {MarginTop: "1pt"},
		"Scale of 3": {Scale: 3}, "has no space": {Width: "0"}, "does not print": {PageRanges: "one"}, `MarginLeft "NaN"`: {MarginLeft: "NaN"},
	} {
		_, err := p.PDF(testContext(t), o)
		failsWith(t, err, ErrInvalid)
		errorHas(t, err, "pdf", want)
	}
}

func TestPDFWithSecretInATemplate(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	p.Context().AddSecrets("hunter2")
	for _, o := range []PDFOptions{{DisplayHeaderFooter: true, HeaderTemplate: "<b>hunter2</b>"}, {DisplayHeaderFooter: true, FooterTemplate: "<b>hunter2</b>"}} {
		_, err := p.PDF(testContext(t), o)
		failsWith(t, err, ErrInvalid)
		errorHas(t, err, "holds a secret")
	}
}

func TestPDFWithSecret(t *testing.T) {
	t.Parallel()
	const secret = "hunter2"
	s := startServer(t)
	s.Handle("/frame", testserver.Route{Body: `<p class=inner>` + secret})
	s.Handle("/"+secret, testserver.Route{Body: `<p>fine`})
	b := launchBrowser(t)
	for name, c := range map[string]struct {
		html string
		want []string // nil for a page that prints
	}{
		"text":              {`<table><td class="token new" id=t>it is hunter2`, []string{`the page has a secret in <td id="t" class="token new">`}},
		"split text":        {`<p>hun<b>ter</b>2`, []string{"<p>"}},
		"hidden text":       {`<p style="display:none">hunter2`, []string{"<p>"}},
		"other capitals":    {`<p>HUNTER2`, []string{"<p>"}},
		"open root":         {`<div><template shadowrootmode=open><i>hunter2</i></template></div>`, []string{"<i>"}},
		"closed root":       {`<div><template shadowrootmode=closed><i>hunter2</i></template></div>`, []string{"<i>"}},
		"generated text":    {`<style>em::before { content: "hunter2" }</style><em>a</em>`, []string{"<em>"}},
		"text of attribute": {`<style>em::after { content: attr(data-x) }</style><em data-x=hunter2>a</em>`, []string{"<em>"}},
		"value":             {`<input value=hunter2>`, []string{"<input>"}},
		"placeholder":       {`<textarea placeholder=hunter2></textarea>`, []string{"<textarea>"}},
		"password hint":     {`<input type=password placeholder=hunter2>`, []string{"<input>"}},
		"entry":             {`<select><option>a<option>hunter2</select>`, []string{"<option>"}},
		"alt":               {`<img alt=hunter2>`, []string{"<img>"}},
		"tooltip":           {`<p title=hunter2>a`, []string{"<p>"}},
		"aria":              {`<p aria-label=hunter2>a`, []string{"<p>"}},
		"link":              {`<a href="/?token=hunter2">a</a>`, []string{"<a>"}},
		"title":             {`<title>hunter2</title>`, []string{"the page has a secret in its title"}},
		"iframe":            {`<iframe src="` + s.Prefix + `/frame"></iframe>`, []string{"the iframe " + s.Prefix + "/frame has a secret", `<p class="inner">`}},
		"other process":     {`<iframe src="` + s.Cross + `/frame"></iframe>`, []string{`<p class="inner">`}},
		"address of iframe": {`<iframe src="` + s.Cross + `/hunter2"></iframe>`, []string{"its address"}},
		"before it prints":  {`<p>a<script>addEventListener('beforeprint', () => { document.querySelector('p').textContent = 'hunter2' }); addEventListener('afterprint', () => { document.querySelector('p').textContent = 'a' })</script>`, []string{"<p>"}},
		"nothing":           {`<p>fine<script>'hunter2'</script><style>/* hunter2 */</style><b data-x=hunter2>a</b>`, nil},
		"password":          {`<input type=password value=hunter2>`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := pageOf(t, b)
			openAt(t, p, s.Prefix+"/empty.html")
			content(t, p, "<!doctype html>"+c.html)
			p.Context().AddSecrets(secret)
			file, err := p.PDF(testContext(t), PDFOptions{})
			if c.want == nil {
				do(t, err)
				if !bytes.HasPrefix(file, []byte("%PDF-")) {
					t.Errorf("no PDF: %.100q", file)
				}
				if left := script[bool](t, p, `() => !!globalThis.__saltimbanquePrint`); left {
					t.Error("the page can see the search")
				}
				return
			}
			failsWith(t, err, ErrInvalid)
			for _, want := range c.want {
				errorHas(t, err, strings.ReplaceAll(want, secret, "***"))
			}
			if file != nil || strings.Contains(fmt.Sprint(err), secret) {
				t.Errorf("%d bytes, %v", len(file), err)
			}
			do(t, p.Close())
		})
	}
}
