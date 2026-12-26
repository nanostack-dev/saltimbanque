package saltimbanque

import (
	"testing"
	"time"
)

func TestDragBy(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	const page = `<body style="margin:0"><div id=a style="position:absolute;left:100px;top:100px;width:50px;height:50px;background:red"></div>
		<input id=r type=range min=0 max=100 value=0 style="position:absolute;left:300px;top:300px;width:216px;margin:0">
		<script>window.log = []; let last;
		a.onpointerdown = e => { last = [e.clientX, e.clientY]; a.setPointerCapture(e.pointerId); log.push('down') };
		a.onpointermove = e => { if (!last) return; a.style.left = a.offsetLeft + e.clientX - last[0] + 'px'; a.style.top = a.offsetTop + e.clientY - last[1] + 'px'; last = [e.clientX, e.clientY] };
		a.onpointerup = () => { last = null; log.push('up') }</script>`
	place := func() string { return script[string](t, p, "[a.offsetLeft, a.offsetTop, ...log].join()") }

	fresh(t, p, page)
	a := p.Locator("#a")
	do(t, a.DragBy(ctx, 200, 40))
	equal(t, "moved", place(), "300,140,down,up")
	do(t, a.DragBy(ctx, -3, 0, From(1, 1)))
	equal(t, "moved a little", place(), "297,140,down,up,down,up")
	do(t, a.DragBy(ctx, 10, 0, Trial()))
	equal(t, "after a trial", place(), "297,140,down,up,down,up")

	do(t, p.Locator("#r").DragBy(ctx, 100, 0, From(8, 8)))
	equal(t, "slider", script[string](t, p, "r.value"), "50")

	failsWith(t, a.DragBy(ctx, 0, 0), ErrInvalid, "goes nowhere")
	for _, option := range [][]ActionOption{nil, {Trial()}, {Force()}} {
		start := time.Now()
		failsWith(t, a.DragBy(ctx, 5000, 0, option...), ErrInvalid, "outside of the viewport of 1280 by 720")
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("a drag out of the page failed after %v", took)
		}
	}
	failsWith(t, p.Locator("#none").DragBy(within(t, time.Second), 10, 0), ErrNotFound)
	equal(t, "after drags that failed", place(), "297,140,down,up,down,up")
}

// The element is covered at first, and the page gets one press only.
func TestDragByWaitsForTheElement(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<body style="margin:0"><div id=a style="width:50px;height:50px;background:red"></div>
		<div id=cover style="position:fixed;inset:0;background:#0008"></div>
		<script>window.log = []; for (const type of ['mousedown', 'mouseup']) addEventListener(type, e => log.push(type + ' ' + (e.target.id || e.target.localName)));
		setTimeout(() => cover.remove(), 600)</script>`)
	do(t, p.Locator("#a").DragBy(testContext(t), 100, 100))
	equal(t, "events", script[string](t, p, "log.join()"), "mousedown a,mouseup body")
}

func TestDragByInIframe(t *testing.T) {
	t.Parallel()
	p := isolatedPage(t)
	s := startServer(t)
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<body style="margin:0"><iframe style="margin:50px;border:5px solid;width:400px;height:300px" src="`+s.Cross+`/input/button.html"></iframe>`)
	button := p.FrameLocator("iframe").Locator("button")
	do(t, button.Evaluate(testContext(t), `b => { b.style.cssText = 'position:absolute;left:10px;top:10px;width:40px;height:40px'; let at;
		b.onmousedown = e => { at = [e.clientX - 10, e.clientY - 10] }; onmousemove = e => { if (at) { b.style.left = e.clientX - at[0] + 'px'; b.style.top = e.clientY - at[1] + 'px' } }; onmouseup = () => at = null }`, nil))
	do(t, button.DragBy(testContext(t), 120, 60))
	var got string
	do(t, button.Evaluate(testContext(t), "b => b.style.left + ' ' + b.style.top", &got))
	equal(t, "place", got, "130px 70px")
}
