package saltimbanque

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/profile"
)

// host is what a browser runs in: a process of ours, or that of somebody else.
type host interface {
	// workspace is a private directory on this machine, for videos and traces. It goes away with
	// stop.
	workspace() string

	// files returns nil when the files of the browser are out of reach.
	files() fileStore

	// stop waits for the end of a browser that was asked to close, and ends it when patience is
	// over. It removes what is left of it.
	stop(patience time.Duration) error

	// lastWords explains an end that nobody has asked for. It can take a moment.
	lastWords() string
}

// fileStore holds the files that the browser and this program give each other. Paths are those
// that the browser knows, with a slash before each name of ours.
type fileStore interface {
	driver.Files
	MakeDir(ctx context.Context, prefix string) (dir string, err error)
	Open(ctx context.Context, path string) (io.ReadCloser, error)

	// Lend makes files and folders of this machine known to the browser. dir is empty, or it has
	// the copies.
	Lend(ctx context.Context, paths []string) (same []string, dir string, err error)
}

// localFiles is a directory of this machine, which the browser sees too.
type localFiles struct{ dir string }

func (l localFiles) MakeDir(_ context.Context, prefix string) (string, error) {
	return os.MkdirTemp(l.dir, prefix)
}

func (localFiles) List(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, err
}

func (localFiles) Open(_ context.Context, path string) (io.ReadCloser, error) { return os.Open(path) }

func (localFiles) Remove(path string) error { return profile.RemoveAll(filepath.FromSlash(path)) }

func (localFiles) Lend(_ context.Context, paths []string) ([]string, string, error) {
	return paths, "", nil
}

// workspace is the directory for what the context records. A client of NewAPI has one of its own.
// It is always inside a profile: a killed program removes nothing, and only the lock of a profile
// tells the next launch that its program is dead.
func (c *BrowserContext) workspace() (string, error) {
	b := c.browser
	if b.host != nil {
		return b.host.workspace(), nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.closing {
		return "", errContextClosed
	}
	if b.own == nil {
		own, err := profile.New("", "")
		if err != nil {
			return "", err
		}
		b.own = own
	}
	return b.own.Downloads(), nil
}

// tempDir makes a private directory that can outlive the browser. After remove, or after the end
// of the program, whatever ends it, nothing is left of it: see package profile.
func (b *Browser) tempDir() (dir string, remove func() error, err error) {
	p, err := profile.New(b.workDir, "")
	if err != nil {
		return "", nil, err
	}
	return p.Downloads(), p.Remove, nil
}

func (p *process) workspace() string { return p.downloads }

func (p *process) files() fileStore { return localFiles{p.downloads} }

// isShared reports whether the browser belongs to somebody else.
func (b *Browser) isShared() bool {
	r, ok := b.host.(*remote)
	return ok && r.isShared
}

// reach returns the store of the browser.
func (b *Browser) reach() (fileStore, error) {
	if files := b.host.files(); files != nil {
		return files, nil
	}
	return nil, errFarFiles
}
