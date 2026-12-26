package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// performanceCategories are those of Playwright, which the tools for performance read.
var performanceCategories = []string{
	"-*", "devtools.timeline", "v8.execute", "disabled-by-default-devtools.timeline",
	"disabled-by-default-devtools.timeline.frame", "toplevel", "blink.console", "blink.user_timing", "latencyInfo",
	"disabled-by-default-devtools.timeline.stack", "disabled-by-default-v8.cpu_profiler", "disabled-by-default-v8.cpu_profiler.hires",
}

// performanceTrace is a driver.Trace.
type performanceTrace struct {
	*remote
	complete chan string // the stream with the trace
}

// StartTrace is a part of driver.Tracer.
func (b *Browser) StartTrace(ctx context.Context, page driver.PageID, categories []string, pictures bool) (driver.Trace, error) {
	t := &performanceTrace{complete: make(chan string, 1)}
	receive := func(method string, raw json.RawMessage) {
		if method != "Tracing.tracingComplete" {
			return
		}
		select {
		case t.complete <- decode[struct {
			Stream string `json:"stream"`
		}](raw).Stream:
		default: // it comes once
		}
	}
	var err error
	if page == "" {
		t.remote, err = b.attach(ctx, "Target.attachToBrowserTarget", nil, receive)
	} else {
		t.remote, err = b.attachTo(ctx, string(page), receive)
	}
	if err != nil {
		return nil, err
	}
	if len(categories) == 0 {
		categories = performanceCategories
	}
	if pictures {
		categories = append(slices.Clone(categories), "disabled-by-default-devtools.screenshot")
	}
	err = t.cdp.Call(ctx, "Tracing.start", params{"transferMode": "ReturnAsStream", "categories": strings.Join(categories, ",")}, nil)
	if err != nil {
		t.drop()
		return nil, t.failure(err)
	}
	return t, nil
}

// Stop is a part of driver.Trace.
func (t *performanceTrace) Stop(ctx context.Context, to io.Writer) error {
	defer t.drop()
	if err := t.cdp.Call(ctx, "Tracing.end", nil, nil); err != nil {
		return t.failure(err)
	}
	select {
	case stream := <-t.complete:
		err := copyStream(ctx, t.cdp, stream, to)
		if errors.Is(err, driver.ErrWorldEnded) {
			return driver.ErrDetached
		}
		return err
	case <-t.cdp.Done():
		return t.failure(t.cdp.Err())
	case <-ctx.Done():
		return ctx.Err()
	}
}
