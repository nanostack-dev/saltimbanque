package trace

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// CleanPerformance copies a trace of the browser itself, a JSON object with the list traceEvents. It
// covers what clean finds, and leaves the pictures out, because nobody can look into them.
func CleanPerformance(ctx context.Context, from io.Reader, to io.Writer, clean Cleaner) error {
	d, out := json.NewDecoder(from), bufio.NewWriter(to)
	d.UseNumber()
	if err := expect(d, '{'); err != nil {
		return err
	}
	separator := "{"
	for d.More() {
		name, err := d.Token()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s%q:", separator, name)
		separator = ","
		if name == "traceEvents" {
			err = cleanEvents(ctx, d, out, clean)
		} else {
			var v any
			if err = d.Decode(&v); err == nil {
				err = writeClean(ctx, out, v, clean)
			}
		}
		if err != nil {
			return err
		}
	}
	if separator == "{" {
		return errors.New("the trace is empty")
	}
	if err := expect(d, '}'); err != nil {
		return err
	}
	_, _ = out.WriteString("}") // Flush has the error
	return out.Flush()
}

func expect(d *json.Decoder, want json.Delim) error {
	switch t, err := d.Token(); {
	case err != nil:
		return err
	case t != want:
		return fmt.Errorf("the trace has %v in place of %v", t, want)
	}
	return nil
}

func cleanEvents(ctx context.Context, d *json.Decoder, out *bufio.Writer, clean Cleaner) error {
	if err := expect(d, '['); err != nil {
		return err
	}
	_, _ = out.WriteString("[")
	for first := true; d.More(); {
		var event map[string]any
		if err := errors.Join(d.Decode(&event), ctx.Err()); err != nil {
			return err
		}
		if kind, _ := event["cat"].(string); strings.Contains(kind, "devtools.screenshot") {
			continue
		}
		if !first {
			_, _ = out.WriteString(",\n")
		}
		first = false
		cleanBut(ctx, event, clean, []string{"ph", "cat"})
		if err := writeClean(ctx, out, event, nil); err != nil {
			return err
		}
	}
	_, _ = out.WriteString("]")
	return expect(d, ']')
}

func writeClean(ctx context.Context, out *bufio.Writer, v any, clean Cleaner) error {
	if clean != nil {
		v = cleanTexts(ctx, v, clean)
	}
	line, err := encode(v)
	if err != nil {
		return err
	}
	_, err = out.Write(line[:len(line)-1]) // without the line break
	return err
}
