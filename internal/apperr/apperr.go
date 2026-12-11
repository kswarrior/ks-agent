package apperr

import "fmt"

type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func New(status int, format string, args ...any) *Error {
	return &Error{Status: status, Message: fmt.Sprintf(format, args...)}
}

func BadRequest(format string, args ...any) *Error { return New(400, format, args...) }
func NotFound(format string, args ...any) *Error   { return New(404, format, args...) }
func Conflict(format string, args ...any) *Error   { return New(409, format, args...) }
