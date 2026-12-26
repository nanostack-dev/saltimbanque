package saltimbanque

import (
	"context"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// A dialog stops all pages of its process. The error of the one that waits names it.
func TestDialogOfAnotherPageIsNamed(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/popup.html", testserver.Route{Body: `<button>b</button>`})
	p := openPage(t)
	openAt(t, p, srv.Prefix+"/popup.html")
	child := popup(t, p, "() => { window.w = window.open('/popup.html') }")
	release := make(chan struct{})
	child.OnDialog(func(*Dialog) error { <-release; return nil })
	open := func() {
		script[any](t, child, "() => { setTimeout(alert, 0) }")
		eventually(t, "the dialog", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return child.dialog != nil })
	}
	b := p.Locator("button")
	const says = "popup.html has an open dialog (alert) that nobody has answered"
	p.hooks.beforePress = func() {
		p.hooks.beforePress = nil
		open()
	}
	errorHas(t, b.Click(within(t, time.Second)), "click", says)
	for name, act := range map[string]func(context.Context) error{
		"click":    func(ctx context.Context) error { return b.Click(ctx) },
		"expect":   func(ctx context.Context) error { return Expect(b).ToBeVisible(ctx) },
		"evaluate": func(ctx context.Context) error { return p.Evaluate(ctx, "1", nil) },
	} {
		errorHas(t, act(within(t, 200*time.Millisecond)), name, says)
	}
	close(release)
	do(t, b.Click(testContext(t)))
}
