package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nanostack-dev/saltimbanque/steps"
)

// store saves files of a run in a directory, or nothing when dir is empty.
type store struct {
	dir   string
	saved []string // paths of the downloads, in order
}

type savedPicture struct {
	Step      int    `json:"step"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Path      string `json:"path,omitempty"`
}

type savedDownload struct {
	steps.Download
	Path string `json:"path,omitempty"`
}

func newStore(dir string) (*store, error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return &store{dir: dir}, nil
}

func (s *store) pictures(list []steps.Picture) ([]savedPicture, error) {
	var saved []savedPicture
	var errs []error
	for _, p := range list {
		one := savedPicture{Step: p.Step, Name: p.Name, MediaType: p.MediaType}
		if s.dir != "" {
			one.Path = s.path(p.Step, p.Name, "."+strings.TrimPrefix(p.MediaType, "image/"))
			errs = append(errs, writePrivate(one.Path, p.Bytes))
		}
		saved = append(saved, one)
	}
	return saved, errors.Join(errs...)
}

// download runs during the run. downloads completes its work afterwards.
func (s *store) download(d steps.Download, content io.Reader) error {
	if s.dir == "" {
		return nil
	}
	path := s.path(d.Step, d.Name, "-"+d.File)
	f, err := openPrivate(path)
	if err != nil {
		return err
	}
	s.saved = append(s.saved, path)
	_, err = io.Copy(f, content)
	return errors.Join(err, f.Close())
}

// openPrivate makes a file that only the current user can read: what a run saves has what a
// signed-in person sees, and a trace has cookies and tokens. A file that is there already gets the
// same mode.
func openPrivate(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() { // not /dev/stdout
		_ = f.Chmod(0o600) // it belongs to somebody else, who let us write
	}
	return f, nil
}

func writePrivate(path string, content []byte) error {
	f, err := openPrivate(path)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	return errors.Join(err, f.Close())
}

// downloads adds the paths to the downloads of the result. A step after a download can
// read a secret that is in the name of the file, so the name is made again.
func (s *store) downloads(list []steps.Download) ([]savedDownload, error) {
	var out []savedDownload
	var errs []error
	for i, d := range list {
		one := savedDownload{Download: d}
		if s.dir != "" {
			one.Path = s.path(d.Step, d.Name, "-"+d.File)
			errs = append(errs, os.Rename(s.saved[i], one.Path))
		}
		out = append(out, one)
	}
	return out, errors.Join(errs...)
}

// recorded is a file that a run writes at its end, for an option such as --trace. It does not
// exist before something is written, so a run that never starts leaves none.
type recorded struct {
	path string
	file *os.File
}

func (r *recorded) Write(data []byte) (n int, err error) {
	if r.file == nil {
		if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
			return 0, err
		}
		if r.file, err = openPrivate(r.path); err != nil {
			return 0, err
		}
	}
	return r.file.Write(data)
}

// close returns the path, or "" when nothing was written.
func (r *recorded) close() (path string, err error) {
	if r.file == nil {
		return "", nil
	}
	return r.path, r.file.Close()
}

// path builds a file name that starts with the step number. A page chooses the
// name of a download, so nothing in it may lead elsewhere.
func (s *store) path(step int, name, end string) string {
	safe := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' || r == 0x7f {
			return '_'
		}
		return r
	}, fmt.Sprintf("%02d-%s%s", step+1, name, end))
	if len(safe) > 150 { // most file systems stop at 255 bytes
		ext := filepath.Ext(safe)
		if len(ext) > 20 {
			ext = ""
		}
		safe = strings.ToValidUTF8(safe[:120], "") + ext
	}
	return filepath.Join(s.dir, safe)
}
