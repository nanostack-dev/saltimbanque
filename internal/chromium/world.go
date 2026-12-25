package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// World is an execution context.
type World struct {
	session *cdp.Session
	kind    driver.WorldKind
	frameID driver.FrameID
	id      int    // reused by other documents: only for DOM.resolveNode
	unique  string // never reused
	ended   chan struct{}
	large   *largeScripts

	// Guarded by Page.mu.
	frame  *frame
	ending bool // ended closes soon
}

var _ driver.World = (*World)(nil)

// Kind tells whether the world is that of the page.
func (w *World) Kind() driver.WorldKind { return w.kind }

func (w *World) alive() bool {
	select {
	case <-w.ended:
		return false
	default:
		return true
	}
}

type argument struct {
	Value               json.RawMessage `json:"value,omitempty"`
	ObjectID            string          `json:"objectId,omitempty"`
	UnserializableValue string          `json:"unserializableValue,omitempty"`
}

type callFunctionParams struct {
	Function        string     `json:"functionDeclaration"`
	ObjectID        string     `json:"objectId,omitempty"`
	UniqueContextID string     `json:"uniqueContextId,omitempty"`
	Arguments       []argument `json:"arguments"`
	ReturnByValue   bool       `json:"returnByValue"`
	AwaitPromise    bool       `json:"awaitPromise"`
	UserGesture     bool       `json:"userGesture"`
}

type evaluateParams struct {
	Expression      string `json:"expression"`
	UniqueContextID string `json:"uniqueContextId"`
	ReturnByValue   bool   `json:"returnByValue"`
	AwaitPromise    bool   `json:"awaitPromise"`
	UserGesture     bool   `json:"userGesture"`
}

// largeScript is the length from which on it is worth to keep the encoded form.
const largeScript = 64 << 10

// largeScripts keeps the last large script as JSON. The same one goes into each document,
// and to encode it took more memory than all else that this process needs for a page.
type largeScripts struct {
	mu     sync.Mutex
	source string
	json   []byte
}

func (l *largeScripts) command(p evaluateParams) cdp.Encoded {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.source != p.Expression {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)     // it would make the script a tenth longer
		_ = e.Encode(p.Expression) // a string always encodes
		l.source, l.json = p.Expression, bytes.TrimSpace(b.Bytes())
	}
	p.Expression = ""
	rest, _ := json.Marshal(p)
	const empty = `{"expression":""`
	return slices.Concat([]byte(`{"expression":`), l.json, rest[len(empty):])
}

// command returns the command for a script. The answer of one that waits is a value, or
// an object when the caller keeps it.
func (w *World) command(c driver.Call, waits bool) (method string, args any) {
	byValue := waits && !c.Keep
	if !c.Function {
		p := evaluateParams{Expression: c.Source, UniqueContextID: w.unique, ReturnByValue: byValue, AwaitPromise: waits, UserGesture: waits}
		if len(c.Source) >= largeScript {
			return "Runtime.evaluate", w.large.command(p)
		}
		return "Runtime.evaluate", p
	}
	p := callFunctionParams{Function: c.Source, Arguments: make([]argument, len(c.Args)), ReturnByValue: byValue, AwaitPromise: waits, UserGesture: waits}
	if c.This != nil {
		p.ObjectID = c.This.Ref
	} else {
		p.UniqueContextID = w.unique
	}
	for i, a := range c.Args {
		p.Arguments[i] = argument{Value: a.JSON, UnserializableValue: a.Number}
		if a.Object != nil {
			p.Arguments[i].ObjectID = a.Object.Ref
		}
	}
	return "Runtime.callFunctionOn", p
}

// Call waits for the answer, the end of the document, or ctx.
func (w *World) Call(ctx context.Context, c driver.Call) (driver.Value, error) {
	if err := ctx.Err(); err != nil {
		return driver.Value{}, err
	}
	method, args := w.command(c, true)
	call := w.session.Start(method, args)
	select {
	case r := <-call.Reply():
		return w.result(r)
	case <-ctx.Done():
		call.Cancel()
		return driver.Value{}, ctx.Err()
	case <-w.ended:
		// The answer can already be there when a call ends its own document.
		select {
		case r := <-call.Reply():
			return w.result(r)
		case <-time.After(20 * time.Millisecond):
		}
		call.Cancel()
		return driver.Value{}, driver.ErrWorldEnded
	}
}

// Post starts a script without waiting for it.
func (w *World) Post(c driver.Call) {
	if w.alive() {
		method, args := w.command(c, false)
		w.session.Send(method, args, nil)
	}
}

// Release forgets objects without waiting.
func (w *World) Release(objects ...driver.Object) {
	if !w.alive() {
		return
	}
	for _, o := range objects {
		w.session.Send("Runtime.releaseObject", params{"objectId": o.Ref}, nil)
	}
}

func (w *World) result(r cdp.Reply) (driver.Value, error) {
	var res struct {
		Result    remoteObject      `json:"result"`
		Exception *exceptionDetails `json:"exceptionDetails"`
	}
	if err := r.Decode(&res); err != nil {
		return driver.Value{}, scriptFailure(err)
	}
	if res.Exception != nil {
		return driver.Value{}, &driver.ScriptError{Message: res.Exception.message()}
	}
	if res.Result.ObjectID != "" {
		return driver.Value{Object: w.object(res.Result.ObjectID)}, nil
	}
	return res.Result.value(), nil
}

func (w *World) object(id string) *driver.Object { return &driver.Object{World: w, Ref: id} }

// scriptFailure tells a value that cannot be returned, which is final, from a document
// that is gone.
func scriptFailure(err error) error {
	refused, ok := errors.AsType[*cdp.Error](err)
	if !ok {
		return translate(err)
	}
	for _, text := range []string{"Object reference chain is too long", "Object couldn't be returned by value", "Cannot return"} {
		if strings.Contains(refused.Message, text) {
			return &driver.ScriptError{Message: "the result cannot be converted to JSON"}
		}
	}
	for _, text := range []string{"Invalid parameters", "JavaScript world"} {
		if strings.Contains(refused.Message, text) {
			return translate(err)
		}
	}
	return fmt.Errorf("%w: %s", driver.ErrWorldEnded, refused.Message)
}
