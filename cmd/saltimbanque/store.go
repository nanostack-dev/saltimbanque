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
			errs = append(errs, os.WriteFile(one.Path, p.Bytes, 0o644))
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
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	s.saved = append(s.saved, path)
	_, err = io.Copy(f, content)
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
