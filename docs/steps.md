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
- `run` does the steps. Here it takes `{{password}}` from the environment variable `SHOP_PASSWORD`. For a value that is not secret write `--input email=ada@example.com`. `--headed` shows the browser, `--browser` with a name chooses it, and `--out results` saves the pictures and a picture of the failure.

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
  - press: Enter
    on: textbox "Name"
  - click: button "Save"
  - screenshot: saved
```

| Verb | Does | Options |
|---|---|---|
| `goto` | Opens an address and waits until it has loaded | |
| `click` | Clicks an element | `button`: `left`, `right` or `middle`. `count`: 2 for a double click. `modifiers`: keys to hold, such as `[Shift]`. `position`: a point in the element, `{x: 10, y: 5}`. `dialog`, `opens`, `downloads`, `optional`: see below |
| `fill` | Replaces the text of a field. It fails when the page keeps the old text | `value`, required. `""` clears the field |
| `press` | Presses a key or several keys: `Enter`, `Control+A` | `on`: the element that gets the key. Without it, the focused element gets it |
| `select` | Chooses an entry of a list. It does not notice when the page puts the old entry back, see below | One of `option` (the text you see), `value` and `index` (0 is the first) |
| `check`, `uncheck` | Turns a checkbox or switch on or off. `check` also takes a radio button. A click turns most half-set boxes on, so `uncheck` can fail there: write `check` before it | |
| `hover` | Moves the mouse over an element | |
| `upload` | Chooses files | `files`, required: names, never paths. `saltimbanque run --file photo=ada.png` gives the file |
| `expect` | Checks the page, see below | |
| `read` | Saves a text for later steps, see below | `save_as`, required. `attribute`, `matches`, `secret` |
| `screenshot` | Takes a picture and gives it this name. `saltimbanque run` keeps the first 20 and warns about the others | |

Every verb with an element also takes `within` and `frame`. The names of keys are those of the browser: `Enter`, `Tab`, `Escape`, `ArrowDown`. The keys to hold are `Alt`, `Control`, `Meta`, `Shift` and `ControlOrMeta`, which is Meta on a Mac and Control elsewhere.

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

- `dialog` answers the box that the browser shows: `accept`, `dismiss`, or `{accept: text}` when it asks for a text.
- `downloads` gives the file a name in the result.
- `opens` gives the new page a name. Later steps use it with `page`. A step without `page` uses the first page.

A dialog that you do not mention is dismissed, a download is refused, and the report has a warning. The question "Leave this page?" is accepted. A warning stands at the last step that did something, because its page may need a moment to open a dialog.

### A click that may not be needed

A cookie banner is not always there. `optional: true` skips the click when it is not possible in time, because the button is not there, is disabled or is covered. The report shows the step as skipped, with the reason. It needs `timeout_ms`, and only `click` has it.

```yaml
steps:
  - goto: https://shop.example
  - click: button "Accept cookies"
    optional: true
    timeout_ms: 2000
```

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
| `count` | How many elements there are. `count: 0` is for none |

A step checks one thing. For two checks write two steps.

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

You can use `{{ }}` in values, names, addresses and expected texts, not in verbs, roles, `css` or the names that you give yourself.

**Secrets.** A secret prints as `***` in every report, error and warning, and pictures cover each text of the page that shows it. A value is secret when you give it with `--secret-env`, or when `read` has `secret: true`.

- Read a secret as soon as the page shows it. Until then nobody knows it, so a picture that is taken before the `read` can show it, also the picture of a failure. The `read` gives a warning when there are such pictures.
- When a `read` with `secret: true` fails, there is no picture of the failure and no list of the elements that match: they can show the secret.
- Pictures do not cover a secret in a canvas, an image or a video.
- A secret is also found in the forms that addresses, HTML, JSON, base64 and the names of downloads give it, and one that you give encoded for an address also in its plain form. Other encodings are not found, and neither is a secret that the page shows in pieces.
- Do not put a secret in an address or in the name of an element: the site and its logs see it there.
- A secret of one or two characters hides these characters everywhere in the report. Pictures cover texts only for secrets of four characters or more, and fields always.

## What does not exist

| You look for | Write this |
|---|---|
| `wait`, `sleep`, `pause` | Nothing: each step waits for its element. For something slow, check it with more time: `expect: {text: Done}` with `timeout_ms: 60000` |
| `scroll` | Nothing: each step scrolls to its element. To load the rest of a long list, `hover: {role: listitem, nth: -1}` |
| `drag` | Use the buttons or keys that the page offers for the same thing. A Go test can use `Locator.DragTo` |
| `evaluate`, `script` | Do what a person does on the page. There is no JavaScript in a file |
| `if` | `optional: true` on a click that is not always needed. Else write one file for each case |
| `loop`, `repeat` | Write each step, or run the file once for each value of an input |
| `reload` | `goto` with the address that the page has now. With another part behind `#` alone, the page is not loaded again |
| `back` | Click a link of the page, or `goto` with the address |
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
timeout_ms: 90000
inputs: [email, password]
steps:
  - goto: /
```

| Key | Meaning |
|---|---|
| `steps` | The steps. Required |
| `name` | Name of the test, for reports |
| `base_url` | The start of every address that begins with `/`, in `goto` and `url`. It ends with the host: for `https://shop.example/staging` write the path in each step, `goto: /staging/login`. It may hold an input: `"{{shopUrl}}"` |
| `browser` | `chromium`, `firefox` or `webkit`, when the file needs this one. It does not run in another. Today there is only `chromium` |
| `viewport` | Size of the page, at most 25 million pixels |
| `locale` | Language of the browser, such as `fr` or `fr-CA` |
| `timezone` | Such as `Europe/Paris` |
| `timeout_ms` | Time limit of the whole file |
| `inputs` | The names that `{{ }}` may use. Without this list every name is accepted |

A file has at most 1000 steps, 1000 inputs, 1000 different names in `{{ }}` and 1 MiB. While it runs, one text has at most 1 MiB, the texts of one step 4 MiB and all saved values 8 MiB.

## For programs

The rest is for people who run step files from Go.

```go
script, err := steps.Parse(data)
browser, err := saltimbanque.Launch(ctx, script.LaunchOptions()...)
page, err := browser.NewPage(ctx, script.ContextOptions()...)
result, err := steps.Run(ctx, page, script, steps.Options{Resolve: resolve})
```

- `Parse` returns every mistake with line and column, at most 100. Its time grows with the size of the file, not faster.
- `Run` cannot change the browser, nor the size, language or time zone of a page that exists. Pass `script.LaunchOptions()` and `script.ContextOptions()` when you create them. A page in another browser than the file asks for is an error that matches `saltimbanque.ErrUnsupported`.
- `Resolve` gives the value of each `{{name}}` and says whether it is secret. It is called once for each name, before the first step. If one has no value, no step runs.
- `OnStep` may receive a text before a later `read` with `secret: true` marks it as secret. The texts of the result are clean. Pictures that were taken before the `read` are not.
- The status of a step is `passed`, `failed`, `skipped` or `not_run`. The result also holds pages, downloads, dialogs and warnings, at most 50 of each, with long texts cut. Saved values are not cut: together they have at most 8 MiB. Of the pictures it keeps 20, with at most 20 MiB together, or what you set in `Options`.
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
