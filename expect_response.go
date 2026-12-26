package saltimbanque

import "errors"

// ExpectResponse starts an expectation about an answer to an APIContext.
//
//	return saltimbanque.ExpectResponse(answer).ToBeOK()
func ExpectResponse(r *APIResponse) *ResponseExpectation { return &ResponseExpectation{response: r} }

// ResponseExpectation is a check of an answer that has come. It never waits.
//
//saltimbanquetest:wrap
type ResponseExpectation struct {
	response *APIResponse
	not      bool
}

// Not turns the next check around.
func (e *ResponseExpectation) Not() *ResponseExpectation {
	return &ResponseExpectation{response: e.response, not: !e.not}
}

// ToBeOK checks that the status is one from 200 to 299. The error shows the status and the
// start of the content.
func (e *ResponseExpectation) ToBeOK() error {
	op := "expect to be OK"
	if e.not {
		op = "expect not to be OK"
	}
	r := e.response
	if r == nil {
		return &Error{Op: op, Kind: ErrInvalid, Reason: "there is no answer to check", Err: errors.New("nil *APIResponse")}
	}
	if r.OK() == e.not {
		return r.context.redact(&Error{Op: op, Target: r.url, Kind: ErrExpectation, Reason: "the server answered " + r.summary()})
	}
	return nil
}
