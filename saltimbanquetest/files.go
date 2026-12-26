package saltimbanquetest

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// updateVariable set to 1 writes the expected files that differ or are missing.
const updateVariable = "SALTIMBANQUE_UPDATE"

func updates() (bool, error) {
	switch v := os.Getenv(updateVariable); v {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%w: %s is %q: use 1 to write the expected files", saltimbanque.ErrInvalid, updateVariable, v)
	}
}

// ToHaveScreenshot compares a picture of the element with the file
// testdata/screenshots/<test>/<name>-<browser>-<system>.png, because each browser and each
// system draws letters in its own way.
//
//	p.Expect(p.GetByRole("figure")).ToHaveScreenshot("sales", saltimbanque.MaxDiffPixels(50))
//
// A file that is missing is written, and the test fails at its end: look at the picture and
// commit it. After a change that is right, SALTIMBANQUE_UPDATE=1 go test writes the files that
// differ. A failure saves the new picture and one that shows the difference.
func (e *Expectation) ToHaveScreenshot(name string, opts ...saltimbanque.CompareOption) {
	e.s.Helper()
	e.s.compareScreenshot(name, e.raw, opts, e.raw.ToHaveScreenshot)
}

// ToHaveScreenshot compares a picture of the page with a file, as Expectation.ToHaveScreenshot
// does.
//
//	p.ExpectPage().ToHaveScreenshot("cart", saltimbanque.FullPage())
func (e *PageExpectation) ToHaveScreenshot(name string, opts ...saltimbanque.CompareOption) {
	e.s.Helper()
	e.s.compareScreenshot(name, e.raw, opts, e.raw.ToHaveScreenshot)
}

type comparison func(ctx context.Context, want []byte, opts ...saltimbanque.CompareOption) error

func (s *scope) compareScreenshot(name string, target any, opts []saltimbanque.CompareOption, compare comparison) {
	s.Helper()
	browser := string(s.page.Context().Browser().Name())
	s.compareFile(&expectedFile{
		name:   strings.TrimSuffix(name, ".png"),
		dir:    "screenshots",
		ending: "-" + browser + "-" + runtime.GOOS + ".png",
		target: target,
		check:  func(ctx context.Context, want []byte) error { return compare(ctx, want, opts...) },
		take: func(ctx context.Context) ([]byte, error) {
			return bridge.StillPicture(ctx, target, opts)
		},
	})
}

// ToMatchAriaSnapshotFile compares the accessible content of the element with the file
// testdata/aria/<test>/<name>.yml, as ToMatchAriaSnapshot does. A file that is missing is
// written, and SALTIMBANQUE_UPDATE=1 writes one that differs, as for ToHaveScreenshot. You can
// edit it: leave out what does not matter, and write /patterns/.
//
//	p.Expect(p.GetByRole("navigation")).ToMatchAriaSnapshotFile("menu")
func (e *Expectation) ToMatchAriaSnapshotFile(name string) {
	e.s.Helper()
	e.s.compareAria(name, e.raw, e.raw.ToMatchAriaSnapshot)
}

// ToMatchAriaSnapshotFile compares the accessible content of the page with a file, as
// Expectation.ToMatchAriaSnapshotFile does.
//
//	p.ExpectPage().ToMatchAriaSnapshotFile("cart")
func (e *PageExpectation) ToMatchAriaSnapshotFile(name string) {
	e.s.Helper()
	e.s.compareAria(name, e.raw, e.raw.ToMatchAriaSnapshot)
}

func (s *scope) compareAria(name string, target any, match func(context.Context, string) error) {
	s.Helper()
	s.compareFile(&expectedFile{
		name:   strings.TrimSuffix(name, ".yml"),
		dir:    "aria",
		ending: ".yml",
		target: target,
		check:  func(ctx context.Context, want []byte) error { return match(ctx, string(want)) },
		take: func(ctx context.Context) ([]byte, error) {
			snapshot, err := bridge.StillAria(ctx, target)
			if err == nil && bridge.HoldsSecret(s.page.Context(), snapshot) {
				err = fmt.Errorf("%w: the content has a secret of the context, so it goes into no file: compare a part without it", saltimbanque.ErrInvalid)
			}
			return []byte(snapshot + "\n"), err
		},
	})
}

// expectedFile is a file in testdata with what a check compares.
type expectedFile struct {
	name, dir, ending string
	target            any // the expectation
	check             func(ctx context.Context, want []byte) error
	take              func(ctx context.Context) ([]byte, error)
}

func (s *scope) compareFile(f *expectedFile) {
	s.Helper()
	update, err := updates()
	if err == nil && strings.Trim(f.name, "./\\ ") == "" {
		err = fmt.Errorf("%w: %q is no name for a file in testdata", saltimbanque.ErrInvalid, f.name)
	}
	if err != nil {
		s.fail(err.Error())
		return
	}
	path := filepath.Join("testdata", f.dir, fileName(s.Name()), fileName(f.name)+f.ending)
	want, err := os.ReadFile(path)
	missing := errors.Is(err, fs.ErrNotExist)
	switch {
	case missing && bridge.IsNot(f.target):
		s.fail(path + " is missing, and a check with Not does not write it")
		return
	case err != nil && !missing:
		s.fail(err.Error())
		return
	case !missing:
		ctx, cancel := s.call()
		err = f.check(ctx, want)
		cancel()
		if err == nil {
			return
		}
		canWrite := errors.Is(err, saltimbanque.ErrExpectation) && !bridge.IsNot(f.target)
		if !update || !canWrite {
			text := err.Error() + s.saveDiff(f, err) + "\nexpected: " + path
			if canWrite {
				text += " (when the page is right, run the test with " + updateVariable + "=1)"
			}
			s.fail(text)
			return
		}
	}
	if !s.claim(path) {
		s.fail(path + " was written by this test already, and now the page is different: use another name")
		return
	}
	ctx, cancel := s.call()
	defer cancel()
	got, err := f.take(ctx)
	if err == nil {
		err = errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, got, 0o644))
	}
	if err != nil {
		s.fail(path + " is not written: " + err.Error())
		return
	}
	if update {
		s.Log("wrote " + path)
		return
	}
	last := *s
	last.soft, last.try = true, nil // Eventually would try again, and the new file is fine then
	last.fail(path + " was missing and is written now: look at it, and run the test again")
}

// claim notes that the test writes a file. It reports false when it has done so before.
func (t *test) claim(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.written[path] {
		return false
	}
	if t.written == nil {
		t.written = map[string]bool{}
	}
	t.written[path] = true
	return true
}

// saveDiff writes the pictures of a failure, and returns lines that say where.
func (s *scope) saveDiff(f *expectedFile, err error) string {
	diff, ok := errors.AsType[*saltimbanque.ImageDiff](err)
	if !ok {
		return ""
	}
	var lines strings.Builder
	base := strings.ReplaceAll(fileName(f.name), "/", "-")
	for _, file := range []struct {
		what    string
		picture []byte
	}{{"got", diff.Got}, {"diff", diff.Diff}} {
		path := filepath.Join(s.ArtifactDir(), base+"-"+file.what+".png")
		if err := os.WriteFile(path, file.picture, 0o600); err != nil {
			fmt.Fprintf(&lines, "\n%s: %v", file.what, err)
			continue
		}
		fmt.Fprintf(&lines, "\n%s: %s%s", file.what, path, s.fate())
	}
	return lines.String()
}

// fileName makes a path of a text such as the name of a test. What a file system can refuse
// is replaced, and a number keeps two such texts apart.
func fileName(text string) string {
	parts := strings.Split(text, "/")
	for i, part := range parts {
		clean := strings.Map(func(r rune) rune {
			if strings.ContainsRune(`<>:"\|?*`, r) || !unicode.IsPrint(r) {
				return '_'
			}
			return r
		}, part)
		clean = strings.TrimRight(clean, ". ")
		if len(clean) > maxFileName {
			clean = strings.ToValidUTF8(clean[:maxFileName], "")
		}
		if clean != part {
			clean += fmt.Sprintf("-%08x", crc32.ChecksumIEEE([]byte(part)))
		}
		parts[i] = clean
	}
	return filepath.Join(parts...)
}

const maxFileName = 150
