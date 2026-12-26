package trace

import (
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

func TestCleanPerformance(t *testing.T) {
	var secrets redact.Set
	secrets.Add("12345")
	clean := func(in string) (string, error) {
		var out strings.Builder
		err := CleanPerformance(t.Context(), strings.NewReader(in), &out, &secrets)
		return out.String(), err
	}
	got, err := clean(`{"traceEvents":[{"name":"a 12345","ts":12345,"ph":"X"},{"cat":"x,disabled-by-default-devtools.screenshot","args":{}},{"args":{"url":["<12345>"]},"cat":"b"}],"metadata":{"command":"12345"}}`)
	want := "{\"traceEvents\":[{\"name\":\"a ***\",\"ph\":\"X\",\"ts\":12345},\n{\"args\":{\"url\":[\"<***>\"]},\"cat\":\"b\"}],\"metadata\":{\"command\":\"***\"}}"
	if err != nil || got != want {
		t.Errorf("%s, %v", got, err)
	}
	for _, in := range []string{"", "[]", "{}", `{"traceEvents":{}}`, `{"traceEvents":[{"a":1}`, `{"traceEvents":[1]}`, `{"a":1`} {
		if got, err := clean(in); err == nil {
			t.Errorf("%q: %s", in, got)
		}
	}
}
