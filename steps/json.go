package steps

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// parseJSON turns a JSON object into the nodes that the YAML parser gives, so
// that one decoder reads both. It returns nil when data is not a JSON object.
// The YAML parser itself cannot read every JSON text: it refuses "\/" and
// characters written as two \u escapes, as PHP and Python write them.
func parseJSON(data []byte) *yaml.Node {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if !bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{")) || !json.Valid(data) {
		return nil
	}
	return newJSONReader(data).node()
}

type jsonReader struct {
	*json.Decoder
	data         []byte
	offset       int
	line, column int // of offset, from 1
}

func newJSONReader(data []byte) *jsonReader {
	r := &jsonReader{Decoder: json.NewDecoder(bytes.NewReader(data)), data: data, line: 1, column: 1}
	r.UseNumber()
	return r
}

// node reads the next value. The data is valid, so Token cannot fail.
func (r *jsonReader) node() *yaml.Node {
	r.advance()
	n := &yaml.Node{Kind: yaml.ScalarNode, Line: r.line, Column: r.column}
	token, _ := r.Token()
	switch token := token.(type) {
	case json.Delim:
		n.Kind, n.Tag = yaml.MappingNode, "!!map"
		if token == '[' {
			n.Kind, n.Tag = yaml.SequenceNode, "!!seq"
		}
		for r.More() {
			n.Content = append(n.Content, r.node()) // in an object, a key and its value in turn
		}
		_, _ = r.Token()
	case string:
		n.Tag, n.Style, n.Value = "!!str", yaml.DoubleQuotedStyle, token
		raw := r.data[r.offset:r.InputOffset()]
		if strings.ContainsRune(token, utf8.RuneError) && !bytes.Contains(raw, []byte("\uFFFD")) && !replacement.Match(raw) {
			n.Value = "\xff" // the validator refuses it, with the place
		}
	case json.Number:
		n.Tag, n.Value = "!!float", token.String()
	case bool:
		n.Tag, n.Value = "!!bool", "false"
		if token {
			n.Value = "true"
		}
	default:
		n.Tag, n.Value = "!!null", "null"
	}
	return n
}

// replacement is the escape of U+FFFD. The decoder also gives this character for
// bytes and escapes that are no character.
var replacement = regexp.MustCompile(`\\u[fF]{3}[dD]`)

// advance goes to the first character of the next token.
func (r *jsonReader) advance() {
	end := int(r.InputOffset())
	for ; r.offset < end || r.offset < len(r.data) && bytes.IndexByte([]byte(" \t\r\n,:"), r.data[r.offset]) >= 0; r.offset++ {
		switch c := r.data[r.offset]; {
		case c == '\n':
			r.line, r.column = r.line+1, 1
		case c&0xC0 != 0x80: // the first byte of a character
			r.column++
		}
	}
}

// readJSON is the body of the UnmarshalJSON methods. The data may be a part of a
// larger text, so the problems have a path and no line.
func readJSON(data []byte, read func(*decoder, *yaml.Node)) error {
	if !json.Valid(data) {
		return errors.New("this is not valid JSON")
	}
	d := newDecoder()
	read(d, newJSONReader(data).node())
	if len(d.problems) == 0 {
		return nil
	}
	for i := range d.problems {
		d.problems[i].Line, d.problems[i].Column = 0, 0
	}
	return d.problems
}
