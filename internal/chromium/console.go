package chromium

import (
	"encoding/json"
	"strings"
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

// consoleHandles counts the objects that the console of one session keeps alive
// for us.
type consoleHandles int

// release lets them go in batches.
func (n *consoleHandles) release(session *cdp.Session, objects ...remoteObject) {
	for _, o := range objects {
		if o.ObjectID != "" {
			*n++
		}
	}
	if *n >= 100 {
		*n = 0
		session.Send("Runtime.releaseObjectGroup", params{"objectGroup": "console"}, nil)
	}
}

// onConsoleEvent handles what the scripts of a page or a worker write. raw is nil
// when it was too long to keep.
func (p *Page) onConsoleEvent(session *cdp.Session, handles *consoleHandles, method string, raw json.RawMessage) {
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
		if p.watch.Console {
			p.report(e.message())
		}
		handles.release(session, e.Args...)
	case "Runtime.exceptionThrown":
		if raw == nil {
			p.report(driver.Exception{Lost: true})
			return
		}
		e := decode[struct {
			Details exceptionDetails `json:"exceptionDetails"`
		}](raw).Details
		p.report(e.report())
		if e.Exception != nil {
			handles.release(session, *e.Exception)
		}
	}
}

// report tells of a message if somebody watches the console.
func (p *Page) report(e driver.Event) {
	if p.watch.Console {
		p.tell(e)
	}
}

func (e *consoleEvent) message() driver.Console {
	m := driver.Console{Type: e.Type, Time: moment(e.Timestamp)}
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
