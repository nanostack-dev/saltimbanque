package saltimbanque

import (
	"fmt"
	"math"
	"testing"
	"time"
)

var clockStart = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

// The waits of the library look at the page with timers of their own. With a clock that
// stands still, one that takes the timers of the page would never end.
func TestClockDoesNotStopWaits(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	do(t, p.Clock().PauseAt(ctx, clockStart))
	content(t, p, `<style>@keyframes slide { from { margin-left: 100px } }</style>
		<button style="animation: slide .2s" onclick="this.textContent = 'Paid'; Promise.resolve().then(() => document.body.append('Thanks'))">Pay</button><input>`)
	do(t, p.GetByRole("button").Click(ctx))
	do(t, p.GetByText("Thanks").WaitFor(ctx, StateVisible))
	do(t, p.Locator("input").Fill(ctx, "4242"))
	do(t, p.Locator("input").PressSequentially(ctx, "42"))
	do(t, Expect(p.Locator("input")).ToHaveValue(ctx, "424242"))
	do(t, p.WaitForLoadState(ctx, Load))
	do(t, p.WaitForFunction(ctx, "() => { window.looks = (window.looks || 0) + 1; return looks > 3; }", nil))
	do(t, p.Locator("input").WaitForFunction(ctx, "() => ++window.looks > 9", nil))
	_, err := p.Screenshot(ctx, FullPage())
	do(t, err)
	_, err = p.GetByRole("button").Screenshot(ctx)
	do(t, err)
	equal(t, "the time after all of it", script[int64](t, p, "Date.now()"), clockStart.UnixMilli())
}

// The pages get the state of the clock, not a list of all calls.
func TestScriptsOfTheClock(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	clock := p.Clock()
	do(t, clock.PauseAt(ctx, clockStart))
	for range 20 {
		do(t, clock.RunFor(ctx, time.Second))
	}
	p.browser.mu.Lock()
	n := len(p.context.scripts.list)
	p.browser.mu.Unlock()
	equal(t, "scripts", n, 2)

	other, err := p.context.NewPage(ctx)
	do(t, err)
	want := clockStart.Add(20 * time.Second).UnixMilli()
	equal(t, "a new page", script[int64](t, other, "Date.now()"), want)
	equal(t, "its performance.now", script[int64](t, other, "performance.now()"), 20_000)
	do(t, clock.SetFixedTime(ctx, clockStart))
	do(t, clock.FastForward(ctx, time.Minute))
	do(t, clock.PauseAt(ctx, clockStart.Add(time.Hour)))
	third, err := p.context.NewPage(ctx)
	do(t, err)
	for i, page := range []*Page{p, other, third} {
		equal(t, fmt.Sprintf("page %d, paused after a fixed time", i), script[int64](t, page, "Date.now()"), clockStart.Add(time.Hour).UnixMilli())
	}
}

// A page that opens during a call has the time after it, and the timers of the call run once.
func TestClockWhilePagesOpen(t *testing.T) {
	t.Parallel()
	c, err := launchBrowser(t).NewContext(t.Context())
	do(t, err)
	ctx := testContext(t)
	clock := c.Clock()
	do(t, clock.PauseAt(ctx, clockStart))
	for i := range 10 {
		pages := make(chan *Page, 3)
		failed := make(chan error, 5)
		for range cap(pages) {
			go func() {
				p, err := c.NewPage(ctx)
				pages <- p
				failed <- err
			}()
		}
		for range 2 {
			go func() { failed <- clock.RunFor(ctx, time.Second) }()
		}
		for range cap(failed) {
			do(t, <-failed)
		}
		want := clockStart.Add(time.Duration(2*i+2) * time.Second).UnixMilli()
		for range cap(pages) {
			p := <-pages
			equal(t, "the time of a page", script[int64](t, p, "Date.now()"), want)
			do(t, p.Close())
		}
	}
}

func TestCallsOfTheClockThatAreRefused(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	ctx := testContext(t)
	clock := p.Clock()
	failsWith(t, clock.Install(ctx, clockStart, clockStart), ErrInvalid, "install the clock: ", "it starts at one time, not at 2")
	failsWith(t, clock.FastForward(ctx, -time.Second), ErrInvalid, "SetSystemTime can set it back")
	failsWith(t, clock.SetFixedTime(ctx, time.UnixMilli(math.MaxInt64)), ErrInvalid, "a page has no date for")
	equal(t, "a clock without a call that worked", script[bool](t, p, "Date.now.toString().includes('native')"), true)

	do(t, clock.Install(ctx, clockStart))
	failsWith(t, clock.PauseAt(ctx, clockStart.Add(-time.Hour)), ErrInvalid, "2026-12-24T08:00:00Z is in the past: the pages have 2026-12-24T09:00:0")
	do(t, clock.PauseAt(ctx, clockStart.Add(time.Hour)))
	do(t, p.Evaluate(ctx, `() => { setTimeout(() => { throw new Error('no session') }, 1000) }`, nil))
	errorHas(t, clock.RunFor(ctx, 2*time.Second), "run the clock 2s: ", "no session")
	equal(t, "the time after an exception", script[int64](t, p, "Date.now()"), clockStart.Add(time.Hour+2*time.Second).UnixMilli())
	do(t, p.context.Close())
	failsWith(t, clock.Resume(ctx), ErrClosed)
}

// An init script between two calls sees the time of the first call. It must not spoil the
// second for the rest of the document.
func TestInitScriptThatReadsTheTime(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := openPage(t)
	ctx := testContext(t)
	clock := p.Clock()
	do(t, clock.PauseAt(ctx, clockStart))
	do(t, clock.RunFor(ctx, time.Second))
	_, err := p.context.AddInitScript(ctx, "window.early = [Date.now(), performance.now()]")
	do(t, err)
	do(t, clock.RunFor(ctx, 2*time.Second))
	openAt(t, p, s.Prefix+"/empty.html")
	at := clockStart.UnixMilli()
	equal(t, "the times of a paused page", script[string](t, p, "JSON.stringify([...early, Date.now(), performance.now()])"),
		fmt.Sprintf("[%d,1000,%d,3000]", at+1000, at+3000))

	do(t, clock.Resume(ctx))
	openAt(t, p, s.Prefix+"/empty.html")
	eventually(t, "the time to run", func() bool { return script[int64](t, p, "Date.now()") > at+3100 })
	equal(t, "performance.now goes with Date.now", script[bool](t, p, fmt.Sprintf("Math.abs(Date.now() - %d - performance.now()) < 50", at)), true)
}
