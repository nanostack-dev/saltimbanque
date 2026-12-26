package conformance

import (
	"time"
)

func init() {
	// clock install [TIME] | fixed TIME | system TIME | pause TIME | forward DURATION |
	// run DURATION | resume, where a time is in milliseconds or like 2020-01-01T00:00:00Z
	register(area{commands: map[string]func(*runner, *args){"clock": func(r *runner, a *args) {
		clock := r.context.Clock()
		duration := func() time.Duration {
			d, err := time.ParseDuration(a.next())
			check(err)
			return d
		}
		instant := func() time.Time {
			word := a.next()
			if t, err := time.Parse(time.RFC3339, word); err == nil {
				return t
			}
			return time.UnixMilli(int64(atof(word)))
		}
		switch what := a.next(); what {
		case "install":
			if a.empty() {
				check(clock.Install(r.ctx))
				return
			}
			check(clock.Install(r.ctx, instant()))
		case "fixed":
			check(clock.SetFixedTime(r.ctx, instant()))
		case "system":
			check(clock.SetSystemTime(r.ctx, instant()))
		case "pause":
			check(clock.PauseAt(r.ctx, instant()))
		case "forward":
			check(clock.FastForward(r.ctx, duration()))
		case "run":
			check(clock.RunFor(r.ctx, duration()))
		case "resume":
			check(clock.Resume(r.ctx))
		default:
			failf("unknown clock command %q", what)
		}
	}}})
}
