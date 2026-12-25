# Design of saltimbanque v0.1

Agreed before the first implementation, 2026-12-24. This is a snapshot: the code and its tests are the truth.

```
 Go test / program        YAML step file
        |                      |
   saltimbanque API  <-----------  steps
        |
  actions + expectations      (Go: decide, retry, report)
        |
  frames, worlds, navigation  (Go: one ordered dispatcher)
        |            \
  internal/cdp        internal/injected   (JS in an isolated world: find, check, guard the click)
        |                                     = Playwright's injected script + our adapter
  Chromium over a pipe  --->  internal/egress (optional: every connection goes through your dialer)
```

## Goals

1. As reliable as Playwright on goto, click, fill, press, select, check, hover, upload, expect, iframes, shadow DOM, popups, dialogs, downloads, screenshots. Measured, not claimed.
2. Lighter: no Node.js, one yaml dependency, no recording by default.
3. API that a Playwright user can read at once, in idiomatic Go.
4. A YAML step list with the same behaviour, checked before a browser starts.

Not goals for v0.1: Firefox and WebKit, tracing, video, network mocks, a test runner.

## Decisions

| Topic | Decision | Why |
|---|---|---|
| Finding elements | Embed Playwright 1.66.1's injected script, minified, behind our own small adapter | 60 of 60 locators gave the same elements; a rewrite of roles and accessible names would be 1,400 lines of spec edge cases |
| Transport | Own client over `--remote-debugging-pipe` | No port to attack, no websocket dependency |
| Order | One reader goroutine applies all state changes in message order; handlers never block; writes go through a queue | A Go goroutine woken by a reply races with later events |
| Waiting | Poll inside the page on animation frames in bounded slices, re-resolve from Go | Playwright sleeps up to 500 ms between looks |
| Click proof | Press again only when our own guard swallowed the gesture | Any other repeat closes menus and submits twice |
| Fill proof | The target must hold focus before text is sent, and after | Otherwise a password can land in another field |
| Out-of-process iframes | Map points through the iframe's content quad | Playwright misses borders, padding and transforms |
| Strictness | Playwright's count, but an ambiguity must last 300 ms | Two views overlap during a route change |
| Network policy | A loopback proxy that dials through the caller's function | Request interception misses WebSockets and redirects |
| Evidence | Nothing recorded while steps pass | Tracing doubled the time of 200 actions |
