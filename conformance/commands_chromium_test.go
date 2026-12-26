package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

// protocol is a session of the protocol and what it has heard.
type protocol struct {
	*saltimbanque.CDPSession
	heard []any
}

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// protocol NAME page|frame FRAME|browser opens a session. For the others see speak.
		"protocol": func(r *runner, a *args) {
			name, what := a.next(), a.next()
			var s *saltimbanque.CDPSession
			var err error
			switch what {
			case "page":
				s, err = r.page.Chromium().NewSession(r.ctx)
			case "frame":
				s, err = r.frameOf(a.next()).Chromium().NewSession(r.ctx)
			case "browser":
				s, err = r.browser.Chromium().NewSession(r.ctx)
			default:
				r.speak(r.protocols[name], what, a)
				return
			}
			check(err)
			r.protocols[name] = &protocol{CDPSession: s}
		},
		// coverage start [js] [css] [anonymous]
		// coverage stop JSON compares {js: [...], css: [...]}, see fits
		"coverage": func(r *runner, a *args) {
			if a.next() == "stop" {
				used, err := r.page.Chromium().StopCoverage(r.ctx)
				check(err)
				css := []any{}
				for _, s := range used.CSS {
					ranges, texts := []any{}, []any{}
					for _, at := range s.Used {
						ranges, texts = append(ranges, []any{at.Start, at.End}), append(texts, s.Text[at.Start:at.End])
					}
					css = append(css, map[string]any{"url": s.URL, "text": s.Text, "ranges": ranges, "used": texts})
				}
				check(fits(asJSON(map[string]any{"js": append([]saltimbanque.ScriptCoverage{}, used.JS...), "css": css}), parseJSON(a.rest()), "coverage"))
				return
			}
			o := a.options().only("js", "css", "anonymous")
			check(r.page.Chromium().StartCoverage(r.ctx, saltimbanque.CoverageOptions{
				SkipJS: o.has("css"), SkipCSS: o.has("js"), AnonymousScripts: o.has("anonymous"),
			}))
		},
		// performance start page|browser [pictures] [categories=A,B]
		// performance stop JSON compares the file, see fits
		"performance": func(r *runner, a *args) {
			if a.next() == "stop" {
				var file bytes.Buffer
				check(r.browser.Chromium().StopTracing(r.ctx, &file))
				check(fits(parseJSON(file.String()), parseJSON(a.rest()), "trace"))
				return
			}
			var trace saltimbanque.ChromiumTrace
			if a.next() == "page" {
				trace.Page = r.page
			}
			o := a.options().only("pictures", "categories")
			trace.Screenshots = o.has("pictures")
			if o.has("categories") {
				trace.Categories = strings.Split(o.get("categories"), ",")
			}
			check(r.browser.Chromium().StartTracing(r.ctx, trace))
		},
		// webmcp tools JSON compares the tools of the frame, see fits; webmcp call NAME [INPUT] keeps
		// the answer for "webmcp answer JSON".
		"webmcp": func(r *runner, a *args) {
			w := r.page.Chromium().WebMCP()
			if r.frame != nil {
				w = r.frame.Chromium().WebMCP()
			}
			switch what := a.next(); what {
			case "tools":
				tools, err := w.Tools(r.ctx)
				check(err)
				check(fits(asJSON(append([]saltimbanque.WebMCPTool{}, tools...)), parseJSON(a.rest()), "tools"))
			case "call":
				name, input := a.next(), any(nil)
				ctx := r.ctx
				if o := a.option("timeout"); o != nil {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, parseDuration(o.(string)))
					defer stop()
				}
				if !a.empty() {
					input = parseJSON(a.rest())
				}
				r.toolAnswer = nil
				check(w.Call(ctx, name, input, &r.toolAnswer))
			case "answer":
				equal(r.toolAnswer, parseJSON(a.rest()))
			default:
				failf("unknown word %q", what)
			}
		},
	}})
}

// speak uses a session:
//
//	send METHOD [JSON]
//	answers JSON METHOD [JSON]   compares the answer, see fits
//	hear METHOD|all              keeps these events
//	heard JSON                   compares them soon, as {method, params}
//	detach
//	over                         waits for its end
func (r *runner) speak(s *protocol, what string, a *args) {
	if s == nil {
		failf("there is no such session")
	}
	params := func() any {
		if a.empty() {
			return nil
		}
		return parseJSON(a.rest())
	}
	switch what {
	case "send":
		method := a.next()
		check(s.Send(r.ctx, method, params(), nil))
	case "answers":
		want, method := parseJSON(a.next()), a.next()
		var got any
		check(s.Send(r.ctx, method, params(), &got))
		check(fits(got, want, method))
	case "hear":
		name := a.next()
		if name == "all" {
			name = ""
		}
		s.On(name, func(method string, params json.RawMessage) {
			r.mu.Lock()
			defer r.mu.Unlock()
			s.heard = append(s.heard, map[string]any{"method": method, "params": parseJSON(string(params))})
		})
	case "heard":
		want := parseJSON(a.rest())
		r.soon(func() error {
			r.mu.Lock()
			defer r.mu.Unlock()
			return fits(append([]any{}, s.heard...), want, "events")
		})
	case "detach":
		check(s.Detach(r.ctx))
	case "over":
		select {
		case <-s.Done():
		case <-r.ctx.Done():
			check(r.ctx.Err())
		}
	default:
		failf("a session has no %q", what)
	}
}

func asJSON(v any) (plain any) {
	text, err := json.Marshal(v)
	check(err)
	check(json.Unmarshal(text, &plain))
	return plain
}
