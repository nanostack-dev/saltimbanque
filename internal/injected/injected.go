// Package injected holds the JavaScript that saltimbanque runs inside pages: a
// minified build of Playwright's injected script, which finds elements and reads
// their state, and our own adapter on top of it.
//
// It runs in an isolated world, one instance per document. Early goes into every
// new document. The larger Source is evaluated when a document is first used; its
// result is the adapter, and Go keeps the objectId of it. Function returns the
// declaration for a Runtime.callFunctionOn on that objectId, with the matching
// Args value as the only argument, returnByValue and awaitPromise.
package injected

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:generate npm --prefix gen ci --ignore-scripts --no-audit --no-fund
//go:generate npm --prefix gen run generate

var (
	//go:embed injected.min.js
	playwright string
	//go:embed search.js
	search string
	//go:embed adapter.js
	adapter string
	//go:embed early.js
	early string
	//go:embed dispatch.js
	dispatch string
	//go:embed drop.js
	drop string
	//go:embed property.js
	property string
	//go:embed bindings.js
	bindings string
	//go:embed storage.min.js
	storage string
	//go:embed storage.js
	storageRules string
	//go:embed clock.min.js
	clock string
	//go:embed snapshot.min.js
	snapshot string
	//go:embed clock.js
	clockRules string
	//go:embed wait.js
	wait string
	//go:embed tag.js
	tag string
	//go:embed passkeys.js
	passkeys string
	//go:embed websocket.js
	webSocket string
	//go:embed webmcp.js
	webMCP string
	//go:embed engines.js
	engines string
	//go:embed VERSION
	version string
)

// Early registers the listeners of the click guard before any script of the
// page. Give it to Page.addScriptToEvaluateOnNewDocument with the world name.
// Running it twice in one world does nothing.
func Early() string { return early }

// Tell is the name of the function through which Early and the adapter tell Go of input that
// arrives. Early finds it on the global object of its world.
const Tell = "__saltimbanqueTell"

// What a document tells of input, at once: a document that leaves answers no question.
const (
	ToldPress   = "press"   // a press, or a move for a guard that waits for one, reached the element
	ToldClick   = "click"   // the click event did too
	ToldMiss    = "miss"    // the guard kept the gesture from the page
	ToldLeaves  = "leaves"  // the page began to leave, and the guard keeps from it what comes now
	ToldStray   = "stray"   // a press came to an element, and no guard was there
	ToldBlank   = "blank"   // the same, on a place without an element
	ToldRelease = "release" // a button was released, and no guard was there
	ToldTapped  = "tapped"  // the click of a tap came without a guard
	ToldText    = "text"    // a key or a text came to the document
)

// Version names the vendored script and the tool that minified it.
func Version() string { return version }

// The functions of the storage script.
const (
	CollectStorage = "collect" // {indexedDB, opfs}, returns the storage of the origin in the format of Playwright, null in an iframe
	RestoreStorage = "restore" // that storage, and whether to remove first what is there
)

// Storage is the declaration of a function of the storage script. Call it in the isolated
// world of a page.
func Storage(browser, function string) string {
	name, _ := json.Marshal(browser)
	return "function(...args) {\nconst module = {};\n" + storage + "\nreturn (" + expression(storageRules) +
		")(new (module.exports.StorageScript())(" + string(name) + "))." + function + "(...args);\n}"
}

// Snapshotter is a script for the world of the page, which takes snapshots for a trace. It
// keeps itself in the window under the key, which no loop over the window finds. scripts says
// whether those of the page run.
func Snapshotter(key string, scripts bool) string {
	name, _ := json.Marshal(key)
	return fmt.Sprintf("(() => {\nif (%[1]s in globalThis) return;\n"+
		"Object.defineProperty(globalThis, %[1]s, { value: undefined, writable: true });\n%[2]s\nframeSnapshotStreamer(%[1]s, %[3]t);\n})()", name, snapshot, scripts)
}

// TakeSnapshot is an expression for the document as it is now, or undefined without the
// script. reset is "history" for one that refers to no earlier snapshot, "targets" for one
// without the marks so far, or empty.
func TakeSnapshot(key, reset string) string {
	name, _ := json.Marshal(key)
	return fmt.Sprintf("globalThis[%s]?.captureSnapshot(%q)", name, reset)
}

// MarkTarget is the declaration of a function for an element that the next snapshots show as
// the one that an action was about.
const MarkTarget = `function() {
	const options = { bubbles: true, cancelable: true, composed: true };
	this.ownerDocument.dispatchEvent(new CustomEvent('__playwright_reset_targets__', options));
	this.dispatchEvent(new CustomEvent('__playwright_mark_target__', options));
}`

const clockKey = `"__saltimbanqueClock"`

// Clock is a script that puts the clock in a document. Run it in the world of the page, and
// ClockStart after it.
func Clock(browser string) string {
	name, _ := json.Marshal(browser)
	return "(() => {\nif (globalThis[" + clockKey + "]) return;\nconst module = {};\n" + clock + "\n(" + expression(clockRules) +
		")((module.exports.inject())(globalThis, " + string(name) + "), " + clockKey + ");\n})();"
}

// ClockTime is what the clock of a new document shows. All values are in milliseconds.
type ClockTime struct {
	At     int64 `json:"at"`     // the real time at which the others were true
	Origin int64 `json:"origin"` // performance.timeOrigin
	Now    int64 `json:"now"`    // Date.now()
	Ticks  int64 `json:"ticks"`  // performance.now()
	Fixed  bool  `json:"fixed"`  // Date stands still
	Paused bool  `json:"paused"` // nothing goes on by itself
}

// ClockStart is a script that gives a new document the time after a number of calls.
func ClockStart(calls int, t ClockTime) string {
	text, _ := json.Marshal(t)
	return fmt.Sprintf("globalThis[%s].start(%d, %s);", clockKey, calls, text)
}

// ClockCall is the declaration of a function for a document that is open: the number of the
// call, the method and its value. It returns false when the document has no clock yet.
const ClockCall = `async function(call, method, value) {
	const clock = globalThis[` + clockKey + `];
	await clock?.run(call, method, value);
	return !!clock;
}`

// Options say in what page the adapter runs.
type Options struct {
	Browser         string `json:"-"`      // Playwright's script goes around faults of the browser with this name
	TestIDAttribute string `json:"-"`      // to describe elements in errors
	Mobile          bool   `json:"mobile"` // the screen of the device can be smaller than the page

	Engines    []Engine `json:"-"` // of the program
	EnginesKey string   `json:"-"` // that the two worlds of a page share, when there are any
}

// Source is the expression that builds the adapter. Evaluate it in the isolated
// world of a frame, with returnByValue false. Those of o.Engines that run in the world of the
// page need PageEngines there, with the same key.
func Source(o Options) string {
	page, _ := json.Marshal(o)
	install := ""
	if len(o.Engines) > 0 {
		install = "(" + expression(engines) + ").install(injected, " + quote(o.EnginesKey) + ", " + engineList(o.Engines, false) + ");\n"
	}
	return "((options) => {\n" + expression(early) + "\n" + "const module = {};\n" + playwright +
		"\nconst injected = new (module.exports.InjectedScript())(globalThis, options);\n(" +
		expression(search) + ")(injected);\n" + install + "return (" + expression(adapter) +
		")(injected, globalThis.__saltimbanqueRelay, " + string(page) + ");\n})(" + options(o) + ")"
}

func options(o Options) string {
	text, err := json.Marshal(map[string]any{
		"isUnderTest":              false,
		"sdkLanguage":              "javascript",
		"frameSeq":                 0,
		"testIdAttributeName":      o.TestIDAttribute,
		"stableRafCount":           1,
		"browserName":              o.Browser,
		"shouldPrependErrorPrefix": false,
		"isUtilityWorld":           true,
		"customEngines":            []any{},
	})
	if err != nil {
		panic(err) // a map of plain values always encodes
	}
	return string(text)
}

// Engine is a selector engine of the program.
type Engine struct {
	Name   string
	JS     string // an expression: an object with queryAll(root, body), or a function that returns one
	InPage bool   // it runs in the page's own world
}

// PageEngines is an expression for the page's own world: it answers for the engines that run
// there. It is an object, so it can be kept for each document.
func PageEngines(key string, own []Engine) string {
	return "(" + expression(engines) + ").serve(" + quote(key) + ", " + engineList(own, true) + ")"
}

func engineList(own []Engine, page bool) string {
	var b strings.Builder
	b.WriteString("[")
	for _, e := range own {
		create := ", create: () => (" + e.JS + "\n)" // a comment can end the text
		switch {
		case page && !e.InPage:
			continue
		case !page && e.InPage:
			create = ""
		}
		b.WriteString("{ name: " + quote(e.Name) + create + " }, ")
	}
	return b.String() + "]"
}

// Method is a function of the adapter.
type Method string

// The functions of the adapter, each with its argument and result types.
const (
	Resolve    Method = "resolve"    // ResolveArgs, ResolveResult
	Target     Method = "target"     // TargetArgs, TargetResult
	Scripts    Method = "scripts"    // ScriptsArgs, ScriptsResult
	Focus      Method = "focus"      // FocusArgs, FocusResult
	Focused    Method = "focused"    // FocusedArgs, FocusResult
	Blur       Method = "blur"       // Query, Result
	Fill       Method = "fill"       // FillArgs, FillResult
	Filled     Method = "filled"     // FilledArgs, FilledResult
	Select     Method = "select"     // SelectArgs, SelectResult
	SelectText Method = "selectText" // SelectTextArgs, Result
	Upload     Method = "upload"     // UploadArgs, Result
	SetFiles   Method = "setFiles"   // SetFilesArgs, Result
	Choose     Method = "choose"     // see ChooseFunction
	Uploaded   Method = "uploaded"   // IDArgs, Result: Count is the number of files the page got
	HitTest    Method = "hitTest"    // HitTestArgs, HitTestResult
	Finish     Method = "finish"     // FinishArgs, FinishResult
	StopGuard  Method = "stop"       // StopArgs, StopResult
	Stray      Method = "stray"      // StrayArgs, Result: Covered when another element got the press
	Free       Method = "free"       // FreeArgs, Result
	Expect     Method = "expect"     // ExpectArgs, ExpectResult
	Read       Method = "read"       // ReadArgs, ReadResult
	Aria       Method = "aria"       // AriaArgs, AriaResult
	Explain    Method = "explain"    // ExplainArgs, ExplainResult
	Normalize  Method = "normalize"  // Query, NormalizeResult
	Highlight  Method = "highlight"  // HighlightArgs, Result
	Decorate   Method = "decorate"   // DecorateArgs, Result
	Element    Method = "element"    // an element id; call it with returnByValue false
	Elements   Method = "elements"   // a selector; call it with returnByValue false: an array of nodes
	Hold       Method = "hold"       // a node by objectId; returns Result with its id
	Abort      Method = "abort"      // the number of a call that Go gave up; returns what its last look found, or null
)

// Function is the declaration that calls m on the adapter. A second argument, a
// number that is not used again in this document, makes it possible to abort the call.
func Function(m Method) string {
	return "function (args, call) { return this." + string(m) + "(args, call); }"
}

// ChooseFunction is a declaration to call on the adapter, with a file input and ChooseArgs.
// It returns a Result with the number of files that the input has.
func ChooseFunction() string {
	return "function (input, args) { return this." + string(Choose) + "(input, args); }"
}

// DispatchFunction is a declaration to call on an element of the page's own
// world, with the event type and the event init object as arguments.
// The names of more fields and their values, which are objects of the page, follow.
func DispatchFunction() string { return expression(dispatch) }

// Wait is the declaration of a function that returns an object with two methods. run looks
// until js, an expression or a function, finds a truthy value, and stop ends that. The
// arguments are those of js.
func Wait(js string) string {
	return "function (...args) {\nconst look = async () => (" + strings.TrimRight(js, "; \t\r\n") + "\n);\nreturn (" + expression(wait) + ")(look, args, " + clockKey + ");\n}"
}

// Look is the declaration to call on the object of Wait. It takes the time in milliseconds, 0
// for one look or null for no limit, and an element, or null. An element that leaves the page is the end too.
// Without wanted it returns true in place of the value, which can be one that JSON cannot tell.
const (
	Look = `async function (ms, element, wanted) {
	const value = await this.run(ms, element && (() => element.isConnected));
	return wanted ? value : !!value;
}`
	StopLooking = "function () { this.stop(); }"
)

// WebMCP is the declaration of a function that lists the tools of a document, or with a name and
// an input calls one of them.
func WebMCP() string { return expression(webMCP) }

// Tag is the declaration of a function that adds a tag: "script" or "style", an address or
// null, the content or null, and the type or an empty text.
func Tag() string { return expression(tag) }

// Passkeys is a script that gives navigator.credentials the hidden function of Bind with this
// name: it gets a request and returns the answer. Bind comes before it.
func Passkeys(name string) string {
	return fmt.Sprintf("(%s)(%q, %s)", expression(passkeys), Binding, quote(name))
}

// DropFunction is a declaration to call on an element of the page's own world, with
// DropArgs. It returns false when the element does not take the drop.
func DropFunction() string { return expression(drop) }

// PropertyFunction is a declaration to call on an element of the page's own world, with the
// name of a property and the wanted value. It returns an ExpectResult.
func PropertyFunction() string { return expression(property) }

// Binding is the name of the function that a page sends all calls through. After Bind it is
// an object of the page's own world, which the page does not see in a list of names.
const Binding = "__saltimbanqueBinding"

// maxCall is the longest call of a function. An event of a page has to hold it, where
// each character can take six bytes.
const maxCall = 2 << 20

// Bind is a script that adds a function of Go to window. It sends a BoundCall as text. A
// hidden one is not on window: our own scripts call it with Binding.call(name, ...args).
func Bind(name string, hidden bool) string {
	return fmt.Sprintf("(%s)(%q, %s, %t, %d)", expression(bindings), Binding, quote(name), hidden, maxCall)
}

// BoundCall is a call of a function of Bind, or the word of a WebSocket.
type BoundCall struct {
	Name   string            `json:"name"`
	Number int               `json:"number"`
	Args   []json.RawMessage `json:"args"`

	Socket *SocketCall `json:"socket"`
}

// Unbind is a script that takes a function of Bind away.
func Unbind(name string) string { return fmt.Sprintf("%s.remove(%s)", Binding, quote(name)) }

// AnswerFunction is a declaration that answers a BoundCall. It takes the number, the text
// of an error or null, and the value.
func AnswerFunction() string {
	return "function (...answer) { " + Binding + ".answer(...answer); }"
}

const (
	// sockets is the name of the function that takes orders for WebSockets.
	sockets = "__saltimbanqueSockets"

	// maxSocketText is how much of a message goes in one call.
	maxSocketText = maxCall / 2
)

// WebSocket is a script that takes the place of WebSocket. It sends SocketCalls, and obeys
// SocketOrder. Running it twice in one document does nothing.
func WebSocket() string {
	return fmt.Sprintf("(%s)(%q, %q, %d)", expression(webSocket), Binding, sockets, maxSocketText)
}

// SocketCall is what a WebSocket of a page tells.
type SocketCall struct {
	ID   int    `json:"id"`   // unique in the document
	Type string `json:"type"` // open, fromPage, fromServer, pageClosed or serverClosed

	URL       string `json:"url"`
	Protocols string `json:"protocols"` // with spaces between them

	Data   string `json:"data"` // base64 for a binary message
	Binary bool   `json:"binary"`
	More   bool   `json:"more"` // the message goes on in the next call

	Code   int    `json:"code"` // 1005 stands for none
	Reason string `json:"reason"`
}

// SocketOrder is a declaration that takes the id of a SocketCall, an order and its
// arguments: pass, connect, opened, sendToPage, sendToServer (data, binary), closePage or
// closeServer (code, reason).
func SocketOrder() string { return "function (...order) { " + sockets + "(...order); }" }

func quote(text string) string {
	raw, err := json.Marshal(text)
	if err != nil {
		panic(err) // a text always encodes
	}
	return string(raw)
}

// expression drops the comments of a script that have a line of their own, and the white
// space around each line: the browser gets it again for each document. No text of our
// scripts goes over the end of a line.
func expression(script string) string {
	var b strings.Builder
	for line := range strings.Lines(script) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "//") {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return strings.TrimSpace(b.String())
}
