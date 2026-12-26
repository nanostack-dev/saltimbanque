package install

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// unzip unpacks files, directories and links between them. os.Root keeps every entry below dir.
func unzip(archive, dir string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, f := range z.File {
		if err := extract(root, f); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return nil
}

func extract(root *os.Root, f *zip.File) error {
	name := path.Clean(f.Name)
	mode := f.Mode()
	switch {
	case mode.IsDir():
		return root.MkdirAll(name, 0o755)
	case !mode.IsRegular() && mode.Type() != os.ModeSymlink:
		return errors.New("not a file, a directory or a link")
	}
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	if mode.Type() == os.ModeSymlink { // an app of macOS has some
		return link(root, f, name)
	}
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	perm := os.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// link makes a link that stays below the directory of the archive, wherever that moves.
func link(root *os.Root, f *zip.File, name string) error {
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	target, err := io.ReadAll(io.LimitReader(in, 4<<10))
	if err != nil {
		return err
	}
	to := string(target)
	top, _, _ := strings.Cut(name, "/")
	if at := path.Join(path.Dir(name), to); path.IsAbs(to) || !strings.HasPrefix(at, top+"/") {
		return fmt.Errorf("a link to %s", to)
	}
	return root.Symlink(filepath.FromSlash(to), name)
}
