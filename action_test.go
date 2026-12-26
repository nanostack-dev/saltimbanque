package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// watched records the actions of a context.
func watched(t *testing.T, c *BrowserContext) (all func() []*action, stop func()) {
	t.Helper()
	var mu sync.Mutex
	var list []*action
	open := map[*action]bool{}
	stop = c.observe(&observer{
		before: func(_ context.Context, a *action) {
			mu.Lock()
			defer mu.Unlock()
			open[a] = true
			list = append(list, a)
		},
		after: func(_ context.Context, a *action) {
			mu.Lock()
			defer mu.Unlock()
			if !open[a] {
				t.Errorf("%s ends without a start", a.op)
			}
			delete(open, a)
		},
	})
	return func() []*action {
		mu.Lock()
		defer mu.Unlock()
		if len(open) > 0 {
			t.Errorf("%d actions have not ended", len(open))
		}
		got := list
		list = nil
		return got
	}, stop
}

func TestWatchedActions(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	all, stop := watched(t, p.Context())
	ctx := testContext(t)
	openAt(t, p, s.Prefix+"/frames/one-frame.html")
	inner := p.Frames()[1]
	content(t, p, "<button>Go</button><input>")
	button := p.GetByRole("button")
	if err := errors.Join(
		button.Click(ctx), p.Locator("input").Fill(ctx, "typed"), button.DragTo(ctx, p.Locator("input")),
		Expect(button).ToBeVisible(ctx), p.Keyboard().Press(ctx, "A"), ExpectPage(p).ToHaveURL(ctx, "**"),
		second(button.IsVisible(ctx)), second(p.Context().StorageState(ctx)), inner.Page().WaitForLoadState(ctx, Load),
		second(p.Popup(ctx, func(ctx context.Context) error { return p.Evaluate(ctx, "void open()", nil) })),
	); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	failed := p.GetByText("missing").Click(short)
	var got []string
	for _, a := range all() {
		text := a.op
		if a.target != "" {
			text += " " + strings.ReplaceAll(a.target, s.Prefix, "")
		}
		if a.parent != nil {
			text = a.parent.op + " > " + text
		}
		if a.err != nil {
			text += " fails"
		}
		got = append(got, text)
		if a.start.IsZero() || a.end.Before(a.start) || a.context != p.Context() || a.number != int64(len(got)) {
			t.Errorf("%s: number %d from %v to %v", a.op, a.number, a.start, a.end)
		}
		if a.op != "storage state" && a.page != p {
			t.Errorf("%s has another page", a.op)
		}
	}
	want := []string{
		"goto /frames/one-frame.html", "set content", `click getByRole("button")`, `fill locator("input")`, `drag getByRole("button")`,
		`expect to be visible getByRole("button")`, "press A", "expect to have URL **", `read visibility getByRole("button")`,
		"storage state", "wait for load state load", "popup", "popup > evaluate", `click getByText("missing") fails`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if failed == nil {
		t.Error("the click did not fail")
	}
	stop()
	if err := button.Click(ctx); err != nil || len(all()) != 0 || p.Context().observers.Load() != nil {
		t.Errorf("after the end somebody watches: %v", err)
	}
}

// Where the mouse goes, in the main viewport also for an iframe.
func TestWatchedAim(t *testing.T) {
	p := openPage(t)
	content(t, p, `<body style="margin: 0"><iframe style="border: 0; position: absolute; left: 100px; top: 50px"
		srcdoc="<button style='position: absolute; left: 10px; top: 20px; width: 40px; height: 30px; padding: 0'>x</button>"></iframe>`)
	var got []string
	defer p.Context().observe(&observer{aimed: func(ctx context.Context, a *action, _ *aimed, at point) {
		got = append(got, fmt.Sprintf("%s %v,%v", a.op, at.X, at.Y))
		if err := p.Evaluate(ctx, "1", nil); err != nil { // it can use the page
			t.Error(err)
		}
	}})()
	button := p.Frames()[1].Locator("button")
	if err := errors.Join(button.Click(testContext(t)), button.Hover(testContext(t)), button.Click(testContext(t), Trial())); err != nil {
		t.Fatal(err)
	}
	equal(t, "aims", strings.Join(got, " "), "click 130,85 hover 130,85")
}

// notActions take a context, but do not act on a page.
var notActions = map[string]string{
	"Browser":         "there is no context yet that somebody could watch",
	"ChromiumBrowser": "it acts on the browser, not in a context",
	"Request":         "it only waits for what is on its way",
	"Response":        "it only waits for what is on its way",
	"Download":        "it only waits for the file",
	"Tracing":         "a recording does not have itself in it",
	"Video":           "it only waits for the file",
	"Route":           "it answers a request of the page, beside the actions",
}

// TestEveryActionIsSeen follows the calls inside the package: each public method that takes
// a context has to get to perform.
func TestEveryActionIsSeen(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	// Without the other packages, which would take seconds, their types are unknown. What
	// this package calls in itself is known all the same.
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	config := types.Config{Error: func(error) {}, Importer: noPackages{}}
	_, _ = config.Check("saltimbanque", fset, files, info)

	uses := map[*types.Func]map[*types.Func]bool{}
	byName := map[string][]*types.Func{} // for the methods of an interface
	var public []*types.Func
	for _, file := range files {
		for _, d := range file.Decls {
			f, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			fn, ok := info.Defs[f.Name].(*types.Func)
			if !ok {
				continue // the same function for another system
			}
			byName[fn.Name()] = append(byName[fn.Name()], fn)
			uses[fn] = map[*types.Func]bool{}
			ast.Inspect(f.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if used, ok := info.Uses[id].(*types.Func); ok {
						uses[fn][used.Origin()] = true
					}
				}
				return true
			})
			if owner := ownerOf(fn); f.Name.IsExported() && ast.IsExported(owner) && notActions[owner] == "" &&
				len(f.Type.Params.List) > 0 && types.ExprString(f.Type.Params.List[0].Type) == "context.Context" {
				public = append(public, fn)
			}
		}
	}
	if len(public) < 80 {
		t.Fatalf("found only %d methods", len(public))
	}
	for _, method := range public {
		seen, next, watched := map[*types.Func]bool{}, []*types.Func{method}, false
		for len(next) > 0 && !watched {
			at := next[0]
			next = next[1:]
			if seen[at] {
				continue
			}
			seen[at] = true
			watched = at.Name() == "perform"
			if uses[at] == nil {
				next = append(next, byName[at.Name()]...)
			}
			next = append(next, slices.Collect(maps.Keys(uses[at]))...)
		}
		if !watched {
			t.Errorf("nobody who watches the actions sees %s.%s: let it go through perform", ownerOf(method), method.Name())
		}
	}
}

type noPackages struct{}

func (noPackages) Import(path string) (*types.Package, error) { return nil, errors.New("no " + path) }

// ownerOf returns the name of the type that a method belongs to.
func ownerOf(fn *types.Func) string {
	recv := fn.Signature().Recv()
	if recv == nil {
		return ""
	}
	typ := recv.Type()
	if p, ok := typ.(*types.Pointer); ok {
		typ = p.Elem()
	}
	if n, ok := typ.(*types.Named); ok {
		return n.Obj().Name()
	}
	return ""
}

// Who cancels an action before a poll in the page is over hears what it was waiting for, not that
// the page did not answer.
func TestCancelSaysWhatTheActionWaitsFor(t *testing.T) {
	p := openPage(t)
	content(t, p, `<button style="display:none">Pay</button>`)
	quickest := time.Hour
	for range 5 {
		ctx, cancel := context.WithCancel(testContext(t))
		began := time.Now()
		stop := p.Context().observe(&observer{log: func(_ *action, text string) {
			if strings.HasPrefix(text, "  ") { // a reason
				quickest = min(quickest, time.Since(began))
				cancel()
			}
		}})
		err := p.Locator("button").Click(ctx)
		stop()
		cancel()
		failsWith(t, err, context.Canceled)
		errorHas(t, err, "hidden", "then the caller cancelled")
	}
	if quickest > pollSlice/2 {
		t.Errorf("the first reason came after %v", quickest)
	}
}

// The page has said what the click waits for, and computes from the first poll on.
func TestCancelWhenThePageComputesInTheFirstPoll(t *testing.T) {
	p := openPage(t)
	var err error
	for range 10 { // a slow machine has not looked before the page computes
		content(t, p, `<button style="display:none">Pay</button>`)
		script[any](t, p, `() => { setTimeout(() => { for (const end = Date.now() + 1500; Date.now() < end;); }, 50) }`)
		ctx, cancel := context.WithCancel(testContext(t))
		time.AfterFunc(300*time.Millisecond, cancel)
		err = p.Locator("button").Click(ctx)
		cancel()
		failsWith(t, err, context.Canceled)
		if strings.Contains(err.Error(), "hidden") {
			return
		}
	}
	t.Error(err)
}

// The page has said what the click waits for, and computes when the click ends.
func TestEndOfAnActionOnABusyPage(t *testing.T) {
	p := openPage(t)
	var err error
	for _, begin := range []int{300, 3000} { // a slow machine has not looked before the first one
		content(t, p, `<button style="display:none">Pay</button>`)
		script[any](t, p, `ms => { setTimeout(() => { for (const end = Date.now() + 2500; Date.now() < end;); }, ms) }`, begin)
		ctx, cancel := context.WithTimeout(testContext(t), time.Duration(begin+1000)*time.Millisecond)
		err = p.Locator("button").Click(ctx)
		cancel()
		if err != nil && strings.Contains(err.Error(), "hidden") {
			break
		}
	}
	failsWith(t, err, context.DeadlineExceeded)
	errorHas(t, err, "hidden", "timed out")
}
