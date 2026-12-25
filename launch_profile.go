package saltimbanque

import (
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
	// A directory without a lock file belongs to a creation that was cut short.
	draftAge = time.Hour
)

// profile is the private directory of one browser. Its lock ends with this
// process, however it ends, and tells later launches that the directory is free.
type profile struct {
	dir  string
	lock io.Closer
}

func newProfile() (*profile, error) {
	// The directory gets its final name once it is locked, so that the janitor of
	// another process never sees it without its lock.
	draft, err := os.MkdirTemp("", draftPrefix)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(draft), profilePrefix+strings.TrimPrefix(filepath.Base(draft), draftPrefix))
	lock, err := lockDir(draft, dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(draft))
	}
	p := &profile{dir: dir, lock: lock}
	for _, sub := range []string{p.userData(), p.downloads()} {
		if err := os.Mkdir(sub, 0o700); err != nil {
			return nil, errors.Join(err, p.remove())
		}
	}
	return p, nil
}

func (p *profile) userData() string  { return filepath.Join(p.dir, "data") }
func (p *profile) downloads() string { return filepath.Join(p.dir, "downloads") }

func (p *profile) remove() error {
	removeSocket(p.userData())
	// The lock file goes with the directory. Unlock first: Windows keeps open files.
	return errors.Join(p.lock.Close(), removeAll(p.dir))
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
func removeOrphans() {
	tmp := os.TempDir()
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(tmp, e.Name())
		switch {
		case !e.IsDir():
		case strings.HasPrefix(e.Name(), profilePrefix):
			if isOrphan(dir) {
				removeSocket(filepath.Join(dir, "data"))
				_ = os.RemoveAll(dir)
			}
		case strings.HasPrefix(e.Name(), draftPrefix):
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > draftAge {
				_ = os.RemoveAll(dir)
			}
		}
	}
}
