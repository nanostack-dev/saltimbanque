package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nanostack-dev/saltimbanque/steps"
)

func title(script *steps.Script, path string) string {
	if script.Name != "" {
		return script.Name
	}
	return path
}

// printStep writes one line for a finished step, and its reason when it failed.
func printStep(w io.Writer, s steps.StepResult) {
	mark, ok := map[steps.Status]string{steps.Passed: "ok", steps.Failed: "FAIL", steps.Skipped: "skip"}[s.Status]
	if !ok {
		return
	}
	fmt.Fprintf(w, "  %-4s %3d  %s  (%s)\n", mark, s.Index+1, describe(s), seconds(s.DurationMS))
	if s.Error != "" {
		fmt.Fprintln(w, indent(s.Error))
	}
	for _, warning := range s.Warnings {
		fmt.Fprintln(w, indent("warning: "+warning))
	}
}

// printLateWarnings writes the warnings that came after the end of their step, such as one about
// the video. printed says how many of each step are there already.
func printLateWarnings(w io.Writer, list []steps.StepResult, printed []int) {
	for i, s := range list {
		for _, warning := range s.Warnings[min(printed[i], len(s.Warnings)):] {
			fmt.Fprintf(w, "  warning in step %d: %s\n", i+1, printable(warning))
		}
	}
}

func describe(s steps.StepResult) string {
	action := strings.TrimSpace(string(s.Verb) + " " + s.Target)
	if s.Name != "" {
		action = s.Name + ": " + action
	}
	return strings.Join(strings.Fields(printable(action)), " ")
}

func (r report) print(w io.Writer) {
	for _, d := range r.Dialogs {
		fmt.Fprintf(w, "  dialog in step %d: %s %q, %s\n", d.Step+1, d.Type, d.Message, d.Answer)
	}
	for _, p := range r.Pages {
		if p.Name == "" {
			fmt.Fprintf(w, "  page opened in step %d: %s\n", p.Step+1, printable(p.URL))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Values)) {
		fmt.Fprintf(w, "  %s = %s\n", name, printable(r.Values[name].String()))
	}
	for _, p := range r.Screenshots {
		if p.Path != "" {
			fmt.Fprintf(w, "  screenshot %s: %s\n", printable(p.Name), p.Path)
		}
	}
	for _, d := range r.Downloads {
		if d.Path != "" {
			fmt.Fprintf(w, "  download %s: %s\n", printable(d.Name), d.Path)
		}
	}
	if r.Trace != "" {
		fmt.Fprintf(w, "  trace: %s, open it with: npx playwright show-trace %[1]s\n", r.Trace)
	}
	switch {
	case r.Video != "":
		fmt.Fprintf(w, "  video: %s\n", r.Video)
	case r.VideoFile != nil && r.VideoFile.Err != nil:
		fmt.Fprintf(w, "  no video: %s\n", printable(r.VideoFile.Error))
	}
	n := map[steps.Status]int{}
	for _, s := range r.Steps {
		n[s.Status]++
	}
	parts := []string{fmt.Sprintf("%d of %s passed", n[steps.Passed], count(len(r.Steps), "step"))}
	for _, other := range []struct {
		status steps.Status
		text   string
	}{{steps.Skipped, "skipped"}, {steps.NotRun, "not run"}} {
		if n[other.status] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[other.status], other.text))
		}
	}
	fmt.Fprintf(w, "%s: %s, %s\n", strings.ToUpper(string(r.Status)), strings.Join(parts, ", "), seconds(r.DurationMS))
}

func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

func seconds(ms int64) string {
	return fmt.Sprintf("%.1fs", (time.Duration(ms) * time.Millisecond).Seconds())
}

func indent(s string) string {
	return "            " + strings.ReplaceAll(printable(s), "\n", "\n            ")
}

// printable keeps control codes that a page wrote away from the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return ' '
		}
		return r
	}, s)
}

// report is the result as JSON, with the paths of saved files in place of the
// bytes of pictures.
type report struct {
	*steps.Result
	Screenshots []savedPicture  `json:"screenshots,omitempty"`
	Downloads   []savedDownload `json:"downloads,omitempty"`
	Trace       string          `json:"trace,omitempty"`
	Video       string          `json:"video,omitempty"`

	VideoFile *steps.VideoFile `json:"video_file,omitempty"` // what is in it, or why there is none
}
