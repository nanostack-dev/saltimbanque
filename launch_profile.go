package saltimbanque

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
	profilePrefix = "saltimbanque-profile-"
	draftPrefix   = "saltimbanque-draft-"
	lockName      = "saltimbanque.lock"
	ownData       = "data" // of the browser
	// A directory without a lock file belongs to a creation that was cut short.
	draftAge = time.Hour
)

// profile is the private directory of one browser. Its lock ends with this
// process, however it ends, and tells later launches that the directory is free.
type profile struct {
	dir   string
	lock  io.Closer
	users string    // the directory of LaunchPersistent, which stays; empty for one in dir
	held  io.Closer // its lock
	over  bool      // leave has run
}

var errInUse = errors.New("another browser uses the directory of the profile: close it, or take another directory")

// newProfile makes the directory of a browser in the directory work, which is that for temporary
// files when it is empty.
func newProfile(work, users string) (*profile, error) {
	removeOrphans(work)
	if work != "" {
		if err := os.MkdirAll(work, 0o755); err != nil {
			return nil, err
		}
	}
	// The directory gets its final name once it is locked, so that the janitor of
	// another process never sees it without its lock.
	draft, err := os.MkdirTemp(work, draftPrefix)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(draft), profilePrefix+strings.TrimPrefix(filepath.Base(draft), draftPrefix))
	lock, err := lockDir(draft, dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(draft))
	}
	p := &profile{dir: dir, lock: lock, users: users}
	for _, sub := range []string{p.userData(), p.downloads()} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return nil, errors.Join(err, p.remove())
		}
	}
	if users != "" {
		if p.held, err = holdDir(users); err != nil {
			return nil, errors.Join(err, p.remove())
		}
	}
	return p, nil
}

func (p *profile) downloads() string { return filepath.Join(p.dir, "downloads") }

func (p *profile) userData() string {
	if p.users != "" {
		return p.users
	}
	return filepath.Join(p.dir, ownData)
}

// leave removes what the browser has written for itself. What it has made for the program, such
// as downloads and videos, can still be read after a crash.
func (p *profile) leave() error {
	if p.over {
		return nil // the directory of the user can have another browser already
	}
	p.over = true
	if p.held != nil {
		defer p.held.Close()
	}
	if p.users == "" || p.held != nil {
		removeSocket(p.userData())
	}
	return removeAll(filepath.Join(p.dir, ownData))
}

// remove ends the profile.
func (p *profile) remove() error {
	err := p.leave()
	// The lock file goes with the directory. Unlock first: Windows keeps open files.
	return errors.Join(err, p.lock.Close(), removeAll(p.dir))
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

// removeAll tries again for a while: a process that is ending can still write.
func removeAll(dir string) error {
	var err error
	for wait := 10 * time.Millisecond; wait < time.Second; wait *= 2 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(wait)
	}
	return err
}

// removeOrphans deletes the profiles of programs that ended without Close. Errors
// do not matter: the next launch tries again.
func removeOrphans(work string) {
	work = cmp.Or(work, os.TempDir())
	entries, err := os.ReadDir(work)
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(work, e.Name())
		switch {
		case !e.IsDir():
		case strings.HasPrefix(e.Name(), profilePrefix):
			if isOrphan(dir) {
				removeSocket(filepath.Join(dir, ownData))
				_ = os.RemoveAll(dir)
			}
		case strings.HasPrefix(e.Name(), draftPrefix):
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > draftAge {
				_ = os.RemoveAll(dir)
			}
		}
	}
}
