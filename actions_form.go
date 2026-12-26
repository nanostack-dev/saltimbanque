package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// SelectOption selects options and returns their values. Without a choice it clears the
// selection. The page may change the selection afterwards, as a list that works as a
// menu does. That is not an error. Use ToHaveValue to check what is selected.
//
// It also takes the options Force, Trial and NoWait.
func (l *Locator) SelectOption(ctx context.Context, args ...SelectArg) ([]string, error) {
	const op = "select"
	cfg, err := newSelectConfig(op, args)
	var wanted []injected.Choice
	if err == nil {
		wanted, err = wireChoices(cfg.choices)
	}
	if err != nil {
		return nil, l.invalidOption(op, err)
	}
	var values []string
	err = l.change(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		if err := s.hydrate(ctx, pressListeners, nil); err != nil {
			return err
		}
		b := s.page.beginBarrier()
		defer b.end()
		var r injected.SelectResult
		if err := s.frame.ask(ctx, injected.Select, injected.SelectArgs{Query: s.query(), Choices: wanted, Force: cfg.force, Trial: cfg.trial}, &r); err != nil {
			return err
		}
		if err := s.verdict(r.Result); err != nil {
			return err
		}
		values = r.Values
		if cfg.trial || cfg.noWait {
			return nil
		}
		return s.page.afterInput(b.finish(ctx))
	})
	if err != nil {
		return nil, err
	}
	return values, nil
}

func wireChoices(choices []Choice) ([]injected.Choice, error) {
	wanted := []injected.Choice{}
	for _, c := range choices {
		w := injected.Choice{Value: c.Value, Index: c.Index}
		if c.Option != "" {
			w.Option = &c.Option
		}
		if c.Label != "" {
			w.Label = &c.Label
		}
		if w == (injected.Choice{}) {
			return nil, fmt.Errorf(`%w: a Choice needs an Option, a Label, a Value or an Index; for an option without a label use Index, and Value("") for one without a value`, ErrInvalid)
		}
		wanted = append(wanted, w)
	}
	return wanted, nil
}

// maxUpload bounds the files that are sent to the page as content.
const maxUpload = 50 << 20

// upload is what SetInputFiles gives to the page: paths or contents.
type upload struct {
	count     int
	paths     []string
	lent      []string // the same, as the browser knows them; nil until it has got them
	directory bool
	files     []injected.File
}

// SetInputFiles gives files to an <input type="file">, which may be hidden. Without
// files it empties the input.
func (l *Locator) SetInputFiles(ctx context.Context, files ...File) error {
	const op = "upload"
	u, err := l.page.newUpload(files)
	if err != nil {
		return l.invalidOption(op, err)
	}
	return l.change(ctx, op, false, func(ctx context.Context, s *spot) error {
		if err := s.hydrate(ctx, pressListeners, nil); err != nil {
			return err
		}
		var r injected.Result
		args := injected.UploadArgs{Query: s.query(), Count: u.count, Directory: u.directory}
		if err := s.frame.ask(ctx, injected.Upload, args, &r); err != nil {
			return err
		}
		if err := s.verdict(r); err != nil {
			return err
		}
		b := s.page.beginBarrier()
		defer b.end()
		if err := s.setFiles(ctx, r.ID, u); err != nil {
			return err
		}
		return s.page.afterInput(b.finish(ctx))
	})
}

func (s *spot) setFiles(ctx context.Context, id int64, u *upload) error {
	if len(u.paths) == 0 {
		var r injected.Result
		if err := s.frame.ask(ctx, injected.SetFiles, injected.SetFilesArgs{ID: id, Files: u.files}, &r); err != nil {
			return err
		}
		if err := s.verdict(r); err != nil {
			return err
		}
	} else {
		el, err := s.element(ctx, id)
		if err != nil {
			return err
		}
		defer el.release()
		if err := s.page.setPaths(ctx, el, u); err != nil {
			return err
		}
		if u.directory {
			return s.page.awaitDirectory(ctx, el)
		}
	}
	var r injected.Result
	err := s.frame.ask(ctx, injected.Uploaded, injected.IDArgs{ID: id}, &r)
	if err != nil {
		return s.page.afterInput(err)
	}
	if r.Status == injected.OK && r.Count != u.count {
		return notKept(fmt.Sprintf("the input took %d of %d files", r.Count, u.count))
	}
	return nil
}

// awaitDirectory waits until the browser has listed the files of a directory.
func (p *Page) awaitDirectory(ctx context.Context, input *handle) error {
	for {
		var n int
		if err := input.call(ctx, "function() { return this.files.length }", &n); err != nil {
			return p.afterInput(err)
		}
		if n > 0 {
			return nil
		}
		if err := pause(ctx, retryPause); err != nil {
			return phase("the browser found no files in the directory", err)
		}
	}
}

// setPaths gives files of this machine to the input.
func (p *Page) setPaths(ctx context.Context, input *handle, u *upload) error {
	files, err := p.browser.reach()
	if err != nil {
		return err
	}
	if u.lent == nil {
		var dir string
		if u.lent, dir, err = files.Lend(ctx, u.paths); err != nil {
			return err
		}
		if dir != "" {
			p.browser.mu.Lock()
			p.context.lent = append(p.context.lent, dir) // a page can read them at any time
			p.browser.mu.Unlock()
		}
	}
	return p.driverError(p.driver.SetFiles(ctx, input.object, u.lent))
}

func (p *Page) newUpload(files []File) (*upload, error) {
	u := &upload{count: len(files), files: []injected.File{}}
	_, far := p.browser.reach()
	for _, f := range files {
		switch {
		case f.Path != "" && f.Body != nil:
			return nil, fmt.Errorf("%w: a File has a Path or a Body, not both", ErrInvalid)
		case f.Path != "" && far != nil:
			if err := u.addCopy(f.Path); err != nil {
				return nil, err
			}
		case f.Path != "":
			if err := u.addPath(f.Path); err != nil {
				return nil, err
			}
		default:
			if err := u.addContent(f); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case len(u.paths) > 0 && len(u.files) > 0:
		return nil, fmt.Errorf("%w: files with a Path cannot go together with files with a Body", ErrInvalid)
	case u.directory && u.count > 1:
		return nil, fmt.Errorf("%w: a directory has to be the only file", ErrInvalid)
	}
	return u, nil
}

func (u *upload) addPath(path string) error {
	full, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	info, err := os.Stat(full)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	u.paths = append(u.paths, full)
	u.directory = u.directory || info.IsDir()
	return nil
}

// addCopy reads a file for a browser that does not see it.
func (u *upload) addCopy(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%w: %s is a folder: %w", ErrUnsupported, path, errFarFiles)
	}
	if err := u.addContent(File{Name: filepath.Base(path), Body: file}); err != nil {
		return err
	}
	u.files[len(u.files)-1].LastModifiedMS = info.ModTime().UnixMilli()
	return nil
}

func (u *upload) addContent(f File) error {
	if f.Name == "" {
		return fmt.Errorf("%w: a File with a Body needs a Name", ErrInvalid)
	}
	content := []byte{}
	if f.Body != nil {
		left := maxUpload
		for _, other := range u.files {
			left -= len(other.Base64)
		}
		var err error
		if content, err = io.ReadAll(io.LimitReader(f.Body, int64(left)+1)); err != nil {
			return fmt.Errorf("read %s: %w", f.Name, err)
		}
		if len(content) > left {
			return fmt.Errorf("%w: more than %d MB of content; write it to a file and use Path", ErrInvalid, maxUpload>>20)
		}
	}
	typ := f.MIMEType
	if typ == "" {
		// Without the charset that Go adds: a browser gives the page none.
		typ, _, _ = strings.Cut(mime.TypeByExtension(filepath.Ext(f.Name)), ";")
	}
	if typ == "" {
		typ = "application/octet-stream"
	}
	u.files = append(u.files, injected.File{Name: f.Name, MIMEType: typ, Base64: content, LastModifiedMS: time.Now().UnixMilli()})
	return nil
}

// DispatchEvent sends an untrusted event. The element may be hidden or covered. init has the
// fields of the event, and a JSHandle can be one of them, such as a DataTransfer.
func (l *Locator) DispatchEvent(ctx context.Context, typ string, init map[string]any) error {
	plain, names, values := map[string]any{}, []string{}, []any{}
	for name, value := range init {
		if _, ok := asHandle(value); ok {
			names, values = append(names, name), append(values, value)
		} else {
			plain[name] = value
		}
	}
	list := append([]any{typ, plain, names}, values...)
	return l.act(ctx, "dispatch "+typ, func(ctx context.Context, s *spot) error {
		el, err := s.reach(ctx)
		if err != nil {
			return err
		}
		defer el.release()
		node, err := el.adopt(ctx, mainWorld)
		if err != nil {
			return err
		}
		defer node.release()
		b := s.page.beginBarrier()
		defer b.end()
		runHook(s.page.hooks.beforeInput)
		if err := node.call(ctx, injected.DispatchFunction(), nil, list...); err != nil {
			if thrown, ok := errors.AsType[*scriptError](err); ok {
				return &obstacle{kind: ErrInvalid, final: true, reason: thrown.Message}
			}
			return s.unanswered(ctx, el, err)
		}
		return s.page.afterInput(b.finish(ctx))
	})
}

// unanswered handles the error of a script that sends events to an element. The answer comes
// also when an event leads to another document. Only one that removes its own iframe has none.
func (s *spot) unanswered(ctx context.Context, el *handle, err error) error {
	if retriable(err) && s.frame.await(ctx, func() bool { return s.frame.worlds[utilityWorld] != nil && !s.frame.shows(el.ctx.js) }) == nil {
		return notKept("another document came before the event")
	}
	return s.page.afterInput(err)
}
