package injected

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// A client of the DevTools protocol, just large enough for these tests: the
// scripts must be proven on their own, without the engine of the library.
type client struct {
	cmd    *exec.Cmd
	dir    string
	out    *os.File
	mu     sync.Mutex
	last   int
	wait   map[int]chan reply
	frames map[string]string // frame id to session of an out-of-process iframe
}

type reply struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Params json.RawMessage `json:"params"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type dict = map[string]any

var (
	browser *client
	site    *httptest.Server
	pages   sync.Map // path to HTML
)

func TestMain(m *testing.M) {
	code := runTests(m)
	os.Exit(code)
}

func runTests(m *testing.M) int {
	site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		html, ok := pages.Load(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, html.(string))
	}))
	defer site.Close()
	if path, err := (chromium.Kind{}).Find(false, ""); err == nil && runtime.GOOS != "windows" {
		if browser, err = launch(path); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer browser.close()
	}
	return m.Run()
}

func launch(path string) (*client, error) {
	dir, err := os.MkdirTemp("", "injected")
	if err != nil {
		return nil, err
	}
	childIn, out, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	in, childOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, "--headless", "--no-sandbox", "--remote-debugging-pipe", "--no-startup-window",
		"--user-data-dir="+dir, "--site-per-process", "--disable-back-forward-cache",
		"--disable-background-timer-throttling", "--disable-renderer-backgrounding", "--disable-backgrounding-occluded-windows")
	cmd.ExtraFiles = []*os.File{childIn, childOut}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	_ = childIn.Close()
	_ = childOut.Close()
	c := &client{cmd: cmd, dir: dir, out: out, wait: map[int]chan reply{}, frames: map[string]string{}}
	go c.read(in)
	return c, nil
}

func (c *client) read(in io.Reader) {
	r := bufio.NewReader(in)
	for {
		raw, err := r.ReadBytes(0)
		if err != nil {
			return
		}
		var msg reply
		if json.Unmarshal(raw[:len(raw)-1], &msg) != nil {
			continue
		}
		c.mu.Lock()
		ch := c.wait[msg.ID]
		delete(c.wait, msg.ID)
		if msg.Method == "Target.attachedToTarget" {
			var p struct {
				SessionID  string
				TargetInfo struct{ TargetID, Type string }
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.TargetInfo.Type == "iframe" {
				c.frames[p.TargetInfo.TargetID] = p.SessionID
			}
		}
		c.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

func (c *client) send(session, method string, params any) chan reply {
	ch := make(chan reply, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last++
	c.wait[c.last] = ch
	msg := dict{"id": c.last, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		panic(err)
	}
	_, _ = c.out.Write(append(raw, 0))
	return ch
}

func receive(ch chan reply, method string, out any) error {
	select {
	case r := <-ch:
		if r.Error != nil {
			return fmt.Errorf("%s: %s", method, r.Error.Message)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(r.Result, out)
	case <-time.After(15 * time.Second):
		return errors.New(method + ": no answer")
	}
}

func (c *client) call(session, method string, params, out any) error {
	return receive(c.send(session, method, params), method, out)
}

func (c *client) close() {
	_ = c.call("", "Browser.close", dict{}, nil)
	_ = c.cmd.Wait()
	_ = os.RemoveAll(c.dir)
}

// A tab is one page in its own context; a realm is one frame of it, with the adapter.
type tab struct {
	*realm
	target string
}

type realm struct {
	t       *testing.T
	session string // of the frame
	page    string // of the page: mouse and text go there
	frame   string
	context int
	adapter string // objectId, once it is used
}

const worldName = "saltimbanque"

func openTab(t *testing.T) *tab {
	t.Helper()
	if browser == nil {
		testserver.Browser(t)
		t.Skip("not on this system")
	}
	var ids struct{ BrowserContextID, TargetID, SessionID string }
	check(t, browser.call("", "Target.createBrowserContext", dict{}, &ids))
	check(t, browser.call("", "Target.createTarget", dict{"url": "about:blank", "browserContextId": ids.BrowserContextID}, &ids))
	check(t, browser.call("", "Target.attachToTarget", dict{"targetId": ids.TargetID, "flatten": true}, &ids))
	t.Cleanup(func() {
		_ = browser.call("", "Target.disposeBrowserContext", dict{"browserContextId": ids.BrowserContextID}, nil)
	})
	r := &realm{t: t, session: ids.SessionID, page: ids.SessionID, frame: ids.TargetID}
	r.send("Page.enable", dict{}, nil)
	r.send("Target.setAutoAttach", dict{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, nil)
	r.send("Emulation.setFocusEmulationEnabled", dict{"enabled": true}, nil)
	r.send("Emulation.setDeviceMetricsOverride", dict{"width": 1280, "height": 720, "deviceScaleFactor": 1, "mobile": false}, nil)
	r.send("Page.addScriptToEvaluateOnNewDocument", dict{"source": Early(), "worldName": worldName}, nil)
	return &tab{realm: r, target: ids.TargetID}
}

// open shows html in a new tab.
func open(t *testing.T, html string) *tab {
	t.Helper()
	p := openTab(t)
	p.load(serve(t, "/"+t.Name(), html))
	return p
}

func serve(t *testing.T, path, html string) string {
	path = strings.ReplaceAll(path, "#", "-")
	pages.Store(path, html)
	t.Cleanup(func() { pages.Delete(path) })
	return site.URL + path
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (r *realm) send(method string, params, out any) {
	r.t.Helper()
	check(r.t, browser.call(r.session, method, params, out))
}

func (p *tab) load(url string) {
	p.t.Helper()
	p.send("Page.navigate", dict{"url": url}, nil)
	p.waitFor("location.href !== 'about:blank' && document.readyState === 'complete'")
	p.enter()
}

func (r *realm) enter() {
	r.t.Helper()
	var world struct{ ExecutionContextID int }
	r.send("Page.createIsolatedWorld", dict{"frameId": r.frame, "worldName": worldName, "grantUniveralAccess": true}, &world)
	r.context, r.adapter = world.ExecutionContextID, ""
}

type remote struct {
	Result struct {
		Type, ObjectID string
		Value          json.RawMessage
	}
	ExceptionDetails *struct {
		Text      string
		Exception struct{ Description string }
	}
}

func (r *realm) finish(what string, res remote) json.RawMessage {
	r.t.Helper()
	if e := res.ExceptionDetails; e != nil {
		r.t.Fatalf("%s: %s %s", what, e.Text, e.Exception.Description)
	}
	return res.Result.Value
}

// eval runs an expression in the page's own world of the main frame.
func (r *realm) eval(expression string) string {
	r.t.Helper()
	var res remote
	r.send("Runtime.evaluate", dict{"expression": expression, "returnByValue": true, "awaitPromise": true}, &res)
	return string(r.finish(expression, res))
}

func (r *realm) waitFor(expression string) {
	r.t.Helper()
	for range 2000 {
		if r.eval("!!("+expression+")") == "true" {
			return
		}
		time.Sleep(3 * time.Millisecond)
	}
	r.t.Fatalf("never true: %s", expression)
}

func (r *realm) use() string {
	r.t.Helper()
	if r.adapter == "" {
		var res remote
		r.send("Runtime.evaluate", dict{"expression": Source(Options{Browser: "chromium", TestIDAttribute: "data-testid"}), "contextId": r.context}, &res)
		r.finish("source", res)
		r.adapter = res.Result.ObjectID
	}
	return r.adapter
}

func (r *realm) start(m Method, args any) chan reply {
	r.t.Helper()
	return browser.send(r.session, "Runtime.callFunctionOn", dict{
		"objectId": r.use(), "functionDeclaration": Function(m), "arguments": []dict{{"value": args}},
		"returnByValue": m != Element, "awaitPromise": true, "userGesture": true,
	})
}

func (r *realm) end(m Method, ch chan reply, out any) {
	r.t.Helper()
	var res remote
	check(r.t, receive(ch, string(m), &res))
	value := r.finish(string(m), res)
	if s, ok := out.(*string); ok && m == Element {
		*s = res.Result.ObjectID
		return
	}
	check(r.t, json.Unmarshal(value, out))
}

// call runs one function of the adapter.
func call[R any](r *realm, m Method, args any) R {
	r.t.Helper()
	var out R
	r.end(m, r.start(m, args), &out)
	return out
}

func query(selector string, budget time.Duration) Query {
	return Query{Selector: selector, Strict: true, FrameVisible: true, BudgetMS: int(budget.Milliseconds()), AmbiguityMS: AmbiguityMS}
}

func (r *realm) mouse(events ...dict) {
	r.t.Helper()
	var sent []chan reply
	for _, e := range events {
		sent = append(sent, browser.send(r.page, "Input.dispatchMouseEvent", e))
	}
	for _, ch := range sent {
		check(r.t, receive(ch, "mouse", nil))
	}
}

func (r *realm) move(p Point) {
	r.t.Helper()
	r.mouse(dict{"type": "mouseMoved", "x": p.X, "y": p.Y})
}

func (r *realm) press(p Point) {
	r.t.Helper()
	at := func(kind string, buttons int) dict {
		return dict{"type": kind, "x": p.X, "y": p.Y, "button": "left", "buttons": buttons, "clickCount": 1}
	}
	r.mouse(dict{"type": "mouseMoved", "x": p.X, "y": p.Y}, at("mousePressed", 1), at("mouseReleased", 0))
}

func (r *realm) insertText(text string) {
	r.t.Helper()
	check(r.t, browser.call(r.page, "Input.insertText", dict{"text": text}, nil))
}

// child enters the iframe that the selector finds, in its own process or not.
func (r *realm) child(selector string) *realm {
	r.t.Helper()
	found := call[ResolveResult](r, Resolve, ResolveArgs{Query: query(selector, time.Second), IFrame: true})
	if found.Status != OK {
		r.t.Fatalf("iframe %s: %+v", selector, found)
	}
	var object string
	r.end(Element, r.start(Element, found.ID), &object)
	var node struct{ Node struct{ FrameID string } }
	r.send("DOM.describeNode", dict{"objectId": object}, &node)
	child := &realm{t: r.t, session: r.session, page: r.page, frame: node.Node.FrameID}
	browser.mu.Lock()
	if session, ok := browser.frames[child.frame]; ok {
		child.session = session
	}
	browser.mu.Unlock()
	child.enter()
	return child
}
