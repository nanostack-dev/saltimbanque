# A browser on another machine

`Serve` starts a browser for each program that connects to it, and `Connect` gives such a browser to a program. From then on it is as one of `Launch`.

On the machine with the browsers:

```go
ln, err := net.Listen("tcp", "127.0.0.1:4444")
if err != nil {
	return err
}
server, err := saltimbanque.Serve(ln, saltimbanque.MaxClients(4))
if err != nil {
	return err
}
defer server.Close()
fmt.Println(server.Endpoint()) // ws://127.0.0.1:4444/ and a secret path
<-server.Done()
```

In the program:

```go
browser, err := saltimbanque.Connect(ctx, os.Getenv("BROWSER_ENDPOINT"))
if err != nil {
	return err
}
defer browser.Close()
```

## Who can reach it

**Whoever knows the endpoint controls a browser with the rights of the program that serves.** That is more than looking at pages: a browser opens `file:///etc/passwd`, writes files, and reaches every address that its machine reaches, those behind a firewall included. So:

- The endpoint has a random path, new for each server. Treat it as a password: no logs, no command lines, no repository.
- `Serve` listens only on an address of its own machine, such as 127.0.0.1. For any other one it wants `AllowHosts` with the names that clients use, so that nobody opens it by accident.
- To reach it from elsewhere, take an SSH tunnel: `ssh -L 4444:127.0.0.1:4444 build-machine`. Then nothing is open to the network.
- If it has to be open to a network, put a proxy with TLS in front of it and use `wss://`. Without TLS, everybody on the way can read the endpoint. `ConnectHeaders` carries what the proxy asks for.
- Requests of web pages are refused, and so are names that are not in `AllowHosts`.
- Run it as a user with few rights, or in a container.

## What is different

- **Addresses are those of the other machine.** `localhost` is over there. A test server here needs `ssh -R`, or an address that the other machine reaches.
- **Files travel.** Uploads with `File.Path`, folders too, are copied to the server, and downloads come back when you open or save them. Videos, traces and HAR files are written here.
- **Requests of `API` and of `Route.Fetch` come from here**, not from the server.
- `Proxy` and `ClientCertificates` of one context do not work, because their traffic goes through the program: give `Proxy` to `Serve`, and it holds for all. `Dialer` works only with `Launch`.
- Each action asks the browser some questions, so the distance between the machines adds to each.
- When the connection ends, the browser ends too, with all that it has. Every call fails with `ErrClosed`, which says why.

Keep the same version of saltimbanque on both sides: `Connect` refuses a server that it does not understand, and the browser is the one of the server. With `MaxClients` programs connected, the next one gets an error at once.

A browser with a debugging port that somebody else has started is another case: [docs/chromium.md](chromium.md).
