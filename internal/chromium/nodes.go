package chromium

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// about runs one command about an object on the session that it lives in.
func about(ctx context.Context, o driver.Object, method string, args params, result any) error {
	args["objectId"] = o.Ref
	return nodeFailure(o.World.(*World).session.Call(ctx, method, args, result))
}

func nodeFailure(err error) error {
	refused, ok := errors.AsType[*cdp.Error](err)
	if !ok {
		return translate(err)
	}
	says := func(texts ...string) bool {
		for _, text := range texts {
			if strings.Contains(refused.Message, text) {
				return true
			}
		}
		return false
	}
	switch {
	case says("does not have a layout object", "Could not compute"):
		return driver.ErrNoLayout
	case says("detached from document"):
		return driver.ErrNoNode
	case says("Cannot find context", "Could not find object", "Could not find node", "No node", "Inspected target navigated", "Frame with the given"):
		return fmt.Errorf("%w: %s", driver.ErrWorldEnded, refused.Message)
	}
	return translate(err)
}

type listener struct {
	Type          string `json:"type"`
	BackendNodeID int    `json:"backendNodeId"`
}

func listeners(ctx context.Context, node driver.Object) ([]listener, error) {
	var res struct {
		Listeners []listener `json:"listeners"`
	}
	err := about(ctx, node, "DOMDebugger.getEventListeners", params{}, &res)
	return res.Listeners, err
}

// pathJS lists the node and what is around it, up to below the body. It runs among the
// scripts of the page, which can have a class Node of their own, so it uses no global
// name. It ends where the page has changed what it reads: a form can show a field as its
// parentNode, and the way up is a circle then.
const pathJS = `function() {
	const path = [];
	const above = n => n.assignedSlot || n.parentNode || n.nodeType === 11 && n.host || null;
	try {
		for (let n = this; n; n = above(n)) {
			const up = above(n), top = up && above(up);
			if (n.nodeType === 9 || up && up.nodeType === 9 || top && top.nodeType === 9)
				break;
			for (let i = 0; i < path.length; i++) {
				if (path[i] === n)
					return path;
			}
			path[path.length] = n;
		}
	} catch {}
	return path;
}`

// Listens asks the browser about each node. The console function getEventListeners would
// need one command for all, but it runs in the page: one that has its own function of that
// name would get the call.
func (p *Page) Listens(ctx context.Context, node driver.Object, events []string) (bool, error) {
	v, err := node.World.Call(ctx, driver.Call{Source: pathJS, Function: true, This: &node, Keep: true})
	if err != nil || v.Object == nil {
		return false, err
	}
	defer node.World.Release(*v.Object)
	path, err := p.Properties(ctx, *v.Object)
	if err != nil {
		return false, err
	}
	found := make([]bool, len(path))
	failed := make([]error, len(path))
	var all sync.WaitGroup
	for i, item := range path {
		all.Go(func() {
			defer node.World.Release(item.Value)
			if strings.Trim(item.Name, "0123456789") != "" {
				return // not a place in the list
			}
			var list []listener
			list, failed[i] = listeners(ctx, item.Value)
			found[i] = slices.ContainsFunc(list, func(l listener) bool { return slices.Contains(events, l.Type) })
		})
	}
	all.Wait()
	if slices.Contains(found, true) {
		return true, nil
	}
	return false, errors.Join(failed...)
}

// Adopt finds the node by its number.
//
// DOM.describeNode would tell the number, but with all attributes of the node, and a page
// can make those 100 MB long. A listener has the number too, and those of the isolated
// world are hidden from the page.
func (p *Page) Adopt(ctx context.Context, node driver.Object, to driver.World) (driver.Object, error) {
	const listen = "function() { EventTarget.prototype.addEventListener.call(this, 'saltimbanque', Object) }"
	node.World.Post(driver.Call{Source: listen, Function: true, This: &node})
	list, err := listeners(ctx, node)
	if err != nil {
		return driver.Object{}, err
	}
	if len(list) == 0 {
		return driver.Object{}, driver.ErrNoNode
	}
	return to.(*World).resolve(ctx, list[0].BackendNodeID)
}

// resolve returns the node with this number.
func (w *World) resolve(ctx context.Context, backendNodeID int) (driver.Object, error) {
	// The number of a dead context can belong to another document by now.
	if !w.alive() {
		return driver.Object{}, driver.ErrWorldEnded
	}
	var res struct {
		Object remoteObject `json:"object"`
	}
	err := w.session.Call(ctx, "DOM.resolveNode", params{"backendNodeId": backendNodeID, "executionContextId": w.id}, &res)
	if isRefused(err) {
		return driver.Object{}, fmt.Errorf("%w: %w", driver.ErrWorldEnded, err)
	}
	if err != nil {
		return driver.Object{}, translate(err)
	}
	if !w.alive() || res.Object.ObjectID == "" || res.Object.Subtype == "null" {
		return driver.Object{}, driver.ErrWorldEnded
	}
	return *w.object(res.Object.ObjectID), nil
}

// ContentFrame asks for the window of the element, which names its frame. It does not use
// DOM.describeNode, see Adopt.
func (p *Page) ContentFrame(ctx context.Context, element driver.Object) (driver.FrameID, error) {
	var res struct {
		Result struct {
			ObjectID string `json:"objectId"`
			Window   struct {
				Value struct {
					FrameID driver.FrameID `json:"context"`
				} `json:"value"`
			} `json:"deepSerializedValue"`
		} `json:"result"`
	}
	if err := about(ctx, element, "Runtime.callFunctionOn", params{
		"functionDeclaration":  "function() { return this.contentWindow }",
		"serializationOptions": params{"serialization": "deep", "maxDepth": 0},
	}, &res); err != nil {
		return "", err
	}
	if res.Result.ObjectID != "" {
		element.World.Release(driver.Object{Ref: res.Result.ObjectID})
	}
	return res.Result.Window.Value.FrameID, nil
}

// FrameElement returns the iframe element of a frame.
func (p *Page) FrameElement(ctx context.Context, f driver.FrameID, in driver.World) (driver.Object, error) {
	w := in.(*World)
	var res struct {
		BackendNodeID int `json:"backendNodeId"`
	}
	if err := w.session.Call(ctx, "DOM.getFrameOwner", params{"frameId": string(f)}, &res); err != nil {
		if isRefused(err) {
			return driver.Object{}, driver.ErrFrameGone
		}
		return driver.Object{}, translate(err)
	}
	return w.resolve(ctx, res.BackendNodeID)
}

type rawQuad [8]float64

func (v rawQuad) quad() driver.Quad {
	return driver.Quad{{X: v[0], Y: v[1]}, {X: v[2], Y: v[3]}, {X: v[4], Y: v[5]}, {X: v[6], Y: v[7]}}
}

// layOut makes the page compute positions before the next command reads them: the
// DOM domain reports the last layout, which a script can have made wrong since.
// It costs no round trip, because a renderer handles commands in order.
func layOut(node driver.Object) {
	node.World.(*World).session.Send("Runtime.callFunctionOn", params{
		"objectId": node.Ref, "functionDeclaration": "function() { (this.parentElement || this).getBoundingClientRect?.() }",
	}, nil)
}

// Box returns the CSS boxes of the node.
func (p *Page) Box(ctx context.Context, node driver.Object) (driver.Box, error) {
	var res struct {
		Model struct {
			Content rawQuad `json:"content"`
			Border  rawQuad `json:"border"`
		} `json:"model"`
	}
	layOut(node)
	if err := about(ctx, node, "DOM.getBoxModel", params{}, &res); err != nil {
		return driver.Box{}, err
	}
	return driver.Box{Content: res.Model.Content.quad(), Border: res.Model.Border.quad()}, nil
}

// ScrollIntoView scrolls through all iframes. The position is final when it returns.
func (p *Page) ScrollIntoView(ctx context.Context, node driver.Object) error {
	return about(ctx, node, "DOM.scrollIntoViewIfNeeded", params{}, nil)
}

// SetFiles gives files to a file input.
func (p *Page) SetFiles(ctx context.Context, input driver.Object, paths []string) error {
	return about(ctx, input, "DOM.setFileInputFiles", params{"files": paths}, nil)
}

// Properties returns the own properties that hold an object.
func (p *Page) Properties(ctx context.Context, o driver.Object) ([]driver.Property, error) {
	var res struct {
		Result []struct {
			Name  string        `json:"name"`
			Value *remoteObject `json:"value"`
		} `json:"result"`
	}
	if err := about(ctx, o, "Runtime.getProperties", params{"ownProperties": true}, &res); err != nil {
		return nil, err
	}
	var list []driver.Property
	for _, r := range res.Result {
		if r.Value != nil && r.Value.ObjectID != "" {
			list = append(list, driver.Property{Name: r.Name, Value: driver.Object{World: o.World, Ref: r.Value.ObjectID}})
		}
	}
	return list, nil
}

// ClosedRoots looks once at each process.
func (p *Page) ClosedRoots(ctx context.Context, worlds []driver.World) map[driver.World][]driver.Object {
	bySession := map[*cdp.Session][]*World{}
	for _, w := range worlds {
		w := w.(*World)
		bySession[w.session] = append(bySession[w.session], w)
	}
	var mu sync.Mutex
	found := map[driver.World][]driver.Object{}
	var wait sync.WaitGroup
	for session, here := range bySession {
		wait.Go(func() {
			numbers := closedRoots(ctx, session)
			for _, w := range here {
				roots, searched := numbers[w.frameID]
				if !searched {
					continue
				}
				wait.Go(func() {
					objects := make([]driver.Object, len(roots))
					for i, number := range roots {
						var err error
						if objects[i], err = w.resolve(ctx, number); err != nil {
							w.Release(objects[:i]...)
							return
						}
					}
					mu.Lock()
					defer mu.Unlock()
					found[w] = objects
				})
			}
		})
	}
	wait.Wait()
	return found
}

type documentNode struct {
	NodeID         int            `json:"nodeId"`
	ParentID       int            `json:"parentId"`
	BackendNodeID  int            `json:"backendNodeId"`
	FrameID        driver.FrameID `json:"frameId"`
	ShadowRootType string         `json:"shadowRootType"`
	ShadowRoots    []documentNode `json:"shadowRoots"`
}

// closedRoots returns the numbers of the closed roots in the frames of one process.
// DOM.describeNode is no way to do this: it fails on a document with more than some 150
// nested elements.
func closedRoots(ctx context.Context, session *cdp.Session) map[driver.FrameID][]int {
	var document struct {
		Nodes []documentNode `json:"nodes"`
	}
	session.Send("DOM.enable", nil, nil)
	err := session.Call(ctx, "DOM.getFlattenedDocument", params{"depth": -1, "pierce": true}, &document)
	session.Send("DOM.disable", nil, nil)
	if err != nil {
		return nil
	}
	parents, frames, closed := map[int]int{}, map[int]driver.FrameID{}, []documentNode{}
	for _, n := range document.Nodes {
		parents[n.NodeID] = n.ParentID
		frames[n.NodeID] = n.FrameID
		for _, root := range n.ShadowRoots {
			parents[root.NodeID] = n.NodeID
			if root.ShadowRootType == "closed" {
				closed = append(closed, root)
			}
		}
	}
	// The topmost element below the document knows the frame.
	frameOf := func(node int) driver.FrameID {
		for parents[parents[node]] != 0 {
			node = parents[node]
		}
		return frames[node]
	}
	found := map[driver.FrameID][]int{}
	for _, n := range document.Nodes {
		if n.FrameID != "" && parents[n.ParentID] == 0 {
			found[n.FrameID] = nil
		}
	}
	for _, root := range closed {
		found[frameOf(root.NodeID)] = append(found[frameOf(root.NodeID)], root.BackendNodeID)
	}
	return found
}
