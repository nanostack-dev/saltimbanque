# Your first test

We write a test that signs in to a small practice shop and puts something in the cart. It takes about five minutes. You need Go 1.26 or later, and no knowledge of browsers.

At the end, the run looks like this:

```
shop.yaml
  ok     1  goto /saltimbanque/try/  (0.1s)
  ok     2  fill textbox "Email"  (0.0s)
  ok     3  fill textbox "Password"  (0.0s)
  ok     4  click button "Sign in"  (0.1s)
  ok     5  expect heading "Welcome back"  (0.8s)
  ok     6  click button "Add to cart"  (0.1s)
  ok     7  expect status  (0.5s)
PASSED: 7 of 7 steps passed, 1.6s
```

## Install

```bash
go install github.com/nanostack-dev/saltimbanque/cmd/saltimbanque@latest
saltimbanque install
```

The second command downloads the browser, once. If your shell does not find `saltimbanque`, add the directory `$(go env GOPATH)/bin` to your `PATH`.

## Write the test

First, open the [practice shop](https://nanostack-dev.github.io/saltimbanque/try/) and sign in by hand. The page says which password it takes. Notice that it answers slowly, as real sites do.

Now save this as `shop.yaml`:

```yaml
base_url: https://nanostack-dev.github.io
inputs: [password]
steps:
  - goto: /saltimbanque/try/
  - fill: textbox "Email"
    value: ada@example.com
  - fill: textbox "Password"
    value: "{{password}}"
  - click: button "Sign in"
  - expect: heading "Welcome back"
  - click: button "Add to cart"
  - expect: status
    contains: 1 item
```

Each step names an element as a person would: by what it is and what it says.

## Run it

Put the password into an environment variable, then run the file:

```bash
export SHOP_PASSWORD=somersault
saltimbanque run shop.yaml --secret-env password=SHOP_PASSWORD
```

Notice the time of step 5. The shop took most of a second to answer, and the test waited for it. You wrote no pause.

## See it fail

A test is only worth something if it fails when it should. Change the last line to `contains: 2 items` and run it again, with a directory for pictures:

```bash
saltimbanque run shop.yaml --secret-env password=SHOP_PASSWORD --out results
```

After five seconds the last step gives up:

```
  FAIL   7  expect status  (5.0s)
            expect to contain text: found "1 item", expected "2 items"; gave up after 5s, the default limit of expect
  screenshot failure: results/07-failure.png
```

It says what was there and what you expected. The picture shows the page at that moment. The password is in neither.

## The same test in Go

If you write Go, the test can stand beside your others. In a module of your own, run `go get github.com/nanostack-dev/saltimbanque`, and save this as `shop_test.go`:

```go
package shop

import (
	"testing"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/saltimbanquetest"
)

func TestCart(t *testing.T) {
	p := saltimbanquetest.New(t)
	p.Goto("https://nanostack-dev.github.io/saltimbanque/try/")
	p.GetByLabel("Email").Fill("ada@example.com")
	p.GetByLabel("Password").Fill("somersault", saltimbanque.Secret())
	p.GetByRole("button", saltimbanque.Name("Sign in")).Click()
	p.GetByRole("button", saltimbanque.Name("Add to cart")).Click()
	p.Expect(p.GetByRole("status")).ToHaveText("1 item")
}
```

Run it with `go test`. Notice that nothing checks "Welcome back" here: the click on “Add to cart” waits until the button is there.

You have a test that signs in, waits by itself and says what is wrong. Next, write one for your own site: [Browser tests in YAML](steps.md) has every step and check, and [Tests in Go](testing.md) covers pictures, expected files and CI.
