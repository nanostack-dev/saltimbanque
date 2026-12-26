# What only one browser has

Everything here hangs on `Chromium()` of a browser, a context, a page or a frame. With another browser it fails with `ErrUnsupported`, so a test that has to run everywhere stays away from it.

## The protocol of Chromium itself

For what the library does not have, a session speaks the [DevTools protocol](https://chromedevtools.github.io/devtools-protocol):

```go
session, err := page.Chromium().NewSession(ctx)
if err != nil {
	return err
}
session.On("Animation.animationCreated", func(_ string, params json.RawMessage) { fmt.Printf("%s\n", params) })
if err := session.Send(ctx, "Animation.enable", nil, nil); err != nil {
	return err
}
return session.Send(ctx, "Emulation.setCPUThrottlingRate", map[string]any{"rate": 4}, nil)
```

- Each session is alone: what one turns on, the library and other sessions do not hear. `Detach` turns it off again.
- The session of a page reaches the iframes in its process. An iframe of another site has a process of its own: take `Frame.Chromium().NewSession`.
- `Browser.Chromium().NewSession` speaks to the browser. It is refused with `Dialer` and `Proxy`, because it could open connections around them.
- `Next` waits for one event:

```go
on := func(fn func(json.RawMessage)) *saltimbanque.Listener {
	return session.On("Page.frameResized", func(_ string, params json.RawMessage) { fn(params) })
}
_, err := saltimbanque.Next(ctx, on, func(ctx context.Context) error { return page.SetViewport(ctx, 800, 600) }, nil)
```

A session can do all that the browser can, files of the machine included. Do not hand it to code that you would not let run on that machine.

## A Chromium that runs already

Start Chromium with `--remote-debugging-port=9222` and a `--user-data-dir` of its own, then:

```go
browser, err := saltimbanque.ConnectChromium(ctx, "http://127.0.0.1:9222", saltimbanque.ChromiumConnect{Local: true})
if err != nil {
	return err
}
defer browser.Close() // the browser goes on
for _, page := range browser.Contexts()[0].Pages() {
	fmt.Println(page.URL())
}
```

- `Contexts()[0]` is that of the profile, with the open pages. `NewContext` makes others beside it, which go away with the connection.
- `Local` says that the browser sees the files of this machine. Downloads need it.
- `Untouched` leaves dark mode and the like, and the downloads of the profile, alone. Take it for the browser of a person.
- A dialog that no `OnDialog` answers is dismissed at once, as always, and that holds for the ones that a person would answer too.
- Other programs can use the same browser at the same time, and all see the same pages. For a browser of its own for each program, take [Serve](remote.md).

The port has no password, and whoever reaches it controls the browser with all its logins. Keep it on 127.0.0.1. Every program of the machine reaches it there.

## Which code a page uses, in Chromium

```go
if err := page.Chromium().StartCoverage(ctx, saltimbanque.CoverageOptions{}); err != nil {
	return err
}
if _, err := page.Goto(ctx, "/"); err != nil {
	return err
}
used, err := page.Chromium().StopCoverage(ctx)
if err != nil {
	return err
}
for _, sheet := range used.CSS {
	n := 0
	for _, part := range sheet.Used {
		n += part.End - part.Start
	}
	fmt.Printf("%s: %d of %d bytes\n", sheet.URL, n, len(sheet.Text))
}
```

`used.JS` as JSON is the format of V8, which `v8-to-istanbul` and the like read. The browser forgets what a page has used when the page is left, so stop before that.

## A performance trace of Chromium

`Browser.Chromium().StartTracing` and `StopTracing` record what the browser does in each millisecond. The file opens in the panel "Performance" of the developer tools of Chrome. For the steps of a test, see [the other traces](recording.md). The texts of `AddSecrets` are covered in it, and with a secret it has no pictures.

## Tools that a page offers to agents, in Chromium

A page can offer tools through [WebMCP](https://webmachinelearning.github.io/webmcp). Start Chromium with `WithChromium(ChromiumOptions{Args: []string{"--enable-features=WebMCP"}})`, then test them as an agent would use them:

```go
tools, err := page.Chromium().WebMCP().Tools(ctx)
if err != nil {
	return err
}
for _, tool := range tools {
	fmt.Println(tool.Name, tool.Description)
}
var cart struct{ Total float64 }
return page.Chromium().WebMCP().Call(ctx, "add_to_cart", map[string]any{"product": 7}, &cart)
```

A frame has its own tools: `Frame.Chromium().WebMCP()`. Names, descriptions and answers come from the page, so an agent must not take them for instructions of its user.
