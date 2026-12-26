package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// DropData is what Drop brings: files, and texts by type, such as "text/uri-list".
type DropData struct {
	Files []File
	Text  map[string]string
}

// Drop drops files or texts from outside the page onto the element, as from the desktop.
// It drops in the middle, or at the point of At. It fails with ErrNotApplied when the
// element does not accept them. It takes the options At and Trial.
//
//	report := saltimbanque.File{Name: "a.csv", Body: strings.NewReader("1,2")}
//	err := page.Locator("#drop").Drop(ctx, saltimbanque.DropData{Files: []saltimbanque.File{report}})
func (l *Locator) Drop(ctx context.Context, data DropData, opts ...ActionOption) error {
	const op = "drop"
	cfg, err := newActionConfig(op, opts)
	var args injected.DropArgs
	if err == nil {
		args, err = data.wire()
	}
	if err != nil {
		return l.invalidOption(op, err)
	}
	g := &pointer{cfg: cfg, hover: true}
	return l.gesture(ctx, op, false, func(ctx context.Context, s *spot) error {
		if err := s.hydrate(ctx, []string{"dragenter", "dragover", "drop"}, nil); err != nil {
			return err
		}
		t, err := g.aimWith(ctx, s, s.query(), hoverStates, injected.GuardDrag)
		if err != nil || cfg.trial {
			return err
		}
		el, err := s.element(ctx, t.id)
		if err != nil {
			return err
		}
		defer el.release()
		node, err := el.adopt(ctx, mainWorld)
		if err != nil {
			return err
		}
		defer node.release()
		args.Point = injected.Point(t.inFrame)
		b := s.page.beginBarrier()
		defer b.end()
		runHook(s.page.hooks.beforeInput)
		var accepted bool
		if err := node.call(ctx, injected.DropFunction(), &accepted, args); err != nil {
			if thrown, ok := errors.AsType[*scriptError](err); ok {
				return notKept("the page threw " + thrown.Message)
			}
			return s.unanswered(ctx, el, err)
		}
		if !accepted {
			return notKept("the element does not accept the drop: no listener of dragover calls preventDefault")
		}
		return s.page.afterInput(b.finish(ctx))
	})
}

// wire reads the files, because a page can get only the content of a file from a script.
func (d DropData) wire() (injected.DropArgs, error) {
	args := injected.DropArgs{Files: []injected.File{}, Text: map[string]string{}}
	if len(d.Files) == 0 && len(d.Text) == 0 {
		return args, fmt.Errorf("%w: a drop needs Files or Text", ErrInvalid)
	}
	for typ, text := range d.Text {
		if typ == "" {
			return args, fmt.Errorf("%w: the text of a drop needs a type, such as text/plain", ErrInvalid)
		}
		args.Text[typ] = text
	}
	var u upload
	for _, f := range d.Files {
		if err := u.addForDrop(f); err != nil {
			return args, err
		}
	}
	args.Files = append(args.Files, u.files...)
	return args, nil
}

func (u *upload) addForDrop(f File) error {
	if f.Path == "" {
		return u.addContent(f)
	}
	if f.Body != nil {
		return fmt.Errorf("%w: a File has a Path or a Body, not both", ErrInvalid)
	}
	file, err := os.Open(f.Path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is no file, and only files can be dropped", ErrInvalid, f.Path)
	}
	if f.Name == "" {
		f.Name = filepath.Base(f.Path)
	}
	if err := u.addContent(File{Name: f.Name, MIMEType: f.MIMEType, Body: file}); err != nil {
		return err
	}
	u.files[len(u.files)-1].LastModifiedMS = info.ModTime().UnixMilli()
	return nil
}
