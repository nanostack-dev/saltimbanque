package chromium

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// remote is a session beside those that the driver needs, so that what somebody turns on in it
// does not reach them.
type remote struct{ root, cdp *cdp.Session }

// NewSession is a part of driver.Remote.
func (b *Browser) NewSession(ctx context.Context, _ driver.FrameID, receive func(string, json.RawMessage)) (driver.Session, error) {
	return orNil(b.attach(ctx, "Target.attachToBrowserTarget", nil, receive))
}

// NewSession is a part of driver.Remote.
func (p *Page) NewSession(ctx context.Context, frame driver.FrameID, receive func(string, json.RawMessage)) (driver.Session, error) {
	p.mu.Lock()
	f := p.frames[frame]
	s := p.rootedAt(f)
	p.mu.Unlock()
	switch {
	case f == nil:
		return nil, driver.ErrFrameGone
	case s == nil:
		return nil, driver.ErrShared
	}
	return orNil(p.browser.attachTo(ctx, s.targetID, receive))
}

// orNil keeps a nil pointer from becoming an interface that is not nil.
func orNil(r *remote, err error) (driver.Session, error) {
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (b *Browser) attachTo(ctx context.Context, target string, receive func(string, json.RawMessage)) (*remote, error) {
	return b.attach(ctx, "Target.attachToTarget", params{"targetId": target, "flatten": true}, receive)
}

// attach opens another session with a target that has one. onAttached hears of it too, and does
// nothing.
func (b *Browser) attach(ctx context.Context, method string, args any, receive func(string, json.RawMessage)) (*remote, error) {
	type answer struct {
		SessionID string `json:"sessionId"`
	}
	r := &remote{root: b.root}
	_, err := create(ctx, b, method, args, func(a answer, late bool) {
		switch {
		case a.SessionID == "":
		case late:
			b.root.Send("Target.detachFromTarget", params{"sessionId": a.SessionID}, nil)
		default:
			s := b.conn.Session(a.SessionID)
			r.cdp = s
			s.Handle(func(method string, raw json.RawMessage) {
				receive(method, raw)
				if method == "Inspector.targetCrashed" {
					s.Close(cdp.ErrCrashed) // or a command waits for ever
				}
			})
		}
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Send is a part of driver.Session.
func (r *remote) Send(ctx context.Context, method string, args json.RawMessage) (json.RawMessage, error) {
	var result json.RawMessage
	var sent any
	if args != nil {
		sent = cdp.Encoded(args)
	}
	return result, r.failure(r.cdp.Call(ctx, method, sent, &result))
}

func (r *remote) failure(err error) error {
	if errors.Is(err, cdp.ErrSessionClosed) {
		return driver.ErrDetached
	}
	if refused, ok := errors.AsType[*cdp.Error](err); ok { // who has sent the command knows its name
		text := refused.Message
		if refused.Data != "" {
			text += " (" + refused.Data + ")"
		}
		return &driver.Refused{Text: text}
	}
	return translate(err)
}

// Done is a part of driver.Session.
func (r *remote) Done() <-chan struct{} { return r.cdp.Done() }

// Close is a part of driver.Session.
func (r *remote) Close(ctx context.Context) error {
	if err := r.cdp.Err(); err != nil {
		return r.failure(err)
	}
	err := r.root.Call(ctx, "Target.detachFromTarget", params{"sessionId": r.cdp.ID()}, nil)
	if isRefused(err) {
		return driver.ErrDetached // since
	}
	return translate(err)
}

// drop ends the session without waiting.
func (r *remote) drop() {
	r.root.Send("Target.detachFromTarget", params{"sessionId": r.cdp.ID()}, nil)
}
