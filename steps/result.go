package steps

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// Status is the state of a step or of a whole run.
type Status string

// Statuses. A run is passed or failed. Running appears only in Options.OnStep.
const (
	Passed  Status = "passed"
	Failed  Status = "failed"
	Skipped Status = "skipped" // an optional click whose element did not appear
	NotRun  Status = "not_run" // an earlier step failed
	Running Status = "running"
)

// Result tells what a run did. No text in it holds a secret: secrets print ***. It
// keeps 50 pages, dialogs, downloads, page errors and warnings, and the last step has a warning with
// the number of the others. Long texts are cut, but not the saved values.
type Result struct {
	Name       string           `json:"name,omitempty"`
	Status     Status           `json:"status"`
	DurationMS int64            `json:"duration_ms"`
	Steps      []StepResult     `json:"steps"`
	Values     map[string]Value `json:"values,omitempty"` // saved by read, by save_as name

	Screenshots []Picture    `json:"screenshots,omitempty"`
	Pages       []OpenedPage `json:"pages,omitempty"`   // pages that opened during the run
	Dialogs     []Dialog     `json:"dialogs,omitempty"` // dialogs that no step declared
	Downloads   []Download   `json:"downloads,omitempty"`
	PageErrors  []PageError  `json:"page_errors,omitempty"` // that failed a step, see Script.FailOnPageErrors
	Video       *VideoFile   `json:"video,omitempty"`       // nil without Options.Video, and when the run stopped before the recording
}

// VideoFile is what Options.Video has got.
type VideoFile struct {
	ContentType string `json:"content_type,omitempty"` // video/mp4, image/gif or video/webm
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	DurationMS  int64  `json:"duration_ms,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`

	// Err says why there is no video. Then the fields above are empty, and what Options.Video has
	// got, if anything, is no video. Test for it with errors.Is:
	//
	//   - saltimbanque.ErrVideoSecret: the run knows a secret, see Options.VideoWithSecrets
	//   - saltimbanque.ErrVideoTooLarge: it has more bytes than Options.MaxVideoBytes
	//   - exec.ErrNotFound: the file needs ffmpeg, or another ffmpeg
	//   - context.Canceled: the run was cancelled before the video was converted
	Err error `json:"-"`
	// Error is the text of Err.
	Error string `json:"error,omitempty"`
}

// StepResult is the outcome of one step.
type StepResult struct {
	Index      int      `json:"index"` // from 0
	Name       string   `json:"name,omitempty"`
	Verb       Verb     `json:"verb"`
	Target     string   `json:"target,omitempty"`
	Secret     bool     `json:"secret,omitempty"` // the step typed a secret
	Status     Status   `json:"status"`
	DurationMS int64    `json:"duration_ms"`
	Error      string   `json:"error,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

// Value is a text that a read step saved. A secret prints as *** everywhere;
// only Reveal returns it.
type Value struct {
	text   string
	secret bool
}

// Reveal returns the text, also when it is a secret.
func (v Value) Reveal() string { return v.text }

// Secret reports whether the value must stay out of reports.
func (v Value) Secret() bool { return v.secret }

// String returns the text, or *** for a secret.
func (v Value) String() string {
	if v.secret {
		return redact.Mark
	}
	return v.text
}

// Format keeps every verb of package fmt, such as %#v, from printing a secret.
func (v Value) Format(f fmt.State, verb rune) {
	_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), v.String())
}

// LogValue implements slog.LogValuer.
func (v Value) LogValue() slog.Value { return slog.StringValue(v.String()) }

// MarshalJSON writes the text and whether it is a secret.
func (v Value) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Text   string `json:"text"`
		Secret bool   `json:"secret,omitempty"`
	}{v.String(), v.secret})
}

// Picture is a screenshot.
type Picture struct {
	Step      int    `json:"step"`
	Name      string `json:"name"` // "failure" for the picture taken when a step fails
	MediaType string `json:"media_type"`
	Bytes     []byte `json:"bytes"`
}

// OpenedPage is a tab or popup that opened during the run.
type OpenedPage struct {
	Step int                `json:"step"`
	Name string             `json:"name,omitempty"` // empty when no step declared it with opens
	URL  string             `json:"url"`
	Page *saltimbanque.Page `json:"-"`
}

// Dialog is a dialog that no step declared.
type Dialog struct {
	Step    int    `json:"step"`
	Type    string `json:"type"` // alert, confirm, prompt or beforeunload
	Message string `json:"message"`
	Answer  string `json:"answer"` // accepted or dismissed
}

// PageError is an error of a page that no script has caught, or a promise that was rejected and
// that nobody handles.
type PageError struct {
	Step    int    `json:"step"`           // during which it came
	Page    string `json:"page,omitempty"` // the name given by opens, or the address; empty for the page of the run
	Message string `json:"message"`        // such as TypeError: x is null
	Times   int    `json:"times"`          // how often it came from the same place
	URL     string `json:"url,omitempty"`  // of the script
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Stack   string `json:"stack,omitempty"`
}

// Download is a file that a click downloaded.
type Download struct {
	Step  int    `json:"step"`
	Name  string `json:"name"` // the name given by downloads
	File  string `json:"file"` // the name that the page proposed
	URL   string `json:"url"`
	Bytes int64  `json:"bytes"`
}
