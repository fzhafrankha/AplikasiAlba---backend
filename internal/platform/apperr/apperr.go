// Package apperr defines the typed error returned by services and rendered by the response layer.
package apperr

import (
	"errors"
	"net/http"
)

type Error struct {
	Status  int
	Code    string
	Message string
	Details any
	Err     error // wrapped cause, never exposed to clients
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Message + ": " + e.Err.Error()
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func (e *Error) WithDetails(d any) *Error {
	cp := *e
	cp.Details = d
	return &cp
}

func New(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

func BadRequest(code, msg string) *Error   { return New(http.StatusBadRequest, code, msg) }
func Unauthorized(code, msg string) *Error { return New(http.StatusUnauthorized, code, msg) }
func Forbidden(code, msg string) *Error    { return New(http.StatusForbidden, code, msg) }
func NotFound(code, msg string) *Error     { return New(http.StatusNotFound, code, msg) }
func Conflict(code, msg string) *Error     { return New(http.StatusConflict, code, msg) }
func Unprocessable(code, msg string) *Error {
	return New(http.StatusUnprocessableEntity, code, msg)
}
func TooMany(code, msg string) *Error { return New(http.StatusTooManyRequests, code, msg) }

func Internal(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "Terjadi kesalahan pada server.", Err: err}
}

func Upstream(code string, err error) *Error {
	return &Error{Status: http.StatusBadGateway, Code: code, Message: "Layanan eksternal sedang bermasalah, coba lagi nanti.", Err: err}
}

// Common errors shared across modules.
var (
	ErrUnauthenticated = Unauthorized("UNAUTHENTICATED", "Autentikasi diperlukan.")
	ErrForbidden       = Forbidden("FORBIDDEN", "Anda tidak memiliki akses ke resource ini.")
	ErrNotFound        = NotFound("NOT_FOUND", "Resource tidak ditemukan.")
	ErrValidation      = BadRequest("VALIDATION_ERROR", "Input tidak valid.")
)

// As extracts an *Error from any error chain.
func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}
