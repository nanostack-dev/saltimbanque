package saltimbanque

import (
	"context"
	"testing"
)

const asksToStay = `<body>a<script>addEventListener('beforeunload', e => { e.preventDefault(); e.returnValue = 'stay' })</script>`

func TestCloseThatAsks(t *testing.T) {
	t.Parallel()
	b := launchBrowser(t)
	for name, stays := range map[string]bool{"stays": true, "goes": false} {
		t.Run(name, func(t *testing.T) {
			p := pageOf(t, b, RecordVideo())
			content(t, p, asksToStay)
			do(t, p.Locator("body").Click(testContext(t)))
			asked := make(chan string, 1)
			p.OnDialog(func(d *Dialog) error {
				asked <- d.Type()
				if stays {
					return d.Dismiss()
				}
				return d.Accept("")
			})
			if !stays {
				_, err := Next(testContext(t), p.OnClose, func(context.Context) error { return p.Close(RunBeforeUnload()) }, nil)
				do(t, err)
				equal(t, "dialog", <-asked, "beforeunload")
				eventually(t, "its context goes with it", p.Context().Closed)
				saved(t, p.Video())
				return
			}
			do(t, p.Close(RunBeforeUnload()))
			equal(t, "dialog", <-asked, "beforeunload")
			equal(t, "text", script[string](t, p, "() => document.body.firstChild.data"), "a")
			equal(t, "closed", p.Closed(), false)
			do(t, p.Close())
			equal(t, "context closed", p.Context().Closed(), true)
			do(t, p.Close(RunBeforeUnload())) // once more
		})
	}
}

func TestBringToFront(t *testing.T) {
	t.Parallel()
	c, err := launchBrowser(t).NewContext(testContext(t))
	do(t, err)
	first, err := c.NewPage(testContext(t))
	do(t, err)
	second, err := c.NewPage(testContext(t), Background())
	do(t, err)
	do(t, first.BringToFront(testContext(t)))
	for _, p := range []*Page{first, second} {
		equal(t, "visibility", script[string](t, p, "() => document.visibilityState"), "visible")
		equal(t, "focus", script[bool](t, p, "() => document.hasFocus()"), true)
	}
	do(t, second.Close())
	failsWith(t, second.BringToFront(testContext(t)), ErrClosed)
}
