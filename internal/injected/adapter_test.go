package injected

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const enterFrame = " >> internal:control=enter-frame >> "

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	check(t, err)
	return string(raw)
}

func (r *realm) read(selector, what, name string) string {
	r.t.Helper()
	q := query(selector, 0)
	got := call[ReadResult](r, Read, ReadArgs{Query: q, What: what, Name: name})
	if got.Status != OK {
		r.t.Fatalf("read %s of %s: %+v", what, selector, got)
	}
	return string(got.Value)
}

// aim waits until the element can be clicked, and arms the guard.
func (r *realm) aim(selector string, budget time.Duration) TargetResult {
	r.t.Helper()
	return call[TargetResult](r, Target, TargetArgs{
		Query:  query(selector, budget),
		States: []string{StateVisible, StateEnabled, StateStable, StateNotInert},
		Aim:    &Aim{Scroll: ScrollAuto, Guard: GuardMouse},
	})
}

func (r *realm) mustAim(selector string) TargetResult {
	r.t.Helper()
	got := r.aim(selector, 2*time.Second)
	if got.Status != OK {
		r.t.Fatalf("aim at %s: %+v", selector, got)
	}
	return got
}

func (r *realm) click(selector string) StopResult {
	r.t.Helper()
	got := r.mustAim(selector)
	r.press(got.Point)
	return call[StopResult](r, StopGuard, StopArgs{Guard: got.Guard})
}

func wantStatus(t *testing.T, got Result, status Status, reason string) {
	t.Helper()
	if got.Status != status || !strings.Contains(got.Reason, reason) {
		t.Fatalf("got %+v, want %s with %q", got, status, reason)
	}
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %s, want %s", what, got, want)
	}
}

func TestLocatorsFindTheSameElementsAsPlaywright(t *testing.T) {
	var goldens []struct {
		Expression, Selector string
		IDs                  []string
	}
	check(t, json.Unmarshal([]byte(readFile(t, "testdata/locators.json")), &goldens))
	if len(goldens) < 90 {
		t.Fatalf("only %d locators", len(goldens))
	}
	p := openTab(t)
	serve(t, "/frame", readFile(t, "testdata/frame.html"))
	p.load(serve(t, "/fixture", readFile(t, "testdata/fixture.html")))
	for _, g := range goldens {
		r := p.realm
		hops := strings.Split(g.Selector, enterFrame)
		for _, hop := range hops[:len(hops)-1] {
			r = r.child(hop)
		}
		selector := hops[len(hops)-1]
		var count int
		check(t, json.Unmarshal([]byte(r.read(selector, ReadCount, "")), &count))
		got := []string{}
		for i := range count {
			nth := fmt.Sprintf("%s >> nth=%d", selector, i)
			var id *string
			check(t, json.Unmarshal([]byte(r.read(nth, ReadAttribute, "id")), &id))
			if id == nil {
				tag := strings.FieldsFunc(r.read(nth, ReadPreview, ""), func(c rune) bool { return strings.ContainsRune(`"<> `, c) })
				id = &tag[0]
			}
			got = append(got, *id)
		}
		if !slices.Equal(got, g.IDs) {
			t.Errorf("%s: got %v, Playwright %v", g.Expression, got, g.IDs)
		}
	}
}

// Playwright 1.66.1 builds broken selectors from the first two expressions. These
// are the strings that Regex.selectorBody writes for them.
func TestRegexEscapes(t *testing.T) {
	p := open(t, `<p>a""b <i>i</i></p><b>x\"y</b><u>"q" >> 'r'</u>`)
	for selector, count := range map[string]string{
		`internal:text=/a\"\"b/ >> i`:                            "1",
		`internal:text=/x\\\"y/ >> nth=0`:                        "1",
		`internal:text=/\x22q\x22 \x3e\x3e \x27r\x27/u >> nth=0`: "1",
	} {
		want(t, selector, p.read(selector, ReadCount, ""), count)
	}
}

func TestAbsentArgumentIsAnError(t *testing.T) {
	p := open(t, `<button>x</button>`)
	got := call[Result](p.realm, Resolve, dict{"selector": "button", "id": 0, "strict": true, "budgetMs": 0, "ambiguityMs": 0, "yield": false, "iframe": false})
	wantStatus(t, got, Failed, "resolve needs frameVisible")
}

func TestHiddenIframeHidesItsContent(t *testing.T) {
	p := open(t, `<button>x</button>`)
	args := TargetArgs{Query: query("button", 0), States: []string{StateVisible}}
	wantStatus(t, call[TargetResult](p.realm, Target, args).Result, OK, "")
	args.FrameVisible = false
	wantStatus(t, call[TargetResult](p.realm, Target, args).Result, NotReady, "inside a hidden iframe")
	want(t, "visible", string(call[ReadResult](p.realm, Read, ReadArgs{Query: args.Query, What: ReadVisible}).Value), "false")
}

func TestAmbiguityMustLast(t *testing.T) {
	p := open(t, `<button id=a>Save</button><button id=b>Save draft</button>`)
	var got ResolveResult
	d := time.Hour
	for tries := 0; tries < 5 && d > 900*time.Millisecond; tries++ { // a slow machine makes one late, not all
		start := time.Now()
		got = call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query(`internal:role=button[name="Save"i]`, 0)})
		wantStatus(t, got.Result, Ambiguous, "2 elements match")
		d = time.Since(start)
	}
	if d < 300*time.Millisecond || d > 900*time.Millisecond {
		t.Errorf("answered after %v", d)
	}
	if got.Matches[0].Selector != `internal:role=button[name="Save"s]` || got.Matches[1].Preview != `<button id="b">Save draft</button>` {
		t.Errorf("candidates: %+v", got.Matches)
	}
	p.eval(`setTimeout(() => a.remove(), 150)`)
	got = call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query(`internal:role=button[name="Save"i]`, 0)})
	wantStatus(t, got.Result, OK, "")
}

// The page draws for longer than several matches have to last, and its timer, which takes the old
// button away, comes only then.
func TestAmbiguityOnAMachineThatDrawsSlowly(t *testing.T) {
	for range 5 {
		p := open(t, `<button id=a>Save</button><button id=b>Save</button>`)
		p.eval(`setTimeout(() => a.remove(), 150);
			setTimeout(() => requestAnimationFrame(() => { for (const end = performance.now() + 500; performance.now() < end;); }), 50); 0`)
		got := call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query("button", 5*time.Second)})
		wantStatus(t, got.Result, OK, "")
	}
}

// slowFrameJS measures the frames of the page.
const slowFrameJS = `new Promise(done => {
	const times = [];
	const step = t => { times.push(t); times.length < 40 ? requestAnimationFrame(step) : done(Math.max(...times.slice(1).map((t, i) => t - times[i]))); };
	requestAnimationFrame(step);
})`

func TestPollingNoticesAChangeWithinFrames(t *testing.T) {
	p := open(t, `<body></body>`)
	p.use()
	var lags []float64
	for i := range 20 {
		p.eval(fmt.Sprintf(`document.body.innerHTML = ''; setTimeout(() => { document.body.innerHTML = '<p>x</p>'; window.at = performance.timeOrigin + performance.now() }, %d); 0`, 100+17*i))
		got := call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query("p", 3*time.Second)})
		seen := p.eval(`performance.timeOrigin + performance.now() - window.at`)
		wantStatus(t, got.Result, OK, "")
		var lag float64
		check(t, json.Unmarshal([]byte(seen), &lag))
		lags = append(lags, lag)
	}
	sort.Float64s(lags)
	t.Logf("lag p50 %.1f ms, max %.1f ms", lags[10], lags[19])
	// The poll looks once in each frame, and a machine can draw frames slowly.
	var frame float64
	check(t, json.Unmarshal([]byte(p.eval(slowFrameJS)), &frame))
	if lags[18] > 60+frame {
		t.Errorf("p95 lag is %.1f ms, a slow frame takes %.1f ms", lags[18], frame)
	}
}

func bigPage() string {
	var b strings.Builder
	for i := range 2400 {
		fmt.Fprintf(&b, `<div><span>Item %d</span><a href="#%d">Open %d</a><button>Buy %d</button><b>x</b></div>`, i, i, i, i)
	}
	return b.String()
}

// It counts the time of the processor. A gap between two tasks says nothing on a busy
// machine, where other programs run in it.
func TestPollingDoesNotLoadAHeavyPage(t *testing.T) {
	p := open(t, bigPage())
	args := ResolveArgs{Query: query(`internal:role=button[name="Pay"i]`, 0)}
	call[ResolveResult](p.realm, Resolve, args) // the first query fills caches
	p.send("Performance.enable", dict{"timeDomain": "threadTicks"}, nil)
	busy := func() (seconds float64) {
		var res struct {
			Metrics []struct {
				Name  string
				Value float64
			}
		}
		p.send("Performance.getMetrics", nil, &res)
		for _, m := range res.Metrics {
			if m.Name == "TaskDuration" {
				seconds = m.Value
			}
		}
		return seconds
	}
	const budget = 2 * time.Second
	args.BudgetMS = int(budget.Milliseconds())
	before := busy()
	wantStatus(t, call[ResolveResult](p.realm, Resolve, args).Result, Missing, "")
	share := (busy() - before) / budget.Seconds()
	if share == 0 || share > 0.25 {
		t.Errorf("polling used %.0f %% of the main thread", share*100)
	}
}

// On a heavy page a lookup is not repeated in every frame, so the element could
// stop matching in between: it is looked up again before the guard is armed.
func TestTargetStillMatchesWhenItIsReady(t *testing.T) {
	p := open(t, `<button id=b style="position:fixed;left:0;top:0;z-index:9">Save me</button>`+bigPage())
	for range 5 {
		p.eval(`b.textContent = 'Save me'; { let n = 0; const move = () => {
			b.style.left = ++n + 'px';
			if (n < 25) requestAnimationFrame(move); else b.textContent = 'Delete all'; }; requestAnimationFrame(move); } 0`)
		if got := p.aim(`internal:role=button[name="Save me"i]`, 700*time.Millisecond); got.Status == OK {
			t.Fatalf("%+v", got)
		}
	}
}

// An element from an earlier search saves the first one, and no more: the page can have
// changed since then.
func TestFoundElementIsCheckedAgain(t *testing.T) {
	p := open(t, `<button id=a class=x>A</button><button id=b>B</button>`)
	found := call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query(".x", 0)}).ID
	aim := func(selector string, budget time.Duration) TargetResult {
		return call[TargetResult](p.realm, Target, TargetArgs{
			Query:  query(selector, budget),
			States: []string{StateVisible, StateEnabled, StateStable, StateNotInert},
			Aim:    &Aim{Scroll: ScrollAuto, Guard: GuardMouse}, Found: found,
		})
	}
	if got := aim(".x", time.Second); got.Status != OK || got.ID != found {
		t.Fatalf("the same element: %+v", got)
	}
	p.eval(`a.className = ''; b.className = 'x'; 0`)
	if got := aim(".x", time.Second); got.Status != OK || got.ID == found {
		t.Fatalf("another element: %+v", got)
	}
	p.eval(`a.className = 'x'; 0`)
	wantStatus(t, aim(".x", time.Second).Result, Ambiguous, "2 elements match")
	p.eval(`a.className = b.className = ''; 0`)
	wantStatus(t, aim(".x", 200*time.Millisecond).Result, Missing, "no element matches")
	p.eval(`b.className = 'x'; a.remove(); 0`)
	if got := aim(".x", time.Second); got.Status != OK || got.ID == found {
		t.Fatalf("after its removal: %+v", got)
	}
}

func TestReadyWaits(t *testing.T) {
	for _, c := range []struct{ name, html, later, status, reason string }{
		{"hidden", `<div style="display:none"><button>x</button></div>`, `document.querySelector('div').style.display=''`, "notready", "hidden by display: none on <div>\u2026</div>"},
		{"no size", `<button style="width:0;height:0;padding:0;border:0"></button>`, `document.querySelector('button').style=''`, "notready", "its size is 0 x 0"},
		{"visibility", `<button style="visibility:hidden">x</button>`, `document.querySelector('button').style=''`, "notready", "visibility: hidden"},
		{"disabled", `<button disabled>x</button>`, `document.querySelector('button').disabled=false`, "notready", "disabled"},
		{"fieldset", `<fieldset disabled id=f><button>x</button></fieldset>`, `f.disabled=false`, "notready", `disabled by <fieldset id="f" disabled>`},
		{"inert", `<div inert><button>x</button></div>`, `document.querySelector('div').inert=false`, "notready", "inert because of <div inert>"},
		{"modal", `<button>x</button><dialog id=d><p>hi</dialog><script>d.showModal()</script>`, `d.close()`, "covered", `behind the open dialog <dialog open id="d">`},
		{"cover", `<button>x</button><div class=cookie style="position:fixed;inset:0">Cookies</div>`, `document.querySelector('.cookie').remove()`, "covered", `covered by <div class="cookie">Cookies</div>`},
		{"pointer-events", `<div id=o style="pointer-events:none"><button>x</button></div>`, `o.style=''`, "covered", `pointer-events is none on <div id="o">`},
		{"moving", `<button style="position:relative">x</button><script>{const b=document.querySelector('button');let x=0;(function f(){if(!window.halt){b.style.left=(x=(x+7)%300)+'px';requestAnimationFrame(f)}})()}</script>`, `window.halt=true`, "notready", "7 px since the last frame"},
		{"missing", `<p>`, `document.body.innerHTML='<button>x</button>'`, "missing", "no element matches"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := open(t, c.html)
			var got TargetResult
			for _, limit := range []time.Duration{500 * time.Millisecond, 5 * time.Second} {
				if got = p.aim("button", limit); got.Reason != "not seen at rest yet" { // a slow machine has not drawn 3 frames
					break
				}
			}
			wantStatus(t, got.Result, Status(c.status), c.reason)
			ch := p.start(Target, TargetArgs{Query: query("button", 5*time.Second), States: []string{StateVisible, StateEnabled, StateStable, StateNotInert}, Aim: &Aim{Scroll: ScrollAuto, Guard: GuardMouse}})
			p.eval(c.later + "; 0")
			p.end(Target, ch, &got)
			wantStatus(t, got.Result, OK, "")
			p.press(got.Point)
			if stop := call[StopResult](p.realm, StopGuard, StopArgs{Guard: got.Guard}); !stop.Clicked || stop.Missed {
				t.Errorf("%+v", stop)
			}
		})
	}
}

func TestAnimations(t *testing.T) {
	const button = `<body style="margin:0"><style>button{position:absolute;left:100px;top:100px;width:120px;height:40px;%s}
		@keyframes pulse{50%%{transform:scale(1.08)}} @keyframes slide{from{left:0}}</style>
		<button onclick="window.n=(window.n||0)+1">x</button>`
	t.Run("a slide that ends is waited for", func(t *testing.T) {
		p := open(t, fmt.Sprintf(button, "animation:slide .5s linear"))
		if got := p.mustAim("button"); got.Point != (Point{160, 120}) || got.Moving {
			t.Errorf("%+v", got)
		}
	})
	t.Run("an endless pulse is clicked", func(t *testing.T) {
		p := open(t, fmt.Sprintf(button, "animation:pulse 1.2s infinite"))
		for range 10 {
			got := p.mustAim("button")
			p.press(got.Point)
			if stop := call[StopResult](p.realm, StopGuard, StopArgs{Guard: got.Guard}); !stop.Clicked {
				t.Fatalf("%+v %+v", got, stop)
			}
		}
		want(t, "clicks", p.eval("n"), "10")
	})
	t.Run("an endless pulse on a machine that draws slowly", func(t *testing.T) {
		p := open(t, fmt.Sprintf(button, "animation:pulse 1.2s infinite")+`<script>
			(function burn() { const end = performance.now() + 400; while (performance.now() < end); requestAnimationFrame(burn) })()</script>`)
		wantStatus(t, p.aim("button", time.Second).Result, OK, "")
	})
	t.Run("an animation that never goes on, on a machine that draws slowly", func(t *testing.T) {
		p := open(t, fmt.Sprintf(button, "")+`<script>document.querySelector('button').animate({ opacity: [1, .5] }, 1000).playbackRate = 0;
			(function burn() { const end = performance.now() + 60; while (performance.now() < end); requestAnimationFrame(burn) })()</script>`)
		wantStatus(t, p.aim("button", time.Second).Result, OK, "")
	})
	t.Run("a pulse that also slides in", func(t *testing.T) {
		p := open(t, fmt.Sprintf(button, "animation:pulse 1.2s infinite, slide .6s linear"))
		if got := p.mustAim("button"); got.Point.X < 150 {
			t.Errorf("clicked on the way: %+v", got)
		}
	})
}

func TestScrolling(t *testing.T) {
	for _, c := range []struct{ name, html string }{
		{"smooth", `<style>html{scroll-behavior:smooth}</style><div style="height:5000px"></div><button>x</button><div style="height:5000px"></div>`},
		{"container", `<div style="height:900px"></div><div style="overflow:auto;height:200px;width:200px"><div style="height:2000px;width:2000px"></div><button style="margin-left:1500px">x</button></div>`},
		{"sticky header", `<div style="position:fixed;top:0;left:0;right:0;height:65%;background:red"></div><div style="height:3000px"></div><button>x</button><div style="height:3000px"></div>`},
		{"sticky footer", `<div style="position:fixed;bottom:0;left:0;right:0;height:65%;background:red"></div><div style="height:3000px"></div><button>x</button><div style="height:3000px"></div>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := open(t, c.html)
			got := p.mustAim("button")
			p.press(got.Point)
			if stop := call[StopResult](p.realm, StopGuard, StopArgs{Guard: got.Guard}); !stop.Clicked || !got.Scrolled {
				t.Errorf("%+v %+v", got, stop)
			}
		})
	}
	t.Run("visible stays", func(t *testing.T) {
		p := open(t, `<button>x</button><div style="height:5000px">`)
		if got := p.mustAim("button"); got.Scrolled {
			t.Errorf("%+v", got)
		}
	})
	t.Run("position in a large element", func(t *testing.T) {
		p := open(t, `<body style="margin:0"><div style="overflow:auto;width:300px;height:300px"><button style="border:8px solid;width:2000px;height:2000px" onclick="window.at=[event.offsetX,event.offsetY]">x</button></div>`)
		got := call[TargetResult](p.realm, Target, TargetArgs{Query: query("button", time.Second), Aim: &Aim{Position: &Point{1900, 1910}, Scroll: ScrollAuto, Guard: GuardMouse}})
		wantStatus(t, got.Result, OK, "")
		p.press(got.Point)
		want(t, "offset", p.eval("at"), "[1900,1910]")
	})
	t.Run("no scrolling when it is forbidden", func(t *testing.T) {
		p := open(t, `<div style="height:5000px"></div><button>x</button>`)
		got := call[TargetResult](p.realm, Target, TargetArgs{Query: query("button", 0), Aim: &Aim{Scroll: ScrollNone, Guard: GuardMouse}})
		wantStatus(t, got.Result, NotReady, "outside of the viewport")
	})
}

func TestRotatedAndHalfHidden(t *testing.T) {
	p := open(t, `<body style="margin:0"><button style="position:fixed;left:-280px;top:200px;width:400px;height:30px;transform:rotate(45deg)">x</button>`)
	if stop := p.click("button"); !stop.Clicked {
		t.Errorf("%+v", stop)
	}
}

func TestCoverIsReportedAtOnceWhenAsked(t *testing.T) {
	p := open(t, `<button>x</button><div style="position:fixed;inset:0">over</div>`)
	start := time.Now()
	q := query("button", 5*time.Second)
	q.Yield = true
	got := call[TargetResult](p.realm, Target, TargetArgs{Query: q, Aim: &Aim{Scroll: ScrollAuto, Guard: GuardMouse}})
	wantStatus(t, got.Result, Covered, "over")
	if time.Since(start) > time.Second || got.Point == (Point{}) {
		t.Errorf("after %v: %+v", time.Since(start), got)
	}
}

// Records what the page itself sees, from its first script on.
const recorder = `<script>window.seen=[];for(const t of ['pointerdown','mousedown','pointerup','mouseup','click'])addEventListener(t,e=>seen.push(t+':'+(e.target.id||e.target.localName)),true)</script>`

func TestGuard(t *testing.T) {
	t.Run("a press that misses is hidden from the page", func(t *testing.T) {
		p := open(t, recorder+`<body style="margin:0"><button id=b style="position:absolute;left:0;top:0;width:50px;height:50px" onmousemove="this.style.left='200px'">x</button>`)
		first := p.click("button")
		if !first.Missed || !first.Swallowed || first.Arrived || !first.Attached || first.Reason == "" {
			t.Errorf("first: %+v", first)
		}
		want(t, "events", p.eval("seen"), "[]")
		second := p.click("button")
		if second.Missed || !second.Clicked {
			t.Errorf("second: %+v", second)
		}
		want(t, "events", p.eval("seen"), `["pointerdown:b","mousedown:b","pointerup:b","mouseup:b","click:b"]`)
	})
	t.Run("a menu that opens on pointerdown", func(t *testing.T) {
		p := open(t, `<button id=b>menu</button><div id=m hidden>items</div><script>b.addEventListener('pointerdown',e=>{m.hidden=false;e.preventDefault();document.body.style.pointerEvents='none'})</script>`)
		got := p.click("button")
		if got.Missed || !got.Arrived || got.Clicked {
			t.Errorf("%+v", got)
		}
		want(t, "menu hidden", p.eval("m.hidden"), "false")
	})
	t.Run("an element that removes itself", func(t *testing.T) {
		p := open(t, `<button onpointerdown="this.remove()">x</button>`)
		if got := p.click("button"); got.Missed || !got.Arrived || got.Attached {
			t.Errorf("%+v", got)
		}
	})
	t.Run("an element removed by the hover", func(t *testing.T) {
		p := open(t, recorder+`<button onmousemove="this.remove()">x</button>`)
		if got := p.click("button"); !got.Missed || got.Attached {
			t.Errorf("%+v", got)
		}
		want(t, "events", p.eval("seen"), "[]")
	})
	// From Cypress issue 2956: the hit test finds the box, the event went to the body.
	t.Run("an element that jumps back", func(t *testing.T) {
		p := open(t, recorder+`<style>#sq6{width:100px;height:100px;background:red}#sq6.hover{margin-left:100px}</style><div id=sq6></div>
			<script>sq6.addEventListener('mouseenter',()=>sq6.classList.add('hover'));sq6.addEventListener('mouseleave',()=>sq6.classList.remove('hover'))</script>`)
		got := p.click("#sq6")
		if !got.Missed || got.Arrived {
			t.Errorf("%+v", got)
		}
		want(t, "events", p.eval("seen"), "[]")
		t.Log(got.Reason)
	})
	t.Run("inside a closed shadow root", func(t *testing.T) {
		p := open(t, `<div id=h></div><script>window.root=h.attachShadow({mode:'closed'});root.innerHTML='<div id=in></div>';const o=root.getElementById('in').attachShadow({mode:'open'});o.innerHTML='<button><b>x</b></button>';window.b=o.querySelector('button');b.onclick=()=>window.n=1</script>`)
		// No selector can enter a closed root, so hand the node over by id.
		var res remote
		p.send("Runtime.evaluate", dict{"expression": "b"}, &res)
		var node struct{ Node struct{ BackendNodeID int } }
		p.send("DOM.describeNode", dict{"objectId": res.Result.ObjectID}, &node)
		var own struct{ Object struct{ ObjectID string } }
		p.send("DOM.resolveNode", dict{"backendNodeId": node.Node.BackendNodeID, "executionContextId": p.context}, &own)
		p.send("Runtime.callFunctionOn", dict{"objectId": p.use(), "functionDeclaration": Function(Hold), "arguments": []dict{{"objectId": own.Object.ObjectID}}, "returnByValue": true}, &res)
		var holding Result
		check(t, json.Unmarshal(res.Result.Value, &holding))
		got := call[TargetResult](p.realm, Target, TargetArgs{Query: Query{ID: holding.ID, FrameVisible: true}, Aim: &Aim{Scroll: ScrollAuto, Guard: GuardMouse}})
		wantStatus(t, got.Result, OK, "")
		p.press(got.Point)
		if stop := call[StopResult](p.realm, StopGuard, StopArgs{Guard: got.Guard}); stop.Missed || !stop.Clicked {
			t.Errorf("%+v", stop)
		}
		want(t, "clicks", p.eval("n"), "1")
	})
	t.Run("a trial", func(t *testing.T) {
		p := open(t, recorder+`<button>x</button>`)
		aimed := call[TargetResult](p.realm, Target, TargetArgs{Query: query("button", time.Second), Aim: &Aim{Scroll: ScrollAuto, Guard: GuardMouse, Trial: true}})
		p.press(aimed.Point)
		if got := call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard}); got.Missed || !got.Swallowed || got.Arrived {
			t.Errorf("%+v", got)
		}
		want(t, "events", p.eval("seen"), "[]")
		p.press(aimed.Point)
		want(t, "events after the guard is gone", p.eval("seen.length"), "5")
	})
	t.Run("after document.open", func(t *testing.T) {
		p := open(t, `<p>old`)
		p.use()
		p.eval(`document.open(); document.write('<button id=b style="position:absolute" onmousemove="this.style.left=\'300px\'">x</button>'); document.close(); 0`)
		if got := p.click("button"); !got.Missed {
			t.Errorf("%+v", got)
		}
		if got := p.click("button"); !got.Clicked {
			t.Errorf("%+v", got)
		}
	})
	t.Run("events of the page itself do not count", func(t *testing.T) {
		p := open(t, `<button>x</button>`)
		aimed := p.mustAim("button")
		p.eval(`document.body.click(); 0`)
		p.press(aimed.Point)
		if got := call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard}); got.Missed || !got.Clicked {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a hover", func(t *testing.T) {
		p := open(t, `<body style="margin:0"><button id=b onmousemove="window.n=(window.n||0)+1">x</button><div id=over style="position:absolute;inset:0" hidden>over</div>`)
		hover := func() StopResult {
			aimed := call[TargetResult](p.realm, Target, TargetArgs{Query: query("button", time.Second), Aim: &Aim{Scroll: ScrollAuto, Guard: GuardHover}})
			wantStatus(t, aimed.Result, OK, "")
			p.eval("over.hidden = !window.n; 0")
			p.move(aimed.Point)
			p.eval("over.hidden = true; 0")
			return call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard})
		}
		if got := hover(); got.Missed || !got.Arrived {
			t.Errorf("%+v", got)
		}
		p.move(Point{500, 500})
		if got := hover(); !got.Missed || !strings.Contains(got.Cover, "over") {
			t.Errorf("%+v", got)
		}
		want(t, "moves", p.eval("n"), "1")
	})
	t.Run("a drop needs only the first test", func(t *testing.T) {
		p := open(t, `<button>x</button>`)
		aimed := call[TargetResult](p.realm, Target, TargetArgs{Query: query("button", time.Second), Aim: &Aim{Scroll: ScrollAuto, Guard: GuardDrag}})
		if wantStatus(t, aimed.Result, OK, ""); aimed.Guard != 0 {
			t.Errorf("%+v", aimed)
		}
	})
	t.Run("a release that did not come", func(t *testing.T) {
		p := open(t, recorder+`<button>x</button>`)
		aimed := p.mustAim("button")
		mouse := func(kind string) {
			check(t, browser.call(p.session, "Input.dispatchMouseEvent", dict{"type": kind, "x": aimed.Point.X, "y": aimed.Point.Y, "button": "left", "buttons": 1, "clickCount": 1}, nil))
		}
		stop := func(drop bool) StopResult {
			return call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard, Drop: drop})
		}
		mouse("mousePressed")
		if got := stop(false); !got.Held || !got.Arrived || got.Clicked {
			t.Errorf("after the press: %+v", got)
		}
		mouse("mouseReleased")
		if got := stop(false); got.Held || !got.Clicked {
			t.Errorf("after the release: %+v", got)
		}
	})
	t.Run("a guard that waits for a release is gone when the action is over", func(t *testing.T) {
		p := open(t, `<button style="position:relative" onmousedown="this.style.left='300px'; window.n = (window.n || 0) + 1">x</button>`)
		aimed := p.mustAim("button")
		p.press(aimed.Point)
		if got := call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard}); !got.Strayed {
			t.Errorf("%+v", got)
		}
		call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard, Drop: true})
		p.press(Point{aimed.Point.X + 300, aimed.Point.Y})
		want(t, "presses", p.eval("n"), "2")
	})
	t.Run("no event", func(t *testing.T) {
		p := open(t, `<button>x</button>`)
		aimed := p.mustAim("button")
		got := call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard})
		if got.Status != OK || got.Missed || got.Arrived || !got.Silent || len(got.Events) != 0 {
			t.Errorf("%+v", got)
		}
		// It waits for another press until the action is over.
		if again := call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard, Drop: true}); again.Status != OK {
			t.Errorf("%+v", again)
		}
		if again := call[StopResult](p.realm, StopGuard, StopArgs{Guard: aimed.Guard}); again.Status != Missing {
			t.Errorf("%+v", again)
		}
	})
}

func TestIframes(t *testing.T) {
	inner := `<body style="margin:0"><div style="height:1500px"></div><button onclick="window.n=1">x</button><input>`
	for _, c := range []struct{ name, host string }{{"same process", ""}, {"own process", strings.Replace(site.URL, "127.0.0.1", "localhost", 1)}} {
		t.Run(c.name, func(t *testing.T) {
			serve(t, "/inner", inner)
			p := open(t, `<body style="margin:0"><div style="height:3000px"></div><iframe src="`+c.host+`/inner" style="border:20px solid;padding:10px;width:300px;height:200px"></iframe>`)
			f := p.child("iframe")
			if c.host != "" && f.session == p.session {
				t.Fatal("the iframe shares the process of the page")
			}
			got := f.mustAim("button")
			// The page must show the element, not only the iframe around it.
			var box Rect
			check(t, json.Unmarshal([]byte(p.read("iframe", ReadBox, "")), &box))
			at := Point{box.X + 30 + got.Point.X, box.Y + 30 + got.Point.Y}
			if at.Y < 0 || at.Y > 720 {
				t.Fatalf("still outside of the page: %+v", at)
			}
			frame := call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query("iframe", 0), IFrame: true})
			wantStatus(t, call[HitTestResult](p.realm, HitTest, HitTestArgs{frame.ID, at}).Result, OK, "")
			p.press(at)
			if stop := call[StopResult](f, StopGuard, StopArgs{Guard: got.Guard}); !stop.Clicked {
				t.Errorf("%+v", stop)
			}
			fill := call[FillResult](f, Fill, FillArgs{Query: query("input", time.Second), Value: "a"})
			wantStatus(t, fill.Result, OK, "")
			f.insertText("a")
			if done := call[FilledResult](f, Filled, FilledArgs{ID: fill.ID}); done.Kept != KeptExact || !done.Focused {
				t.Errorf("%+v", done)
			}
		})
	}
	t.Run("not an iframe", func(t *testing.T) {
		p := open(t, `<div>x</div>`)
		wantStatus(t, call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query("div", 0), IFrame: true}).Result, Failed, "<div>x</div> is not an iframe")
	})
}

func (r *realm) fill(selector, value string, budget time.Duration) FillResult {
	r.t.Helper()
	got := call[FillResult](r, Fill, FillArgs{Query: query(selector, budget), Value: value})
	if got.Status == OK && got.Input == InputText {
		r.insertText(value)
	}
	return got
}

func TestFill(t *testing.T) {
	for _, c := range []struct{ name, html, selector, value, kept string }{
		{"input", `<input value=old>`, "input", "new", KeptExact},
		{"textarea", `<textarea>old</textarea>`, "textarea", "a\nb", KeptExact},
		{"label", `<label for=i>Name</label><input id=i>`, "label", "x", KeptExact},
		{"editable", `<div contenteditable>old <b>text</b></div>`, "div", "new text", KeptExact},
		{"editable child", `<div contenteditable>keep <b>old</b></div>`, "b", "new", KeptExact},
		{"number", `<input type=number>`, "input", " 12.5 ", KeptExact},
		{"maxlength", `<input maxlength=3>`, "input", "hello", KeptChanged},
		{"mask", `<input oninput="this.value=this.value.replace(/\D/g,'')">`, "input", "(1) 2", KeptChanged},
		{"cleared", `<input oninput="this.value=''">`, "input", "abc", KeptEmpty},
		{"put back", `<input value=old oninput="this.value='old'">`, "input", "new", KeptOld},
		{"put back, a number", `<input value=1 oninput="this.value='1'">`, "input", "10", KeptOld},
		{"put before the old text", `<input value=old onbeforeinput="event.preventDefault();this.value='new old'">`, "input", "new", KeptJoined},
		{"put behind the old number", `<input value="1,000" onbeforeinput="event.preventDefault();this.value='10,002,000'">`, "input", "2000", KeptJoined},
		{"put into the old text", `<div contenteditable onbeforeinput="event.preventDefault();this.textContent='olnew d text'">old text</div>`, "div", "new ", KeptJoined},
		{"mask that had the text", `<input value="(415) 555" oninput="this.value='(415) 555'">`, "input", "415555", KeptChanged},
		{"price that had the value", `<input value="$1,234.50" oninput="this.value='$1,234.50'">`, "input", "1234.5", KeptChanged},
		{"limit that had the text", `<input value=hel maxlength=3>`, "input", "hello", KeptChanged},
		{"mask that appears with the focus", `<input onfocus="this.value='__/__'" oninput="this.value='__/__'">`, "input", "1234", KeptOld},
		{"date", `<input type=date>`, "input", "2026-12-24", KeptExact},
		{"color", `<input type=color>`, "input", "#FF00aa", KeptExact},
		{"range", `<input type=range>`, "input", "42", KeptExact},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := open(t, c.html)
			got := p.fill(c.selector, c.value, time.Second)
			wantStatus(t, got.Result, OK, "")
			done := call[FilledResult](p.realm, Filled, FilledArgs{ID: got.ID})
			if done.Kept != c.kept || got.Input != InputNone && !done.Focused {
				t.Errorf("%+v %+v", got, done)
			}
		})
	}
	for _, c := range []struct{ name, html, value, status, reason string }{
		{"checkbox", `<input type=checkbox>`, "x", "failed", "cannot be filled"},
		{"text in a number", `<input type=number>`, "abc", "failed", "Cannot type text into input[type=number]"},
		{"bad date", `<input type=date>`, "2020-13-40", "failed", "does not accept this value"},
		{"date without time", `<input type=datetime-local>`, "1959-09-13", "failed", "does not accept this value"},
		{"bad color", `<input type=color>`, "red", "failed", "does not accept this value"},
		{"over the end of a range", `<input type=range max=10>`, "50", "failed", "does not accept this value, the nearest is 10"},
		{"between the steps of a range", `<input type=range step=10>`, "42", "failed", "the nearest is 40"},
		{"text in a range", `<input type=range>`, "x", "failed", "does not accept this value"},
		{"read only", `<input readonly>`, "x", "notready", "read only"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := open(t, c.html)
			wantStatus(t, p.fill("input", c.value, 0).Result, Status(c.status), c.reason)
		})
	}
}

// Playwright types the text into the other field in all of these pages.
func TestFillNeverTypesIntoAnotherField(t *testing.T) {
	for _, c := range []struct{ name, html, status, reason string }{
		{"modal dialog", `<input id=bg><dialog id=d><input id=other></dialog><script>d.showModal()</script>`, "covered", "behind the open dialog"},
		{"inert around a slot", `<div id=h><input id=bg></div><input id=other autofocus><script>h.attachShadow({mode:'open'}).innerHTML='<div inert><slot></slot></div>';other.focus()</script>`, "notready", "inert because of <div inert>"},
		{"inert around a closed slot", `<div id=h><input id=bg></div><input id=other><script>h.attachShadow({mode:'closed'}).innerHTML='<div inert><slot></slot></div>';other.focus()</script>`, "notready", "cannot take the focus"},
		{"focus thief", `<input id=bg onfocus="other.focus()"><input id=other>`, "notready", `the focus stays on <input id="other"/>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := open(t, c.html)
			wantStatus(t, p.fill("#bg", "secret", 200*time.Millisecond).Result, Status(c.status), c.reason)
			want(t, "values", p.eval("[bg.value, other.value]"), `["",""]`)
			focus := call[FocusResult](p.realm, Focus, FocusArgs{Query: query("#bg", 0)})
			if focus.Status == OK || focus.Focused {
				t.Errorf("focus: %+v", focus)
			}
		})
	}
	t.Run("late focus thief", func(t *testing.T) {
		p := open(t, `<input id=bg onfocus="setTimeout(()=>other.focus())"><input id=other>`)
		got := call[FillResult](p.realm, Fill, FillArgs{Query: query("#bg", 0), Value: "secret"})
		p.waitFor("document.activeElement === other")
		p.insertText("secret")
		done := call[FilledResult](p.realm, Filled, FilledArgs{ID: got.ID})
		if done.Focused || done.Kept != KeptEmpty || done.Active != `<input id="other"/>` {
			t.Errorf("%+v", done)
		}
	})
}

func TestFocus(t *testing.T) {
	p := open(t, `<div id=box><input id=i value=abc></div><button id=b><span>go</span></button><p id=p>x</p><div id=ce contenteditable>abc</div>`)
	focus := func(selector, caret string, within bool) FocusResult {
		return call[FocusResult](p.realm, Focus, FocusArgs{Query: query(selector, 0), Caret: caret, AllowWithin: within})
	}
	wantStatus(t, focus("#i", CaretStart, false).Result, OK, "")
	want(t, "caret", p.eval("i.selectionStart"), "0")
	wantStatus(t, focus("#p", "", false).Result, NotReady, `the focus stays on <input id="i"/>`)
	wantStatus(t, focus("#box", "", false).Result, NotReady, "cannot take the focus")
	wantStatus(t, focus("#box", "", true).Result, OK, "")
	wantStatus(t, focus("body", "", true).Result, OK, "")
	wantStatus(t, focus("span", "", false).Result, OK, "")
	want(t, "active", p.eval("document.activeElement.id"), `"b"`)
	focus("#i", CaretEnd, false)
	want(t, "caret", p.eval("i.selectionStart"), "3")
	focus("#ce", CaretEnd, false)
	p.insertText("d")
	want(t, "editable", p.eval("ce.textContent"), `"abcd"`)
	wantStatus(t, call[Result](p.realm, Blur, query("#ce", 0)), OK, "")
	want(t, "active", p.eval("document.activeElement.localName"), `"body"`)
}

func TestSelect(t *testing.T) {
	const page = `<select id=s><option value=r>Red</option><option value=g>Dark   green</option><option value=x disabled>No</option></select>
		<select id=m multiple><option>a</option><option selected>b</option><option>c</option></select>
		<script>window.log=[];for(const t of ['input','change'])addEventListener(t,e=>log.push(t+':'+e.target.id))</script>`
	choose := func(p *tab, selector string, budget time.Duration, choices ...Choice) SelectResult {
		return call[SelectResult](p.realm, Select, SelectArgs{Query: query(selector, budget), Choices: choices})
	}
	t.Run("by label, value and index", func(t *testing.T) {
		p := open(t, page)
		for _, c := range []struct {
			choice Choice
			want   string
		}{{Choice{Label: new("Dark green")}, "g"}, {Choice{Value: new("r")}, "r"}, {Choice{Index: new(1)}, "g"}, {Choice{Index: new(0)}, "r"}} {
			got := choose(p, "#s", 0, c.choice)
			if got.Status != OK || !slices.Equal(got.Values, []string{c.want}) || !got.Changed {
				t.Errorf("%+v", got)
			}
			want(t, "value", p.eval("s.value"), `"`+c.want+`"`)
		}
	})
	t.Run("several", func(t *testing.T) {
		p := open(t, page)
		if got := choose(p, "#m", 0, Choice{Label: new("c")}, Choice{Index: new(0)}); !slices.Equal(got.Values, []string{"a", "c"}) {
			t.Errorf("%+v", got)
		}
		if got := choose(p, "#m", 0); got.Status != OK || len(got.Values) != 0 || !got.Changed {
			t.Errorf("%+v", got)
		}
		wantStatus(t, choose(p, "#s", 0, Choice{Index: new(0)}, Choice{Index: new(1)}).Result, Failed, "takes one option, not 2")
	})
	t.Run("events also without a change", func(t *testing.T) {
		p := open(t, page)
		if got := choose(p, "#s", 0, Choice{Label: new("Red")}); got.Status != OK || got.Changed {
			t.Errorf("%+v", got)
		}
		want(t, "events", p.eval("log"), `["input:s","change:s"]`)
	})
	t.Run("trial", func(t *testing.T) {
		p := open(t, page)
		got := call[SelectResult](p.realm, Select, SelectArgs{Query: query("#s", 0), Choices: []Choice{{Index: new(1)}}, Trial: true})
		if got.Status != OK || got.Changed || !slices.Equal(got.Values, []string{"g"}) {
			t.Errorf("%+v", got)
		}
		want(t, "value and events", p.eval("[s.value, log.length]"), `["r",0]`)
	})
	t.Run("waits", func(t *testing.T) {
		p := open(t, page)
		wantStatus(t, choose(p, "#s", 0, Choice{Label: new("No")}).Result, NotReady, `the option with label "No" is disabled`)
		wantStatus(t, choose(p, "#s", 0, Choice{Label: new("Blue")}).Result, NotReady, `has no option with label "Blue"`)
		p.eval(`setTimeout(() => s.add(new Option('Blue', 'b')), 100); 0`)
		if got := choose(p, "#s", 3*time.Second, Choice{Label: new("Blue")}); !slices.Equal(got.Values, []string{"b"}) {
			t.Errorf("%+v", got)
		}
		wantStatus(t, choose(p, "body", 0, Choice{Label: new("Blue")}).Result, Failed, "is not a <select> element")
	})
}

func TestUpload(t *testing.T) {
	p := open(t, `<input id=one type=file onchange="window.names=[...this.files].map(f=>f.name+':'+f.size+':'+f.type);this.value=''">
		<input id=many type=file multiple><input id=off type=file disabled><input id=text><input id=dir type=file webkitdirectory>`)
	upload := func(selector string, count int) Result {
		return call[Result](p.realm, Upload, UploadArgs{Query: query(selector, 0), Count: count})
	}
	wantStatus(t, upload("#text", 1), Failed, `is not an <input type="file">`)
	wantStatus(t, upload("#one", 2), Failed, "takes one file, not 2")
	wantStatus(t, upload("#off", 1), NotReady, "disabled")
	wantStatus(t, upload("#dir", 1), Failed, "takes a directory")

	ready := upload("#one", 1)
	wantStatus(t, ready, OK, "")
	set := call[Result](p.realm, SetFiles, SetFilesArgs{ID: ready.ID, Files: []File{{Name: "é.txt", MIMEType: "text/plain", Base64: []byte("héllo")}}})
	if set.Count != 1 {
		t.Errorf("%+v", set)
	}
	want(t, "files", p.eval("names[0] === 'é.txt:6:text/plain'"), "true")

	// The page clears this input in its change handler: that is not a failure.
	path := t.TempDir() + "/a.txt"
	check(t, os.WriteFile(path, []byte("hi"), 0o600))
	ready = upload("#one", 1)
	var object string
	p.end(Element, p.start(Element, ready.ID), &object)
	p.send("DOM.setFileInputFiles", dict{"objectId": object, "files": []string{path}}, nil)
	if got := call[Result](p.realm, Uploaded, IDArgs{ready.ID}); got.Count != 1 {
		t.Errorf("%+v", got)
	}
	want(t, "files", p.eval("names"), `["a.txt:2:text/plain"]`)

	ready = upload("#many", 0)
	if got := call[Result](p.realm, SetFiles, SetFilesArgs{ID: ready.ID}); got.Status != OK || got.Count != 0 {
		t.Errorf("%+v", got)
	}
}

func text(s string) []ExpectedText {
	return []ExpectedText{{String: &s, NormalizeWhiteSpace: true}}
}

func TestExpect(t *testing.T) {
	p := open(t, `<title>A  title</title><h1>Hello   World</h1><p id=empty></p><ul><li>a<li>b</ul><input id=i value=v><input type=checkbox id=c checked>
		<button disabled class="a b" style="color:rgb(1,2,3)" data-x="">Off</button><div style="height:3000px"></div><p id=far>far</p>`)
	pattern := func(source, flags string) []ExpectedText {
		return []ExpectedText{{RegexSource: &source, RegexFlags: flags}}
	}
	for _, c := range []struct {
		name     string
		args     ExpectArgs
		selector string
		status   Status
	}{
		{"text", ExpectArgs{Expression: "to.have.text", ExpectedText: text("Hello World")}, "h1", OK},
		{"other text", ExpectArgs{Expression: "to.have.text", ExpectedText: text("Hello")}, "h1", Unmet},
		{"substring", ExpectArgs{Expression: "to.have.text", ExpectedText: []ExpectedText{{String: new("Hello"), MatchSubstring: true}}}, "h1", OK},
		{"empty text", ExpectArgs{Expression: "to.have.text", ExpectedText: text("")}, "#empty", OK},
		{"not empty text", ExpectArgs{Expression: "to.have.text", ExpectedText: text(""), IsNot: true}, "#empty", Unmet},
		{"regex keeps its i flag", ExpectArgs{Expression: "to.have.text", ExpectedText: pattern(`^hello\s+world$`, "i")}, "h1", OK},
		{"empty regex", ExpectArgs{Expression: "to.have.text", ExpectedText: pattern("", "")}, "h1", OK},
		{"no text given", ExpectArgs{Expression: "to.have.text", ExpectedText: []ExpectedText{{}}, IsNot: true}, "h1", Failed},
		{"text of nothing", ExpectArgs{Expression: "to.have.text", ExpectedText: text("x"), IsNot: true}, "#nope", Unmet},
		{"list", ExpectArgs{Expression: "to.have.text.array", ExpectedText: append(text("a"), text("b")...)}, "li", OK},
		{"empty list", ExpectArgs{Expression: "to.have.text.array", ExpectedText: []ExpectedText{}}, "#nope", OK},
		{"count", ExpectArgs{Expression: "to.have.count", ExpectedNumber: 2}, "li", OK},
		{"count of nothing", ExpectArgs{Expression: "to.have.count"}, "#nope", OK},
		{"count is not zero", ExpectArgs{Expression: "to.have.count", IsNot: true}, "li", OK},
		{"visible", ExpectArgs{Expression: "to.be.visible"}, "h1", OK},
		{"missing is not visible", ExpectArgs{Expression: "to.be.visible", IsNot: true}, "#nope", OK},
		{"missing is hidden", ExpectArgs{Expression: "to.be.hidden"}, "#nope", OK},
		{"missing is never enabled", ExpectArgs{Expression: "to.be.enabled", IsNot: true}, "#nope", Unmet},
		{"disabled", ExpectArgs{Expression: "to.be.disabled"}, "button", OK},
		{"checked", ExpectArgs{Expression: "to.be.checked"}, "#c", OK},
		{"not checked", ExpectArgs{Expression: "to.be.checked", IsNot: true}, "#c", Unmet},
		{"value", ExpectArgs{Expression: "to.have.value", ExpectedText: text("v")}, "#i", OK},
		{"attribute", ExpectArgs{Expression: "to.have.attribute.value", ExpressionArg: "data-x", ExpectedText: text("")}, "button", OK},
		{"class", ExpectArgs{Expression: "to.have.class", ExpectedText: text("a b")}, "button", OK},
		{"css", ExpectArgs{Expression: "to.have.css", ExpressionArg: "color", ExpectedText: text("rgb(1, 2, 3)")}, "button", OK},
		{"name", ExpectArgs{Expression: "to.have.accessible.name", ExpectedText: text("Off")}, "button", OK},
		{"title", ExpectArgs{Expression: "to.have.title", ExpectedText: text("A title")}, ":root", OK},
		{"in viewport", ExpectArgs{Expression: "to.be.in.viewport"}, "h1", OK},
		{"not in viewport", ExpectArgs{Expression: "to.be.in.viewport", IsNot: true}, "#far", OK},
		{"strict", ExpectArgs{Expression: "to.be.visible"}, "li", Ambiguous},
		{"wrong element", ExpectArgs{Expression: "to.have.value", ExpectedText: text("v")}, "h1", Failed},
		{"unknown", ExpectArgs{Expression: "to.be.nice"}, "h1", Failed},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.args.Query = query(c.selector, 0)
			got := call[ExpectResult](p.realm, Expect, c.args)
			if got.Status != c.status || got.Holds == c.args.IsNot && got.Status == OK {
				t.Errorf("%+v", got)
			}
			if passes := c.args.PassesWhenMissing(); c.selector == "#nope" && passes != (got.Status == OK) {
				t.Errorf("without a page: %v", passes)
			}
		})
	}
	t.Run("waits", func(t *testing.T) {
		p.eval(`setTimeout(() => document.querySelector('h1').textContent = 'Later', 120); 0`)
		args := ExpectArgs{Query: query("h1", 3*time.Second), Expression: "to.have.text", ExpectedText: text("Later")}
		wantStatus(t, call[ExpectResult](p.realm, Expect, args).Result, OK, "")
	})
	t.Run("snapshot", func(t *testing.T) {
		args := ExpectArgs{Query: query("h1", 0), Expression: "to.have.text", ExpectedText: text("No"), Snapshot: true}
		got := call[ExpectResult](p.realm, Expect, args)
		if got.Status != Unmet || got.Snapshot != `- heading "Later" [level=1]` || string(got.Received) != `"Later"` {
			t.Errorf("%+v %s", got, got.Received)
		}
		args.Selector = "#nope"
		if got = call[ExpectResult](p.realm, Expect, args); !got.Missing || !strings.Contains(got.Snapshot, "checkbox [checked]") {
			t.Errorf("%+v", got)
		}
	})
}

func TestRead(t *testing.T) {
	p := open(t, `<body style="margin:0"><p id=p>a  <b>b</b><i style="display:none">c</i></p><label id=l>N<input id=i value=v></label><b id=none style="display:none">x</b>
		<div id=box style="position:absolute;left:1.5px;top:200px;width:10px;height:0"></div><form id=f></form>`)
	for _, c := range []struct{ selector, what, name, want string }{
		{"#p", ReadTextContent, "", `"a  bc"`},
		{"#p", ReadInnerText, "", `"a b"`},
		{"#p b", ReadInnerHTML, "", `"b"`},
		{"#l", ReadInputValue, "", `"v"`},
		{"#i", ReadAttribute, "value", `"v"`},
		{"#i", ReadAttribute, "nope", `null`},
		{"#box", ReadBox, "", `{"x":1.5,"y":200,"width":10,"height":0}`},
		{"#none", ReadBox, "", `null`},
		{"#none", ReadVisible, "", `false`},
		{"#nope", ReadVisible, "", `false`},
		{"#nope", ReadHidden, "", `true`},
		{"#i", ReadEnabled, "", `true`},
		{"#i", ReadEditable, "", `true`},
		{"#f", ReadEnabled, "", `true`},
		{"b", ReadCount, "", `2`},
		{"b", ReadInnerTexts, "", `["b","x"]`},
		{"#nope", ReadCount, "", `0`},
	} {
		want(t, c.selector+" "+c.what, p.read(c.selector, c.what, c.name), c.want)
	}
	got := call[ReadResult](p.realm, Read, ReadArgs{Query: query("#nope", 50*time.Millisecond), What: ReadInnerText})
	wantStatus(t, got.Result, Missing, "")
	got = call[ReadResult](p.realm, Read, ReadArgs{Query: query("#p", 0), What: ReadInputValue})
	wantStatus(t, got.Result, Failed, "is not an <input>")
	got = call[ReadResult](p.realm, Read, ReadArgs{Query: query("a[", 0), What: ReadInnerText})
	wantStatus(t, got.Result, Failed, "a[")
}

func TestExplainIsBoundedOnAHeavyPage(t *testing.T) {
	p := open(t, bigPage())
	p.use()
	for _, selector := range []string{`internal:role=button[name="Pay 7"i]`, `internal:label="Pay"i`, `internal:text="Itemm 7"i`, "button"} {
		best := time.Hour // a busy machine makes some tries slow
		for i := 0; i < 3 && best > 3*time.Second; i++ {
			start := time.Now()
			got := call[ExplainResult](p.realm, Explain, ExplainArgs{selector})
			best = min(best, time.Since(start))
			t.Logf("%s: %v, %d matches", selector, time.Since(start).Round(time.Millisecond), len(got.Matches))
		}
		if best > 3*time.Second {
			t.Errorf("%s took %v", selector, best)
		}
	}
}

func TestExplain(t *testing.T) {
	p := open(t, `<main><a href="#">Sign in</a><button>Log in</button><button>Cancel</button><label>E-mail <input id=e value=secret></label>
		<input id=s placeholder="Search products"><p>Welcome back, Ada</p><i data-testid=user-menu>x</i></main><div role=dialog><button>Pay</button></div>`)
	explain := func(selector string) ExplainResult {
		return call[ExplainResult](p.realm, Explain, ExplainArgs{selector})
	}
	for _, c := range []struct{ selector, match, note string }{
		{`internal:role=button[name="Sign in"i]`, `internal:role=link[name="Sign in"i]`, "its role is link"},
		{`internal:role=button[name="Sign in"i]`, `internal:role=button[name="Log in"i]`, "its name differs"},
		{`internal:role=button[name="log in"s]`, `internal:role=button[name="Log in"i]`, "its name differs"},
		{`internal:role=button[pressed=true][name="Log"i]`, `internal:role=button[name="Log in"i]`, "its state differs"},
		{`internal:role=button[pressed=true][name=/^log/i]`, `internal:role=button[name="Log in"i]`, "its state differs"},
		{`internal:role=button[name=/^[/]/]`, `internal:role=button[name="Log in"i]`, "its name differs"},
		{`internal:label="Email"i`, `internal:role=textbox[name="E-mail"i]`, "its label differs"},
		{`internal:label="Search product"i`, `internal:role=textbox[name="Search products"i]`, "its placeholder is close"},
		{`internal:text="Welcome back Ada"i`, `internal:text="Welcome back, Ada"i`, "its text differs"},
		{`internal:testid=[data-testid="usermenu"s]`, `internal:testid=[data-testid="user-menu"s]`, "its data-testid differs"},
	} {
		got := explain(c.selector)
		if !slices.ContainsFunc(got.Matches, func(m Match) bool { return m.Selector == c.match && m.Note == c.note }) {
			t.Errorf("%s: no %s (%s) in %+v", c.selector, c.match, c.note, got.Matches)
		}
		if raw, _ := json.Marshal(got); strings.Contains(string(raw), "secret") {
			t.Errorf("a value leaked: %s", raw)
		}
	}
	got := explain(`internal:role=dialog >> internal:role=button[name="Sign in"i]`)
	if got.Status != Missing || got.Prefix != "internal:role=dialog" || got.PrefixCount != 1 {
		t.Errorf("%+v", got)
	}
	if got = explain("button"); got.Status != OK || got.Count != 3 || len(got.Matches) != 3 {
		t.Errorf("%+v", got)
	}
}

func TestFormControlsCannotShadowDOMMethods(t *testing.T) {
	p := open(t, `<form id=f style="width:300px" onclick="window.n=1"><input name=matches><input name=closest><input name=isConnected><input name=getBoundingClientRect0>
		<input name=parentNode><input name=parentElement><input name=nodeType><input name=host><input name=namespaceURI><input name=attributes><input name=getRootNode><input name=localName><input name=scrollIntoView><p id=p>text</p></form>`)
	got := call[TargetResult](p.realm, Target, TargetArgs{
		Query:  query("id=f", time.Second),
		States: []string{StateVisible, StateEnabled, StateStable, StateNotInert},
		Aim:    &Aim{Position: &Point{290, 2}, Scroll: ScrollAuto, Guard: GuardMouse},
	})
	wantStatus(t, got.Result, OK, "")
	p.press(got.Point)
	if stop := call[StopResult](p.realm, StopGuard, StopArgs{Guard: got.Guard}); !stop.Clicked {
		t.Errorf("%+v", stop)
	}
	want(t, "preview", p.read("id=f", ReadPreview, "")[:10], `"<form id=`)
	want(t, "enabled", p.read("id=f", ReadEnabled, ""), "true")
	if stop := p.click("id=p"); !stop.Clicked {
		t.Errorf("%+v", stop)
	}
}

func TestTypedValuesStayOutOfDescriptions(t *testing.T) {
	p := open(t, `<input id=i value=hunter2 aria-label=Password><textarea id=t>hunter2</textarea><div id=e contenteditable>hunter2</div>`)
	for _, selector := range []string{"#i", "#t", "#e"} {
		if got := p.read(selector, ReadPreview, ""); strings.Contains(got, "hunter2") {
			t.Error(got)
		}
	}
}

func TestHeldElements(t *testing.T) {
	p := open(t, `<button>x</button>`)
	first := call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query("button", 0)})
	again := call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: query("button", 0)})
	if first.ID == 0 || first.ID != again.ID || !first.Visible {
		t.Errorf("%+v %+v", first, again)
	}
	p.eval(`document.querySelector('button').remove()`)
	wantStatus(t, call[ResolveResult](p.realm, Resolve, ResolveArgs{Query: Query{ID: first.ID}}).Result, Detached, "removed")
	wantStatus(t, call[HitTestResult](p.realm, HitTest, HitTestArgs{ID: first.ID}).Result, Detached, "")
	wantStatus(t, call[HitTestResult](p.realm, HitTest, HitTestArgs{ID: first.ID}).Result, Detached, "")
}

func TestDispatch(t *testing.T) {
	p := open(t, `<button id=b>x</button><script>for(const t of ['click','keydown','thing'])b.addEventListener(t,e=>window.got=[e.constructor.name,e.bubbles,e.key,e.detail&&e.detail.a,e.clientX])</script>`)
	for _, c := range []struct {
		typ  string
		init dict
		want string
	}{
		{"click", dict{"clientX": 5}, `["MouseEvent",true,null,0,5]`},
		{"keydown", dict{"key": "a", "bubbles": false}, `["KeyboardEvent",false,"a",0,null]`},
		{"thing", dict{"detail": dict{"a": 1}}, `["CustomEvent",true,null,1,null]`},
	} {
		var res remote
		p.send("Runtime.evaluate", dict{"expression": "b"}, &res)
		p.send("Runtime.callFunctionOn", dict{"objectId": res.Result.ObjectID, "functionDeclaration": DispatchFunction(), "arguments": []dict{{"value": c.typ}, {"value": c.init}}}, &res)
		p.finish("dispatch", res)
		want(t, c.typ, p.eval("got"), c.want)
	}
}

// A page that breaks its own builtins and forbids scripts from elsewhere.
func TestHostilePage(t *testing.T) {
	p := open(t, `<meta http-equiv=Content-Security-Policy content="script-src 'unsafe-inline'; require-trusted-types-for 'script'">
		<script>Map=function(){throw 1};Array.prototype.includes=()=>false;Element.prototype.matches=()=>false;requestAnimationFrame=()=>0;Promise.prototype.then=null;performance.now=()=>0</script>
		<button onclick="window.n=1">x</button>`)
	if stop := p.click("button"); !stop.Clicked {
		t.Errorf("%+v", stop)
	}
	want(t, "clicked", p.eval("window.n"), "1")
	if got := p.eval(`Object.getOwnPropertyNames(window).filter(n => /saltimbanque|playwright|injected/i.test(n))`); got != "[]" {
		t.Errorf("names in the page: %s", got)
	}
}

func TestAbort(t *testing.T) {
	p := open(t, `<input id=i type=date disabled><button id=b disabled>b</button>`)
	abort := func(number int) string {
		var res remote
		check(t, receive(browser.send(p.session, "Runtime.callFunctionOn", dict{
			"objectId": p.use(), "functionDeclaration": Function(Abort), "arguments": []dict{{"value": number}}, "returnByValue": true,
		}), "abort", &res))
		return string(p.finish("abort", res))
	}
	started := func(m Method, args any, number int) chan reply {
		return browser.send(p.session, "Runtime.callFunctionOn", dict{
			"objectId": p.use(), "functionDeclaration": Function(m), "arguments": []dict{{"value": args}, {"value": number}},
			"returnByValue": true, "awaitPromise": true,
		})
	}
	fill := started(Fill, FillArgs{Query: query("#i", 5*time.Second), Value: "2024-01-02"}, 1)
	click := started(Target, TargetArgs{Query: query("#b", 5*time.Second), States: []string{StateEnabled}, Aim: &Aim{Scroll: ScrollAuto, Guard: GuardMouse}}, 2)
	time.Sleep(50 * time.Millisecond)
	if got := abort(1); !strings.Contains(got, `"reason":"disabled"`) {
		t.Errorf("the last look of the fill: %s", got)
	}
	want(t, "an unknown call", abort(9), "null")
	p.eval("i.disabled = b.disabled = false")
	var target TargetResult
	p.end(Target, click, &target)
	wantStatus(t, target.Result, OK, "")
	var filled FillResult
	p.end(Fill, fill, &filled)
	want(t, "value", p.eval("i.value"), `""`)
	want(t, "a call that ended well", abort(2), "null")
	want(t, "its guard", string(call[StopResult](p.realm, StopGuard, StopArgs{Guard: target.Guard}).Status), string(Missing))
}

func TestAnimationThatHasJustStarted(t *testing.T) {
	p := open(t, `<style>@keyframes move { from { margin-left: 0 } to { margin-left: 400px } }</style><button id=b>b</button>`)
	const transition = "b.style.transition = 'none', b.style.marginLeft = '0', b.offsetWidth, b.style.transition = 'margin 20s linear', b.offsetWidth, b.style.marginLeft = '200px'"
	const endless = "b.outerHTML = '<button id=b style=\"animation: 3s linear infinite move\">b</button>'"
	for i := range 30 {
		p.eval([]string{transition, endless}[i%2])
		// Start at different moments of a frame.
		time.Sleep(time.Duration(i) * time.Millisecond)
		got := call[TargetResult](p.realm, Target, TargetArgs{Query: query("#b", 100*time.Millisecond), States: []string{StateStable}})
		wantStatus(t, got.Result, NotReady, "")
	}
}

// Without two frames nothing tells whether an element moves.
func TestTooFewFramesAreNoMove(t *testing.T) {
	p := open(t, `<button id=b>b</button>`)
	got := call[TargetResult](p.realm, Target, TargetArgs{Query: query("#b", 0), States: []string{StateStable}})
	wantStatus(t, got.Result, NotReady, "not seen at rest yet")
}

// Scrolling drives this animation, so its time does not go on.
func TestScrollDrivenAnimationIsAtRest(t *testing.T) {
	p := open(t, `<style>@keyframes move { from { margin-left: 0 } to { margin-left: 100px } } body { height: 3000px }</style>
		<button id=b style="animation: move linear; animation-timeline: scroll()">b</button>`)
	got := call[TargetResult](p.realm, Target, TargetArgs{Query: query("#b", 5*time.Second), States: []string{StateStable}})
	wantStatus(t, got.Result, OK, "")
}

// The points of Playwright are the middles of the boxes that DOM.getContentQuads gives.
func TestPointsAreInTheContentBoxes(t *testing.T) {
	for i, body := range []string{
		`<label id=l><input type=checkbox> I agree to the <a href="#terms">Terms of Service</a></label>`,
		`<span id=l>A <button>Remove filter</button></span>`,
		`<a id=l href="#"><img width=50 height=40> text <b>bold</b></a>`,
		`<a id=l href="#" style="border:1px solid"><b>a<i>b</i></b>c</a>`,
		`<a id=l href="#"><b style="background:red">a<i>b</i></b>c</a>`,
		`<a id=l href="#"><div>block</div>after</a>`,
		`<a id=l href="#">one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen</a>`,
		`<a id=l href="#" style="display:contents"><b>x</b>y</a>`,
		`<a id=l href="#" style="padding:5px"></a>`,
		`<svg width=100 height=100><a id=l><rect width=20 height=20></rect><rect x=10 width=20 height=20></rect></a></svg>`,
		`<my-button id=l><b>go</b></my-button><script>document.querySelector('my-button').attachShadow({mode:'open'}).innerHTML='<i>&gt; </i><slot></slot>'</script>`,
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			p := open(t, `<!doctype html><body style="width:380px">`+body)
			var element string
			var boxes struct{ Quads [][8]float64 }
			got := call[TargetResult](p.realm, Target, TargetArgs{Query: query("#l", time.Second), Aim: &Aim{Guard: GuardDrag}})
			p.end(Element, p.start(Element, got.ID), &element)
			p.send("DOM.getContentQuads", dict{"objectId": element}, &boxes)
			q := boxes.Quads[0]
			if got.Status != OK || math.Abs(got.Point.X-(q[0]+q[4])/2) > 0.02 || math.Abs(got.Point.Y-(q[1]+q[5])/2) > 0.02 {
				t.Errorf("%s\naims at %v (%s), the first box is %v", body, got.Point, got.Reason, q)
			}
		})
	}
}
