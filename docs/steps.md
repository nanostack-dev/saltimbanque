# Browser tests in YAML

A step file says what a person does in a web page and what they must see then. saltimbanque opens a browser, does the steps in order and stops at the first one that fails. You need no code.

```yaml
base_url: https://shop.example
inputs: [password]
steps:
  - goto: /login
  - fill: textbox "Email"
    value: ada@example.com
  - fill: {label: Password}
    value: "{{password}}"
  - click: button "Sign in"
  - expect: heading "Welcome, Ada"
```

## Run your first file

Save the example as `login.yaml` with an address and texts of your own site. Then:

```
go install github.com/nanostack-dev/saltimbanque/cmd/saltimbanque@latest
saltimbanque install
saltimbanque check login.yaml
saltimbanque run login.yaml --secret-env password=SHOP_PASSWORD
```

- `install` downloads the browser, once.
- `check` finds mistakes in the file without a browser.
- `run` does the steps. Here it takes `{{password}}` from the environment variable `SHOP_PASSWORD`. For a value that is not secret write `--input email=ada@example.com`. `--headed` shows the browser (`saltimbanque install --headed` downloads one that has a window), `--browser` with a name chooses it, `--out results` saves the pictures and a picture of the failure, `--trace shop.zip` records each step for a viewer, and `--video shop.mp4` films the page: see [A video of the run](#a-video-of-the-run) and [recording.md](recording.md).

A failure names the step, what was on the page and what you expected:

```
  ok     5  expect heading "Welcome, Ada"  (0.0s)
  FAIL   6  expect status  (0.5s)
            expect to contain text: found "2 items", expected "3 items"; gave up after 500ms, the timeout_ms of this step
```

To get completion in your editor, put this line at the top of the file:

```
# yaml-language-server: $schema=https://raw.githubusercontent.com/nanostack-dev/saltimbanque/main/schema/steps.schema.json
```

## How a step is written

Each step starts with `- ` and a verb. The verb holds the element. The options stand below it, in line with the verb:

```yaml
steps:
  - goto: https://shop.example
  - click: button "Delete"
    within: row "Invoice 42"
    dialog: accept
    timeout_ms: 10000
```

Three options fit every step:

- `name`: a label for the report.
- `timeout_ms`: how long the step may take, in milliseconds. Without it a step has 30 seconds and `expect` has 5.
- `page`: the page that the step uses, see [New pages](#dialogs-new-pages-and-downloads).

You never write a pause. A step waits until its element is there, visible, enabled, at rest and not covered. `expect` waits until the page is as you say.

## Name an element

**By role and name.** Write what the element is, and its name in double quotes: `button "Sign in"`, `link "Help"`, `heading "Welcome"`, `textbox "Email"`, `checkbox "I agree"`, `combobox "Country"`, `row "Invoice 42"`. The name is what a screen reader says, most often the text you see. A role alone matches any name: `status`.

**By something else.** Write one of these keys in `{ }`:

| Key | Finds | Example |
|---|---|---|
| `label` | A field by its label | `{label: Password}` |
| `placeholder` | A field by the grey text inside it | `{placeholder: Search}` |
| `text` | An element by its text | `{text: Out of stock}` |
| `alt` | An image by its description | `{alt: Company logo}` |
| `title` | An element by its `title`, or an iframe | `{title: Secure payment}` |
| `testid` | The attribute `data-testid` | `{testid: total}` |
| `css` | A CSS selector, when nothing else works | `{css: ".cart > li"}` |
| `role` | A role, together with `name` | `{role: button, name: Save}` |

These keys can stand beside them:

| Key | Meaning | Example |
|---|---|---|
| `exact: false` | A part of the text is enough, in any case. Without it the whole text must be equal. | `{text: out of, exact: false}` |
| `has_text` | Only an element that contains this text, in any case | `{role: row, has_text: Ada}` |
| `nth` | One of several: 0 is the first, -1 the last | `{role: listitem, nth: 0}` |

For a pattern write `matches` inside the text: `{role: link, name: {matches: '^Order \d+$'}}`. A pattern also finds a whole word: `{role: row, has_text: Ada}` finds the row of Canada too, and `{role: row, has_text: {matches: '\bAda\b'}}` does not.

When several elements match, the step fails and lists them. Name the element better, or say where it is with `within`:

```yaml
steps:
  - goto: https://shop.example/users
  - click: button "Edit"
    within: {role: row, has_text: Ada}
```

An element inside an iframe needs `frame`. For an iframe inside an iframe write a list, the outer one first:

```yaml
steps:
  - goto: https://shop.example/pay
  - fill: textbox "Card number"
    value: "4242424242424242"
    frame: {title: Secure payment}
  - fill: textbox "CVC"
    value: "123"
    frame: [{title: Secure payment}, {css: "iframe[name=cvc]"}]
```

Good to know:

- A password field is a `textbox` too, and is counted with the others.
- A styled checkbox is often covered by its own label, and `check` says so. Click the label then: `click: {text: Newsletter}`, and check the state with `expect`.
- A `<label>` around a list also contains the texts of its options. Use `combobox "Country"` there.

## Do something

```yaml
base_url: https://shop.example
steps:
  - goto: /profile
  - fill: textbox "Name"
    value: Ada Lovelace
  - fill: textbox "Nickname"
    value: ""
  - select: combobox "Country"
    option: Canada
  - check: checkbox "I agree"
  - uncheck: checkbox "Newsletter"
  - upload: {label: Photo}
    files: [photo]
  - hover: button "Help"
  - drag: {text: Holiday photos}
    to: {role: region, name: Archive}
  - press: Enter
    on: textbox "Name"
  - click: button "Save"
  - screenshot: saved
```

| Verb | Does | Options |
|---|---|---|
| `goto` | Opens an address and waits until it has loaded | `dialog`, `responds`: see below |
| `go` | `go: back` and `go: forward` are the buttons of the browser, see [Back and forward](#back-and-forward) | `dialog`, `responds`: see below |
| `click` | Clicks an element | `button`: `left`, `right` or `middle`. `count`: 2 for a double click. `modifiers`: keys to hold, such as `[Shift]`. `position`: a point in the element, `{x: 10, y: 5}`. `dialog`, `opens`, `downloads`, `responds`, `optional`: see below |
| `fill` | Replaces the text of a field. It fails when the page keeps the old text | `value`, required. `""` clears the field |
| `press` | Presses a key or several keys: `Enter`, `Control+A` | `on`: the element that gets the key. Without it, the focused element gets it. `dialog`, `responds`: see below |
| `select` | Chooses an entry of a list. It does not notice when the page puts the old entry back, see below | One of `option` (the text you see), `value` and `index` (0 is the first) |
| `check`, `uncheck` | Turns a checkbox or switch on or off. `check` also takes a radio button. A click turns most half-set boxes on, so `uncheck` can fail there: write `check` before it | |
| `hover` | Moves the mouse over an element | |
| `drag` | Takes hold of the middle of an element and moves it with the mouse. The page decides what a drag does, so check that after it | One of `to`: the element to drop on, and `by`: how far to go in pixels, `{x: 120, y: 0}`. Negative numbers go to the left and up. `dialog`, `responds`: see below |
| `upload` | Chooses files in a file field, or clicks the button that asks for them | `files`, required: names, never paths. `saltimbanque run --file photo=ada.png` gives the file |
| `expect` | Checks the page, see below | |
| `read` | Saves a text for later steps, see below | `save_as`, required. `attribute`, `matches`, `secret` |
| `screenshot` | Takes a picture and gives it this name. `saltimbanque run` keeps the first 20 and warns about the others | |
| `clock` | Changes the time that the pages see, see below | |
| `mock` | Answers requests in place of the server, see [Requests of the page](#requests-of-the-page) | |

Every verb with an element also takes `within` and `frame`. In a `drag`, `within` holds only the element that you drag, so you can take the handle of one row to another row. `frame` holds both. The names of keys are those of the browser: `Enter`, `Tab`, `Escape`, `ArrowDown`. The keys to hold are `Alt`, `Control`, `Meta`, `Shift` and `ControlOrMeta`, which is Meta on a Mac and Control elsewhere.

### Back and forward

```yaml
base_url: https://shop.example
steps:
  - goto: /tea
  - click: link "Green tea"
  - expect: heading "Green tea"
  - go: back
  - expect: heading "All teas"
  - go: forward
  - expect: heading "Green tea"
```

- The step waits until the page before is there and has loaded. An app that changes its address without a new document counts too, and so does a link in an iframe. What the app draws afterwards is for the next `expect`.
- It fails when there is nothing to go back to. The empty page that a tab starts with, before the first `goto`, does not count.
- An app can take the way back for itself, for example to close a menu. Check with `expect: page` where the step has led.

### Dialogs, new pages and downloads

Say on the click what it causes. The step fails when it does not happen.

```yaml
steps:
  - goto: https://shop.example/invoices
  - click: button "Delete"
    dialog: accept
  - click: button "Rename"
    dialog: {accept: New name}
  - click: button "Export"
    downloads: report
  - click: link "Receipt"
    opens: receipt
  - expect: heading "Receipt"
    page: receipt
```

- `dialog` answers the box that the browser shows: `accept`, `dismiss`, or `{accept: text}` when it asks for a text. `goto`, `go`, `press` and `drag` take it too. It holds for the first box of the step.
- `downloads` gives the file a name in the result.
- `opens` gives the new page a name. Later steps use it with `page`. A step without `page` uses the first page.

A dialog that you do not mention is dismissed, a download is refused, and the report has a warning. The question "Leave this page?" is accepted. To stay, write `dialog: dismiss` on the step that would leave, also when another box comes first: the step passes, and the page keeps what the user typed. A warning stands at the last step that did something, because its page may need a moment to open a dialog.

### A click that may not be needed

A step may be needed on some days only. `optional: true` skips the click when it is not possible in time, because the button is not there, is disabled or is covered. The report shows the step as skipped, with the reason. It needs `timeout_ms`, and only `click` has it.

```yaml
steps:
  - goto: https://shop.example
  - click: button "Skip the tour"
    optional: true
    timeout_ms: 2000
```

### The clock

With `clock` at the top of the file, the pages start at a time that you choose. From there the time runs on. The verb `clock` moves it, so a session that ends after 30 minutes takes a moment to test:

```yaml
base_url: https://shop.example
clock: 2026-12-24T09:00:00Z
steps:
  - goto: /cart
  - clock: {fast_forward: 30m}
  - expect: heading "Your session has ended"
```

Each step makes one change:

| Change | Does |
|---|---|
| `clock: {fast_forward: 30m}` | Jumps ahead, as when a laptop was closed. What is due happens once |
| `clock: {run_for: 10s}` | Lets the time pass at once. What is due happens as often as it is due, so for hours or days `fast_forward` is better |
| `clock: {pause_at: 2026-12-24T10:00:00Z}` | Jumps ahead to a time and stops there |
| `clock: {resume: true}` | Lets the time run again |
| `clock: {fixed_time: 2026-12-24T10:00:00Z}` | The date stands still, but counters and animations of the page go on |
| `clock: {system_time: 2026-12-24T10:00:00Z}` | Sets the date, also back. Nothing happens because of it |

- A time needs its zone: `Z`, or a difference such as `-05:00`. What the page shows also depends on `timezone`.
- A length of time has a unit: `500ms`, `30s`, `5m`, `1h30m`. The limits in `timeout_ms` are something else: they are short, and in the real time of the machine. No limit gets longer or shorter by the clock.
- Without `clock` at the top, the first change puts the clock in place. A page that is open keeps what it has started before, so write it at the top, or before `goto`.
- All pages of the test have the same clock. A background worker of a page keeps the real time.

### Wait for an answer of the server

`responds` says that the step sends a request, and which answer must come. The step fails when it does not come in time.

```yaml
base_url: https://shop.example
steps:
  - goto: /cart
  - click: button "Pay"
    responds: {url: "**/api/pay", method: POST, status: 200}
  - expect: heading "Thank you"
```

Only `url` is required. An answer to a request that was sent before the step does not count. When answers with another status come, the report shows the last one. `click`, `press`, `drag`, `goto` and `go` have this option.

## Requests of the page

`mock` answers requests in place of the server, from this step to the end of the file. `mocks` at the top of the file does it from the start:

```yaml
base_url: https://shop.example
mocks:
  - url: "**/api/stock/*"
    json: {available: false}
steps:
  - goto: /product/7
  - expect: button "Notify me"
  - mock: {url: "**/api/notify", method: POST, status: 500, times: 1}
  - click: button "Notify me"
  - expect: {text: Please try again}
  - mock: {url: /api/notify, delay: 2s}
  - click: button "Notify me"
  - expect: status
    text: Sending
```

| Key | Meaning |
|---|---|
| `url` | The address, required. `*` stands for any text without `/`, `**` for any text, `{a,b}` for one of the two. `/api/cart` starts from `base_url`. A pattern also has to fit the part behind `?`: end it with `**` when there may be one |
| `method` | Such as `POST`. Without it every method fits |
| `status` | Status of the answer, 200 when you leave it out |
| `json` | Content of the answer, any value: `json: [{id: 7, name: Ada}]` |
| `body` | Content of the answer as a text, in place of `json` |
| `content_type` | Type of the content, when it is not JSON or plain text: `text/csv` |
| `headers` | More headers of the answer: `headers: {X-Total: 3}` |
| `abort` | `abort: true` lets the request fail, as it does without a network |
| `times` | How many requests the mock answers. The next ones go to the server |
| `delay` | How long the request waits, such as `500ms` or `2s`, at most 20 seconds. A mock with a `delay` alone sends the request to the server after it, also when an earlier mock fits |

- The mock that comes last in the file is asked first. A request that no mock takes goes to the server, and so does one that the page made before the step.
- A mock is data. One with an answer never takes a request for a page, an iframe, a script or a worker: the real one comes from the server, and the report has a warning that names the mock. So write a narrow pattern, such as `**/api/**`. `abort` and `delay` work for every request.
- A site can have a service worker, which passes requests on. Nobody can tell then what the page asked for, so a mock with an answer does not take them either, and the report says so.
- While there is a mock, the browser does not use its cache.

## A site behind a login of the browser

Many test sites ask for a name and a password in a window of the browser, before there is a page. Give them at the top of the file:

```yaml
base_url: https://staging.shop.example
inputs: [password]
http_credentials: {username: ada, password: "{{password}}"}
steps:
  - goto: /
```

- The password is always the name of an input, so that it is not in the file. The report hides it.
- Only the site of `base_url` gets the login, or that of the first `goto` when there is no `base_url`. For another site, add its `origin` to the map, such as https://login.example.
- With a wrong login, the page is what the site shows then, often with status 401.

A login with fields in a page is something else: use `fill` and `click`.

For a banner that can come at any time, use `overlays`, see "Top of the file".

## Check what the page shows

`expect` with an element alone checks that it is visible. Add one option to check something else:

```yaml
steps:
  - goto: https://shop.example/cart
  - expect: heading "Your cart"
  - expect: status
    text: 2 items
  - expect: {testid: total}
    contains: $40
  - expect: {testid: order}
    matches: '^Order \d+$'
  - expect: textbox "Email"
    value: ada@example.com
  - expect: listitem
    count: 2
  - expect: button "Pay"
    state: enabled
  - expect: {text: Loading}
    state: hidden
```

| Option | Checks |
|---|---|
| `state` | `visible`, `hidden`, `enabled`, `disabled`, `checked`, `unchecked` or `focused` |
| `text` | The whole text. Several spaces or lines count as one space |
| `contains` | A part of the text |
| `matches` | A regular expression, as in JavaScript |
| `value` | The content of a field |
| `count` | How many elements there are. `count: 0` is for none, see below |
| `aria` | What is inside, as a list, see below |

A step checks one thing. For two checks write two steps.

`count: 0` and `state: hidden` pass at the first moment without the element. Right after `goto` that is an empty page, so first expect something that the page shows when it is ready. `saltimbanque check` warns of it.

`text`, `contains` and `matches` see the text as a person does, on one line: with the capitals that the style of the page makes, without hidden parts, and with only the chosen entry of a closed list. What stands in a field is not part of the text: check it with `value`. An element that is itself hidden has the text that it would show.

After a `select`, check the choice with `text`, which is the entry that you see, or with `value`, which is the name that the page gives it:

```yaml
steps:
  - goto: https://shop.example/profile
  - select: combobox "Country"
    option: Canada
  - expect: combobox "Country"
    text: Canada
```

`expect: page` checks the address or the title of the page:

```yaml
base_url: https://shop.example
steps:
  - goto: /search?q=blue shoes
  - expect: page
    url: /search
  - expect: page
    url: /search?q=blue shoes
  - expect: page
    url: {matches: '/orders/\d+$'}
  - expect: page
    title: {contains: Search}
```

- `url: /search` accepts any query and fragment behind it. Write them to compare them too. Write a query as you read it: the step knows that the browser turns a space into `%20` or `+`.
- `{contains: ...}` is a part of the address, also written as you read it. `{matches: ...}` sees the address as the browser writes it, so there a space is `%20`.
- A form also encodes signs such as `@`, `/` and `,` in the query. After it write what the browser shows: `/search?email=ada%40shop.example`.
- Write a host name with accents as the browser shows it, in the form that starts with `xn--`.
- For a text anywhere on the page write `expect: {text: Thank you, exact: false}`.

**Several elements at once.** `aria` compares what a screen reader gets with a list of roles, names and texts, for one element or for the page:

```yaml
steps:
  - goto: https://shop.example/cart
  - expect: page
    aria: |
      - heading "Your cart" [level=1]
      - list:
          - /children: equal
          - listitem: /^Tea \d+ g$/
          - listitem: Cup
      - link "Pay":
          - /url: /pay
      - button "Empty the cart" [disabled]
```

- Elements that the list leaves out do not matter, and neither do attributes. The order does. Elements side by side in the list must be side by side in the page too, not in different groups.
- A button, link, heading, cell, row, option, tab or checkbox has its text as its name, in double quotes. Other elements have it after a colon. A name or a text is compared whole. Between slashes it is a regular expression.
- `/children: equal` allows no other children, and `deep-equal` none at any depth.
- The attributes are `checked`, `disabled`, `expanded`, `invalid`, `level`, `pressed`, `required` and `selected`, also as `[checked=false]`.
- For a field, the text after the colon is its content.
- When it fails, the step shows the lines that differ. To write the first list, start with one line, such as `- heading "?"`, and copy from there.

## Values

**Inputs.** `{{password}}` stands for a value that you give when you run the file. List the names in `inputs`, so that a typing error is found before the run. Always put quotes around a value with `{{`.

**Saved values.** `read` saves the text of an element. Later steps use it with `steps.` in front:

```yaml
base_url: https://shop.example
inputs: [email]
steps:
  - goto: /checkout
  - fill: textbox "Email"
    value: "{{email}}"
  - click: button "Pay"
  - read: {testid: confirmation}
    matches: 'Order (\d+)'
    save_as: orderId
  - goto: /orders
  - expect: row "Order {{steps.orderId}}"
```

`matches` saves only the part in `( )`. It is a regular expression, as in JavaScript. `attribute: href` saves an attribute in place of the text. For a field, `read` saves its content, and for a list the `value` of the chosen entry. The text of another element is saved as a person sees it, on one line.

You can use `{{ }}` in values, names, addresses, expected texts and the answers of mocks, not in verbs, roles, `css` or the names that you give yourself.

**Secrets.** A secret prints as `***` in every report, error and warning, and pictures cover each text of the page that shows it. A value is secret when you give it with `--secret-env`, or when `read` has `secret: true`.

- Read a secret as soon as the page shows it. Until then nobody knows it, so a picture that is taken before the `read` can show it, also the picture of a failure. The `read` gives a warning when there are such pictures.
- When a `read` with `secret: true` fails, there is no picture of the failure and no list of the elements that match: they can show the secret.
- Pictures do not cover a secret in a canvas, an image or a video. A run with a secret has no [video](#a-video-of-the-run) without `with_secrets: true`.
- A secret is also found in the forms that addresses, HTML, JSON, base64 and the names of downloads give it, and one that you give encoded for an address also in its plain form. Other encodings are not found, and neither is a secret that the page shows in pieces.
- Do not put a secret in an address or in the name of an element: the site and its logs see it there.
- A secret of one or two characters hides these characters everywhere in the report. Pictures cover texts only for secrets of four characters or more, and fields always.

## What does not exist

| You look for | Write this |
|---|---|
| `wait`, `sleep`, `pause` | Nothing: each step waits for its element. To see what a page does later, move its [clock](#the-clock). For something slow, check it with more time: `expect: {text: Done}` with `timeout_ms: 60000` |
| `scroll` | Nothing: each step scrolls to its element. To load the rest of a long list, `hover: {role: listitem, nth: -1}` |
| `evaluate`, `script` | Do what a person does on the page. There is no JavaScript in a file |
| `if` | `optional: true` on a click that is not always needed. Else write one file for each case |
| `loop`, `repeat` | Write each step, or run the file once for each value of an input |
| `reload` | `goto` with the address that the page has now. With another part behind `#` alone, the page is not loaded again |
| `focus` | Nothing: `fill` does it, and `press` with `on` |

## When a text needs quotes

A text without quotes is fine as long as it has no special character. When in doubt, use single quotes: nothing has a meaning inside them, and a `'` is written `''`.

| You wrote | The check says |
|---|---|
| `click: Sign in` | `"Sign in" is plain text, not a target: write button "Sign in" or {text: "Sign in"}` |
| `click: button "Total: 5"` | `": " inside a value needs quotes: put the whole value in single quotes: 'button "Total: 5"'` |
| `click: {text: Forgot password?}` | `the text needs quotes: "Forgot password?"` |
| `click: {css: input[name=a]}` | `the text needs quotes: "input[name=a]"` |
| `click: {text: Hello, world}` | `a comma ends the text inside { }: put the text in quotes: "Hello, world"` |
| `value: {{email}}` | `{{email}} without quotes is a YAML map: quote it: "{{email}}"` |
| `value: @ada` | `a value cannot start with @: quote it: "@ada"` |
| `value: "\d+"` | `\d has no meaning in double quotes: use single quotes: '\d+'` |
| `value:` | `the value is missing: write "" for an empty text` |
| `value: Order # 12` | `" #" starts a comment, so the value ends at "Order": put the whole value in single quotes: 'Order # 12', or only the text before a comment: 'Order' # 12` |
| `double_click: button "Save"` | `unknown key "double_click", did you mean click with count: 2?` |

A value keeps its spelling: `value: 007` types `007`. A comment starts with `#`, with two spaces in front of it when it stands after a text.

## Top of the file

```yaml
name: Buy a plan
base_url: https://shop.example
viewport: 1280x720
locale: fr-CA
timezone: America/Montreal
color_scheme: dark
geolocation: {latitude: 45.5, longitude: -73.57}
permissions: [clipboard-write]
clock: 2026-12-24T09:00:00Z
timeout_ms: 90000
inputs: [email, password]
overlays:
  - when: dialog "Cookies"
    click: button "Reject all"
steps:
  - goto: /
```

| Key | Meaning |
|---|---|
| `steps` | The steps. Required |
| `name` | Name of the test, for reports |
| `base_url` | The start of every address that begins with `/`, in `goto` and `url`. It ends with the host: for `https://shop.example/staging` write the path in each step, `goto: /staging/login`. It may hold an input: `"{{shopUrl}}"` |
| `browser` | `chromium`, `firefox` or `webkit`, when the file needs this one. It does not run in another. Today there is only `chromium` |
| `device` | A phone, a tablet or a desktop of [Playwright's list](https://github.com/microsoft/playwright/blob/main/packages/playwright-core/src/server/deviceDescriptorsSource.json), such as `Pixel 7` or `iPhone 15 landscape`: its size, touch events and user agent. The browser stays the same: `iPhone 15` does not run Safari |
| `viewport` | Size of the page, at most 25 million pixels. It wins over the size of `device` |
| `locale` | Language of the browser, such as `fr` or `fr-CA` |
| `timezone` | Such as `Europe/Paris` |
| `color_scheme` | `light` (default), `dark` or `no-preference`, for pages that ask with `prefers-color-scheme` |
| `geolocation` | Where the device is, in degrees: `{latitude: 48.85, longitude: 2.35}`. Pages may read it without asking |
| `permissions` | What pages may do without asking, such as `[clipboard-write, notifications]`, see [Copy and paste](#copy-and-paste) |
| `clock` | The time that the pages see at the first step, see [The clock](#the-clock) |
| `http_credentials` | The login for a site that asks for one before it shows a page, see [A site behind a login of the browser](#a-site-behind-a-login-of-the-browser) |
| `mocks` | Answers for requests, in place of the server, see [Requests of the page](#requests-of-the-page) |
| `video` | A video of the run, see [A video of the run](#a-video-of-the-run) |
| `fail_on_page_errors` | `true`, or the errors to allow: a step fails when a page has an error that no script has caught, see [Errors of the page](#errors-of-the-page) |
| `timeout_ms` | Time limit of the whole file |
| `inputs` | The names that `{{ }}` may use. Without this list every name is accepted |
| `overlays` | What can come over the page at any time, and how to close it, see below |

### Copy and paste

`press: ControlOrMeta+C` and `press: ControlOrMeta+V` work as they do for a person, and need nothing. A button of the page that copies needs a permission, or the browser refuses it:

```yaml
base_url: https://shop.example
permissions: [clipboard-write]
steps:
  - goto: /orders/12
  - click: button "Copy the number"
  - expect: status
    text: Copied
  - press: ControlOrMeta+V
    on: textbox "Search"
```

A button that pastes, or a page that reads the clipboard by itself, needs `clipboard-read`. A browser with a window, as with `--headed`, has the clipboard of the machine, so a file with `clipboard-read` does not run there: no page gets what you have copied elsewhere. `press: ControlOrMeta+V` types it into the page, though.

### A video of the run

`video: true` films the page from the first step to the last one, also when a step fails. Without the key there is no video.

```yaml
base_url: https://shop.example
video:
  size: 960x540
  show_actions: true
steps:
  - goto: /
  - click: link "Tea"
```

| Key | Meaning |
|---|---|
| `format` | `mp4` (default) or `gif`. An mp4 file has AV1: Chrome, Edge and Firefox play it, and Safari on machines with a decoder for it. A gif plays everywhere, but takes 3 to 14 times as many bytes |
| `size` | The picture fits in it and keeps the shape of the page. The default is the size of the page, up to 1920 by 1920. Half the width and height take 0.4 to 0.5 of the bytes |
| `quality` | `high` (default), `medium` or `low`, for a smaller file. An mp4 file gets softer, and with `low` the smallest gray text can be hard to read. A gif gets 64 or 16 colors in place of 256, and its text stays sharp |
| `fps` | Pictures a second at most, from 1 to 60, for a gif to 50. The default is 25, for a gif 10. Less makes the video less smooth, but hardly smaller |
| `show_actions` | `true` shows the pointer, an outline around the element and the name of the step before each action. Each action takes half a second longer. The limits of the steps and of the file do not count that time, for up to 5 seconds of a step, and the pictures that steps take do not show it |
| `with_secrets` | `true` films a run with secrets too. Nothing can cover a secret in a video: everybody who gets it sees what the page shows |

This is what 8 to 12 seconds took at 1280 by 720:

| The page | mp4 | `quality: medium` | `quality: low` | gif |
|---|---|---|---|---|
| A long article that scrolls | 580 KB | 350 KB | 220 KB | 7.7 MB |
| Four sites, one after the other | 350 KB | 270 KB | 160 KB | 1.5 MB |
| Typing into a list | 37 KB | 11 KB | 8 KB | 390 KB |

- **To watch it**, run the file with `--out results`, which writes `results/video.mp4`, or with `--video shop.mp4`, whose extension wins over `format`. `--video` also films when the file has no `video`.
- **ffmpeg.** A gif and a quality below `high` need the program [ffmpeg](https://ffmpeg.org), in `PATH` or at the path in the variable `SALTIMBANQUE_FFMPEG`. The rest needs nothing. The file is converted after the last step, for two minutes at most. A `quality` that takes longer, or that makes no smaller file, gives the video as the browser has made it.
- **A video never decides over a run** when only the file asks for it: if there is none, the report says why, and the steps count alone. With `--video`, the command stops before the first step when it cannot film.
- The video shows the page that the run starts with, not one that a click opens.

### Errors of the page

A page can look right while one of its scripts has failed. With `fail_on_page_errors: true`, a step fails when a page has an error during it that no script has caught. Turn it on for an app that is yours. It is off without the key, because the scripts of other sites, and those that a page takes from elsewhere, often fail without harm.

```yaml
base_url: https://shop.example
fail_on_page_errors:
  allow:
    - "Error: no connection to the chat"
    - {contains: was not hydrated}
    - {matches: '^ChunkLoadError: Loading chunk \d+ failed'}
steps:
  - goto: /
  - click: button "Pay"
```

The failure names the error, the place in the source and the step:

```
  FAIL   2  click button "Pay"  (0.1s)
            an uncaught error in the page: TypeError: total is undefined (https://shop.example/app.js:12:7)
            when it is expected, add it to allow in fail_on_page_errors
```

- **What counts**: an exception that no script catches, and a promise that is rejected and that nobody handles. It counts in the page, in its iframes and workers, and in each page that opens during the run. `console.error` does not count, and neither does an error that the page handles itself, a request that fails, the script of a service worker or a shared worker, or the remark of a browser about a `ResizeObserver` loop.
- **`allow`** names errors that are expected. A plain text is the whole error, as the report shows it, with its kind in front: `TypeError: total is undefined`. `contains` is a part of it, and `matches` a pattern, as in JavaScript. Several spaces or lines count as one space.
- **Which step fails**: the one that runs when the error comes. That can be a later one than the step that caused it, when the page works on something meanwhile. The step still runs to its end, and the steps after it do not run. A step that acts takes up to a tenth of a second longer, because browsers tell that late of a rejected promise.
- **A step that fails by itself** keeps its own reason, and the errors stand below it. They are often the cause.
- **At the end**, the page has 50 milliseconds after the last step. An error that comes later, or while the page closes, does not count, and what fails in the event `pagehide` is never reported. A promise that is rejected right before the page leaves can get lost too. So end the file with an `expect` for what the page shows when it is ready.
- Secrets in the text of an error print as `***`.

### Banners that come at any time

A cookie banner or an offer can come before any step. `overlays` names each one: `when` is the element that shows that it is there, and `click` closes it. Before each action and each check, the banner is closed when it is visible, and then the step goes on. The time counts for the step. This holds for every page that the file uses.

```yaml
overlays:
  - when: {text: Sign up to the newsletter}
    click: button "No thanks"
  - when: button "Accept"
    click: button "Accept"
    frame: {title: Cookie settings}
steps:
  - goto: https://shop.example
  - click: button "Start here"
```

`frame` is the iframe that holds both elements. After the click, `when` must no longer be visible: else the step fails and says so. `read` and `screenshot` close nothing. A file has at most 20 overlays.

A file has at most 1000 steps, 1000 mocks, 1000 inputs, 1000 different names in `{{ }}` and 1 MiB. While it runs, one text has at most 1 MiB, the texts of one step 4 MiB and all saved values 8 MiB.

## For programs

The rest is for people who run step files from Go.

```go
script, err := steps.Parse(data)
browser, err := saltimbanque.Launch(ctx, script.LaunchOptions()...)
page, err := browser.NewPage(ctx, script.ContextOptions()...)
result, err := steps.Run(ctx, page, script, steps.Options{Resolve: resolve})
```

- `Parse` returns every mistake with line and column, at most 100. Its time grows with the size of the file, not faster.
- `Run` cannot change the browser, nor what the top of the file says of the device, for a page that exists. Pass `script.LaunchOptions()` and `script.ContextOptions()` when you create them. A page in another browser than the file asks for is an error that matches `saltimbanque.ErrUnsupported`.
- `Run` puts the `clock` in place, and it stays in the pages after `Run`: a page cannot go back to the real time. A second script with the same `clock` goes on where the first one stopped. One with another `clock` is an error that matches `saltimbanque.ErrInvalid`: give it a page of a new browser context.
- `Resolve` gives the value of each `{{name}}` and says whether it is secret. It is called once for each name, before the first step. If one has no value, no step runs.
- `Options.Secrets` are secrets that your program knows, such as those that it has put into the file itself. The report, the pictures and the recordings hide them, as those that `Resolve` marks.
- `Options.Video` gets the video, and without it there is none, whatever the file asks for. To film only when the file does, set it when `script.Video` is not nil. `MaxVideoBytes` limits the file: at the limit the recording stops and is deleted. With `VideoMayFail`, nothing about the video changes the run. `Result.Video` has the type, size and length of the file, or the reason why there is none in `Err`, which matches `saltimbanque.ErrVideoSecret`, `saltimbanque.ErrVideoTooLarge`, or `exec.ErrNotFound` when ffmpeg is missing or cannot do it.
- `Script.FailOnPageErrors` is the setting `fail_on_page_errors`. The error of a step that failed because of it, or beside it, matches `steps.ErrPageError`, and `Result.PageErrors` has each error with its place and its stack. Only the page of the run and those that open during it count, not other pages that your program has open in the same browser context.
- `Warnings` finds what a file may do and what is probably not meant, such as a `count: 0` right after `goto`.
- `OnStep` may receive a text before a later `read` with `secret: true` marks it as secret. The texts of the result are clean. Pictures that were taken before the `read` are not.
- The status of a step is `passed`, `failed`, `skipped` or `not_run`. The result also holds pages, downloads, dialogs, page errors and warnings, at most 50 of each, with long texts cut. Saved values are not cut: together they have at most 8 MiB. Of the pictures it keeps 20, with at most 20 MiB together, or what you set in `Options`.
- The error of `Run` matches `steps.ErrTimeout` when the `timeout_ms` of the whole file ended the run, and the errors of package saltimbanque, such as `saltimbanque.ErrNotFound`, when a step failed.
- `ParseNode` reads a script that is one value of a larger YAML file. Its mistakes have the lines of that file. Give it the bytes of that file too: without them it can refuse a comment that stands behind a text without quotes. Limit the size of the file yourself.
- A page that does not trust you, or that you do not trust, can use much processor time and memory. All pages of a browser also share one clipboard. So give each customer a browser of their own, `Run` a context with a deadline, and the process a limit for memory.

A script can be JSON, with the same keys and values:

```json
{
  "base_url": "https://shop.example",
  "steps": [
    {"goto": "/login"},
    {"fill": {"label": "Password"}, "value": "{{password}}"},
    {"click": "button \"Sign in\""},
    {"expect": "status", "contains": "Welcome"}
  ]
}
```

Give it to `Parse`, which checks everything. `json.Unmarshal` into a `Script` refuses unknown keys, empty texts and `null`, and `Validate` checks the rest. `Marshal` writes a script as YAML, and `Parse` reads the same script back. Comments are not kept.
