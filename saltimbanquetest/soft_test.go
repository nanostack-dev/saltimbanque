package saltimbanquetest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func TestSoftChecks(t *testing.T) {
	t.Parallel()
	needBrowser(t)
	went := []string{}
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.SetContent("<title>Shop</title><p>12.00</p>")
		quick := p.Timeout(100 * time.Millisecond)
		quick.ExpectSoft(p.Locator("p")).ToHaveText("12.00")
		if t.Failed() {
			went = append(went, "failed too early")
		}
		quick.ExpectSoft(p.Locator("p"), "the total").ToHaveText("13.00")
		quick.ExpectSoft(p.Locator("p")).Not().ToHaveText("12.00")
		quick.ExpectPageSoft("the title").ToHaveTitle("Other")
		if !t.Failed() {
			went = append(went, "not failed")
		}
		went = append(went, "after soft")
		quick.Expect(p.Locator("p")).ToHaveText("14.00")
		went = append(went, "after hard")
	})
	says(t, text, "the total\n", `"13.00"`, "not to have text", "the title\n", `"14.00"`)
	if strings.Join(went, ",") != "after soft" {
		t.Errorf("the test went on: %q", went)
	}
	if n := strings.Count(text, "page: "); n != 4 {
		t.Errorf("%d failures in %s", n, text)
	}
}

func TestStep(t *testing.T) {
	t.Parallel()
	needBrowser(t)
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Step("open the shop", func() { p.SetContent("<p>hi") })
		p.Step("buy", func() { p.Timeout(50 * time.Millisecond).Locator("button").Click() })
		t.Log("too far")
	})
	first, second := strings.Index(text, "step: open the shop"), strings.Index(text, "step: buy")
	if first < 0 || second < first || strings.Index(text, "click") < second || strings.Contains(text, "too far") {
		t.Error(text)
	}
}

func TestEventually(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	fast := saltimbanque.Every(10 * time.Millisecond)

	tries := 0
	run := func(run func(p *Page)) func(testing.TB) {
		return func(t testing.TB) {
			p := New(t)
			p.Goto(url)
			run(p)
		}
	}
	text := passes(t, run(func(p *Page) {
		p.Eventually(func(p *Page) {
			tries++
			p.Evaluate("n => { out.textContent = n }", nil, tries)
			p.Timeout(20 * time.Millisecond).Expect(p.Locator("#out")).ToHaveText("3")
		}, fast)
	}))
	if tries != 3 || strings.Contains(text, "screenshot") {
		t.Errorf("%d tries, %s", tries, text)
	}

	// Every kind of failure ends a try, and the last one is reported once.
	for name, c := range map[string]struct {
		check func(outer, p *Page)
		says  string
	}{
		"action":        {func(_, p *Page) { p.Timeout(20 * time.Millisecond).Locator("#no").Click() }, "#no"},
		"fatal":         {func(_, p *Page) { p.Fatalf("total %d", 7) }, "total 7"},
		"outer locator": {func(outer, p *Page) { p.Timeout(20 * time.Millisecond).Expect(outer.Locator("#out")).ToHaveText("no") }, `"no"`},
		"soft":          {func(_, p *Page) { p.Timeout(20 * time.Millisecond).ExpectSoft(p.Locator("#out")).ToHaveText("no") }, `"no"`},
		"popup":         {func(_, p *Page) { p.Popup(func() { p.Timeout(20 * time.Millisecond).Locator("#no").Click() }) }, "#no"},
		"handler": {func(_, p *Page) {
			l := p.Expose("ask", func(*Call) any { p.Fatalf("a bad answer"); return nil })
			defer l.Stop()
			p.Evaluate("ask().catch(() => 0)", nil)
			p.Title()
		}, "a bad answer"},
		"two tries": {func(_, p *Page) {
			p.Timeout(50*time.Millisecond).Eventually(func(p *Page) { p.Fatalf("inner") }, fast)
		}, "inner"},
	} {
		tries, after := 0, false
		text := failure(t, run(func(p *Page) {
			p.Timeout(1500*time.Millisecond).Eventually(func(inner *Page) { tries++; c.check(p, inner) }, fast)
			after = true
		}))
		says(t, text, c.says, "eventually", "timed out")
		if tries < 2 || after || strings.Count(text, "page: ") != 1 {
			t.Errorf("%s: %d tries, went on %t: %s", name, tries, after, text)
		}
	}

	// The test itself can still end in a try, and a panic of the program stays one.
	tries = 0
	says(t, failure(t, func(t testing.TB) {
		New(t).Eventually(func(*Page) { tries++; t.Fatal("enough") }, fast)
	}), "enough")
	if tries != 1 {
		t.Errorf("Fatal of the test ended %d tries", tries)
	}
	caught := errors.New("mine")
	passes(t, func(t testing.TB) {
		defer func() {
			if got := recover(); got != any(caught) {
				t.Error("the panic became", got)
			}
		}()
		New(t).Eventually(func(*Page) { panic(caught) }, fast)
	})

	// A function that the page calls after the try fails the test, as everywhere else.
	text = failure(t, run(func(p *Page) {
		p.Eventually(func(p *Page) { p.OnConsole(func(saltimbanque.ConsoleMessage) { p.Fatalf("too late") }) })
		p.Evaluate("console.log(1)", nil)
		for range 100 {
			p.Title()
		}
	}))
	says(t, text, "too late")

	says(t, failure(t, run(func(p *Page) { p.Eventually(nil) })), "needs a function")
	says(t, failure(t, run(func(p *Page) { p.Eventually(func(*Page) {}, saltimbanque.Every(0)) })), "Every needs pauses above 0")
}
