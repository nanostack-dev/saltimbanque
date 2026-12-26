//go:build unix

package profile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// lockDir locks dir through a file in it and then renames it to final.
func lockDir(dir, final string) (io.Closer, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// A file system without locks only loses the cleanup of orphans.
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err := os.Rename(dir, final); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// holdDir locks the directory of LaunchPersistent for this browser, or fails with ErrInUse.
func holdDir(dir string) (io.Closer, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// A file system without locks cannot tell.
	if errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK) {
		return nil, errors.Join(ErrInUse, f.Close())
	}
	return heldDir{f}, nil
}

// heldDir unlocks before it closes: a program that starts at the same time has a copy of the
// file for a moment, and with it the lock.
type heldDir struct{ *os.File }

func (d heldDir) Close() error {
	return errors.Join(syscall.Flock(int(d.Fd()), syscall.LOCK_UN), d.File.Close())
}

// isOrphan reports whether no living process holds the lock of a profile. A lock
// works across containers that share a directory; a process number would not.
func isOrphan(dir string) bool {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}
