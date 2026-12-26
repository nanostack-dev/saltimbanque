package chromium

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

type consoleEvent struct {
	Type       string         `json:"type"`
	Args       []remoteObject `json:"args"`
	ContextID  int            `json:"executionContextId"`
	StackTrace stackTrace     `json:"stackTrace"`
	Timestamp  float64        `json:"timestamp"`
}

type stackTrace struct {
	CallFrames []struct {
		FunctionName string `json:"functionName"`
		URL          string `json:"url"`
		LineNumber   int    `json:"lineNumber"`
		ColumnNumber int    `json:"columnNumber"`
	} `json:"callFrames"`
}

// top returns the place of the script that ran. Lines and columns count from 1.
func (s *stackTrace) top() (url string, line, column int) {
	if len(s.CallFrames) == 0 {
		return "", 0, 0
	}
	at := s.CallFrames[0]
	return at.URL, at.LineNumber + 1, at.ColumnNumber + 1
}

// moment reads milliseconds since 1970.
func moment(ms float64) time.Time { return time.UnixMicro(int64(ms * 1000)) }

// consoleHandles are the objects that the console of one session keeps alive for us.
type consoleHandles struct {
	session *cdp.Session

	mu   sync.Mutex
	open int      // messages whose objects somebody still reads
	done []string // what nobody needs any more
}

// forget lets objects go, in batches.
func (h *consoleHandles) forget(objects ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.done = append(h.done, objects...)
	switch {
	case len(h.done) < 100:
		return
	case h.open == 0:
		h.session.Send("Runtime.releaseObjectGroup", params{"objectGroup": "console"}, nil)
	default:
		for _, o := range h.done {
			h.session.Send("Runtime.releaseObject", params{"objectId": o}, nil)
		}
	}
	h.done = nil
}

// lend keeps the objects of a message until the function that it returns is called.
func (h *consoleHandles) lend(objects []string) (release func()) {
	if len(objects) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.open++
	return func() {
		h.mu.Lock()
		h.open--
		h.mu.Unlock()
		h.forget(objects...)
	}
}

// onConsoleEvent handles what the scripts of a page or of a worker write. raw is nil when it
// was too long to keep. worldOf returns nil for a context that is not ours.
func (p *Page) onConsoleEvent(handles *consoleHandles, worker driver.WorkerID, worldOf func(id int) *World, method string, raw json.RawMessage) {
	switch method {
	case "Runtime.consoleAPICalled":
		if raw == nil {
			p.report(driver.Console{Lost: true})
			return
		}
		e := decode[consoleEvent](raw)
		if e.ContextID == 0 {
			return // a replay of messages from before we listened
		}
		if !p.watch.Console {
			handles.forget(e.objects()...)
			return
		}
		m := e.message(handles, worldOf(e.ContextID))
		m.Worker = worker
		p.tell(m)
	case "Runtime.exceptionThrown":
		if raw == nil {
			p.report(driver.Exception{Lost: true})
			return
		}
		e := decode[struct {
			Details exceptionDetails `json:"exceptionDetails"`
		}](raw).Details
		p.report(e.report())
		if e.Exception != nil && e.Exception.ObjectID != "" {
			handles.forget(e.Exception.ObjectID)
		}
	}
}

// report tells of a message if somebody watches the console.
func (p *Page) report(e driver.Event) {
	if p.watch.Console {
		p.tell(e)
	}
}

func (e *consoleEvent) objects() (list []string) {
	for _, a := range e.Args {
		if a.ObjectID != "" {
			list = append(list, a.ObjectID)
		}
	}
	return list
}

// message lends its objects, so somebody has to call Release. in can be nil.
func (e *consoleEvent) message(handles *consoleHandles, in *World) driver.Console {
	m := driver.Console{Type: e.Type, Time: moment(e.Timestamp), Release: handles.lend(e.objects())}
	if in != nil {
		m.Frame, m.World, m.Args = in.frameID, in, make([]driver.Value, len(e.Args))
		for i := range e.Args {
			m.Args[i] = in.value(&e.Args[i])
		}
	}
	words := make([]string, len(e.Args))
	for i, a := range e.Args {
		words[i] = a.text()
	}
	m.Text = strings.Join(words, " ")
	m.URL, m.Line, m.Column = e.StackTrace.top()
	return m
}

// onLogEntry reports what the browser itself writes to the console, such as a
// script that failed to load.
func (p *Page) onLogEntry(raw json.RawMessage) {
	if raw == nil || !p.watch.Console {
		return
	}
	e := decode[struct {
		Entry struct {
			Source     string  `json:"source"`
			Level      string  `json:"level"`
			Text       string  `json:"text"`
			URL        string  `json:"url"`
			LineNumber int     `json:"lineNumber"`
			Timestamp  float64 `json:"timestamp"`
		} `json:"entry"`
	}](raw).Entry
	if e.Source == "worker" {
		return
	}
	m := driver.Console{Type: e.Level, Text: e.Text, URL: e.URL, Time: moment(e.Timestamp)}
	if e.LineNumber > 0 {
		m.Line = e.LineNumber + 1
	}
	p.tell(m)
}
