package har

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// messageLines is the kind of a file with a Message on each line.
const messageLines = "messages"

// maxPending is how many bytes of messages stay in memory.
const maxPending = 1 << 20

// Messages keeps what a WebSocket says until Recording.AddSocket.
type Messages struct {
	of      *Recording
	name    string // of the file, once there is one
	pending []byte
}

// Messages returns a place for those of one WebSocket.
func (r *Recording) Messages() *Messages { return &Messages{of: r} }

// Add keeps a message. A Data of bytes is in base64 already.
func (m *Messages) Add(one Message) {
	r := m.of
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.options.Bodies == Omit || r.err != nil || r.removed {
		return
	}
	if r.options.Minimal {
		one.Time = -1
	}
	line, err := marshal(one)
	r.keep(err)
	if m.pending = append(m.pending, line...); len(m.pending) > maxPending {
		r.keep(m.flush())
	}
}

// flush writes to the file. Recording.mu is held.
func (m *Messages) flush() error {
	r := m.of
	if m.name == "" {
		r.sockets++
		m.name = "messages-" + strconv.Itoa(r.sockets)
	}
	f, err := os.OpenFile(filepath.Join(r.dir, m.name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(m.pending)
	m.pending = nil
	return errors.Join(err, f.Close())
}

// AddSocket writes the entry of a WebSocket with its messages.
func (r *Recording) AddSocket(e *Entry, start time.Time, m *Messages) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil || r.removed {
		return
	}
	switch {
	case r.options.Bodies == Omit:
		e.Response.Content.Comment = "recorded without contents"
	case m.name == "" && len(m.pending) == 0: // nobody has said anything
	case r.options.Bodies == Attach:
		r.keep(m.flush())
		e.Response.Content.File = m.name
		r.bodies[m.name] = messageLines
	default:
		list, err := m.all()
		r.keep(err)
		e.Messages = list
	}
	r.write(e, start)
}

func (m *Messages) all() ([]Message, error) {
	lines := m.pending
	if m.name != "" {
		path := filepath.Join(m.of.dir, m.name)
		before, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		lines = append(before, lines...)
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	return readLines(lines)
}

func readLines(text []byte) ([]Message, error) {
	var list []Message
	for line := range bytes.Lines(text) {
		var one Message
		if err := json.Unmarshal(line, &one); err != nil {
			return nil, err
		}
		list = append(list, one)
	}
	return list, nil
}

// coverLines removes the secrets from a file of messages.
func coverLines(text []byte, clean func(string) string) ([]byte, error) {
	list, err := readLines(text)
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, one := range list {
		one.cover(clean)
		line, err := marshal(one)
		if err != nil {
			return nil, err
		}
		out = append(out, line...)
	}
	return out, nil
}

func (m *Message) cover(clean func(string) string) {
	if m.Opcode == TextMessage {
		m.Data = clean(m.Data)
		return
	}
	body, err := base64.StdEncoding.DecodeString(m.Data)
	if body, safe := cover(body, clean); err == nil && safe {
		m.Data = base64.StdEncoding.EncodeToString(body)
		return
	}
	m.Data, m.Comment = "", left
}
