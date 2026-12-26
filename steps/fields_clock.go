package steps

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"gopkg.in/yaml.v3"
)

// The time that pages see. A page cannot go back to the real one, so the clock stays when the
// script has ended.

// ClockChange is what a step does to the clock. Exactly one field is set. FastForward and
// RunFor are durations of Go, the others are times as in RFC 3339.
type ClockChange struct {
	FastForward string `json:"fast_forward,omitempty"` // such as 30m: each timer that is due runs once
	RunFor      string `json:"run_for,omitempty"`      // such as 10s: timers run as often as they are due
	PauseAt     string `json:"pause_at,omitempty"`     // such as 2026-12-24T10:00:00Z
	Resume      bool   `json:"resume,omitempty"`
	FixedTime   string `json:"fixed_time,omitempty"`
	SystemTime  string `json:"system_time,omitempty"`
}

var (
	instant  = object{"type": "string", "pattern": `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.,][0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$`}
	duration = object{"type": "string", "pattern": `^([0-9]+(\.[0-9]*)?(ms|s|m|h))+$`}
)

var clockFields = []field[Script]{{
	name: "clock", doc: "Time that pages see at the first step, such as 2026-12-24T09:00:00Z. It runs on from there.",
	schema: instant,
	set:    func(d *decoder, n *yaml.Node, path string, s *Script) { s.Clock = d.nonEmpty(n, path) },
	get:    func(s *Script) any { return unlessZero(clockText(s.Clock)) },
	check: func(v *validator, path string, s *Script) {
		if _, err := parseInstant(s.Clock); err != nil {
			v.report(path, "%s", err)
		}
	},
}}

var clockKeys = []field[ClockChange]{
	clockKey("fast_forward", "Jump ahead, such as 30m. Each timer that is due runs once.", duration, func(c *ClockChange) *string { return &c.FastForward }),
	clockKey("run_for", "Let the time pass, such as 10s. Every timer runs as often as it is due.", duration, func(c *ClockChange) *string { return &c.RunFor }),
	clockKey("pause_at", "Jump ahead to this time and stop there.", instant, func(c *ClockChange) *string { return &c.PauseAt }),
	{
		name: "resume", doc: "Let the time run again after pause_at.", schema: object{"enum": []bool{true}},
		set: func(d *decoder, n *yaml.Node, path string, c *ClockChange) {
			if c.Resume = d.boolean(n, path); !c.Resume && !d.failed[path] {
				d.fail(n, path, "write resume: true, or pause_at with a time")
			}
		},
		get: func(c *ClockChange) any { return unlessZero(c.Resume) },
	},
	clockKey("fixed_time", "Date stands still at this time, while timers run.", instant, func(c *ClockChange) *string { return &c.FixedTime }),
	clockKey("system_time", "Set the date without running a timer.", instant, func(c *ClockChange) *string { return &c.SystemTime }),
}

// clockKey is one of the changes. All but resume are a text.
func clockKey(name, doc string, schema object, at func(*ClockChange) *string) field[ClockChange] {
	return field[ClockChange]{
		name: name, doc: doc, schema: schema,
		set: func(d *decoder, n *yaml.Node, path string, c *ClockChange) { *at(c) = d.nonEmpty(n, path) },
		get: func(c *ClockChange) any { return unlessZero(clockText(*at(c))) },
	}
}

const clockUsage = "write one change, such as {fast_forward: 30m} or {pause_at: 2026-12-24T10:00:00Z}"

var clockStepFields = []field[Step]{{
	name: "clock", doc: "Change the time that pages see.",
	schema: object{"type": "object", "additionalProperties": false, "oneOf": required(names(clockKeys)), "properties": properties(clockKeys)},
	set: func(d *decoder, n *yaml.Node, path string, s *Step) {
		s.Clock = &ClockChange{}
		if n.Kind != yaml.MappingNode {
			d.fail(n, path, clockUsage)
			return
		}
		d.mapping(n, path, vocabulary{what: "key", known: names(clockKeys), words: clockWords}, func(key string, value *yaml.Node, path string) {
			index(clockKeys)[key].set(d, value, path, s.Clock)
		})
	},
	get:   func(s *Step) any { return deref(s.Clock) },
	check: func(v *validator, path string, s *Step) { v.clock(path, s.Clock) },
}}

var clockVerbs = []verbSpec{{
	name: Clock, options: []string{"timeout_ms", "name"},
	do: func(_ *runner, ctx context.Context, p page, a *action) error { return p.clock(ctx, *a.Clock) },
}}

// String is the change as it is written in YAML.
func (c ClockChange) String() string {
	var pairs []string
	for _, f := range clockKeys {
		if v := f.get(&c); v != nil {
			pairs = append(pairs, f.name+": "+flowValue(v))
		}
	}
	return "{" + strings.Join(pairs, ", ") + "}"
}

func (c ClockChange) flow() string { return c.String() }

// clockText is a time or a duration. Both need no quotes in YAML.
type clockText string

func (t clockText) flow() string { return string(t) }

func (v *validator) clock(path string, c *ClockChange) {
	n := 0
	for _, f := range clockKeys {
		value := f.get(c)
		if v.failed[path+"."+f.name] {
			n++
			continue
		}
		if value == nil {
			continue
		}
		n++
		text, isText := value.(clockText)
		var err error
		switch {
		case !isText:
		case f.name == "fast_forward" || f.name == "run_for":
			_, err = parseClockDuration(string(text))
		default:
			_, err = parseInstant(string(text))
		}
		if err != nil {
			v.report(path+"."+f.name, "%s", err)
		}
	}
	if n != 1 && !v.partial[path] {
		v.report(path, "%s", clockUsage)
	}
}

func parseInstant(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return t, fmt.Errorf("%s is no time with a time zone: write one such as 2026-12-24T09:00:00Z or 2026-12-24T09:00:00-05:00", quote(s))
	}
	return t, nil
}

func parseClockDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	switch _, number := strconv.ParseFloat(s, 64); {
	case strings.HasPrefix(s, "-"):
		return 0, errors.New("time goes on: use system_time to set the date back")
	case number == nil:
		return 0, fmt.Errorf("%s has no unit: write 30s or 30m", s)
	case err != nil:
		return 0, fmt.Errorf("%s is no duration: write one such as 30s, 5m or 1h30m", quote(s))
	}
	return d, nil
}

// checkClock refuses a page that has another clock already. The two scripts would not agree
// on what the time is, and the pages that are open keep what they have seen.
func (r *runner) checkClock() error {
	if r.script.Clock == "" {
		return nil
	}
	want, err := parseInstant(r.script.Clock)
	if err != nil {
		return err
	}
	if at, there := r.root.clockStart(); there && !at.Equal(want.Truncate(time.Millisecond)) {
		return fmt.Errorf("%w: the clock of the page began at %s, and the script has clock: %s: run it on a page of a new browser context",
			saltimbanque.ErrInvalid, at.Format(time.RFC3339Nano), r.script.Clock)
	}
	return nil
}

// installClock leaves a clock that is there as it is: the script goes on where the one before
// it stopped.
func (r *runner) installClock(ctx context.Context) error {
	if _, there := r.root.clockStart(); there || r.script.Clock == "" {
		return nil
	}
	at, err := parseInstant(r.script.Clock)
	if err != nil {
		return err
	}
	return r.root.installClock(ctx, at)
}

func (e enginePage) clockStart() (time.Time, bool) { return e.p.Clock().Started() }

func (e enginePage) installClock(ctx context.Context, at time.Time) error {
	return e.p.Clock().Install(ctx, at)
}

func (e enginePage) clock(ctx context.Context, c ClockChange) error {
	clock := e.p.Clock()
	switch {
	case c.Resume:
		return clock.Resume(ctx)
	case c.FastForward != "":
		return withClockValue(ctx, c.FastForward, parseClockDuration, clock.FastForward)
	case c.RunFor != "":
		return withClockValue(ctx, c.RunFor, parseClockDuration, clock.RunFor)
	case c.PauseAt != "":
		return withClockValue(ctx, c.PauseAt, parseInstant, clock.PauseAt)
	case c.FixedTime != "":
		return withClockValue(ctx, c.FixedTime, parseInstant, clock.SetFixedTime)
	}
	return withClockValue(ctx, c.SystemTime, parseInstant, clock.SetSystemTime)
}

func withClockValue[V any](ctx context.Context, text string, parse func(string) (V, error), call func(context.Context, V) error) error {
	v, err := parse(text)
	if err != nil {
		return err
	}
	return call(ctx, v)
}

// clockWords are for the keys of clock.
var clockWords = map[string]string{
	"forward": "fast_forward", "advance": "fast_forward", "skip": "fast_forward", "jump": "fast_forward",
	"tick": "run_for", "run": "run_for", "wait": "run_for",
	"pause": "pause_at", "stop": "pause_at", "freeze": "fixed_time", "setfixedtime": "fixed_time", "fixed": "fixed_time",
	"setsystemtime": "system_time", "time": "system_time", "now": "system_time", "set": "system_time", "date": "system_time",
	"install": "there is no install here: write clock: 2026-12-24T09:00:00Z at the top of the file",
	"start":   "there is no start here: write clock: 2026-12-24T09:00:00Z at the top of the file",
}
