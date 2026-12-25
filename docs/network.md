# Control the network of the browser

`saltimbanque.Dialer` gives you every connection of the browser: pages, redirects, iframes, `fetch`, workers, WebSockets and downloads. Use it to allow only some addresses, or to reach a network that only your program can reach.

```
page --> browser --> proxy on 127.0.0.1 --> your dial function --> server
```

`Launch` starts the proxy inside your program, on a random port, and `Close` ends it. Without the option there is no proxy.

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
| A connection | The response of the server, unchanged | A tunnel; the proxy does not look inside |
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
| Calls that wait for a function of `OnConsole` and the like | 1,000 or 4 MiB for each page, 64 KiB for one text | Dropped; a message of its own, or the log, tells how many |

Nothing here limits the processor time, the memory of the browser or the size of its profile on the disk. Use a container for that. When your program is process 1 of the container, saltimbanque collects the helper processes of the browser itself, so it needs no init process for them.

## Contexts are not enough between customers

Each context has its own cookies, cache, storage and downloads. The clipboard is the exception: there is one for the whole browser. What a page copies stays there after its context is closed, and a page of any other context gets it when somebody pastes. So start one browser for each customer, and do not let two tests that copy and paste share a browser.

## Limits of this protection

The proxy controls a browser that behaves. It is not a sandbox.

- **Compromised browser.** Code that breaks out of the browser can open its own connections. Only the operating system can stop that: a network namespace, a firewall or a separate machine that can reach nothing else.
- **Other programs on the machine.** The proxy has no password, because a password costs too much, see below. While the browser runs, another local program that finds the port can send requests through your function. It gets what your function allows and nothing more. On Linux the proxy refuses programs of other users; on macOS and Windows it cannot tell. Do not run untrusted programs beside the browser if your function reaches a private network.
- **DNS.** The browser never looks up a name itself while the option is on; your function does. This includes the names that a page gives to `RTCPeerConnection`, also those that end in `.local`.
- **UDP.** `Launch` switches off QUIC and UDP for WebRTC, so all data goes as TCP through the proxy.
- **Invalid addresses.** An `http://` address with a broken escape, such as `/%zz`, gets status 400 from the proxy. HTTPS is not affected.

## With Chromium

- A password on the proxy would make Chromium turn off its cache and pause every request.
- When a page uses `RTCPeerConnection`, Chromium joins the group of multicast DNS, and the system tells that to the local network with an IGMP packet. The packet holds nothing from the page. A firewall can stop it.
