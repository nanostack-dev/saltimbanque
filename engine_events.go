package saltimbanque

import (
	"errors"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// receive applies what the driver says. The driver calls it in the order of the browser.
func (b *Browser) receive(id driver.PageID, events ...driver.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pages[id]
	for _, e := range events {
		switch e := e.(type) {
		case driver.BrowserGone:
			b.onGone()
		case driver.PageOpened:
			b.onPageOpened(id, e)
		case driver.DownloadProgress:
			b.onDownloadProgress(e)
		default:
			switch {
			case p != nil:
				p.apply(e)
			case id == "":
				b.onWorker(e)
				b.onTraffic(nil, e)
			} // or the page was refused
		}
	}
	if p != nil {
		p.notify()
	}
}

func (p *Page) apply(e driver.Event) {
	switch e := e.(type) {
	case driver.PageReady:
		p.finishInit(settingError(e.Err))
	case driver.PageCrashed:
		must(p, &p.on.crashed, &p.context.on.crashed, p)
		p.end(crash(e.Reason))
	case driver.PageClosed:
		p.browser.onPageGone(p, errPageClosed)
	case driver.FrameAttached:
		p.attachFrame(e.Frame, e.Parent, e.OwnViewport)
	case driver.FrameMoved:
		p.inFrame(e.Frame, func(f *Frame) { f.ownViewport = e.OwnViewport })
	case driver.FrameDetached:
		p.inFrame(e.Frame, (*Frame).remove)
	case driver.NavigationRequested:
		p.inFrame(e.Frame, func(f *Frame) { f.requested("", nil) })
	case driver.NavigationDropped:
		p.inFrame(e.Frame, func(f *Frame) { f.dropped(e.Why) })
	case driver.Navigated:
		p.inFrame(e.Frame, func(f *Frame) {
			if e.SameDocument {
				f.commitSameDocument(e.URL)
			} else {
				f.commit(e.ID, e.URL, e.Name)
			}
		})
	case driver.DocumentParsed:
		p.inFrame(e.Frame, func(f *Frame) { f.parsed(e.Loaded) })
	case driver.WorldCreated:
		p.inFrame(e.Frame, func(f *Frame) {
			f.worlds[e.World.Kind()] = &execContext{frame: f, js: e.World, objects: map[string]*lazyObject{}}
		})
	case driver.WorldEnded:
		p.inFrame(e.Frame, func(f *Frame) {
			if kind := e.World.Kind(); f.worlds[kind] != nil && f.worlds[kind].js == e.World {
				f.worlds[kind] = nil
				p.endRouted(func(s *routedSocket) bool { return s.key.world == e.World })
			}
		})
	case driver.WorkerStarted:
		p.onWorkerStarted(e)
	case driver.WorkerReady:
		if w := findWorker(p.workers, e.Worker); w != nil {
			w.setWorld(e.World)
		}
	case driver.WorkerEnded:
		p.workers = dropWorker(p.workers, e.Worker, errWorkerEnded)
	case driver.RequestStarted, driver.ResponseStarted, driver.HeadersKnown, driver.RequestEnded:
		p.browser.onTraffic(p, e)
	case driver.SocketOpened, driver.SocketAsked, driver.SocketAnswered, driver.SocketMessage, driver.SocketFailed, driver.SocketClosed:
		p.onSocketEvent(e)
	case driver.Console:
		p.onConsoleMessage(e)
	case driver.Exception:
		p.onException(e)
	case driver.BindingCalled:
		if e.World.Kind() == driver.Utility {
			p.onTold(e)
		} else {
			p.onBindingCalled(e)
		}
	case driver.DialogOpened:
		p.onDialogOpened(e)
	case driver.DialogClosed:
		p.onDialogClosed(e.ID)
	case driver.FilmFrame:
		p.onFilmFrame(e)
	case driver.FileChooserOpened:
		p.onFileChooser(e)
	case driver.DownloadStarted:
		p.onDownloadStarted(e)
	}
}

func (p *Page) inFrame(id driver.FrameID, do func(*Frame)) {
	if f := p.frameIDs[id]; f != nil {
		do(f)
	}
}

// finishInit makes the page usable, or tells why it never will be. It delivers a
// popup to its opener. browserState.mu is held.
func (p *Page) finishInit(err error) {
	if p.readyDone {
		return
	}
	p.readyDone = true
	p.initErr = err
	close(p.ready)
	if p.opener != nil && !p.earlier && !errors.Is(p.initErr, errPageDownload) {
		p.opener.popupWaiters = deliver(p.opener.popupWaiters, p, nil)
		p.opener.notify()
	}
	// One that is closed already was there. One with a wrong setting never was.
	if err != nil && (errors.Is(err, errPageDownload) || !errors.Is(err, ErrClosed) && !errors.Is(err, ErrCrashed)) {
		p.hidden = true
	}
	p.traceOpening()
	switch {
	case p.held && p.hidden:
		p.met()
	case p.held:
		p.introduce()
	}
}

// end marks the page as closed or crashed: every wait fails with err.
func (p *Page) end(err error) {
	if p.gone != nil {
		return
	}
	p.gone = err
	close(p.goneCh)
	p.finishInit(err)
	for _, w := range p.chooserWaiters {
		w.found <- arrival[*FileChooser]{err: err}
	}
	for _, w := range p.downloadWaiters {
		w.found <- arrival[*Download]{err: err}
	}
	for _, w := range p.popupWaiters {
		w.found <- arrival[*Page]{err: err}
	}
	p.chooserWaiters, p.downloadWaiters, p.popupWaiters = nil, nil, nil
	for _, w := range p.workers {
		w.end(err)
	}
	p.workers = nil
	for id := range p.dialogs {
		p.onDialogClosed(id)
	}
	for id, s := range p.sockets.open {
		s.end(id)
	}
	p.endRouted(func(*routedSocket) bool { return true })
	p.callbacks.mustRun(func() { close(p.heard) })
	p.notify()
}

func crash(reason string) error {
	if reason == "" {
		return errPageCrashed
	}
	return fmt.Errorf("%w: %s", ErrCrashed, reason)
}

func settingError(err error) error {
	if wrong, ok := errors.AsType[*driver.SettingError](err); ok {
		return fmt.Errorf("%w: %w", ErrInvalid, wrong)
	}
	return err
}
