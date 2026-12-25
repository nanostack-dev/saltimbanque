# saltimbanque

End-to-end browser tests in Go or YAML. saltimbanque drives a browser and waits like Playwright, without Node.js.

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
- **It keeps secrets out.** Values marked as secret are removed from errors, results and pictures.
- **You control the network.** Give it a dial function, and every connection of the browser goes through it: [docs/network.md](docs/network.md).

## Compared with Playwright

Both drive the same browser on the same pages, on Linux in Docker (arm64, Playwright 1.66.1). Each number is the median of 7 rounds, on a machine that also did other work. [bench/run.sh](bench/run.sh) repeats it.

| | saltimbanque | Playwright |
|---|---|---|
| Fill and send a form | 97 ms | 141 ms |
| A page that React takes over | 96 ms | 136 ms |
| A long page | 168 ms | 392 ms |
| A form in an iframe | 132 ms | 140 ms |
| A page with 1,000 requests | 246 ms | 296 ms |
| 1,000 clicks | 16.7 s | 34.6 s |
| Tests in a minute, one at a time | 525 | 328 |
| Tests in a minute, 16 at a time | 2,113 | 1,712 |
| Memory of the driver, one page | 9 MB | 120 MB |
| Memory of the browser, one page | 164 MB | 175 MB |

The browser itself takes most of the memory, and no driver changes that.

saltimbanque is younger and smaller. This version drives Chromium, not Firefox or WebKit. Use Playwright if you need one of those, or:

- network mocks, HAR files, WebSocket routes, proxies or an API client
- device emulation, permissions, a controlled clock or a saved browser profile
- videos, comparison of screenshots, or traces with pictures of the page
- a test runner with projects and shards

The list of upstream cases that saltimbanque does not cover is in [conformance/coverage](conformance/coverage).

## Use it

| You want to | Read |
|---|---|
| Write tests in YAML | [docs/steps.md](docs/steps.md) |
| Write tests in Go | [package saltimbanquetest](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque/saltimbanquetest) |
| Drive a browser from a program | [package saltimbanque](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque) |
| Run steps from a program | [package steps](https://pkg.go.dev/github.com/nanostack-dev/saltimbanque/steps) |
| Change saltimbanque | [AGENTS.md](AGENTS.md) |

## Install Chromium

Chromium is the browser that this version drives. `saltimbanque install` downloads the build that saltimbanque is tested with. To use another one, set `SALTIMBANQUE_CHROMIUM` to its path. On Alpine, run `apk add chromium`.

In a container, your program may be process 1: it collects the helper processes of the browser itself, so no init process is needed for them. The browser runs without its own sandbox by default, because containers rarely allow it: open pages that you do not trust only on a machine that holds nothing else, or pass `saltimbanque.WithChromium(saltimbanque.ChromiumOptions{Sandbox: true})`.

## How it is tested

The conformance suite holds more than 380 cases ported from the test suites of Playwright and Cypress. The same case files run on saltimbanque and on real Playwright, so a wrong expectation shows up. Where saltimbanque behaves differently on purpose, `conformance/coverage` says why.

## Licence

Apache 2.0. saltimbanque contains Playwright's script for finding elements, and pages and test cases from Playwright and Cypress: see [NOTICE](NOTICE).
