// Package apperr holds the error kinds services return for problems the
// caller can act on. The API maps each kind to an HTTP status.
package apperr

import (
	"errors"
	"fmt"
)

// ErrNotFound means a named resource doesn't exist (or isn't visible).
var ErrNotFound = errors.New("not found")

// NotFound reports that what the caller named doesn't exist.
func NotFound(what string) error { return fmt.Errorf("%s %w", what, ErrNotFound) }

// InvalidError is input the caller must correct.
type InvalidError struct{ Field, Problem string }

func (e *InvalidError) Error() string { return e.Field + " " + e.Problem }

// Invalid reports that field has a problem.
func Invalid(field, problem string) error { return &InvalidError{Field: field, Problem: problem} }

// ConflictError means the request clashes with the current state, e.g. a key
// that is already taken. Extensions are extra members for the problem
// response, such as the current state the caller should start from.
type ConflictError struct {
	Msg        string
	Extensions map[string]any
}

func (e *ConflictError) Error() string { return e.Msg }

// Conflict reports a clash with the current state.
func Conflict(format string, args ...any) error {
	return &ConflictError{Msg: fmt.Sprintf(format, args...)}
}

// ConflictWith is Conflict with extra members for the problem response,
// such as the current state the caller should start again from.
func ConflictWith(extensions map[string]any, format string, args ...any) error {
	return &ConflictError{Msg: fmt.Sprintf(format, args...), Extensions: extensions}
}

// BadRequestError is a request the server can't make sense of, such as a
// query parameter out of range.
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

// BadRequest reports a malformed request.
func BadRequest(format string, args ...any) error {
	return &BadRequestError{Msg: fmt.Sprintf(format, args...)}
}

// ErrForbidden means the caller may not do this, whoever they are signed in
// as; e.g. approving their own change request.
var ErrForbidden = errors.New("forbidden")

// Forbidden reports why the caller may not do this.
func Forbidden(format string, args ...any) error {
	return fmt.Errorf("%s: %w", fmt.Sprintf(format, args...), ErrForbidden)
}

// Wrap adds context to an unexpected error, leaving nil and this package's
// kinds as they are so the API can map them.
func Wrap(doing string, err error) error {
	if err == nil || IsKnown(err) {
		return err
	}
	return fmt.Errorf("%s: %w", doing, err)
}

// IsKnown reports whether err is one of this package's kinds.
func IsKnown(err error) bool {
	var invalid *InvalidError
	var conflict *ConflictError
	var bad *BadRequestError
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) || errors.As(err, &invalid) || errors.As(err, &conflict) || errors.As(err, &bad)
}
