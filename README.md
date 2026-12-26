<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo/lockup-animated-dark.svg">
    <img src="assets/logo/lockup-animated.svg" alt="saltimbanque" width="560">
  </picture>
</h1>

End-to-end browser tests in Go or YAML, without Node.js. saltimbanque waits like Playwright, and proves that each click reached its element.

[Your first test](https://nanostack-dev.github.io/saltimbanque/docs/start/) | [Guides](https://nanostack-dev.github.io/saltimbanque/docs/) | [Go reference](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque) | [Compared with Playwright](#compared-with-playwright)

```yaml
# login.yaml
base_url: https://shop.example.com
inputs: [email, password]
steps:
  - goto: /login
  - fill: textbox "Email"
    value: "{{email}}"
  - fill: {label: Password}
    value: "{{password}}"
  - click: button "Sign in"
  - expect: heading "Welcome back"
```

```bash
go install github.com/nanostack-dev/saltimbanque/cmd/saltimbanque@latest
saltimbanque install
saltimbanque run login.yaml --input email=ada@example.com --secret-env password=SHOP_PASSWORD
```

The same test in Go:

```go
func TestLogin(t *testing.T) {
	p := saltimbanquetest.New(t)
	p.Goto("https://shop.example.com/login")
	p.GetByLabel("Email").Fill("ada@example.com")
	p.GetByLabel("Password").Fill(os.Getenv("SHOP_PASSWORD"), saltimbanque.Secret())
	p.GetByRole("button", saltimbanque.Name("Sign in")).Click()
	p.Expect(p.GetByRole("heading", saltimbanque.Name("Welcome back"))).ToBeVisible()
}
```

`saltimbanquetest.Main` signs in once for all tests of a package, and sets the address of the site and other options in one place.

## What it does for you

- **It waits.** Every action waits until the element is there, visible, enabled, at rest and not covered. An expectation repeats until it holds. There are no sleeps to write.
- **It proves each click.** saltimbanque checks in the page that the press reached the element. If the element moves away while the button is down, it finishes the click where the element went.
- **It never types into the wrong field.** Text goes out only while the target holds the focus.
- **It waits for React.** On a server-rendered page, a click that arrives before React has taken over is lost. saltimbanque waits for that moment.
- **It says what went wrong.** An error names the element, what is in the way and what looks similar.
- **It keeps secrets out.** Values marked as secret are removed from errors, results, pictures and traces.
- **You control the network.** Give it a dial function, and every connection of the browser goes through it: [docs/network.md](docs/network.md).

## Use it

| You want to | Read |
|---|---|
| Learn it in five minutes | [docs/start.md](docs/start.md) |
| Write tests in YAML | [docs/steps.md](docs/steps.md) |
| Write tests in Go | [docs/testing.md](docs/testing.md), [package saltimbanquetest](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque/saltimbanquetest) |
| See what happened in a run | [docs/recording.md](docs/recording.md) |
| Use a browser of another machine | [docs/remote.md](docs/remote.md) |
| Decide what the browser may reach, and play the server | [docs/network.md](docs/network.md) |
| Use what only one browser has: its raw protocol, code coverage | [docs/chromium.md](docs/chromium.md) |
| Drive a browser from a program | [package saltimbanque](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque) |
| Run steps from a program | [package steps](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque/steps) |
| Change saltimbanque | [AGENTS.md](AGENTS.md) |

## Install Chromium

Chromium is the browser that this version drives. `saltimbanque install` downloads the build that saltimbanque is tested with. `saltimbanque install --headed` downloads the full Chromium of the same version beside it: it has a window, for the option `Headed`, and extensions. Without an installed one, saltimbanque takes a Chromium or Chrome that it finds on the machine, of another version than the tested one. To use a browser of your choice, set `SALTIMBANQUE_CHROMIUM` to its path. On Alpine, run `apk add chromium`.

In a container, your program may be process 1: it collects the helper processes of the browser itself, so no init process is needed for them. The browser runs without its own sandbox by default, because containers rarely allow it: open pages that you do not trust only on a machine that holds nothing else, or pass `saltimbanque.WithChromium(saltimbanque.ChromiumOptions{Sandbox: true})`.

## Compared with Playwright

Both drive the same browser on the same pages, on Linux in Docker (arm64, Playwright 1.66.1). Each number is the median of 5 rounds, on a machine that also did other work. [bench/run.sh](bench/run.sh) repeats it.

| | saltimbanque | Playwright |
|---|---|---|
| 1,000 clicks | 16.7 s | 42.8 s |
| A page that React takes over | 82 ms | 113 ms |
| Tests in a minute, 16 at a time | 3,459 | 2,488 |
| Memory of the driver, one page | 10 MB | 121 MB |

<details>
<summary>All measurements</summary>

| | saltimbanque | Playwright |
|---|---|---|
| Fill and send a form | 85 ms | 118 ms |
| A long page | 141 ms | 316 ms |
| A form in an iframe | 115 ms | 110 ms |
| A page with 1,000 requests | 214 ms | 280 ms |
| Tests in a minute, one at a time | 621 | 449 |
| Memory of the browser, one page | 184 MB | 190 MB |

</details>

The browser itself takes most of the memory, and no driver changes that.

The Go API has the ideas and most of the names of Playwright 1.66: locators, actions with mouse, keyboard and touch, assertions on elements, pictures and accessible content, routes, HAR files, WebSockets, an HTTP client, phones, clock, storage, passkeys, workers and extensions. It records traces for the viewer of Playwright, videos and PDF files, and it drives a browser of another machine or one that runs already.

Use Playwright if you need one of these. saltimbanque does not have them:

- Firefox or WebKit.
- Electron and Android.
- A test runner with projects, shards and retries, a recorder that writes tests, and an inspector. Tests in Go run with `go test`.
- A proxy or client certificates for one context of a browser on another machine. For the whole browser, the server sets the proxy.

What it leaves out or does in another way, case by case, is in [conformance/coverage](conformance/coverage).

## How it is tested

The conformance suite holds more than 1,000 cases. Over 900 of them are ported from the test suites of Playwright and Cypress. The same case files run on saltimbanque and on real Playwright, so a wrong expectation shows up. Where saltimbanque behaves differently on purpose, `conformance/coverage` says why.

All tests run on Linux and macOS. On Windows, saltimbanque is only built.

## Licence

Apache 2.0. saltimbanque contains Playwright's script for finding elements, and pages and test cases from Playwright and Cypress: see [NOTICE](NOTICE).
