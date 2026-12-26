package chromium

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// remoteObject is a value of a script as the protocol describes it.
type remoteObject struct {
	Type                string          `json:"type"`
	Subtype             string          `json:"subtype"`
	ObjectID            string          `json:"objectId"`
	Value               json.RawMessage `json:"value"`
	UnserializableValue string          `json:"unserializableValue"`
	Description         string          `json:"description"`
	Preview             *objectPreview  `json:"preview"`
}

type objectPreview struct {
	Subtype    string `json:"subtype"`
	Overflow   bool   `json:"overflow"`
	Properties []struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"properties"`
}

// exceptionDetails describes an exception that nobody caught.
type exceptionDetails struct {
	Text         string        `json:"text"`
	URL          string        `json:"url"`
	LineNumber   int           `json:"lineNumber"`
	ColumnNumber int           `json:"columnNumber"`
	StackTrace   stackTrace    `json:"stackTrace"`
	Exception    *remoteObject `json:"exception"`
}

// report describes the exception for the program.
func (e *exceptionDetails) report() driver.Exception {
	r := driver.Exception{Message: e.message()}
	if r.URL, r.Line, r.Column = e.StackTrace.top(); r.URL == "" {
		r.URL, r.Line, r.Column = e.URL, e.LineNumber+1, e.ColumnNumber+1
	}
	switch {
	case e.Exception == nil: // of a script from another site
		text := r.Message
		r.Stack = text
		for _, at := range e.StackTrace.CallFrames {
			r.Stack += fmt.Sprintf("\n    at %s (%s:%d:%d)", cmp.Or(at.FunctionName, "<anonymous>"), at.URL, at.LineNumber+1, at.ColumnNumber+1)
		}
		r.Message = strings.TrimPrefix(text, "Uncaught ")
	case e.Exception.Subtype == "error":
		r.Stack = e.Exception.Description
	default:
		return r
	}
	// The stack begins with "TypeError: message", and a page can set another name later.
	r.Name, r.Message, _ = strings.Cut(r.Message, ": ")
	if e.Exception != nil && e.Exception.Preview != nil {
		for _, p := range e.Exception.Preview.Properties {
			if p.Name == "name" {
				r.Name = p.Value
			}
		}
	}
	return r
}

// value returns a plain value, and the zero value for undefined.
func (o *remoteObject) value() driver.Value {
	switch v := o.UnserializableValue; {
	case v == "":
		return driver.Value{JSON: o.Value}
	case v == "-0":
		return driver.Value{JSON: json.RawMessage("0"), Number: v}
	case strings.HasSuffix(v, "n"):
		return driver.Value{JSON: json.RawMessage(strings.TrimSuffix(v, "n")), Number: v}
	default:
		return driver.Value{Number: v}
	}
}

// message is the first line or lines of the exception, without its stack.
func (e *exceptionDetails) message() string {
	if e.Exception == nil {
		return e.Text
	}
	if e.Exception.Subtype == "error" || e.Exception.Type == "object" && e.Exception.Description != "" {
		message, _, _ := strings.Cut(e.Exception.Description, "\n    at ")
		return message
	}
	return e.Exception.text()
}

// text writes a logged value the way a console shows it. Only plain objects and arrays
// show what is in them.
func (o *remoteObject) text() string {
	switch {
	case o.Type == "string":
		var s string
		if json.Unmarshal(o.Value, &s) == nil {
			return s
		}
	case o.UnserializableValue != "":
		return o.UnserializableValue
	case o.Type == "undefined":
		return "undefined"
	case o.Preview != nil && (o.Description == "Object" || o.Subtype == "array"):
		return o.Preview.text(o.Subtype)
	case o.Description != "":
		return o.Description
	}
	return string(o.Value)
}

func (p *objectPreview) text(subtype string) string {
	items := make([]string, 0, len(p.Properties)+1)
	for _, prop := range p.Properties {
		if subtype == "array" {
			items = append(items, prop.Value)
			continue
		}
		items = append(items, prop.Name+": "+prop.Value)
	}
	if p.Overflow {
		items = append(items, "...")
	}
	if subtype == "array" {
		return "[" + strings.Join(items, ", ") + "]"
	}
	return "{" + strings.Join(items, ", ") + "}"
}
