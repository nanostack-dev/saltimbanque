package steps

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// action is a step whose templates have values.
type action struct {
	Step

	secret bool
	result *StepResult
}

func (r *runner) do(ctx context.Context, a *action) error {
	p, err := r.pageOf(&a.Step)
	if err != nil {
		return err
	}
	return a.spec().do(r, ctx, p, a)
}

func (r *runner) pageOf(s *Step) (page, error) {
	if s.Page == "" {
		return r.root, nil
	}
	p, ok := r.pages[s.Page]
	if !ok {
		return nil, fmt.Errorf("page %s is not open", quote(s.Page))
	}
	return p, nil
}

// pathTo lists the hops to the element: iframes, then within, then the target.
func pathTo(s *Step) []lookup {
	var path []lookup
	for _, f := range s.Frame {
		path = append(path, lookup{target: f, frame: true})
	}
	if s.Within != nil {
		path = append(path, lookup{target: *s.Within})
	}
	return append(path, lookup{target: *s.target()})
}

func (r *runner) open(ctx context.Context, p page, a *action) error {
	address, err := resolveAddress(r.script.BaseURL, a.Goto)
	if err != nil {
		return err
	}
	status, err := p.open(ctx, address)
	if err == nil && status >= 400 {
		r.warn(a.result, fmt.Sprintf("the server answered with status %d", status))
	}
	return err
}

func (r *runner) press(ctx context.Context, p page, a *action) error {
	if a.On == nil {
		return p.press(ctx, a.Press)
	}
	return p.find(pathTo(&a.Step)).press(ctx, a.Press)
}

func (r *runner) setChecked(ctx context.Context, p page, a *action) error {
	return p.find(pathTo(&a.Step)).setChecked(ctx, a.Check != nil)
}

func (r *runner) hover(ctx context.Context, p page, a *action) error {
	return p.find(pathTo(&a.Step)).hover(ctx)
}

func (r *runner) screenshot(ctx context.Context, p page, a *action) error {
	return r.picture(ctx, p, a.Screenshot, a.result)
}

func (r *runner) fill(ctx context.Context, p page, a *action) error {
	field := p.find(pathTo(&a.Step))
	if a.secret {
		// Registered first: a fill that fails may have typed something.
		r.secrets = append(r.secrets, secretField{p, a.Subject(), field})
	}
	return field.fill(ctx, *a.Value, a.secret)
}

func (r *runner) choose(ctx context.Context, p page, a *action) error {
	choice := saltimbanque.Label(a.Option)
	switch {
	case a.Value != nil:
		choice = saltimbanque.Value(*a.Value)
	case a.Index != nil:
		choice = saltimbanque.Index(*a.Index)
	}
	field := p.find(pathTo(&a.Step))
	if a.secret {
		r.secrets = append(r.secrets, secretField{p, a.Subject(), field})
	}
	return field.choose(ctx, choice)
}

func (r *runner) upload(ctx context.Context, p page, a *action) error {
	var files []saltimbanque.File
	defer func() {
		for _, f := range files {
			if c, ok := f.Body.(io.Closer); ok {
				_ = c.Close()
			}
		}
	}()
	for _, name := range a.Files {
		f, err := r.options.OpenFile(name)
		if err != nil {
			return fmt.Errorf("cannot open file %s: %w", quote(name), err)
		}
		if f.Name == "" && f.Path == "" {
			f.Name = name
		}
		files = append(files, f)
	}
	return p.find(pathTo(&a.Step)).upload(ctx, files)
}

const (
	lookPause    = 10 * time.Millisecond
	lookPauseMax = 100 * time.Millisecond
	longestQuote = 300
)

// lookAgain calls look until it returns true. No event tells that the text on the
// screen has changed, so there is a pause between two looks.
func lookAgain(ctx context.Context, look func() (done bool, err error)) error {
	for pause := lookPause; ; pause = min(2*pause, lookPauseMax) {
		done, err := look()
		if done {
			return nil
		}
		// A page that navigates in the middle of a look has a new text soon.
		if err != nil && (ctx.Err() != nil || !errors.Is(err, saltimbanque.ErrNavigation)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

// read waits until the element has the attribute and the text matches.
func (r *runner) read(ctx context.Context, p page, a *action) error {
	if a.Secret && len(r.result.Screenshots) > 0 {
		r.warn(a.result, "a picture that was taken before this step may show the secret: read the secret first")
	}
	element := p.find(pathTo(&a.Step))
	var reason string
	var refused error
	err := lookAgain(ctx, func() (bool, error) {
		got, err := element.read(ctx, a.Attribute, a.Matches)
		if err != nil {
			return false, err
		}
		if got.tooLong {
			refused = errors.New("the text is longer than 1 MiB, the limit of read: choose a smaller element")
			return true, nil
		}
		secret := a.Secret || got.password || r.isSecretField(p, a) || r.holdsSecret(got.text)
		text := got.text
		switch {
		case !got.found:
			reason = fmt.Sprintf("the element has no attribute %s", quote(a.Attribute))
			return false, nil
		case a.Matches != "" && !got.matched:
			reason = "the text does not match the pattern"
			if !secret {
				reason += ": " + quote(r.short(got.text, longestQuote))
			}
			return false, nil
		case a.Matches != "":
			text = got.part
		}
		if secret {
			r.secrets = append(r.secrets, secretField{p, a.Subject(), element})
		}
		refused = r.save(a, text, secret)
		return true, nil
	})
	if err != nil && reason != "" && ctx.Err() != nil && !errors.Is(err, saltimbanque.ErrNotFound) {
		return &saltimbanque.Error{Op: "read", Kind: saltimbanque.ErrExpectation, Reason: reason, URL: p.address(), Err: ctx.Err()}
	}
	if e, ok := errors.AsType[*saltimbanque.Error](err); ok && a.Secret {
		c := *e
		c.Matches = nil // each has the text of an element, and nobody knows the secret yet
		err = &c
	}
	return errors.Join(err, refused)
}

func (r *runner) isSecretField(p page, a *action) bool {
	return slices.ContainsFunc(r.secrets, func(f secretField) bool {
		return f.page == p && f.subject == a.Subject()
	})
}

func (r *runner) save(a *action, text string, secret bool) error {
	if secret {
		r.hide(text)
	}
	if r.saved += len(text); r.saved > maxSaved {
		return errors.New("the saved texts are longer than 8 MiB together: read smaller elements")
	}
	if text == "" {
		r.warn(a.result, "the text is empty")
	}
	v := Value{text, secret}
	r.values[savedPrefix+a.SaveAs] = v
	r.result.Values[a.SaveAs] = v
	return nil
}

func (r *runner) click(ctx context.Context, p page, a *action) error {
	how := clickOptions{button: a.Button, modifiers: a.Modifiers, position: a.Position}
	if a.Count != nil {
		how.count = *a.Count
	}
	element := p.find(pathTo(&a.Step))
	click := func(ctx context.Context) error { return element.click(ctx, how) }
	if a.Dialog != nil {
		click = r.withDialog(*a.Dialog, click)
	}
	switch {
	case a.Opens != "":
		opened, err := p.popup(ctx, click)
		if err != nil {
			return err
		}
		r.pages[a.Opens] = opened
		r.known = append(r.known, opened)
		r.addPage(a.result.Index, a.Opens, opened)
		return nil
	case a.Downloads != "":
		return r.download(ctx, p, a, click)
	}
	return click(ctx)
}

func (r *runner) download(ctx context.Context, p page, a *action, click func(context.Context) error) error {
	d, err := p.download(ctx, click)
	if err != nil {
		return err
	}
	content, err := d.Open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = content.Close() }()
	info := Download{Step: a.result.Index, Name: a.Downloads, File: r.short(d.SuggestedName(), maxShown), URL: r.short(d.URL(), maxShown)}
	counted := &countingReader{ctx: ctx, from: content}
	if r.options.OnDownload != nil {
		if err := r.options.OnDownload(info, counted); err != nil {
			return fmt.Errorf("the program that runs the script refused the download: %w", err)
		}
	}
	if _, err := io.Copy(io.Discard, counted); err != nil {
		return fmt.Errorf("cannot read the download: %w", err)
	}
	info.Bytes = counted.n
	if len(r.result.Downloads) < maxKept {
		r.result.Downloads = append(r.result.Downloads, info)
	} else {
		r.left.downloads++
	}
	return nil
}

type countingReader struct {
	ctx  context.Context
	from io.Reader
	n    int64
}

func (c *countingReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.from.Read(b)
	c.n += int64(n)
	return n, err
}

// withDialog runs action and waits for the dialog that it must open.
func (r *runner) withDialog(answer Answer, action func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		awaited := &awaitedDialog{answer: answer, opened: make(chan struct{})}
		r.setAwaited(awaited)
		defer r.setAwaited(nil)
		if err := action(ctx); err != nil {
			return err
		}
		select {
		case <-awaited.opened:
			return nil
		case <-ctx.Done():
			return &saltimbanque.Error{Op: "click", Kind: saltimbanque.ErrExpectation, Reason: "the click opened no dialog", Err: ctx.Err()}
		}
	}
}

func (r *runner) setAwaited(d *awaitedDialog) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.awaited = d
}

// meet prepares a page before the next step: the page of the run, and each page that opens.
func (r *runner) meet(p page) {
	r.stops = append(r.stops, p.watch(r.answerDialog, r.noteRefused))
}

// noteRefused runs on a goroutine of the engine and must not block.
func (r *runner) noteRefused(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.refused) == maxKept {
		r.leftRefused++
		return
	}
	r.refused = append(r.refused, refusal{r.cause, r.short(name, longestQuote)})
}

// answerDialog runs on a goroutine of the engine and must not block.
func (r *runner) answerDialog(d dialog) (err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	leaving := d.Type() == "beforeunload"
	if awaited := r.awaited; awaited != nil && !leaving {
		r.awaited = nil // the next dialog of the same click is not declared
		switch {
		case !awaited.answer.Accept:
			err = d.Dismiss()
		case awaited.answer.Text != nil:
			err = d.Accept(*awaited.answer.Text)
		default:
			err = d.Accept()
		}
		close(awaited.opened)
		return err
	}
	seen := Dialog{Step: r.cause, Type: d.Type(), Answer: "dismissed"}
	if leaving {
		seen.Answer = "accepted"
		err = d.Accept()
	} else {
		err = d.Dismiss()
	}
	if len(r.dialogs) == maxKept {
		r.leftDialogs++
		return err
	}
	seen.Message = r.short(d.Message(), maxShown)
	r.dialogs = append(r.dialogs, seen)
	return err
}

// notice reports the dialogs, downloads and pages that no step declared, at the step that caused
// them. After the last step, it also takes pages that are not ready.
func (r *runner) notice(last bool) {
	r.mu.Lock()
	cause, dialogs := r.cause, r.dialogs[r.reported:]
	r.reported = len(r.dialogs)
	refused := r.refused
	r.refused = nil
	r.mu.Unlock()
	for _, d := range refused {
		res := &r.result.Steps[d.step]
		text := "a download that the step does not declare was refused: " + quote(d.name)
		if res.Verb == Click {
			text += "; to keep it, add downloads to the click"
		}
		r.warn(res, text)
	}
	for _, d := range dialogs {
		res := &r.result.Steps[d.Step]
		text := fmt.Sprintf("a dialog that the step does not declare was %s: %s %s", d.Answer, d.Type, quote(r.short(d.Message, longestQuote)))
		if d.Type != "beforeunload" && res.Verb == Click {
			text += "; to answer it, add dialog to the click"
		}
		r.warn(res, text)
	}

	// A page can be used only some time after it opened, and then another step runs.
	opening := r.root.opening()
	for _, p := range opening {
		if _, ok := r.announced[p]; !ok {
			r.announced[p] = cause
		}
	}
	open := r.root.siblings()
	if last {
		open = append(open, opening...)
	}
	var seen []page
	for _, p := range open {
		if slices.Contains(seen, p) {
			continue // it was ready between the two questions
		}
		seen = append(seen, p)
		if slices.Contains(r.known, p) {
			continue
		}
		step, ok := r.announced[p]
		if !ok {
			step = cause
		}
		res := &r.result.Steps[step]
		text := "a page opened that the step does not declare: " + r.short(cmp.Or(p.address(), "its address is not known yet"), maxShown)
		if res.Verb == Click {
			text += "; to use it, add opens to the click"
		}
		r.warn(res, text)
		r.addPage(step, "", p)
	}
	r.known = seen
	maps.DeleteFunc(r.announced, func(p page, _ int) bool { return !slices.Contains(opening, p) })
}

func (r *runner) addPage(step int, name string, p page) {
	keep := len(r.result.Pages) < maxKept
	if keep || name != "" {
		r.meet(p)
	}
	if !keep {
		r.left.pages++
		return
	}
	info := OpenedPage{Step: step, Name: name, URL: r.short(p.address(), maxShown), Page: p.public()}
	r.result.Pages = append(r.result.Pages, info)
	r.listed = append(r.listed, p)
	if r.options.OnPage != nil {
		r.options.OnPage(info)
	}
}

func (r *runner) picture(ctx context.Context, p page, name string, res *StepResult) error {
	if len(r.result.Screenshots) >= r.options.MaxScreenshots {
		r.warn(res, fmt.Sprintf("the picture was dropped: the limit is %d pictures", r.options.MaxScreenshots))
		return nil
	}
	var cover []element
	for _, s := range r.secrets {
		if s.page == p {
			cover = append(cover, s.field)
		}
	}
	data, err := p.screenshot(ctx, cover)
	if err != nil {
		return err
	}
	if r.bytes+len(data) > r.options.MaxScreenshotBytes {
		r.warn(res, fmt.Sprintf("the picture was dropped: the limit is %d bytes for all pictures", r.options.MaxScreenshotBytes))
		return nil
	}
	r.bytes += len(data)
	r.result.Screenshots = append(r.result.Screenshots, Picture{Step: res.Index, Name: name, MediaType: "image/png", Bytes: data})
	return nil
}

// failurePicture has its own short limit, because the time of the step is over. ctx is
// the context of the caller.
func (r *runner) failurePicture(ctx context.Context, s *Step, res *StepResult) {
	if !r.options.ScreenshotOnFailure || ctx.Err() != nil {
		return
	}
	p, err := r.pageOf(s)
	if err != nil || p.closed() {
		return
	}
	if s.Read != nil && s.Secret {
		r.warn(res, "no picture of the failure: it may show the secret that the step reads")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, failureImageTimeout)
	defer cancel()
	if err := r.picture(ctx, p, failureImage, res); err != nil {
		r.warn(res, "no picture of the failure: "+err.Error())
	}
}
