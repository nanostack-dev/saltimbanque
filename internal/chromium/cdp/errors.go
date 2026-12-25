package cdp

import (
	"errors"
	"fmt"
)

// Reasons why a call gets no answer from the browser. Test with errors.Is.
var (
	ErrSessionClosed = errors.New("protocol session closed")
	ErrCrashed       = errors.New("page crashed")
	ErrDisconnected  = errors.New("browser connection closed")
	ErrTooLong       = fmt.Errorf("the answer of the browser is longer than %d MiB", maxReply>>20)
)

// Error is an answer of the browser that refuses a call.
type Error struct {
	Method  string
	Code    int
	Message string
	Data    string
}

func (e *Error) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Method, e.Message, e.Data)
	}
	return fmt.Sprintf("%s: %s", e.Method, e.Message)
}

// codeSessionNotFound answers a message for a session that is already gone.
const codeSessionNotFound = -32001
