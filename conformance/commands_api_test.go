package conformance

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	words := map[string]func(*runner, *args){
		// client JSON makes a client without a browser, which the next commands use:
		// {"base", "headers", "agent", "insecure", "redirects", "fail", "state", "timeout",
		// "proxy", "login", "certificates"}.
		// "state" is the state of a client, or "mine" for the one of the client so far.
		"client": func(r *runner, a *args) {
			opts := []saltimbanque.APIOption{saltimbanque.Timeouts(10*time.Second, 0)}
			for field, value := range parseJSON(a.next()).(map[string]any) {
				opts = append(opts, r.clientOption(field, value))
			}
			client, err := saltimbanque.NewAPI(r.ctx, opts...)
			check(err)
			r.t.Cleanup(func() { _ = client.Close() })
			r.mu.Lock()
			defer r.mu.Unlock()
			r.client = client
		},
		"client-close": func(r *runner, _ *args) { check(r.api().Close()) },
		// client-state JSON compares cookies, by name and value, and origins.
		"client-state": func(r *runner, a *args) {
			state, err := r.api().StorageState(r.ctx)
			check(err)
			got := map[string]any{"cookies": map[string]any{}, "origins": map[string]any{}}
			for _, k := range state.Cookies {
				got["cookies"].(map[string]any)[k.Name] = k.Value
			}
			for _, o := range state.Origins {
				items := map[string]any{}
				for _, i := range o.LocalStorage {
					items[i.Name] = i.Value
				}
				got["origins"].(map[string]any)[r.path(o.Origin)] = items
			}
			equal(got, parseJSON(a.next()))
		},
		// fetch METHOD URL [OPTIONS] sends a request: {"query", "json", "body", "type", "form",
		// "fields", "files", "headers", "redirects", "retries", "fail", "insecure", "timeout"}.
		// An address of the server can start with its path.
		"fetch": func(r *runner, a *args) {
			method, address := a.next(), unquote(a.next())
			if strings.HasPrefix(address, "/") {
				address = r.server.Prefix + address
			}
			given, ctx := map[string]any{}, r.ctx
			if !a.empty() {
				given = parseJSON(a.next()).(map[string]any)
			}
			if limit, ok := given["timeout"].(string); ok {
				var end func()
				ctx, end = r.limited(options{{key: "timeout", value: limit}})
				defer end()
			}
			answer, err := r.api().Fetch(ctx, method, address, r.requestOptions(given)...)
			check(err)
			r.answered(answer)
		},
		// answer JSON compares fields of the last answer. "sent" is what /echo says that it got,
		// and "parts" are those of a form with files there.
		"answer": func(r *runner, a *args) {
			var want map[string]any
			check(json.Unmarshal([]byte(a.rest()), &want))
			got := map[string]any{}
			for field, value := range want {
				got[field] = r.answerField(r.lastAnswer(), field, value)
			}
			equal(got, want)
		},
		// answer-ok, answer-not-ok are the expectation.
		"answer-ok":     func(r *runner, _ *args) { check(saltimbanque.ExpectResponse(r.lastAnswer()).ToBeOK()) },
		"answer-not-ok": func(r *runner, _ *args) { check(saltimbanque.ExpectResponse(r.lastAnswer()).Not().ToBeOK()) },
	}
	maps.Copy(words, cookieCommands("client-", func(r *runner) cookieJar { return r.api() }))
	register(area{commands: words})
}

// api returns the client of the last command "client", or that of the page.
func (r *runner) api() *saltimbanque.APIContext {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		return r.client
	}
	return r.page.API()
}

func (s *session) answered(a *saltimbanque.APIResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = a
}

func (s *session) lastAnswer() *saltimbanque.APIResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answer == nil {
		failf("nothing was fetched")
	}
	return s.answer
}

func (r *runner) clientOption(field string, value any) saltimbanque.APIOption {
	switch field {
	case "base":
		return saltimbanque.BaseURL(value.(string))
	case "headers":
		return saltimbanque.Headers(headersOf(value))
	case "agent":
		return saltimbanque.UserAgent(value.(string))
	case "insecure":
		return saltimbanque.IgnoreHTTPSErrors()
	case "redirects":
		return saltimbanque.MaxRedirects(int(value.(float64)))
	case "fail":
		return saltimbanque.FailOnStatus()
	case "proxy":
		return saltimbanque.Proxy(proxyOf(value))
	case "certificates":
		return saltimbanque.ClientCertificates(certificatesOf(value)...)
	case "login":
		return saltimbanque.Credentials(credentialsOf(value)...)
	case "timeout":
		limit, err := time.ParseDuration(value.(string))
		check(err)
		return saltimbanque.Timeouts(limit, 0)
	case "state":
		if value == "mine" {
			state, err := r.api().StorageState(r.ctx)
			check(err)
			return saltimbanque.WithStorageState(state)
		}
		var state saltimbanque.StorageState
		text, err := json.Marshal(value)
		check(err)
		check(json.Unmarshal(text, &state))
		return saltimbanque.WithStorageState(&state)
	}
	failf("a client has no option %q", field)
	return nil
}

func headersOf(value any) http.Header {
	h := http.Header{}
	for name, value := range value.(map[string]any) {
		h[name] = []string{value.(string)}
	}
	return h
}

func valuesOf(value any) url.Values {
	out := url.Values{}
	for name, value := range value.(map[string]any) {
		list, several := value.([]any)
		if !several {
			list = []any{value}
		}
		for _, one := range list {
			out.Add(name, one.(string))
		}
	}
	return out
}

func (r *runner) requestOptions(given map[string]any) []saltimbanque.RequestOption {
	var out []saltimbanque.RequestOption
	for field, value := range given {
		switch field {
		case "query":
			out = append(out, saltimbanque.Query(valuesOf(value)))
		case "json":
			out = append(out, saltimbanque.JSONBody(value))
		case "body":
			kind, _ := given["type"].(string)
			out = append(out, saltimbanque.RawBody(kind, []byte(value.(string))))
		case "form":
			out = append(out, saltimbanque.FormBody(valuesOf(value)))
		case "fields":
			files := map[string]saltimbanque.File{}
			if list, ok := given["files"].(map[string]any); ok {
				for name, f := range list {
					f := f.(map[string]any)
					kind, _ := f["type"].(string)
					files[name] = saltimbanque.File{Name: f["name"].(string), MIMEType: kind, Body: strings.NewReader(f["body"].(string))}
				}
			}
			out = append(out, saltimbanque.MultipartBody(valuesOf(value), files))
		case "headers":
			out = append(out, saltimbanque.Headers(headersOf(value)))
		case "redirects":
			out = append(out, saltimbanque.MaxRedirects(int(value.(float64))))
		case "retries":
			out = append(out, saltimbanque.MaxRetries(int(value.(float64))))
		case "fail":
			out = append(out, saltimbanque.FailOnStatus())
		case "insecure":
			out = append(out, saltimbanque.IgnoreHTTPSErrors())
		case "url":
			out = append(out, saltimbanque.Overrides{URL: r.server.Prefix + value.(string)})
		case "method":
			out = append(out, saltimbanque.Overrides{Method: value.(string)})
		case "type", "files", "timeout":
		default:
			failf("a request has no option %q", field)
		}
	}
	return out
}

func (r *runner) answerField(a *saltimbanque.APIResponse, field string, want any) any {
	decoded := func() (out map[string]any) {
		check(a.JSON(&out))
		return out
	}
	switch field {
	case "status":
		return float64(a.Status())
	case "statusText":
		return a.StatusText()
	case "ok":
		return a.OK()
	case "url":
		return r.path(a.URL())
	case "text":
		return a.Text()
	case "json":
		var out any
		check(a.JSON(&out))
		return out
	case "headers":
		return named(a.Headers(), want)
	case "setCookies":
		out := []any{}
		for _, line := range a.Headers().Values("Set-Cookie") {
			out = append(out, line)
		}
		return out
	case "sent":
		sent, got := decoded(), map[string]any{}
		for name, value := range want.(map[string]any) {
			got[name] = sent[name]
			if name == "headers" {
				h := http.Header{}
				for name, value := range sent["headers"].(map[string]any) {
					h.Set(name, value.(string))
				}
				got[name] = named(h, value)
			}
		}
		return got
	case "parts":
		sent := decoded()
		_, params, err := mime.ParseMediaType(sent["headers"].(map[string]any)["content-type"].(string))
		check(err)
		parts := multipart.NewReader(strings.NewReader(sent["body"].(string)), params["boundary"])
		out := []any{}
		for {
			part, err := parts.NextRawPart()
			if errors.Is(err, io.EOF) {
				return out
			}
			check(err)
			text, err := io.ReadAll(part)
			check(err)
			out = append(out, []any{part.Header.Get("Content-Disposition"), part.Header.Get("Content-Type"), string(text)})
		}
	case "local": // it comes from this machine
		return strings.HasPrefix(a.RemoteAddr(), "127.0.0.1:") || strings.HasPrefix(a.RemoteAddr(), "[::1]:")
	case "certificate":
		if a.TLS() == nil {
			return nil
		}
		return a.TLS().Subject
	case "timing": // how the parts follow each other
		t := a.Timing()
		opened := t.ConnectStart >= 0 && t.ConnectEnd >= t.ConnectStart && (t.TLSStart < 0 || t.TLSStart >= t.ConnectStart && t.ConnectEnd >= t.TLSStart)
		switch {
		case t.RequestStart < 0 || t.ResponseStart < t.RequestStart || t.ResponseEnd < t.ResponseStart:
			return "wrong"
		case opened && t.TLSStart >= 0:
			return "secure"
		case opened:
			return "opened"
		}
		return "reused"
	}
	failf("an answer has no field %q", field)
	return nil
}

// named returns the headers that want names, with nil for those that are not there.
func named(h http.Header, want any) any {
	got := map[string]any{}
	for name := range want.(map[string]any) {
		if got[name] = nil; h.Values(name) != nil {
			got[name] = strings.Join(h.Values(name), ", ")
		}
	}
	return got
}
