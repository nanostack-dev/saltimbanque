package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/steps"
)

type runOptions struct {
	path    string
	inputs  map[string]input
	files   map[string]string
	out     string
	trace   recorded
	video   recorded
	asked   bool // the command line asks for the video, not only the file
	secrets bool // the video can have them
	json    bool
	headed  bool
	browser string
}

type input struct {
	text   string
	secret bool
}

func (a *app) runScript(ctx context.Context, args []string) int {
	o, err := a.runOptions(args)
	if err != nil {
		return a.misuse(err)
	}
	script, _, err := a.load(o.path)
	if err == nil {
		err = checkInputs(script, o.inputs)
	}
	if err != nil {
		return a.stopped(o, err)
	}
	if err := o.checkSecrets(script); err != nil {
		return a.misuse(err)
	}
	store, err := newStore(o.out)
	if err != nil {
		return a.stopped(o, err)
	}
	if o.placeVideo(script); script.Video != nil && o.video.path == "" {
		fmt.Fprintln(a.err, "saltimbanque: the file asks for a video: add --out DIRECTORY or --video FILE to get it")
	}
	result, err := a.browse(ctx, script, o, store)
	if result == nil {
		return a.stopped(o, err)
	}
	var failed *steps.StepError
	if err != nil && !errors.As(err, &failed) {
		return a.stopped(o, err)
	}
	pictures, saveErr := store.pictures(result.Screenshots)
	downloads, err := store.downloads(result.Downloads)
	saveErr = errors.Join(saveErr, err)
	trace, err := o.trace.close()
	saveErr = errors.Join(saveErr, err)
	video, err := o.video.close()
	saveErr = errors.Join(saveErr, err)
	if result.Video != nil && result.Video.Err != nil && video != "" { // it is not whole
		saveErr = errors.Join(saveErr, os.Remove(video))
		video = ""
	}
	r := report{Result: result, Screenshots: pictures, Downloads: downloads, Trace: trace, Video: video, VideoFile: result.Video}
	if o.json {
		saveErr = errors.Join(saveErr, writeJSON(a.out, r))
	} else {
		r.print(a.out)
	}
	switch {
	case ctx.Err() != nil:
		return a.cannot(errors.New("interrupted"))
	case saveErr != nil:
		return a.cannot(saveErr)
	case failed != nil:
		return exitFailed
	}
	return exitPassed
}

// browse runs the script in a new browser. Without a result, no step ran.
func (a *app) browse(ctx context.Context, script *steps.Script, o *runOptions, store *store) (result *steps.Result, err error) {
	launch := script.LaunchOptions()
	if o.browser != "" {
		launch = append(launch, saltimbanque.Use(saltimbanque.BrowserName(o.browser)))
	}
	if o.headed {
		launch = append(launch, saltimbanque.Headed())
	}
	browser, err := saltimbanque.Launch(ctx, launch...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := browser.Close(); err != nil {
			fmt.Fprintf(a.err, "saltimbanque: %v\n", err)
		}
	}()
	page, err := browser.NewPage(ctx, script.ContextOptions()...)
	if err != nil {
		return nil, err
	}
	options := steps.Options{
		Resolve: func(name string) (string, bool, error) {
			in, ok := o.inputs[name]
			if !ok {
				return "", false, fmt.Errorf("no value: add --input %s=... or --secret-env %s", name, name)
			}
			return in.text, in.secret, nil
		},
		OpenFile: func(name string) (saltimbanque.File, error) {
			path, ok := o.files[name]
			if !ok {
				return saltimbanque.File{}, fmt.Errorf("unknown file: add --file %s=PATH", name)
			}
			return saltimbanque.File{Path: path}, nil
		},
		OnDownload:          store.download,
		ScreenshotOnFailure: o.out != "",
	}
	if o.trace.path != "" {
		options.Trace = &o.trace
	}
	if o.video.path != "" {
		options.Video, options.VideoFormat, options.VideoWithSecrets, options.VideoMayFail = &o.video, videoFormat(o.video.path), o.secrets, !o.asked
	}
	if !o.json {
		fmt.Fprintln(a.out, printable(title(script, o.path)))
		printed := make([]int, len(script.Steps)) // warnings of each step
		options.OnStep = func(s steps.StepResult) {
			printStep(a.out, s)
			printed[s.Index] = len(s.Warnings)
		}
		defer func() {
			if result != nil {
				printLateWarnings(a.out, result.Steps, printed)
			}
		}()
	}
	result, err = steps.Run(ctx, page, script, options)
	var failed *steps.StepError
	if err != nil && !errors.As(err, &failed) {
		return nil, err
	}
	return result, err
}

func (a *app) runOptions(args []string) (*runOptions, error) {
	o := &runOptions{inputs: map[string]input{}, files: map[string]string{}}
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.BoolVar(&o.json, "json", false, "")
	flags.BoolVar(&o.headed, "headed", false, "")
	flags.StringVar(&o.out, "out", "", "")
	flags.StringVar(&o.trace.path, "trace", "", "")
	flags.StringVar(&o.video.path, "video", "", "")
	flags.BoolVar(&o.secrets, "video-with-secrets", false, "")
	flags.StringVar(&o.browser, "browser", "", "")
	add := func(name string, in input) error {
		if _, twice := o.inputs[name]; twice {
			return fmt.Errorf("%s has two values", name)
		}
		o.inputs[name] = in
		return nil
	}
	flags.Func("input", "", func(s string) error {
		name, value, ok := strings.Cut(s, "=")
		if !ok || name == "" {
			return errors.New("write NAME=VALUE")
		}
		return add(name, input{text: value})
	})
	flags.Func("secret-env", "", func(s string) error {
		name, variable, ok := strings.Cut(s, "=")
		if !ok {
			variable = name
		}
		if name == "" || variable == "" {
			return errors.New("write NAME or NAME=VARIABLE")
		}
		value, ok := a.getenv(variable)
		if !ok {
			return fmt.Errorf("the environment variable %s is not set", variable)
		}
		return add(name, input{value, true})
	})
	flags.Func("file", "", func(s string) error {
		name, path, ok := strings.Cut(s, "=")
		if !ok || name == "" || path == "" {
			return errors.New("write NAME=PATH")
		}
		o.files[name] = path
		return nil
	})
	others, err := parse(flags, args)
	if err != nil {
		return nil, err
	}
	if len(others) != 1 {
		return nil, fmt.Errorf("run needs one step file, got %d", len(others))
	}
	o.path, o.asked = others[0], o.video.path != ""
	return o, o.checkVideo()
}

// placeVideo gives the video that only the file asks for a place beside the pictures.
func (o *runOptions) placeVideo(script *steps.Script) {
	if script.Video != nil && !o.asked && o.out != "" {
		o.video.path = filepath.Join(o.out, "video."+cmp.Or(script.Video.Format, "mp4"))
	}
}

func videoFormat(path string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
}

func (o *runOptions) checkVideo() error {
	if o.video.path == "" {
		return nil
	}
	if !slices.Contains([]string{"mp4", "webm", "gif"}, videoFormat(o.video.path)) {
		return fmt.Errorf("--video writes .mp4, .webm and .gif, and the last two need ffmpeg: end %s in .mp4", o.video.path)
	}
	return nil
}

// checkSecrets says what to do about a video of secrets in the words of the command line.
func (o *runOptions) checkSecrets(script *steps.Script) error {
	if !o.asked || o.secrets || script.Video != nil && script.Video.WithSecrets {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(o.inputs)) {
		if o.inputs[name].secret {
			return fmt.Errorf("a video cannot cover the secret %s: add --video-with-secrets when everybody who gets the video may see what the page shows of it", name)
		}
	}
	return nil
}

func (a *app) load(path string) (*steps.Script, steps.Problems, error) {
	data, err := a.read(path)
	if err != nil {
		return nil, nil, err
	}
	script, err := steps.Parse(data)
	if err != nil {
		return nil, nil, &fileError{path, err}
	}
	return script, steps.Warnings(data), nil
}

func (a *app) read(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(a.in)
	}
	return os.ReadFile(path)
}

// fileError puts the file name in front of each mistake, as compilers do.
type fileError struct {
	path string
	err  error
}

func (e *fileError) Unwrap() error { return e.err }

func (e *fileError) Error() string {
	var problems steps.Problems
	if !errors.As(e.err, &problems) {
		return fmt.Sprintf("%s: %v", e.path, e.err)
	}
	lines := make([]string, len(problems))
	for i, p := range problems {
		where := e.path
		if p.Line > 0 {
			where = fmt.Sprintf("%s:%d:%d", e.path, p.Line, p.Column)
		}
		lines[i] = where + ": " + p.Message
	}
	return strings.Join(lines, "\n")
}

// checkInputs finds values that nothing uses: most often a name with a typing error.
func checkInputs(script *steps.Script, inputs map[string]input) error {
	known := append(script.References(), script.Inputs...)
	var unknown []string
	for name := range inputs {
		if !slices.Contains(known, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	return fmt.Errorf("the script does not use %s", strings.Join(unknown, ", "))
}

func (a *app) check(args []string) int {
	files, err := parse(flag.NewFlagSet("check", flag.ContinueOnError), args)
	if err == nil && len(files) == 0 {
		err = errors.New("check needs a step file")
	}
	if err != nil {
		return a.misuse(err)
	}
	code := exitPassed
	for _, path := range files {
		script, warnings, err := a.load(path)
		var mistakes *fileError
		switch {
		case errors.As(err, &mistakes):
			fmt.Fprintln(a.err, printable(err.Error()))
			code = max(code, exitFailed)
		case err != nil:
			code = a.cannot(err)
		default:
			for _, w := range warnings {
				w.Message = "warning: " + w.Message
				fmt.Fprintln(a.err, printable((&fileError{path, steps.Problems{w}}).Error()))
			}
			fmt.Fprintf(a.out, "%s: ok, %s\n", path, count(len(script.Steps), "step"))
		}
	}
	return code
}

// stopped reports a run without a result.
func (a *app) stopped(o *runOptions, err error) int {
	if o.json {
		var problems steps.Problems
		errors.As(err, &problems)
		if e := writeJSON(a.out, map[string]any{"error": err.Error(), "problems": problems}); e != nil {
			return a.cannot(e)
		}
		return exitCannot
	}
	return a.cannot(err)
}

func writeJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(v)
}
