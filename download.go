package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Download is a finished or running download.
//
//saltimbanquetest:wrap
type Download struct{ downloadState }

type downloadState struct {
	page *Page
	id   driver.DownloadID
	url  string
	name string
	file string        // where the browser writes it
	done chan struct{} // closed when the browser is finished
	err  error         // set before done is closed
	tab  *Page         // an empty tab that exists only for this download

	// Guarded by browserState.mu.
	size    int64 // bytes known so far
	deleted bool
}

// Reasons why a download has no file.
var (
	errKeptDownload     = fmt.Errorf("%w: the browser has given the file to its user, because nobody waits for it: use Page.Download", ErrInvalid)
	errUntouched        = fmt.Errorf("%w: ChromiumConnect.Untouched leaves the downloads of the profile alone: use a context of NewContext", ErrInvalid)
	errRefusedDownload  = fmt.Errorf("%w: refused, because nobody waits for it; use Page.Download or the option AcceptDownloads", ErrInvalid)
	errCanceledDownload = errors.New("the download was cancelled")
	errDeletedDownload  = errors.New("the file was deleted")
)

// downloadsPerContext is how many files of the largest size a context can hold.
const downloadsPerContext = 4

// takesFiles returns why no download can come here, if so.
func (c *BrowserContext) takesFiles() error {
	if c.cfg.page.Untouched {
		return errUntouched
	}
	_, err := c.browser.reach()
	return err
}

// allowDownloads adds n to the number of downloads that somebody wants: calls that
// wait for one, and those that run. While it is zero the browser refuses them all,
// so that a page cannot fill the disk. browserState.mu is held.
func (c *BrowserContext) allowDownloads(n int) {
	before := c.wanted
	c.wanted += n
	if allow := c.wanted > 0; allow != (before > 0) {
		dir := ""
		if allow {
			dir = c.downloadDir
		}
		c.driver.SetDownloads(dir, func() {
			c.browser.mu.Lock()
			defer c.browser.mu.Unlock()
			c.allowing = allow
		})
	}
}

// onDownloadStarted runs with browserState.mu held.
func (p *Page) onDownloadStarted(e driver.DownloadStarted) {
	c := p.context
	var tab *Page
	if !p.readyDone {
		// A tab that only starts a download never shows a document. It belongs to
		// the page that opened it.
		tab = p
		tab.finishInit(errPageDownload)
		if o := tab.opener; o != nil && o.gone == nil {
			p = o
		}
	}
	p.downloads++
	defer p.notify()
	p.traceDownload(e.URL, e.Name)
	d := &Download{downloadState{
		page: p, tab: tab, id: e.ID, url: e.URL, name: safeFileName(e.Name),
		file: c.downloadDir + "/" + filepath.Base(string(e.ID)), done: make(chan struct{}),
	}}
	awaited := len(p.downloadWaiters) > 0 && (tab == nil || !tab.earlier)
	switch {
	case c.allowing && (awaited || c.cfg.acceptDownloads):
		p.browser.downloads[e.ID] = d
		c.allowDownloads(+1)
	case c.shared:
		d.finish(errKeptDownload)
	default:
		c.driver.CancelDownload(e.ID)
		d.url = cutText(d.url) // a page can start any number of these
		d.finish(errRefusedDownload)
	}
	if awaited && d.err == nil {
		p.downloadWaiters = deliver(p.downloadWaiters, d, nil)
	}
	publish(p, &p.on.download, &c.on.download, downloadCalls, len(d.name)+min(len(d.url), maxCallbackText), d)
}

// finish ends a download, with a file if err is nil.
func (d *Download) finish(err error) {
	d.err = err
	close(d.done)
	if d.tab != nil {
		d.tab.driver.Discard() // a browser without a window leaves it open
	}
}

func (b *Browser) onDownloadProgress(e driver.DownloadProgress) {
	d := b.downloads[e.ID]
	if d == nil {
		return
	}
	c := d.page.context
	limit := c.cfg.maxDownload
	c.downloaded += e.Size - d.size
	d.size = e.Size
	switch {
	case e.Size > limit:
		b.dropDownload(e.ID, fmt.Errorf("the file is larger than %d bytes, the limit of the MaxDownload option", limit))
	case c.downloaded/downloadsPerContext > limit:
		b.dropDownload(e.ID, fmt.Errorf("all files of the context are larger than %d times the limit of the MaxDownload option, %d bytes", downloadsPerContext, limit))
	case e.Done:
		b.finishDownload(e.ID, nil)
	case e.Canceled:
		b.dropDownload(e.ID, errCanceledDownload)
	}
}

// dropDownload ends a download without a file.
func (b *Browser) dropDownload(id driver.DownloadID, reason error) {
	d := b.downloads[id]
	c := d.page.context
	c.downloaded -= d.size
	c.driver.CancelDownload(id)
	b.finishDownload(id, reason)
}

func (b *Browser) finishDownload(id driver.DownloadID, err error) {
	if d := b.downloads[id]; d != nil {
		delete(b.downloads, id)
		d.page.context.allowDownloads(-1)
		d.finish(err)
	}
}

// failDownloads ends the running downloads of a context, or all when c is nil.
func (b *Browser) failDownloads(c *BrowserContext) {
	for id, d := range b.downloads {
		if c == nil || d.page.context == c {
			b.finishDownload(id, fmt.Errorf("%w before the download finished", ErrClosed))
		}
	}
}

// safeFileName keeps the last part of a name chosen by the page.
func safeFileName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ':' {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "download"
	}
	return name
}

// SuggestedName is the file name the page proposed, without any path.
func (d *Download) SuggestedName() string { return d.name }

// URL is the address of the file.
func (d *Download) URL() string { return d.url }

// Page returns the page that the download belongs to. For a tab that is only a download
// it is the page that opened the tab.
func (d *Download) Page() *Page { return d.page }

// Cancel stops the download. It does nothing when the download has ended.
func (d *Download) Cancel() {
	b := d.page.browser
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.downloads[d.id] == d {
		b.dropDownload(d.id, errCanceledDownload)
	}
}

// Delete waits for the end and removes the file. It then counts no longer for the limits
// of MaxDownload.
func (d *Download) Delete(ctx context.Context) error {
	if err := d.wait(ctx); err != nil {
		return err
	}
	mu := &d.page.browser.mu
	mu.Lock()
	first := !d.deleted && d.err == nil
	d.deleted = true
	if first {
		d.page.context.downloaded -= d.size
	}
	mu.Unlock()
	if !first {
		return nil
	}
	files, err := d.page.browser.reach()
	if err == nil {
		err = files.Remove(d.file)
	}
	if err != nil {
		return d.fail(err)
	}
	return nil
}

// Failure waits for the end and returns the reason why there is no file, nil for success.
// It is ErrInvalid when the browser was never allowed to write one, see Page.OnDownload.
func (d *Download) Failure(ctx context.Context) error {
	if err := d.wait(ctx); err != nil {
		return err
	}
	if d.err != nil {
		return d.fail(d.err)
	}
	return nil
}

// SaveAs waits for the end and copies the file. It makes the directories that are missing.
func (d *Download) SaveAs(ctx context.Context, path string) error {
	src, err := d.Open(ctx)
	if err != nil {
		return err
	}
	defer src.Close()
	defer context.AfterFunc(ctx, func() { _ = src.Close() })() // it can come from another machine
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return d.fail(err)
	}
	dst, err := os.Create(path)
	if err != nil {
		return d.fail(err)
	}
	_, err = io.Copy(dst, src)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err = errors.Join(err, dst.Close()); err != nil {
		return d.fail(err)
	}
	return nil
}

// Open waits for the download to finish and opens it.
func (d *Download) Open(ctx context.Context) (io.ReadCloser, error) {
	if err := d.Failure(ctx); err != nil {
		return nil, err
	}
	d.page.browser.mu.Lock()
	deleted := d.deleted
	d.page.browser.mu.Unlock()
	if deleted {
		return nil, d.fail(errDeletedDownload)
	}
	files, err := d.page.browser.reach()
	if err != nil {
		return nil, d.fail(err)
	}
	f, err := files.Open(ctx, d.file)
	if err != nil {
		return nil, d.fail(err)
	}
	return f, nil
}

func (d *Download) wait(ctx context.Context) error {
	ctx, cancel := d.page.actionContext(ctx)
	defer cancel()
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
	}
	select {
	case <-d.done: // both
		return nil
	default:
		return d.fail(ctx.Err())
	}
}

func (d *Download) fail(err error) error {
	reason := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "the download did not finish"
	}
	// The page chose this address, so it can hold a secret. A target is not cleaned.
	address := d.page.context.redact(&Error{URL: d.url}).URL
	return d.page.fail("download", address, nil, reason, err)
}
