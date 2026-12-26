package chromium

import (
	"context"
	"io"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// PDF is a part of driver.Printer.
func (p *Page) PDF(ctx context.Context, o driver.PDF, to io.Writer) error {
	args := params{
		"paperWidth": o.Paper.Width, "paperHeight": o.Paper.Height,
		"marginTop": o.Top, "marginRight": o.Right, "marginBottom": o.Bottom, "marginLeft": o.Left,
		"scale": o.Scale, "landscape": o.Landscape, "printBackground": o.Background, "preferCSSPageSize": o.PreferCSS,
		"generateTaggedPDF": o.Tagged, "generateDocumentOutline": o.Outline, "pageRanges": o.Ranges,
		"displayHeaderFooter": o.HeaderFooter,
		"headerTemplate":      o.Header, "footerTemplate": o.Footer,
		"transferMode": "ReturnAsStream", // a file with pictures can be larger than a message
	}
	var file struct {
		Stream string `json:"stream"`
	}
	if err := p.call(ctx, "Page.printToPDF", args, &file); err != nil {
		return err
	}
	defer p.top.cdp.Send("IO.close", params{"handle": file.Stream}, nil)
	return copyStream(ctx, p.top.cdp, file.Stream, to)
}
