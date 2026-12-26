# Tests in Go

Package `saltimbanquetest` has the methods of package `saltimbanque` without the context and the error: a failure ends the test, with the reason and a picture.

```go
func TestCheckout(t *testing.T) {
	p := saltimbanquetest.New(t, saltimbanque.BaseURL("https://shop.test"))
	p.Step("fill the cart", func() {
		p.Goto("/product/7")
		p.GetByRole("button", saltimbanque.Name("Add")).Click()
	})
	p.ExpectSoft(p.GetByTestID("total")).ToHaveText("12.00")
	p.ExpectSoft(p.GetByTestID("tax")).ToHaveText("1.80")
	p.ExpectPage().ToHaveScreenshot("cart", saltimbanquetest.Mask(p.GetByRole("timer")))
}
```

`Step` writes its name to the log, so that a failure shows where the test was. A check of `ExpectSoft` or `ExpectPageSoft` marks the test as failed and lets it go on: one run shows all that is wrong. Actions are never soft, because a test that missed a click is somewhere else.

## Expected files

| Check | File |
|---|---|
| `ToHaveScreenshot("cart")` | `testdata/screenshots/<test>/cart-<browser>-<system>.png` |
| `ToMatchAriaSnapshotFile("cart")` | `testdata/aria/<test>/cart.yml` |

1. Run the test. A file that is missing is written, and the test fails at its end.
2. Look at the file, and commit it.
3. After a change that is right, run the test with `SALTIMBANQUE_UPDATE=1`. It writes only the files that do not match.

A picture is written only when two in a row are equal. A failure keeps the new picture and one that shows the difference in the directory of `t.ArtifactDir()`: run `go test -artifacts` to keep it.

Each browser and each system draws letters in its own way, so each has its own pictures. Make those for CI where CI runs, for example in the same container. When a picture still changes from run to run:

- cover what changes with `Mask`, or hide it with `Style`,
- allow a few pixels with `MaxDiffPixels`. A high limit also hides faults.

The accessible content has no such problem. Use it for what a page says, and a picture for how it looks. You can edit its file: leave out lines, and write `/patterns/`. A page with a secret of `AddSecrets` is never written to it.

## Waiting

Every action and every `Expect` repeats by itself until its time is over. A `time.Sleep` or a loop around them is a mistake.

A condition that no single check can describe goes into `Eventually`. It must be safe to repeat: read, never write.

```go
p.Timeout(30 * time.Second).Eventually(func(p *saltimbanquetest.Page) {
	p.Reload()
	p.Timeout(time.Second).ExpectPage().ToHaveTitle("Export is ready")
}, saltimbanque.Every(time.Second))
```

`saltimbanque.Eventually` does the same without a page. This starts a server that is not written in Go:

```go
func TestDevServer(t *testing.T) {
	server := exec.CommandContext(t.Context(), "npm", "run", "dev")
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	err := saltimbanque.Eventually(t.Context(), func(ctx context.Context) error {
		r, err := http.Get("http://localhost:5173")
		if err == nil {
			err = r.Body.Close()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
```

## Look at the page

`p.Pause()` keeps the page as it is until you press Enter in the terminal. Give the browser a window for it: `saltimbanque.Headed()` in `Config.Launch`. Where there is no terminal, as in CI, it fails at once, so a forgotten one shows.

`Locator.Highlight` draws a box around what a locator finds, and `Locator.Normalize` tells the locator that people should use for an element.

## A test that fails now and then

`go test` has no retries, and a retry would hide the fault. Do this instead:

1. Find it: `go test -run TestCheckout -count=50 -race`.
2. Read the failure. It says what the check saw last and holds a picture. `SALTIMBANQUE_TRACE=failure` with `-artifacts` also keeps a trace of the run that failed, and `SALTIMBANQUE_VIDEO=failure` a video: see [recording.md](recording.md).
3. If CI must go on, run only the failed tests once more: `go test -json` names them, and `-run` takes them. Report them as flaky.
