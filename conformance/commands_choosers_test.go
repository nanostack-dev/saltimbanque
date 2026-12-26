package conformance

import (
	"context"
	"os"
	"path/filepath"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{
		prefixes: map[string]func(*runner, *args){
			// chooser NAME [timeout=T] do COMMAND
			"chooser": func(r *runner, a *args) {
				name := a.next()
				var o options
				for word := a.next(); word != "do"; word = a.next() {
					o = append(o, (&args{text: word}).options()...)
				}
				ctx, cancel := r.limited(o)
				defer cancel()
				c, err := r.page.FileChooser(ctx, func(ctx context.Context) error {
					inner := *r
					inner.ctx = ctx
					return attempt(func() { inner.do(a) })
				})
				check(err)
				r.keepChooser(name, c)
			},
		},
		commands: map[string]func(*runner, *args){
			// choose NAME with the files of upload
			"choose": func(r *runner, a *args) {
				c := r.chooserOf(a.next())
				o := a.options().only("path", "name", "mime", "body", "timeout")
				ctx, cancel := r.limited(o)
				defer cancel()
				check(c.SetFiles(ctx, r.files(o)...))
			},
			"chooser-takes": func(r *runner, a *args) {
				c := r.chooserOf(a.next())
				equal(map[bool]string{true: "many", false: "one"}[c.Multiple()], a.next())
				equal(c.Page() == r.page, true)
			},
			// chooser-on NAME JSON SCRIPT runs on the input
			"chooser-on": func(r *runner, a *args) {
				c, want := r.chooserOf(a.next()), parseJSON(a.next())
				equal(r.evaluateOn(c.Locator(), a.rest()), want)
			},
			// upload-folder LOCATOR gives file1.txt and sub-dir/really.txt in the folder file-upload-test
			"upload-folder": func(r *runner, a *args) {
				folder := filepath.Join(r.t.TempDir(), "file-upload-test")
				check(os.MkdirAll(filepath.Join(folder, "sub-dir"), 0o700))
				check(os.WriteFile(filepath.Join(folder, "file1.txt"), []byte("file1 content"), 0o600))
				check(os.WriteFile(filepath.Join(folder, "sub-dir", "really.txt"), []byte("sub-dir file content"), 0o600))
				check(locate(r.at(), a.next()).SetInputFiles(r.ctx, saltimbanque.File{Path: folder}))
			},
			// count-choosers starts to count, and choosers N compares
			"count-choosers": func(r *runner, _ *args) {
				r.page.OnFileChooser(func(*saltimbanque.FileChooser) { r.record(&r.choosersSeen, "chooser") })
			},
			"choosers": func(r *runner, a *args) {
				n := atoi(a.next())
				r.soonEqual(n, func() any { return len(r.recorded(&r.choosersSeen)) })
			},
		},
	})
}

func (r *runner) keepChooser(name string, c *saltimbanque.FileChooser) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.choosers == nil {
		r.choosers = map[string]*saltimbanque.FileChooser{}
	}
	r.choosers[name] = c
}

func (r *runner) chooserOf(name string) *saltimbanque.FileChooser {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.choosers[name] == nil {
		failf("no file chooser has the name %s", name)
	}
	return r.choosers[name]
}
