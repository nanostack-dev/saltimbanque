package saltimbanque

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func TestHandleInsideAnotherValue(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	h, err := p.EvaluateHandle(ctx, "() => window")
	do(t, err)
	errorHas(t, p.Evaluate(ctx, "all => all[0]", nil, []any{h}), "a JSHandle has to be an argument of its own")
}

func TestHandleAfterItsEnd(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	h, err := p.EvaluateHandle(ctx, "() => [1]")
	do(t, err)
	plain, err := p.EvaluateHandle(ctx, "() => 1")
	do(t, err)
	h.Release()
	h.Release()
	failsWith(t, h.JSON(ctx, nil), ErrInvalid, "the JSHandle was released")
	failsWith(t, p.Evaluate(ctx, "h => h", nil, h), ErrInvalid, "the JSHandle was released")

	h, err = p.EvaluateHandle(ctx, "() => [1]")
	do(t, err)
	openAt(t, p, "about:blank")
	failsWith(t, h.Evaluate(ctx, "h => h", nil), ErrNavigation, "the page navigated")
	failsWith(t, p.Evaluate(ctx, "h => h", nil, h), ErrInvalid, "the page has navigated since")
	// One without an object needs no document.
	equal(t, "a number", script[int](t, p, "n => n + 1", plain), 2)
}

func TestHandleOfPlainValue(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	h, err := p.EvaluateHandle(ctx, "() => Infinity")
	do(t, err)
	var f float64
	do(t, h.JSON(ctx, &f))
	equal(t, "the value", f, math.Inf(1))
	all, err := h.Properties(ctx)
	do(t, err)
	equal(t, "properties", len(all), 0)
	var untouched = "as it was"
	h, err = p.EvaluateHandle(ctx, "() => () => 1")
	do(t, err)
	do(t, h.JSON(ctx, &untouched))
	equal(t, "a function", untouched, "as it was")
	var missing *JSHandle
	equal(t, "no handle", script[bool](t, p, "v => v === null", missing), true)
}

func TestWaitForFunctionEndsWithItsContext(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, "<p>here</p>")
	for name, wait := range map[string]func(context.Context, string, any, ...any) error{
		"page": p.WaitForFunction, "element": p.Locator("p").WaitForFunction,
	} {
		ctx, cancel := context.WithCancel(testContext(t))
		ended := make(chan error, 1)
		go func() { ended <- wait(ctx, "() => { window.looks = (window.looks || 0) + 1; }", nil) }()
		do(t, p.WaitForFunction(testContext(t), "() => window.looks > 1", nil))
		cancel()
		select {
		case err := <-ended:
			failsWith(t, err, ErrExpectation, "has not returned a truthy value")
			failsWith(t, err, context.Canceled)
		case <-time.After(10 * time.Second):
			t.Fatal(name, "goes on")
		}
		equal(t, name+" still runs", script[bool](t, p, `() => {
			const before = window.looks;
			return new Promise(done => setTimeout(() => { done(window.looks !== before); window.looks = 0; }, 250));
		}`), false)
	}
	already, cancel := context.WithCancel(testContext(t))
	cancel()
	failsWith(t, p.WaitForFunction(already, "() => { window.looks = 7; }", nil), context.Canceled)
	equal(t, "looks", script[int](t, p, "window.looks"), 0)
}

func TestTagsThatAreRefused(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	failsWith(t, p.AddScriptTag(ctx, Tag{}), ErrInvalid, "one of URL, Path and Content, not 0")
	failsWith(t, p.AddStyleTag(ctx, Tag{URL: "/a.css", Content: "a {}"}), ErrInvalid, "not 2")
	failsWith(t, p.AddStyleTag(ctx, Tag{Content: "a {}", Type: "text/less"}), ErrInvalid, "only a script has a Type")
	quiet := openPage(t, NoJavaScript())
	failsWith(t, quiet.AddScriptTag(ctx, Tag{Content: "1"}), ErrInvalid, "NoJavaScript")
}

// An error of a tag can hold a secret in its address.
func TestSecretInTheAddressOfATag(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	p.context.AddSecrets("hunter2hunter2")
	err := p.AddScriptTag(testContext(t), Tag{URL: "http://127.0.0.1:1/x.js?key=hunter2hunter2"})
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}
