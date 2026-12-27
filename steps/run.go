package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// Limits on what a run keeps. The page decides how much there is, and the program that
// runs the script stores the result.
const (
	maxSaved  = 8 << 20  // bytes of all saved texts
	maxReason = 16 << 10 // bytes of an error or a warning
	maxShown  = 2 << 10  // bytes of any other text in the result
	maxKept   = 50       // dialogs, pages, downloads, page errors, warnings and reasons not to start, 50 of each

	holdsLimit  = time.Second           // for one search; after it, the text counts as a secret
	shortLimit  = 5 * time.Second       // for all texts during a run; after it, they are hidden
	writeLimit  = 2 * time.Minute       // for each file of Options, such as HAR
	finishLimit = 2 * time.Second       // for all texts at the end
	settleLimit = 50 * time.Millisecond // how long the effects of the last action may take
)

const (
	failureImage          = "failure"
	failureImageTimeout   = 5 * time.Second
	defaultMaxPictures    = 20
	defaultMaxPictureSize = 20 << 20
)

// Options connects a run to the program that starts it. Every field is optional,
// but a script with templates needs Resolve, and one with upload needs OpenFile.
type Options struct {
	// Resolve returns the value of {{name}}. It is called once for each name,
	// before the first step. An error stops the run before the first step. Values
	// marked secret are kept out of the result.
	Resolve func(name string) (text string, secret bool, err error)
	// Secrets are texts that the program knows and that no report may show, as those that Resolve
	// marks secret: they stay out of the result, of errors and of the files below, and pictures
	// cover them. Run knows them before it cuts a long text, so that no part of one is left at
	// the end. A step that types one counts as secret. They stay in the browser context, as with
	// saltimbanque.BrowserContext.AddSecrets.
	Secrets []string
	// OnStep receives each step when it starts, with status running, and when it
	// ends. It is called in order, from the goroutine of Run. A page or a dialog that
	// comes after the end of the step that caused it is a warning of that step in the
	// Result only.
	OnStep func(StepResult)
	// OnPage receives each page that the Result lists, declared or not.
	OnPage func(OpenedPage)
	// OnDownload receives the content of each declared download.
	OnDownload func(d Download, content io.Reader) error
	// OpenFile returns a file by the name used in files. A Body that is an
	// io.Closer is closed after the upload.
	OpenFile func(name string) (saltimbanque.File, error)
	// HAR gets a HAR file with the requests of the run, without the secrets. A step that fails does
	// not keep it back.
	HAR io.Writer
	// Trace gets a trace, which Playwright's viewer opens: npx playwright show-trace FILE. It
	// shows the page before and after each step, and what the page has sent and logged. The
	// secrets are covered. Every step takes longer with it.
	Trace io.Writer
	// Video gets a video of the page that the run starts with: an mp4 file with AV1, which
	// Chrome, Edge and Firefox play. Pages that open later are not in it. When its end can be
	// missing, see saltimbanque.ErrVideoCut, the last step has a warning. Result.Video says what
	// is in the file.
	//
	// Run records whenever Video is there. To record only when the file of steps asks for it, set
	// Video when Script.Video is not nil. The settings of Script.Video count in both cases, and
	// without Video nothing is recorded, whatever the file asks for.
	Video io.Writer
	// VideoFormat is mp4, webm or gif, and wins over the format of Script.Video. The default is
	// mp4. The last two need the program ffmpeg, in PATH or at the path in the variable
	// SALTIMBANQUE_FFMPEG, and so does a quality below high.
	VideoFormat string
	// VideoWithSecrets allows a Video of a script with secrets, as with_secrets of Script.Video
	// does. Nothing can cover them in a video: everybody who gets it sees what the page shows of
	// them. Password fields show dots. Without it, Run refuses such a script before the first step,
	// or runs it without a video, see VideoMayFail.
	VideoWithSecrets bool
	// VideoMayFail keeps the run apart from its video. Whatever goes wrong with the video, the
	// steps run and the status and the error are those of the steps, and Result.Video says why there
	// is none.
	// Without it, a video that cannot be made stops the run before the first step, and one that is
	// not written is an error of Run.
	VideoMayFail bool
	// MaxVideoBytes limits the file. At the limit, the recording stops and is deleted. A GIF has a
	// limit of 100 MiB without it. A recording that is converted afterwards may have three times as
	// much, because it gets smaller.
	MaxVideoBytes int64

	// ScreenshotOnFailure adds a picture named "failure" when a step fails.
	ScreenshotOnFailure bool
	// MaxScreenshots and MaxScreenshotBytes limit what the result keeps. The
	// defaults are 20 pictures and 20 MiB in total. A picture over the limit is
	// dropped with a warning.
	MaxScreenshots     int
	MaxScreenshotBytes int
}

// Run executes the steps on a page and stops at the first failure. Create the
// browser with script.LaunchOptions and the page with script.ContextOptions. During
// the run, Run answers the dialogs that no function of Page.OnDialog has answered. A script
// with http_credentials replaces the credentials of the browser context, and removes them at
// the end.
//
// The result is never nil. The error is nil when every step passed or was
// skipped, a *StepError when a step failed, and another error when the run
// stopped before the first step.
func Run(ctx context.Context, p *saltimbanque.Page, script *Script, options Options) (*Result, error) {
	return run(ctx, enginePage{p}, script, options)
}

// run goes in this order, and an error before the first step is not the error of a step:
//
//  1. prepare checks the script, gives the names their values and covers the secrets.
//  2. It compares the browser of the script with that of the page.
//  3. The login and the mocks start. meet prepares the page, and later each page that opens, before the
//     next step.
//  4. The steps run, while the files of Options, such as HAR, are recorded. At the end, everything that meet has started is stopped.
func run(ctx context.Context, root page, script *Script, options Options) (*Result, error) {
	r := newRunner(root, script, options)
	r.caller = ctx
	started := time.Now()
	err := r.prepare(ctx)
	if err == nil {
		err = r.recorded(ctx, []recording{{what: recordHAR, to: options.HAR}, {what: recordTrace, to: options.Trace}, {what: recordVideo, to: options.Video}})
	}
	if r.took == 0 {
		r.took = time.Since(started)
	}
	r.finish(ctx, r.took, err)
	return r.result, err
}

// recording is a file about the run: the name of the field of Options, and its value.
type recording struct {
	what string
	to   io.Writer
}

const (
	recordHAR   = "HAR"
	recordTrace = "Trace"
	recordVideo = "Video"
)

// recorded does the steps while the files are recorded.
func (r *runner) recorded(ctx context.Context, files []recording) error {
	if len(files) == 0 {
		started := time.Now()
		err := r.steps(ctx)
		r.took = time.Since(started) // the files are no part of it
		return err
	}
	file := files[0]
	if file.to == nil {
		return r.recorded(ctx, files[1:])
	}
	if file.what == recordVideo {
		return r.filmed(ctx)
	}
	stop, err := r.root.record(ctx, file)
	if err != nil {
		return r.unwritten(file, err)
	}
	err = r.recorded(ctx, files[1:])
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeLimit)
	defer cancel()
	return r.orUnwritten(file, err, stop(ctx))
}

// orUnwritten returns the error of a run whose steps ended with err, and whose file with failed.
func (r *runner) orUnwritten(file recording, err, failed error) error {
	switch {
	case failed == nil:
	case err == nil:
		return r.unwritten(file, failed)
	default:
		r.warn(r.lastStep(), r.unwritten(file, failed).Error())
	}
	return err
}

func (r *runner) lastStep() *StepResult { return &r.result.Steps[len(r.result.Steps)-1] }

func (r *runner) unwritten(file recording, err error) error {
	return r.clean(err, "write Options."+file.what+": "+err.Error())
}

type runner struct {
	caller  context.Context // without the limits of the script and the step
	root    page
	script  *Script
	options Options
	redact  redact.Set
	result  *Result
	took    time.Duration // the steps
	shows   bool          // a video shows the actions
	limits  []*limited    // that stand still meanwhile

	values    map[string]Value // of {{name}}, saved values included
	pages     map[string]page  // by the name of opens
	listed    []page           // same order as result.Pages
	known     []page           // open pages that were noticed
	announced map[page]int     // pages that are opening, and the step that caused each
	stops     []func()         // for the end of the run
	over      chan struct{}    // closed at the end of the run
	answering chan struct{}    // has a value for each answer of a mock on its way
	delayed   sync.Map         // the requests that a mock only delayed: those before it leave them alone
	secrets   []secretField
	bytes     int       // size of the pictures kept
	saved     int       // size of the saved texts
	warned    int       // warnings kept
	acted     time.Time // when the last action ended
	left      struct{ pages, downloads, warnings, errors int }

	errors pageErrors
	others []page // of the browser context that were open before the run

	shortening atomic.Int64 // nanoseconds spent in short

	mu          sync.Mutex // guards the fields below, which dialogs change
	cause       int        // the last step that can open a dialog or a page
	awaited     *awaitedDialog
	dialogs     []Dialog
	leftDialogs int
	reported    int       // dialogs that already gave a warning
	refused     []refusal // downloads that did not give a warning yet
	notes       []note    // of mocks that did not give a warning yet
	leftRefused int
}

// secretField is a field that received a secret, to cover in pictures.
type secretField struct {
	page    page
	subject string
	field   element
}

// refusal is a download that no step declares.
type refusal struct {
	step int
	name string
}

func newRunner(root page, script *Script, options Options) *runner {
	if options.MaxScreenshots <= 0 {
		options.MaxScreenshots = defaultMaxPictures
	}
	if options.MaxScreenshotBytes <= 0 {
		options.MaxScreenshotBytes = defaultMaxPictureSize
	}
	r := &runner{
		root: root, script: script, options: options,
		values: map[string]Value{}, pages: map[string]page{}, announced: map[page]int{}, over: make(chan struct{}), answering: make(chan struct{}, maxAnswers),
		result: &Result{Name: script.Name, Status: Failed, Values: map[string]Value{}, Steps: make([]StepResult, len(script.Steps))},
	}
	for i := range script.Steps {
		s := &script.Steps[i]
		r.result.Steps[i] = StepResult{Index: i, Name: s.Name, Verb: s.Verb(), Target: s.Subject(), Status: NotRun}
	}
	return r
}

// prepare finds every reason not to start.
func (r *runner) prepare(ctx context.Context) error {
	for _, secret := range r.options.Secrets {
		r.hide(secret)
	}
	if err := r.script.Validate(); err != nil {
		return r.cleanProblems(err)
	}
	var problems Problems
	add := func(path string, err error) {
		if len(problems) == maxKept {
			return
		}
		problems = append(problems, Problem{Path: path, Message: r.short(err.Error(), maxReason)})
	}
	for i := range r.script.Steps {
		if r.script.Steps[i].Upload != nil && r.options.OpenFile == nil {
			add(stepPath(i), errors.New("upload needs Options.OpenFile"))
		}
	}
	for _, name := range r.script.References() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.resolve(name); err != nil {
			add("", fmt.Errorf("{{%s}} has no value: %w", name, err))
		}
	}
	if len(problems) > 0 {
		return problems
	}
	if path, err := r.fillScript(); err != nil {
		add(path, err)
		return problems
	}
	for i, s := range r.script.Steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(problems) == maxKept {
			break // each costs up to a few megabytes of work
		}
		if err := r.checkEarly(s); err != nil {
			add(stepPath(i), err)
		}
	}
	if len(problems) > 0 {
		return problems
	}
	if r.options.Video != nil && !r.options.VideoMayFail {
		if err := r.checkFilm(); err != nil {
			return fmt.Errorf("%w: %w", saltimbanque.ErrInvalid, err)
		}
	}
	if want, got := r.script.Browser, r.root.browser(); want != "" && want != got {
		return fmt.Errorf("%w: the script asks for %s, but the page is in %s", saltimbanque.ErrUnsupported, want, got)
	}
	return r.checkClock()
}

// anySecret names a secret of the script, or returns "".
func (r *runner) anySecret() string {
	if slices.ContainsFunc(r.options.Secrets, func(s string) bool { return s != "" }) {
		return "the texts of Options.Secrets"
	}
	for _, name := range slices.Sorted(maps.Keys(r.values)) {
		if r.values[name].secret {
			return "the secret {{" + name + "}}"
		}
	}
	for _, s := range r.script.Steps {
		if s.Secret {
			return "the secret {{" + s.SaveAs + "}}"
		}
	}
	if r.script.HTTPCredentials != nil {
		return "the password of http_credentials"
	}
	return ""
}

func stepPath(i int) string { return fmt.Sprintf("steps[%d]", i) }

func (r *runner) resolve(name string) error {
	if r.options.Resolve == nil {
		return errors.New("Options.Resolve is not set")
	}
	text, secret, err := r.options.Resolve(name)
	if secret {
		r.hide(text)
	}
	if err != nil {
		return err
	}
	if !utf8.ValidString(text) {
		return errors.New("the value is not valid UTF-8")
	}
	r.values[name] = Value{text, secret}
	return nil
}

// fillScript gives the keys at the top their values. path is the key of an error.
func (r *runner) fillScript() (path string, err error) {
	filled := *r.script
	for _, f := range scriptFields {
		if f.templates {
			w := &rewriter{fn: func(text string, _ bool) (string, error) { return expand(text, r.lookup) }}
			if f.rewrite(w, &filled); w.err != nil {
				return f.name, w.err
			}
		}
	}
	r.script = &filled
	if filled.BaseURL == "" {
		return "", nil
	}
	return "base_url", checkBase(filled.BaseURL)
}

var errLater = errors.New("needs a value that a step saves")

func (r *runner) lookup(name string) (string, error) {
	v, ok := r.values[name]
	if !ok {
		return "", errLater
	}
	return v.text, nil
}

// checkEarly checks a step whose values are all known before the first step.
func (r *runner) checkEarly(s Step) error {
	s, _, err := r.fillIn(s)
	if errors.Is(err, errLater) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.Mock != nil {
		if _, err := requestPattern(r.script.BaseURL, s.Mock.URL); err != nil {
			return err
		}
	}
	if s.Responds != nil {
		if _, err := requestPattern(r.script.BaseURL, s.Responds.URL); err != nil {
			return err
		}
	}
	address := s.Goto
	if s.URL != nil {
		address = s.URL.Is
	}
	if address == "" {
		return nil
	}
	_, err = resolveAddress(r.script.BaseURL, address)
	return err
}

// fillIn replaces the templates of a step. secret reports whether the step types
// or compares a secret.
func (r *runner) fillIn(s Step) (filled Step, secret bool, err error) {
	size := 0
	filled, err = rewrite(s, func(text string, pattern bool) (string, error) {
		text, err := expand(text, func(name string) (string, error) {
			value, err := r.lookup(name)
			secret = secret || r.values[name].secret
			if pattern {
				value = regexp.QuoteMeta(value)
			}
			return value, err
		})
		if size += len(text); size > maxStep {
			return "", errors.New("the texts of the step are longer than 4 MiB together once the names have values")
		}
		return text, err
	})
	return filled, secret, err
}

// typesSecret reports whether the step types one of Options.Secrets, which stands in the script.
func (r *runner) typesSecret(s *Step) bool {
	if len(r.options.Secrets) == 0 {
		return false
	}
	return s.Value != nil && r.holdsSecret(*s.Value) || s.Option != "" && r.holdsSecret(s.Option)
}

func (r *runner) steps(ctx context.Context) error {
	if ms := r.script.TimeoutMS; ms > 0 {
		var cancel context.CancelFunc
		ctx, cancel = r.limit(ctx, &limitError{time.Duration(ms) * time.Millisecond, "the timeout_ms of the script", true})
		defer cancel()
	}
	if err := r.installClock(ctx); err != nil {
		return err
	}
	r.known = r.root.siblings()
	defer func() {
		close(r.over)
		for _, stop := range r.stops {
			stop()
		}
	}()
	r.watchPages()
	if err := r.logIn(ctx); err != nil {
		return err
	}
	if err := r.startMocks(ctx); err != nil {
		return err
	}
	r.meet(r.root)
	for i := range r.script.Steps {
		if err := r.runStep(ctx, i); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) runStep(ctx context.Context, i int) error {
	r.notice(false) // what came since the last step belongs to it
	res := &r.result.Steps[i]
	acts := !r.script.Steps[i].spec().looks
	if acts {
		r.mu.Lock()
		r.cause = i
		r.mu.Unlock()
	}

	s, secret, err := r.fillIn(r.script.Steps[i])
	secret = secret || r.typesSecret(&s)
	res.Name, res.Target = r.short(s.Name, maxShown), r.short(s.Subject(), maxShown)
	res.Secret = secret && s.Fill != nil
	if s.target() != nil && r.holdsSecret(s.Subject()) {
		r.warn(res, "the target holds a secret: find the element by something else")
	}
	res.Status = Running
	r.notify(*res)
	title := res.Name
	if title == "" {
		title = strings.TrimSpace(string(res.Verb) + " " + res.Target)
	}
	if r.options.Trace != nil {
		defer r.root.group(title)()
	}

	started := time.Now()
	stepCtx, cancel := r.limit(ctx, limitOf(&s))
	defer cancel()
	stepCtx = r.labelled(stepCtx, title)
	if err == nil {
		err = r.do(stepCtx, &action{Step: s, secret: secret, result: res})
	}
	if acts {
		r.acted = time.Now()
	}

	switch {
	case err == nil:
		res.Status = Passed
	case s.Optional && stepCanSkip(ctx, err):
		res.Status = Skipped
	default:
		res.Status = Failed
	}
	text, outOfTime := "", false
	if err != nil {
		text = explain(stepCtx, err, s.Verb())
	}
	if res.Status == Skipped {
		r.warn(res, "skipped: "+text)
		err = nil
	}
	if err != nil {
		limit, ok := errors.AsType[*limitError](context.Cause(ctx))
		outOfTime = ok && limit.script
		r.failurePicture(r.caller, &s, res)
	}
	res.DurationMS = time.Since(started).Milliseconds()
	last := err != nil || i == len(r.script.Steps)-1
	if found := r.uncaught(ctx, acts, last); len(found) > 0 {
		reason := r.keepErrors(i, found, err != nil && s.Read != nil && s.Secret)
		if err != nil {
			text += "\nbesides, there was " + reason
		} else {
			res.Status, last = Failed, true
			r.failurePicture(r.caller, &s, res)
			text = reason + "\nwhen it is expected, add it to allow in fail_on_page_errors"
		}
		err = errors.Join(err, ErrPageError)
	}
	if err != nil {
		clean := r.clean(err, text)
		if outOfTime {
			clean = &outOfTimeError{clean}
		}
		res.Error = clean.Error()
		err = &StepError{Index: i, Verb: res.Verb, Target: res.Target, Name: res.Name, Err: clean}
	}
	if last {
		r.settle(ctx)
	}
	r.notice(last)
	if last {
		r.countLeftOut(res)
	}
	r.notify(*res)
	return err
}

// settle gives the last action a moment to open a page or a dialog. It waits only when
// that action has just ended.
func (r *runner) settle(ctx context.Context) {
	left := settleLimit - time.Since(r.acted)
	if left <= 0 {
		return
	}
	// The browser announces a page or a dialog when it is there, not before.
	select {
	case <-ctx.Done():
	case <-time.After(left):
	}
}

func (r *runner) warn(s *StepResult, text string) {
	if r.warned == maxKept {
		r.left.warnings++
		return
	}
	r.warned++
	s.Warnings = append(s.Warnings, r.short(text, maxReason))
}

// countLeftOut adds the last warning.
func (r *runner) countLeftOut(s *StepResult) {
	r.mu.Lock()
	dialogs := r.leftDialogs
	r.left.warnings += r.leftRefused
	r.mu.Unlock()
	var parts []string
	for _, one := range []struct {
		n    int
		what string
	}{{dialogs, "dialogs"}, {r.left.pages, "pages"}, {r.left.downloads, "downloads"}, {r.left.errors, "page errors"}, {r.left.warnings, "warnings"}} {
		if one.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", one.n, one.what))
		}
	}
	if len(parts) > 0 {
		s.Warnings = append(s.Warnings, fmt.Sprintf("the result keeps %d of each, these are left out: %s", maxKept, strings.Join(parts, ", ")))
	}
}

func (r *runner) notify(res StepResult) {
	if r.options.OnStep != nil {
		res.Warnings = slices.Clone(res.Warnings)
		r.options.OnStep(res)
	}
}

// limitError is the cause of a context that ran out of time.
type limitError struct {
	after  time.Duration
	what   string
	script bool // the limit of the whole script, not of one step
}

func (e *limitError) Error() string { return fmt.Sprintf("gave up after %s, %s", e.after, e.what) }

func limitOf(s *Step) *limitError {
	switch {
	case s.TimeoutMS > 0:
		return &limitError{time.Duration(s.TimeoutMS) * time.Millisecond, "the timeout_ms of this step", false}
	case s.Expect != nil:
		return &limitError{saltimbanque.DefaultExpectTimeout, "the default limit of expect", false}
	}
	return &limitError{saltimbanque.DefaultActionTimeout, "the default limit", false}
}

// stepCanSkip reports whether an optional click found nothing to click. ctx is
// the context of the whole script.
func stepCanSkip(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	return errors.Is(err, saltimbanque.ErrNotFound) || errors.Is(err, saltimbanque.ErrNotReady) || errors.Is(err, saltimbanque.ErrCovered)
}

// explain writes why a step failed and which limit it hit. The verb and the
// target are in the report already.
func explain(ctx context.Context, err error, verb Verb) string {
	text := err.Error()
	if engine, ok := errors.AsType[*saltimbanque.Error](err); ok {
		c := *engine
		c.Target = ""
		if errors.Is(c.Err, context.DeadlineExceeded) {
			c.Err = nil // the limit is written below
		}
		text = c.Error()
		if verb != Expect {
			text = strings.TrimPrefix(text, c.Op+": ")
		}
	}
	if ctx.Err() == nil {
		return text
	}
	reason := "the run was cancelled"
	if limit, ok := errors.AsType[*limitError](context.Cause(ctx)); ok {
		reason = limit.Error()
	} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = "gave up at the deadline of the program that runs the script"
	}
	if text == ctx.Err().Error() {
		return reason
	}
	first, rest, more := strings.Cut(text, "\n")
	first += "; " + reason
	if more {
		return first + "\n" + rest
	}
	return first
}

// finish completes the result. A secret that a late step read may be in the
// texts of earlier steps, so everything is redacted once more.
func (r *runner) finish(ctx context.Context, took time.Duration, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishLimit)
	defer cancel()
	res := r.result
	if err == nil {
		res.Status = Passed
	}
	res.DurationMS = took.Milliseconds()
	r.mu.Lock()
	res.Dialogs = slices.Clone(r.dialogs)
	r.mu.Unlock()
	for i, p := range r.listed {
		if !p.closed() {
			res.Pages[i].URL = p.address()
		}
	}

	clean := func(s *string, limit int) { *s = r.redact.Short(ctx, *s, limit) }
	clean(&res.Name, maxShown)
	for i := range res.Screenshots {
		clean(&res.Screenshots[i].Name, maxShown)
	}
	for i := range res.Steps {
		s := &res.Steps[i]
		clean(&s.Name, maxShown)
		clean(&s.Target, maxShown)
		clean(&s.Error, maxReason)
		for j := range s.Warnings {
			clean(&s.Warnings[j], maxReason)
		}
	}
	for i := range res.Pages {
		clean(&res.Pages[i].URL, maxShown)
	}
	for i := range res.Dialogs {
		clean(&res.Dialogs[i].Message, maxShown)
	}
	for i := range res.Downloads {
		clean(&res.Downloads[i].URL, maxShown)
		clean(&res.Downloads[i].File, maxShown)
	}
	for i := range res.PageErrors {
		e := &res.PageErrors[i]
		for _, text := range []*string{&e.Page, &e.Message, &e.URL, &e.Stack} {
			clean(text, maxShown)
		}
	}
	for name, v := range res.Values {
		v.secret = v.secret || r.redact.Holds(ctx, v.text)
		res.Values[name] = v
	}
}
