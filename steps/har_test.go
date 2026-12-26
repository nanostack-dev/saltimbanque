package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("the disk is full of hunter2") }

// The files begin before the first step and end after the last one, whatever comes of it.
func TestFilesAroundTheSteps(t *testing.T) {
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if strings.HasPrefix(call, "click button") {
			return errors.New("no button")
		}
		return nil
	}
	var har, trace, video strings.Builder
	res, err := run(t.Context(), p, mustParse(t, "steps:\n  - goto: https://a.example\n    name: Open\n  - click: button\n  - click: link\n"), Options{HAR: &har, Trace: &trace, Video: &video})
	if err == nil || res.Status != Failed || har.String() != "{}" || trace.String() != "{}" || video.String() != "{}" {
		t.Errorf("%v, %v, %q, %q, %q", err, res.Status, har.String(), trace.String(), video.String())
	}
	var got []string
	for _, call := range *p.calls {
		if strings.Contains(call, "group") || strings.Contains(call, "record") || strings.Contains(call, "goto") {
			got = append(got, call)
		}
	}
	want := []string{"record HAR", "record Trace", "record Video", "group Open", "goto https://a.example", "end of group", "group click button", "end of group", "stop recording", "stop recording", "stop recording"}
	if !slices.Equal(got, want) {
		t.Errorf("calls\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A video without proof of its end is written, so the run says so and passes.
func TestVideoThatCanLackItsEnd(t *testing.T) {
	for want, fails := range map[Status]error{Passed: saltimbanque.ErrVideoCut, Failed: errors.New("the disk is full")} {
		p := newFake()
		p.on = func(_ context.Context, call string) error {
			if call == "stop recording" {
				return fmt.Errorf("video: %w", fails)
			}
			return nil
		}
		res, err := run(t.Context(), p, mustParse(t, "steps:\n  - click: button\n  - click: link\n"), Options{Video: io.Discard})
		warned := strings.Contains(strings.Join(res.Steps[1].Warnings, " "), "the last change of the page can be missing")
		if res.Status != want || (err == nil) != (want == Passed) || warned != (want == Passed) {
			t.Errorf("%v: %v, %v, %q", fails, res.Status, err, res.Steps[1].Warnings)
		}
	}
}

func TestVideoOfAScriptWithSecrets(t *testing.T) {
	resolve := func(name string) (string, bool, error) { return "hunter2", name == "pw", nil }
	for script, want := range map[string]string{
		"steps:\n  - fill: {label: Password}\n    value: '{{pw}}'\n":                                                        "the secret {{pw}}",
		"steps:\n  - read: status\n    save_as: code\n    secret: true\n":                                                   "the secret {{code}}",
		"http_credentials: {username: ada, password: '{{open}}', origin: 'https://a.example'}\nsteps:\n  - click: button\n": "the password of http_credentials",
	} {
		p, options := newFake(), Options{Video: io.Discard, Resolve: resolve}
		res, err := run(t.Context(), p, mustParse(t, script), options)
		if !errors.Is(err, saltimbanque.ErrInvalid) || !strings.Contains(err.Error(), "cannot cover "+want) || res.Steps[0].Status != NotRun || len(*p.calls) > 0 {
			t.Errorf("%s: %v, %v", script, err, *p.calls)
		}
		p.on = func(context.Context, string) error { return errors.New("no") } // but it was asked
		options.VideoWithSecrets = true
		if _, _ = run(t.Context(), p, mustParse(t, script), options); !slices.Contains(*p.calls, "record Video") {
			t.Errorf("%s: %v", script, *p.calls)
		}
	}
}

func TestHAROption(t *testing.T) {
	script := stepList("  - click: button\n")
	secret := func(string) (string, bool, error) { return "hunter2", true, nil }
	for name, c := range map[string]struct {
		fails   string // the call that does
		full    bool
		wantErr string
		status  Status
		file    string
	}{
		"writes":        {file: "{}", status: Passed},
		"failed step":   {fails: `click button`, file: "{}", wantErr: "no button", status: Failed},
		"full disk":     {full: true, wantErr: "write Options.HAR: the disk is full of ***", status: Failed},
		"cannot start":  {fails: "record HAR", wantErr: "write Options.HAR: no button", status: Failed},
		"both are gone": {fails: `click button`, full: true, wantErr: "no button", status: Failed},
	} {
		t.Run(name, func(t *testing.T) {
			p := newFake()
			p.on = func(_ context.Context, call string) error {
				if c.fails != "" && strings.HasPrefix(call, c.fails) {
					return errors.New("no button")
				}
				return nil
			}
			var out strings.Builder
			options := Options{HAR: &out, Resolve: secret}
			if c.full {
				options.HAR = fullDisk{}
			}
			res, err := run(t.Context(), p, mustParse(t, "base_url: https://{{pw}}.example\n"+script), options)
			if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Errorf("error %v", err)
			}
			if res.Status != c.status || out.String() != c.file {
				t.Errorf("status %s, file %q", res.Status, out.String())
			}
			if name == "both are gone" && !strings.Contains(strings.Join(res.Steps[0].Warnings, " "), "write Options.HAR: the disk is full of ***") {
				t.Errorf("warnings %q", res.Steps[0].Warnings)
			}
		})
	}
}
