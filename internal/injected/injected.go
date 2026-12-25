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
	//go:embed bindings.js
	bindings string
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
	ToldText    = "text"    // a key or a text came to the document
)

// Version names the vendored script and the tool that minified it.
func Version() string { return version }

// Source is the expression that builds the adapter. Evaluate it in the isolated
// world of a frame, with returnByValue false. Playwright's script goes around faults of
// the browser with this name. testIDAttribute is used to describe elements in errors.
func Source(browser, testIDAttribute string) string {
	return "((options) => {\n" + expression(early) + "\n" + "const module = {};\n" + playwright +
		"\nconst injected = new (module.exports.InjectedScript())(globalThis, options);\n(" +
		expression(search) + ")(injected);\nreturn (" + expression(adapter) +
		")(injected, globalThis.__saltimbanqueRelay);\n})(" + options(browser, testIDAttribute) + ")"
}

func options(browser, testIDAttribute string) string {
	text, err := json.Marshal(map[string]any{
		"isUnderTest":              false,
		"sdkLanguage":              "javascript",
		"frameSeq":                 0,
		"testIdAttributeName":      testIDAttribute,
		"stableRafCount":           1,
		"browserName":              browser,
		"shouldPrependErrorPrefix": false,
		"isUtilityWorld":           true,
		"customEngines":            []any{},
	})
	if err != nil {
		panic(err) // a map of plain values always encodes
	}
	return string(text)
}

// Method is a function of the adapter.
type Method string

// The functions of the adapter, each with its argument and result types.
const (
	Resolve   Method = "resolve"  // ResolveArgs, ResolveResult
	Target    Method = "target"   // TargetArgs, TargetResult
	Scripts   Method = "scripts"  // ScriptsArgs, ScriptsResult
	Focus     Method = "focus"    // FocusArgs, FocusResult
	Focused   Method = "focused"  // FocusedArgs, FocusResult
	Blur      Method = "blur"     // Query, Result
	Fill      Method = "fill"     // FillArgs, FillResult
	Filled    Method = "filled"   // FilledArgs, FilledResult
	Select    Method = "select"   // SelectArgs, SelectResult
	Upload    Method = "upload"   // UploadArgs, Result
	SetFiles  Method = "setFiles" // SetFilesArgs, Result
	Uploaded  Method = "uploaded" // IDArgs, Result: Count is the number of files the page got
	HitTest   Method = "hitTest"  // HitTestArgs, HitTestResult
	Finish    Method = "finish"   // FinishArgs, FinishResult
	StopGuard Method = "stop"     // StopArgs, StopResult
	Stray     Method = "stray"    // StrayArgs, Result: Covered when another element got the press
	Expect    Method = "expect"   // ExpectArgs, ExpectResult
	Read      Method = "read"     // ReadArgs, ReadResult
	Explain   Method = "explain"  // ExplainArgs, ExplainResult
	Element   Method = "element"  // an element id; call it with returnByValue false
	Elements  Method = "elements" // a selector; call it with returnByValue false: an array of nodes
	Hold      Method = "hold"     // a node by objectId; returns Result with its id
	Abort     Method = "abort"    // the number of a call that Go gave up; returns what its last look found, or null
)

// Function is the declaration that calls m on the adapter. A second argument, a
// number that is not used again in this document, makes it possible to abort the call.
func Function(m Method) string {
	return "function (args, call) { return this." + string(m) + "(args, call); }"
}

// DispatchFunction is a declaration to call on an element of the page's own
// world, with the event type and the event init object as arguments.
func DispatchFunction() string { return expression(dispatch) }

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

// BoundCall is a call of a function of Bind.
type BoundCall struct {
	Name   string            `json:"name"`
	Number int               `json:"number"`
	Args   []json.RawMessage `json:"args"`
}

// Unbind is a script that takes a function of Bind away.
func Unbind(name string) string { return fmt.Sprintf("%s.remove(%s)", Binding, quote(name)) }

// AnswerFunction is a declaration that answers a BoundCall. It takes the number, the text
// of an error or null, and the value.
func AnswerFunction() string {
	return "function (...answer) { " + Binding + ".answer(...answer); }"
}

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
