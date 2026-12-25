package saltimbanque

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// AddSecrets covers these texts in all errors, logs and pictures of the context from now
// on. A text that is typed with the option Secret is added by itself. What the program
// asks for, such as a console message, still has them.
//
//	page.Context().AddSecrets(token)
//
// One of fewer than 4 characters is covered in the fields of a picture only.
func (c *BrowserContext) AddSecrets(texts ...string) {
	for _, text := range texts {
		c.secrets.Add(text)
	}
}

// A page can make its texts as long as it likes. The search for secrets in those of
// one error is bounded twice: by the size of each text, and by the time.
const (
	maxErrorText = 16 << 10
	redactLimit  = 2 * time.Second
)

// redact removes the secrets that the page shows or sends somewhere else, in every form
// that package redact knows. It cuts long texts.
func (c *BrowserContext) redact(e *Error) *Error {
	if e.Reason == "" && e.Err != nil && !errors.Is(e.Err, context.DeadlineExceeded) {
		e.Reason = e.Err.Error() // or Error would write it as it is
		if e.Kind != nil {
			e.Reason = e.Kind.Error() + ": " + e.Reason
		}
	}
	texts := []*string{&e.Target, &e.Reason, &e.Note, &e.URL}
	for i := range e.Matches {
		texts = append(texts, &e.Matches[i])
	}
	clean(texts, &c.secrets)
	return e
}

// hide does the same for one text.
func (c *BrowserContext) hide(text string) string {
	clean([]*string{&text}, &c.secrets)
	return text
}

func clean(texts []*string, sets ...*redact.Set) {
	ctx, cancel := context.WithTimeout(context.Background(), redactLimit)
	defer cancel()
	for _, text := range texts {
		for _, set := range sets {
			*text = set.Short(ctx, *text, maxErrorText)
		}
	}
}

// cleanLog removes the secrets of all open contexts from what the browser writes to the
// log of the program. The engine and the driver write texts there and no groups.
type cleanLog struct {
	slog.Handler
	mu   sync.Mutex
	sets map[*redact.Set]struct{}
}

func (h *cleanLog) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	sets := slices.Collect(maps.Keys(h.sets))
	h.mu.Unlock()
	hide := func(text string) string {
		clean([]*string{&text}, sets...)
		return text
	}
	out := slog.NewRecord(r.Time, r.Level, hide(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if a.Value.Kind() == slog.KindString {
			a.Value = slog.StringValue(hide(a.Value.String()))
		}
		out.AddAttrs(a)
		return true
	})
	return h.Handler.Handle(ctx, out)
}

// watch covers the secrets of a context until forget.
func (h *cleanLog) watch(s *redact.Set) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sets[s] = struct{}{}
}

func (h *cleanLog) forget(s *redact.Set) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.sets, s)
}
