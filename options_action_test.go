package saltimbanque

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// Every action takes the options that it can use and refuses the others. The table is
// written again here, by the names of the methods.
func TestOptionsOfActions(t *testing.T) {
	p := openPage(t)
	missing := p.Locator("#missing")
	options := map[string]ActionOption{
		"Button": Button("right"), "ClickCount": ClickCount(2), "Modifiers": Modifiers("Shift"), "At": At(1, 1), "From": From(1, 1),
		"Force": Force(), "Trial": Trial(), "NoWait": NoWait(), "Secret": Secret(),
	}
	var known []string
	files, err := filepath.Glob("*.go")
	do(t, err)
	for _, f := range files {
		text, err := os.ReadFile(f)
		do(t, err)
		for _, m := range regexp.MustCompile(`(?m)^func (\w+)\(.*\) ActionOption\b`).FindAllStringSubmatch(string(text), -1) {
			known = append(known, m[1])
		}
	}
	if len(known) != len(options) {
		t.Errorf("the package has the options %v, this test only %d of them", known, len(options))
	}
	for name, action := range map[string]struct {
		run   func(context.Context, ...ActionOption) error
		takes string
	}{
		"Click":    {missing.Click, "Button ClickCount Modifiers At Force Trial NoWait"},
		"DblClick": {missing.DblClick, "Button Modifiers At Force Trial NoWait"},
		"Hover":    {missing.Hover, "Modifiers At Force Trial"},
		"Check":    {missing.Check, "At Force Trial NoWait"},
		"Uncheck":  {missing.Uncheck, "At Force Trial NoWait"},
		"Clear":    {missing.Clear, "Force Trial NoWait"},
		"DragTo": {func(ctx context.Context, o ...ActionOption) error { return missing.DragTo(ctx, missing, o...) },
			"From At Force Trial NoWait"},
		"Fill": {func(ctx context.Context, o ...ActionOption) error { return missing.Fill(ctx, "x", o...) },
			"Force Trial NoWait Secret"},
		"PressSequentially": {func(ctx context.Context, o ...ActionOption) error { return missing.PressSequentially(ctx, "x", o...) },
			"Trial NoWait Secret"},
		"Press": {func(ctx context.Context, o ...ActionOption) error { return missing.Press(ctx, "x", o...) },
			"Trial NoWait"},
		"SelectOption": {func(ctx context.Context, o ...ActionOption) error {
			args := []SelectArg{Label("x")}
			for _, option := range o {
				args = append(args, option)
			}
			_, err := missing.SelectOption(ctx, args...)
			return err
		}, "Force Trial NoWait"},
	} {
		takes := strings.Fields(action.takes)
		for given, option := range options {
			ctx, cancel := context.WithTimeout(testContext(t), time.Millisecond)
			err := action.run(ctx, option)
			cancel()
			switch {
			case slices.Contains(takes, given) && !errors.Is(err, ErrNotFound) && !errors.Is(err, context.DeadlineExceeded):
				t.Errorf("%s with %s: %v", name, given, err)
			case !slices.Contains(takes, given):
				failsWith(t, err, ErrInvalid, given+" does not work with")
			}
		}
	}
	failsWith(t, missing.Press(testContext(t), "x", Force()), ErrInvalid, "Force does not work with press, which takes Trial, NoWait")
}

func TestSelectWithOptions(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<select id=s disabled><option>one</option><option>two</option></select>`)
	s := p.Locator("#s")
	_, err := s.SelectOption(within(t, 200*time.Millisecond), Label("two"))
	failsWith(t, err, ErrNotReady, "disabled")
	got, err := s.SelectOption(testContext(t), Force(), Label("two"))
	do(t, err)
	equal(t, "selected by force", strings.Join(got, " ")+" "+script[string](t, p, "s.value"), "two two")

	got, err = s.SelectOption(testContext(t), Label("one"), Trial(), Force())
	do(t, err)
	equal(t, "after a trial", strings.Join(got, " ")+" "+script[string](t, p, "s.value"), "one two")
	_, err = s.SelectOption(within(t, 200*time.Millisecond), Label("three"), Trial(), Force())
	failsWith(t, err, ErrNotReady, `no option with label "three"`)

	do(t, s.Evaluate(testContext(t), "s => { s.disabled = false; s.onchange = () => location.hash = s.value }", nil))
	_, err = s.SelectOption(testContext(t), Label("one"), NoWait())
	do(t, err)
	do(t, p.WaitForURL(testContext(t), "**#one"))
}

func TestTrialByForce(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<input id=i disabled value=old>`)
	failsWith(t, p.Locator("#i").Fill(within(t, 200*time.Millisecond), "new", Trial()), ErrNotReady, "disabled")
	do(t, p.Locator("#i").Fill(testContext(t), "new", Trial(), Force()))
	equal(t, "value", script[string](t, p, "i.value"), "old")
}

// The browser holds back the answers of a page while a navigation waits for its server.
// NoWait does not wait for them either.
func TestNoWaitWithAServerThatDoesNotAnswer(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/slow.html", testserver.Route{Stall: true})
	b := launchBrowser(t)
	for _, c := range []struct {
		name, tag, on string
		act           func(context.Context, *Locator) error
	}{
		{"click", "button", "click", func(ctx context.Context, l *Locator) error { return l.Click(ctx, NoWait()) }},
		{"press of the mouse", "button", "mousedown", func(ctx context.Context, l *Locator) error { return l.Click(ctx, NoWait()) }},
		{"double click", "button", "click", func(ctx context.Context, l *Locator) error { return l.DblClick(ctx, NoWait()) }},
		{"check", "input type=checkbox", "click", func(ctx context.Context, l *Locator) error { return l.Check(ctx, NoWait()) }},
		{"fill", "input", "input", func(ctx context.Context, l *Locator) error { return l.Fill(ctx, "x", NoWait()) }},
		{"press", "input", "keydown", func(ctx context.Context, l *Locator) error { return l.Press(ctx, "x", NoWait()) }},
		{"type", "input", "keydown", func(ctx context.Context, l *Locator) error { return l.PressSequentially(ctx, "x", NoWait()) }},
		{"drag", "p", "mouseup", func(ctx context.Context, l *Locator) error { return l.DragTo(ctx, l.page.Locator("div"), NoWait()) }},
	} {
		p := pageOf(t, b)
		srv.Handle("/a.html", testserver.Route{Body: `<!doctype html><` + c.tag + ` id=a>a</` + c.tag + `><div>b</div><script>document.addEventListener('` + c.on + `', () => { location.href = '/slow.html' })</script>`})
		openAt(t, p, srv.Prefix+"/a.html")
		before := srv.Requests("/slow.html")
		if err := c.act(within(t, 5*time.Second), p.Locator("#a")); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		eventually(t, c.name, func() bool { return srv.Requests("/slow.html") > before })
	}
}
