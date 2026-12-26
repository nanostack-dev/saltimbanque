package chromium

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

type downloadBeginEvent struct {
	FrameID           driver.FrameID    `json:"frameId"`
	GUID              driver.DownloadID `json:"guid"`
	URL               string            `json:"url"`
	SuggestedFilename string            `json:"suggestedFilename"`
}

type downloadProgressEvent struct {
	GUID          driver.DownloadID `json:"guid"`
	State         string            `json:"state"`
	TotalBytes    float64           `json:"totalBytes"`
	ReceivedBytes float64           `json:"receivedBytes"`
}

func (b *Browser) onDownloadBegin(e downloadBeginEvent) {
	for id, p := range b.pages {
		if p.shows(e.FrameID) {
			b.mu.Lock()
			p.context.files[e.GUID] = true
			b.mu.Unlock()
			b.options.Sink(id, driver.DownloadStarted{ID: e.GUID, URL: e.URL, Name: e.SuggestedFilename})
			return
		}
	}
	// Refused by the browser, or found by the sweep.
}

func (b *Browser) onDownloadProgress(e downloadProgressEvent) {
	b.options.Sink("", driver.DownloadProgress{
		ID: e.GUID, Size: int64(max(e.ReceivedBytes, e.TotalBytes)), Done: e.State == "completed", Canceled: e.State == "canceled",
	})
}

// SetDownloads allows downloads or refuses them.
func (c *Context) SetDownloads(dir string, done func()) {
	b := c.browser
	b.root.Send("Browser.setDownloadBehavior", c.downloads(dir), func(json.RawMessage, error) { done() })
	b.mu.Lock()
	defer b.mu.Unlock()
	c.allowing = dir != ""
	if c.allowing && !c.sweeping {
		c.sweeping = true
		go c.sweep(dir)
	}
}

func (c *Context) downloads(dir string) params {
	if dir == "" && c.ofUser && c.browser.options.Shared {
		return c.named(params{"behavior": "default", "eventsEnabled": true}) // they are those of its user
	}
	if dir == "" {
		return c.named(params{"behavior": "deny", "eventsEnabled": true})
	}
	return c.named(params{"behavior": "allowAndName", "downloadPath": dir, "eventsEnabled": true})
}

// CancelDownload stops a download. The browser may have forgotten it already.
func (c *Context) CancelDownload(id driver.DownloadID) {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	c.cancel(id)
}

// cancel runs with Browser.mu held.
func (c *Context) cancel(id driver.DownloadID) {
	delete(c.files, id)
	c.browser.root.Send("Browser.cancelDownload", c.named(params{"guid": id}), nil)
}

// sweepPause is how often the directory is searched while downloads are allowed. Chromium
// sends no event for the download of an iframe that is gone, so there is nothing else to
// wait for.
const sweepPause = 250 * time.Millisecond

// sweep removes what nobody asked for, until downloads have been refused for a while.
func (c *Context) sweep(dir string) {
	b := c.browser
	for idle := 0; idle < 2; {
		select {
		case <-time.After(sweepPause):
		case <-b.conn.Done():
			return
		}
		files, err := b.options.Files.List(dir)
		if err != nil {
			return // the context is closed
		}
		// One round trip: after it we know every download that has one of the files.
		if b.root.Call(context.Background(), "Browser.getVersion", nil, nil) != nil {
			return
		}
		b.mu.Lock()
		idle++
		files = slices.DeleteFunc(files, func(f string) bool {
			name, _, _ := strings.Cut(f, ".") // .crdownload while it runs
			id := driver.DownloadID(name)
			if !c.files[id] {
				c.cancel(id)
			}
			return c.files[id]
		})
		if c.allowing || len(files) > 0 {
			idle = 0
		}
		c.sweeping = idle < 2
		b.mu.Unlock()
		for _, f := range files { // not under the lock, which other calls need
			_ = b.options.Files.Remove(dir + "/" + f)
		}
	}
}
