// Package apperr carries client-facing errors with an HTTP status and a stable code.
package apperr

import "fmt"

// Error is an error the client caused and can act on. Anything that is not an
// *Error is treated as an internal failure (HTTP 500) and never shown to clients.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func New(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

// Invalid is a 422 for requests that are well-formed JSON but break a rule.
func Invalid(format string, a ...any) *Error {
	return New(422, "validation_error", format, a...)
}

func NotFound(what, id string) *Error {
	return New(404, "not_found", "%s %s not found", what, id)
}
