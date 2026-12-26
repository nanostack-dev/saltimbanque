package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// FileChooser is a file input that asks for files, see Page.FileChooser.
//
//saltimbanquetest:wrap
type FileChooser struct{ chooserState }

type chooserState struct {
	page     *Page
	number   int
	input    *handle
	multiple bool
}

// keptChoosers is how many inputs a page keeps for the locators of old choosers.
const keptChoosers = 100

// onFileChooser runs with browserState.mu held.
func (p *Page) onFileChooser(e driver.FileChooserOpened) {
	f := p.frameIDs[e.Frame]
	if f == nil || f.worlds[utilityWorld] == nil || f.worlds[utilityWorld].js != e.World {
		return
	}
	p.chooserCount++
	c := &FileChooser{chooserState{page: p, number: p.chooserCount, input: &handle{ctx: f.worlds[utilityWorld], object: e.Input}, multiple: e.Multiple}}
	if p.choosers == nil {
		p.choosers = map[int]*FileChooser{}
	}
	p.choosers[c.number] = c
	delete(p.choosers, c.number-keptChoosers)
	p.chooserWaiters = deliver(p.chooserWaiters, c, nil)
	publish(p, &p.on.chooser, &p.context.on.chooser, chooserCalls, 0, c)
}

// OnFileChooser calls fn when the page asks for files. The browser shows no window while
// somebody listens. A page that gets no files goes on as if a person took their time.
func (p *Page) OnFileChooser(fn func(*FileChooser)) *Listener {
	return listen(&p.on.chooser, fn, p, p.heard)
}

// FileChooser runs action and returns the file chooser that it opens. No window comes. For
// an input that is in the page, shown or hidden, Locator.SetInputFiles is enough. Calls of
// FileChooser on one page must not overlap: each takes one chooser.
//
//	chooser, err := page.FileChooser(ctx, func(ctx context.Context) error {
//		return page.GetByRole("button", saltimbanque.Name("Add a photo")).Click(ctx)
//	})
//	if err != nil {
//		return err
//	}
//	return chooser.SetFiles(ctx, saltimbanque.File{Path: "photo.jpg"})
func (p *Page) FileChooser(ctx context.Context, action func(context.Context) error) (c *FileChooser, err error) {
	const what = "file chooser"
	err = p.around(ctx, what, "", func(ctx context.Context) error {
		mu := &p.browser.mu
		mu.Lock()
		p.choosing++
		ready := p.watching()
		mu.Unlock()
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			p.choosing--
			p.watch()
		}()
		select {
		case <-ready:
		case <-ctx.Done():
			return p.fail(what, "", nil, "", ctx.Err())
		}
		c, err = awaitArrival(ctx, p, what, &p.chooserWaiters, action)
		return err
	})
	return c, err
}

// Page returns the page that asks.
func (c *FileChooser) Page() *Page { return c.page }

// Multiple reports whether the input takes more than one file.
func (c *FileChooser) Multiple() bool { return c.multiple }

// Locator returns the input. It finds nothing when the page has not put the input into the
// document. SetFiles works then too.
func (c *FileChooser) Locator() *Locator {
	return c.input.frame().scope().with(chooserEngine + "=" + strconv.Itoa(c.number))
}

// chooserEngine finds the input of a file chooser by its number.
const chooserEngine = "internal:chooser"

var chooserPart = regexp.MustCompile(chooserEngine + `=(\d+)`)

// chosen puts the number that the page gives to the input of a chooser into a selector.
func (s *spot) chosen(ctx context.Context, selector string, failed error) (string, error) {
	return chooserPart.ReplaceAllStringFunc(selector, func(part string) string {
		number, _ := strconv.Atoi(chooserPart.FindStringSubmatch(part)[1])
		s.page.browser.mu.Lock()
		c := s.page.choosers[number]
		s.page.browser.mu.Unlock()
		if c == nil {
			failed = &obstacle{kind: ErrNotFound, final: true, reason: fmt.Sprintf("the page has opened more than %d file choosers since", keptChoosers)}
			return part
		}
		a, err := s.frame.adapter(ctx)
		if err == nil && a.ctx != c.input.ctx {
			err = &obstacle{kind: ErrNotFound, final: true, reason: errChooserGone.Error()}
		}
		var r injected.Result
		if err == nil {
			err = a.call(ctx, injected.Function(injected.Hold), &r, c.input)
		}
		if err != nil {
			failed = err
		}
		return fmt.Sprintf("%s%d", ownerEngine, r.ID)
	}), failed
}

var errChooserGone = errors.New("the document that opened the file chooser is gone")

// SetFiles gives files to the input, as Locator.SetInputFiles does. Without files it
// empties the input.
func (c *FileChooser) SetFiles(ctx context.Context, files ...File) error {
	const op, target = "upload", "file chooser"
	p := c.page
	return p.perform(ctx, op, target, func(ctx context.Context) error {
		ctx, cancel := p.actionContext(ctx)
		defer cancel()
		u, err := c.page.newUpload(files)
		if err != nil {
			return p.fail(op, target, ErrInvalid, "", err)
		}
		if err = c.set(ctx, u); err == nil {
			return nil
		}
		if o, ok := errors.AsType[*obstacle](err); ok {
			return p.fail(op, target, o.kind, o.reason, ctx.Err())
		}
		if retriable(err) {
			return p.fail(op, target, ErrClosed, errChooserGone.Error(), err)
		}
		return p.fail(op, target, nil, "", err)
	})
}

func (c *FileChooser) set(ctx context.Context, u *upload) error {
	a, err := c.input.frame().adapter(ctx)
	if err != nil {
		return err
	}
	if a.ctx != c.input.ctx {
		return errContextLost
	}
	b := c.page.beginBarrier()
	defer b.end()
	inPage := len(u.paths) == 0
	var r injected.Result
	args := injected.ChooseArgs{Count: u.count, Directory: u.directory, Set: inPage, Files: u.files}
	if err := a.call(ctx, injected.ChooseFunction(), &r, c.input, args); err != nil {
		return err
	}
	if r.Status == injected.Failed {
		return &obstacle{kind: ErrInvalid, reason: r.Reason}
	}
	if !inPage {
		if err := c.page.setPaths(ctx, c.input, u); err != nil {
			return err
		}
		if u.directory {
			return c.page.awaitDirectory(ctx, c.input)
		}
	}
	return c.page.afterInput(b.finish(ctx))
}
