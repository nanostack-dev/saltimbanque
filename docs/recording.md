# See what happened

A failed run says what was wrong. When that is not enough, look at the run itself. Nothing is recorded unless you ask for it.

## A trace: every step, before and after

A trace is a file for [Playwright's viewer](https://trace.playwright.dev). It has each action with the document before and after it, the element that it met, pictures of the page on a time line, the requests with their answers, the console and the errors.

```go
tracing := page.Context().Tracing()
if err := tracing.Start(ctx); err != nil {
	return err
}
err := checkout(ctx, page)
return errors.Join(err, tracing.Stop(ctx, "checkout.zip"))
```

Open it with `npx playwright show-trace checkout.zip`, or drop it on the page of the viewer, which uploads nothing.

| You run | A trace comes from |
|---|---|
| Tests in Go | `SALTIMBANQUE_TRACE=failure go test ./... -artifacts`, or `Config.Trace` |
| A file of steps | `saltimbanque run shop.yaml --trace shop.zip` |
| Steps from a program | `steps.Options.Trace` |

- `failure` records each test and keeps the traces of those that fail. `on` keeps all of them. The log says where the file is and how to open it. Every action takes longer with a trace, so turn it on in CI and not at your desk.
- `Page.Step`, `Tracing.Group` and the names of YAML steps put actions under a name.
- `TraceSnapshots` chooses what is kept at each action: `dom`, `aria`, which is what a screen reader gets, and `screen`, a sharp picture. Without it, a trace has `dom`.
- `TraceSources` puts the files of your program into the trace.
- `StartChunk` and `StopChunk` make several files from one recording.

**Secrets.** What `AddSecrets`, the option `Secret` and the secret values of a YAML file name does not get into a trace: `***` stands in its place in documents, addresses, headers, bodies and logs, also when the page splits the text over several elements. From the moment a secret is known, there are no pictures between the actions, and those of an action cover it. Everything else is in the file, cookies and tokens of the requests included, so give it only to people who may see them.

## A video: what a person would have seen

`RecordVideo` films every page of a context, popups too. The browser encodes the video itself, so nothing else has to be installed.

```go
page, err := browser.NewPage(ctx, saltimbanque.RecordVideo())
if err != nil {
	return err
}
if err := checkout(ctx, page); err != nil {
	return err
}
return errors.Join(page.Close(), page.Video().SaveAs(ctx, "checkout.mp4"))
```

| You run | A video comes from |
|---|---|
| Tests in Go | `SALTIMBANQUE_VIDEO=failure go test ./... -artifacts`, or `Config.Video` |
| A file of steps | `saltimbanque run shop.yaml --video shop.mp4`, or [`video` in the file](steps.md#a-video-of-the-run) with `--out` |
| Steps from a program | `steps.Options.Video` |

- **Sharp and small.** The picture has the size of the page. Ten seconds of typing and scrolling at 1280 by 720 take about 280 KB, and a page that rests takes next to nothing. `VideoSize` makes the picture smaller, and small text harder to read. The file shrinks less than the picture: half the width and height took 0.4 to 0.5 of the bytes, and three quarters took 0.8. `FPS` hardly changes the size.
- **Who plays it.** The file is an mp4 with AV1. Chrome, Edge and Firefox play it, and Safari on machines that have a decoder for it. For the others see *Other kinds of files*.
- **When something breaks.** The video is saved until `Browser.Close`, whatever has happened to the page, and `Page.Close` waits until it is complete. When the browser dies or a page closes itself, its last seconds are missing, because the browser hands a video over in parts of a few seconds. If there was no part yet, `SaveAs` says so. The last change of a page that you close is in its video. If nothing proves that, `SaveAs`, `Export` and `Screencast.Stop` write the file and return an error that matches `ErrVideoCut`. A run of steps passes all the same and has a warning.
- **What it costs.** The browser takes about 90 MB more memory for a page of 1280 by 720, and a processor has work while the page moves. The close of a page waits until its last change is in the video: 0.1 to 0.3 seconds, up to 1.2 more after a navigation, because a new document can come into the video a second late, and up to 2.5 when the page computes or a dialog is open. With a low `FPS` it also waits for one more picture: a second with `FPS(1)`.

**Secrets.** Nothing can cover a secret in a video. When the context knows one, by `AddSecrets`, the option `Secret` or HTTP credentials, the recording ends and is deleted, and `SaveAs` returns an error that matches `ErrVideoSecret`. A run of steps with a secret is refused before its first step, or goes on without a video with `steps.Options.VideoMayFail`. If everybody who gets the video may see what the page shows, allow it: `VideoWithSecrets`, `--video-with-secrets`, or `with_secrets: true` in the file of steps. A password field shows dots.

**One part of a run.** `Page.Screencast` records from `Start` to `Stop`, into a file or as pictures for your own program:

```go
cast := page.Screencast()
if err := cast.Start(ctx, saltimbanque.VideoFile("pay.mp4")); err != nil {
	return err
}
return errors.Join(checkout(ctx, page), cast.Stop(ctx))
```

`OnFrame(fn)` calls `fn` with a JPEG each time when the page looks different, for a live view.

**Other kinds of files.** With the program [ffmpeg](https://ffmpeg.org) on the machine, `Export` turns a finished video into H.264, which plays everywhere, into webm, or into a GIF for a pull request:

```go
err := page.Video().Export(ctx, "checkout.gif",
	saltimbanque.ExportSpeed(2), saltimbanque.ExportWidth(800), saltimbanque.ExportRange(0, 20*time.Second))
```

`saltimbanque run --video shop.gif` and `steps.Options.VideoFormat` do the same, and `VideoFormat("webm")` makes `SaveAs` and `Screencast.Stop` write webm. saltimbanque looks for ffmpeg in `PATH`, or at the path in `SALTIMBANQUE_FFMPEG`, and does not bring it along: builds with H.264 have a license of their own. A long GIF takes no more memory than a short one, about 100 MB, but many bytes: 8 MB for ten seconds of a page that scrolls. It runs after the recording, once at a time, so it takes nothing from the browser while it works. It converts each file only when somebody saves it.

## A video that explains

For a demo or a bug report, show people what happens. Each action takes half a second longer then, so leave it out of tests that have to be fast.

```go
page, err := browser.NewPage(ctx, saltimbanque.RecordVideo(saltimbanque.VideoActions(saltimbanque.ActionStyle{
	Highlight: "outline: 3px solid orange",
})))
if err != nil {
	return err
}
cast := page.Screencast()
if err := cast.ShowChapter(ctx, "Pay by card", "from the cart to the receipt", 0); err != nil {
	return err
}
hint, err := cast.ShowOverlay(ctx, `<p style="position: absolute; bottom: 1em; width: 100%; text-align: center">A test card</p>`, 0)
if err != nil {
	return err
}
defer hint.Stop()
return checkout(ctx, page)
```

- `VideoActions` moves a cursor to each element and says what comes: the action and its locator, never what it types. `Screencast.ShowActions` does the same for a part of a run, and without a recording.
- `ShowChapter` shows a title and returns when it is gone. `ShowOverlay` puts your own HTML over the page. It stays when the page goes to another document, and the mouse goes through it.
- They are in screenshots too. `HideOverlays` hides them for a moment.

## Watch it live

`Headed` shows the window of the browser, and `SlowMo` waits after each action, so that you can follow it. `Page.BringToFront` shows another tab.

```go
browser, err := saltimbanque.Launch(ctx, saltimbanque.Headed(), saltimbanque.SlowMo(500*time.Millisecond))
```

## A PDF of the page

`Page.PDF` prints the page as the print dialog of a browser does. A PDF keeps its texts, and nothing can cover them, so it fails when the page holds a text of `AddSecrets`, and says in which element.
