// Package profile makes the private directory of a browser, and removes those that programs left
// behind.
package profile

import (
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	Prefix      = "saltimbanque-profile-"
	DraftPrefix = "saltimbanque-draft-"
	lockName    = "saltimbanque.lock"
	ownData     = "data" // of the browser
	// A directory without a lock file belongs to a creation that was cut short.
	DraftAge = time.Hour
)

// Profile is the private directory of one browser. Its lock ends with this
// process, however it ends, and tells later launches that the directory is free.
type Profile struct {
	Dir   string
	lock  io.Closer
	users string    // the directory of LaunchPersistent, which stays; empty for one in dir
	held  io.Closer // its lock
	over  bool      // Leave has run
}

// ErrInUse says that another browser has the directory of LaunchPersistent.
var ErrInUse = errors.New("another browser uses the directory of the profile: close it, or take another directory")

// New makes the directory of a browser in the directory work, which is that for temporary
// files when it is empty.
func New(work, users string) (*Profile, error) {
	RemoveOrphans(work)
	if work != "" {
		if err := os.MkdirAll(work, 0o755); err != nil {
			return nil, err
		}
	}
	// The directory gets its final name once it is locked, so that the janitor of
	// another process never sees it without its lock.
	draft, err := os.MkdirTemp(work, DraftPrefix)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(draft), Prefix+strings.TrimPrefix(filepath.Base(draft), DraftPrefix))
	lock, err := lockDir(draft, dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(draft))
	}
	p := &Profile{Dir: dir, lock: lock, users: users}
	for _, sub := range []string{p.UserData(), p.Downloads()} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return nil, errors.Join(err, p.Remove())
		}
	}
	if users != "" {
		if p.held, err = holdDir(users); err != nil {
			return nil, errors.Join(err, p.Remove())
		}
	}
	return p, nil
}

// Downloads is where the files for the program go.
func (p *Profile) Downloads() string { return filepath.Join(p.Dir, "downloads") }

// UserData is the directory that the browser gets for its own data.
func (p *Profile) UserData() string {
	if p.users != "" {
		return p.users
	}
	return filepath.Join(p.Dir, ownData)
}

// Leave removes what the browser has written for itself. What it has made for the program, such
// as downloads and videos, can still be read after a crash.
func (p *Profile) Leave() error {
	if p.over {
		return nil // the directory of the user can have another browser already
	}
	p.over = true
	if p.held != nil {
		defer p.held.Close()
	}
	if p.users == "" || p.held != nil {
		removeSocket(p.UserData())
	}
	return RemoveAll(filepath.Join(p.Dir, ownData))
}

// Remove ends the profile.
func (p *Profile) Remove() error {
	err := p.Leave()
	// The lock file goes with the directory. Unlock first: Windows keeps open files.
	return errors.Join(err, p.lock.Close(), RemoveAll(p.Dir))
}

// removeSocket removes the directory that full Chromium makes in the temporary
// directory for its socket, and that it leaves there when it is killed. A link in
// the user data leads to it. The page process may have written that link, so only
// the two files that belong there are removed, never a whole tree.
func removeSocket(userData string) {
	socket, err := os.Readlink(filepath.Join(userData, "SingletonSocket"))
	if err != nil {
		return
	}
	dir := filepath.Dir(socket)
	_ = os.Remove(filepath.Join(dir, "SingletonSocket"))
	_ = os.Remove(filepath.Join(dir, "SingletonCookie"))
	_ = os.Remove(dir)
}

// RemoveAll tries again for a while: a process that is ending can still write.
func RemoveAll(dir string) error {
	var err error
	for wait := 10 * time.Millisecond; wait < time.Second; wait *= 2 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(wait)
	}
	return err
}

// RemoveOrphans deletes the profiles of programs that ended without Close. Errors
// do not matter: the next launch tries again.
func RemoveOrphans(work string) {
	work = cmp.Or(work, os.TempDir())
	entries, err := os.ReadDir(work)
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(work, e.Name())
		switch {
		case !e.IsDir():
		case strings.HasPrefix(e.Name(), Prefix):
			if isOrphan(dir) {
				removeSocket(filepath.Join(dir, ownData))
				_ = os.RemoveAll(dir)
			}
		case strings.HasPrefix(e.Name(), DraftPrefix):
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > DraftAge {
				_ = os.RemoveAll(dir)
			}
		}
	}
}
