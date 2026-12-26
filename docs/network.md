# Control the network of the browser

`saltimbanque.Dialer` gives you every connection of the browser: pages, redirects, iframes, `fetch`, workers, WebSockets and downloads. Use it to allow only some addresses, or to reach a network that only your program can reach.

```
page --> browser --> proxy on 127.0.0.1 --> your dial function --> server
```

`Launch` starts the proxy inside your program, on a random port, and `Close` ends it. Without the option there is no proxy.

`BrowserContext.API`, `Page.API` and `Route.Fetch` send requests from your program, without the browser. Their connections go through the same function. A client of `NewAPI` belongs to no browser and takes the option `Dialer` itself. No client looks at `HTTP_PROXY` and the like.

## Go through a proxy

`saltimbanque.Proxy` sends the traffic through an HTTP, HTTPS or SOCKS5 proxy. It works for the browser, for one context or page, and for `NewAPI`. The proxy of a context replaces that of the browser.

```go
page, err := browser.NewPage(ctx, saltimbanque.Proxy(saltimbanque.ProxyServer{
	URL: "http://proxy.shop.example:3128", Username: "ci", Password: password,
	Bypass: []string{".internal.example", "10.0.0.0/8"},
}))
```

```
page --> browser --> proxy on 127.0.0.1 --> your dial function --> your proxy --> server
                                        \-> your dial function --> server, for Bypass
```

- saltimbanque speaks to your proxy itself. The browser never gets the password, and the password is hidden in errors and traces.
- With a `Dialer`, your function opens the connections to the proxy, and those that `Bypass` keeps away from it. The function sees the address of the proxy then, not those of the servers behind it: decide there which servers a page may reach.
- Without `Bypass` everything goes to the proxy, `localhost` too. An entry is `shop.test` for one host, `.shop.test` for all below it, `*` for all hosts, or a network such as `10.0.0.0/8`, which fits addresses in numbers only. `shop.test:8080` fits one port.
- The proxy looks up the names of the servers.
- A context with a proxy, in a browser without `Proxy` or `Dialer`, does not cover UDP of WebRTC or the names that a page gives to `RTCPeerConnection`. Give the option to `Launch` when that matters.

## Log in to a server

`saltimbanque.Credentials` answers a server that asks for a name and a password with status 401. `BrowserContext.SetCredentials` changes them later.

```go
page, err := browser.NewPage(ctx, saltimbanque.Credentials(saltimbanque.HTTPCredentials{
	Username: "ada", Password: password, Origin: "https://staging.shop.example",
}))
```

- They need an `Origin`. `AnyOrigin: true` gives the password to every server that asks, those of advertisements too.
- Each server gets the login once for a request. When it is wrong, the page sees the answer of the server.
- Requests to the origin stop for a moment, until your program has seen them. Other requests are as fast as before, and the cache stays on.
- `Always: true` is for `Page.API` and `NewAPI`: it sends the login before the server asks.
- A shared worker loads its script with the login, but gets none for what it asks for itself.

## Show a client certificate

Some servers let in only clients with a certificate. `saltimbanque.ClientCertificates` has one for each such server, for a page and its `API`, or for `NewAPI`:

```go
page, err := browser.NewPage(ctx, saltimbanque.ClientCertificates(saltimbanque.ClientCertificate{
	Origin: "https://bank.example", Cert: cert, Key: key,
}))
```

```text
page --> browser --TLS--> proxy on 127.0.0.1 --TLS with the certificate--> server
```

- The TLS connections of this context end in the proxy, inside your program. The browser never gets the key.
- So the proxy checks the certificates of all servers, with those that your computer trusts. When it refuses one, `Goto` says why. `IgnoreHTTPSErrors` turns the check off.
- `Response.TLS` tells of the certificate of the server. HTTP/2 stays HTTP/2.
- A certificate goes only to its `Origin`, and only when the server asks. A redirect does not take it along.
- The `Dialer` and the `Proxy` stay on the way.
- `Cert` and `Key` are PEM. For a `.p12` or `.pfx` file: `openssl pkcs12 -in client.p12 -nodes -out client.pem`, and give the content as both.

## Record and play the answers of a server

`Tracing.StartHAR` writes the requests of a context with their answers to a HAR file, and `RouteFromHAR` answers from it. So a test needs no server, or only the one that it is about.

```go
_, err := page.RouteFromHAR(ctx, "testdata/shop.har", saltimbanque.HARMatch("**/api/**"))
```

In a test, the same line makes the file. Run it once with `SALTIMBANQUE_UPDATE=1`:

```go
p := saltimbanquetest.New(t)
p.RouteFromHAR("testdata/shop.har", saltimbanque.HARMatch("**/api/**"))
p.Goto("https://shop.example")
```

- An entry answers a request with the same method and address, and for a POST with the same body. When several fit, the one with the most equal headers does.
- What is not in the file fails. `HARFallback` lets it go on to the server.
- A path that ends in `.zip` gives one archive. `HARBodies("attach")` puts each content into a file beside the recording.
- A HAR file has the cookies and tokens of the requests. `AddSecrets` and the option `Secret` keep theirs out: `***` stands in their place, and still fits when it is played. A content that is no text, no picture and no font is left out then, and the file says so.
- The messages of a WebSocket are in its entry, or with `HARBodies("attach")` in a file with one message on each line. `RouteFromHAR` does not play them: that takes a `RouteWebSocket`.
- Playwright and the tools of browsers read the files, and saltimbanque reads theirs.
- `steps.Options.HAR` takes the file of a run of steps.

## Listen to WebSockets, and play their server

`OnWebSocket` tells of each connection of a page, its iframes and its workers. A shared worker and a service worker belong to no page, so nobody hears of theirs.

```go
page.OnWebSocket(func(s *saltimbanque.WebSocket) {
	s.OnSent(func(m saltimbanque.WebSocketMessage) { fmt.Println("to", s.URL(), m.Text()) })
	s.OnReceived(func(m saltimbanque.WebSocketMessage) { fmt.Println("from", s.URL(), m.Text()) })
})
```

`RouteWebSocket` plays the server, or stands between the page and the server:

```go
_, err := page.RouteWebSocket(ctx, "wss://chat.test/**", func(r *saltimbanque.WebSocketRoute) {
	server := r.ConnectToServer() // without it there is no server
	r.HandleMessage(func(m saltimbanque.WebSocketMessage) {
		if m.Text() == "ping" {
			r.SendText("pong")
			return
		}
		server.Send(m)
	})
})
```

- Add the route before the page connects. Connections of workers go to the server without one.
- Messages for which there is no `HandleMessage` pass by themselves, and so does the end.
- `ConnectToServer` is a connection of the page, so it takes the way of all its requests: the proxy, the `Dialer` and `AllowedHosts`.
- `OnWebSocket` does not hear of a connection that has a route and no server.

## Allow only some hosts

```go
allowed := map[string]bool{"shop.example:443": true, "cdn.shop.example:443": true}

browser, err := saltimbanque.Launch(ctx, saltimbanque.Dialer(
	func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !allowed[addr] {
			return nil, fmt.Errorf("%w: %s", saltimbanque.ErrBlocked, addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}))
```

`addr` is the host and port that the page asked for, before name resolution. The function sees no path and, for HTTPS, no content.

## Keep pages away from private addresses

A public name can lead to a private address, so check the address after name resolution. `net.Dialer` calls `Control` with the address it is about to use.

```go
d := net.Dialer{Control: func(network, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := to.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return fmt.Errorf("%w: %s", saltimbanque.ErrBlocked, ip)
	}
	return nil
}}
browser, err := saltimbanque.Launch(ctx, saltimbanque.Dialer(d.DialContext))
```

`IsPrivate` does not know every special range. Add those of your network, for example `100.64.0.0/10`.

## What a page sees

| Your function returns | `http://` | `https://` and WebSockets |
|---|---|---|
| A connection | The response of the server, unchanged | A tunnel; the proxy looks inside only with `ClientCertificates` |
| An error that wraps `ErrBlocked` | Status 403 and a text that names the host | The connection fails |
| Another error | The connection fails | The connection fails |

`Goto` returns an error that matches `ErrBlocked` when the document, or the last redirect to it, was refused. The page itself never learns the text of your error.

## Rules for the function

- It runs in several goroutines at once.
- It must return when its context ends. Otherwise `Close` waits 5 seconds and returns an error.
- The connection must not depend on the context after the function has returned.
- The browser keeps connections open and uses them again. A new rule applies to new connections only.
- If the connection has a `CloseWrite` method, the proxy uses it to pass on the end of one direction.

## What a page can use up

These limits hold with and without the `Dialer` option.

| What | Limit | Above it |
|---|---|---|
| Downloads that no `Download` call waits for | None, or the limits below with the `AcceptDownloads` option | Refused; the `Failure` of what `Page.OnDownload` gets says so |
| One download | 256 MiB, or the `MaxDownload` option | Cancelled; the error of the download says so |
| All files of a context | 4 times the limit of one | Cancelled in the same way |
| Open pages of a context | 50 | New popups are closed at once |
| A picture, and the viewport | 25 million pixels | An error, before the browser draws |
| An answer of the browser, such as the result of `Evaluate` | 140 MiB | An error |
| Content of responses, while a call or a function can ask for it | 20 MiB for each renderer, or the `KeepBodies` option | The oldest is forgotten; the error of `Response.Body` says so |
| The body of a request | 8 MiB | `Request.Body` is nil |
| An answer to `API` and `Route.Fetch`, without its compression | 100 MiB | An error |
| Calls that wait for a function of `OnConsole` and the like | 1,000 or 4 MiB for each page, 64 KiB for one text | Dropped; a message of its own, or the log, tells how many |

Nothing here limits the processor time, the memory of the browser or the size of its profile on the disk. Use a container for that. When your program is process 1 of the container, saltimbanque collects the helper processes of the browser itself, so it needs no init process for them.

## Contexts are not enough between customers

Each context has its own cookies, cache, storage and downloads. The clipboard is the exception: there is one for the whole browser. What a page copies stays there after its context is closed, and a page of any other context gets it when somebody pastes. So start one browser for each customer, and do not let two tests that copy and paste share a browser. A browser with a window has the clipboard of the machine: there, no page gets the permission `clipboard-read`.

## Limits of this protection

The proxy controls a browser that behaves. It is not a sandbox.

- **Compromised browser.** Code that breaks out of the browser can open its own connections. Only the operating system can stop that: a network namespace, a firewall or a separate machine that can reach nothing else.
- **Other programs on the machine.** The proxy has no password, because a password costs too much, see below. While the browser runs, another local program that finds the port can send requests through your function. It gets what your function allows and nothing more. On Linux the proxy refuses programs of other users; on macOS and Windows it cannot tell. Do not run untrusted programs beside the browser if your function reaches a private network.
- **DNS.** The browser never looks up a name itself while the option is on; your function does. This includes the names that a page gives to `RTCPeerConnection`, also those that end in `.local`.
- **Your own proxy.** With the option `Proxy`, your function sees the address of that proxy in place of the servers behind it.
- **UDP.** `Launch` switches off QUIC and UDP for WebRTC, so all data goes as TCP through the proxy.
- **Invalid addresses.** An `http://` address with a broken escape, such as `/%zz`, gets status 400 from the proxy. HTTPS is not affected.

## With Chromium

- A password on the proxy would make Chromium turn off its cache and pause every request.
- When a page uses `RTCPeerConnection`, Chromium joins the group of multicast DNS, and the system tells that to the local network with an IGMP packet. The packet holds nothing from the page. A firewall can stop it.
