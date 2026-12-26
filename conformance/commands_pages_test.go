package conformance

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// pdfOptions are those of page.pdf in Playwright.
type pdfOptions struct {
	Format, Width, Height, PageRanges, HeaderTemplate, FooterTemplate string

	Margin struct{ Top, Right, Bottom, Left string }
	Scale  float64

	Landscape, PrintBackground, PreferCSSPageSize, Tagged, Outline, DisplayHeaderFooter bool
}

// pdfSizes are the number of the pages, and the size of the first in inches with two digits.
type pdfSizes struct {
	Pages         int
	Width, Height float64
}

var (
	pdfPage = regexp.MustCompile(`/Type /Page\b`)
	pdfBox  = regexp.MustCompile(`/MediaBox \[0 0 ([0-9.]+) ([0-9.]+)\]`)
)

func init() {
	register(area{launches: map[string]func(string) saltimbanque.LaunchOption{
		"slowmo": func(v string) saltimbanque.LaunchOption { return saltimbanque.SlowMo(parseDuration(v)) },
	}, commands: map[string]func(*runner, *args){
		"front":     func(r *runner, _ *args) { check(r.page.BringToFront(r.ctx)) },
		"ask-close": func(r *runner, _ *args) { check(r.page.Close(saltimbanque.RunBeforeUnload())) },
		// pdf FILE [JSON] prints the page with the options of page.pdf
		"pdf": func(r *runner, a *args) {
			path, o := r.harFile(a.next()), pdfOptions{}
			if !a.empty() {
				check(json.Unmarshal([]byte(a.rest()), &o))
			}
			file, err := r.page.PDF(r.ctx, saltimbanque.PDFOptions{
				Format: o.Format, Width: o.Width, Height: o.Height, PageRanges: o.PageRanges, Scale: o.Scale,
				MarginTop: o.Margin.Top, MarginRight: o.Margin.Right, MarginBottom: o.Margin.Bottom, MarginLeft: o.Margin.Left,
				Landscape: o.Landscape, PrintBackground: o.PrintBackground, PreferCSSPageSize: o.PreferCSSPageSize, Tagged: o.Tagged, Outline: o.Outline,
				DisplayHeaderFooter: o.DisplayHeaderFooter, HeaderTemplate: o.HeaderTemplate, FooterTemplate: o.FooterTemplate,
			})
			check(err)
			check(os.WriteFile(path, file, 0o600))
		},
		// printed FILE JSON compares its pdfSizes
		"printed": func(r *runner, a *args) {
			file, err := os.ReadFile(r.harFile(a.next()))
			check(err)
			got := pdfSizes{Pages: len(pdfPage.FindAll(file, -1))}
			if box := pdfBox.FindSubmatch(file); box != nil {
				got.Width, got.Height = inches(box[1]), inches(box[2])
			}
			var want pdfSizes
			check(json.Unmarshal([]byte(a.rest()), &want))
			if got != want {
				failf("the file has %+v, want %+v", got, want)
			}
		},
		// larger FILE FILE wants the first to have more bytes
		"larger": func(r *runner, a *args) {
			first, err := os.Stat(r.harFile(a.next()))
			check(err)
			second, err := os.Stat(r.harFile(a.next()))
			check(err)
			if first.Size() <= second.Size() {
				failf("%d bytes, and the other file has %d", first.Size(), second.Size())
			}
		},
	}, prefixes: map[string]func(*runner, *args){
		// slow DURATION COMMAND wants the command to take at least that long
		"slow": func(r *runner, a *args) {
			least, begin := parseDuration(a.next()), time.Now()
			r.do(a)
			if took := time.Since(begin); took < least {
				failf("it took %v", took)
			}
		},
	}})
}

func inches(points []byte) float64 {
	n, err := strconv.ParseFloat(string(points), 64)
	check(err)
	n, err = strconv.ParseFloat(strconv.FormatFloat(n/72, 'f', 2, 64), 64)
	check(err)
	return n
}
