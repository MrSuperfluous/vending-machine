package domain

import "errors"

var (
	ErrNotFound               = errors.New("resource not found")
	ErrStaleClaim             = errors.New("evaluation lease lost")
	ErrCommercialStateChanged = errors.New("commercial state changed before execution")
)

type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func NewError(code, message string) error {
	return &Error{Code: code, Message: message}
}
