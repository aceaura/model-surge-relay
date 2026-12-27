// Package apperr defines safe errors shared by the management and data planes.
package apperr

import (
	"errors"
	"net/http"
)

type Code string

const (
	Unauthorized          Code = "unauthorized"
	NotFound              Code = "not_found"
	InvalidRequest        Code = "invalid_request"
	CapabilityUnsupported Code = "capability_unsupported"
	Conflict              Code = "conflict"
	Disabled              Code = "disabled"
	NoAvailableUpstream   Code = "no_available_upstream"
	RateLimitExceeded     Code = "rate_limit_exceeded"
	ServiceUnavailable    Code = "service_unavailable"
	Internal              Code = "internal_error"
)

type Error struct {
	Code      Code   `json:"code"`
	Message   string `json:"message"`
	Field     string `json:"field,omitempty"`
	Retryable bool   `json:"retryable"`
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

func New(code Code, message string) *Error {
	return &Error{Code: code, Message: message, Retryable: retryable(code)}
}

func Field(code Code, field, message string) *Error {
	e := New(code, message)
	e.Field = field
	return e
}

func retryable(code Code) bool {
	return code == NoAvailableUpstream || code == RateLimitExceeded || code == ServiceUnavailable || code == Internal
}

func Status(code Code) int {
	switch code {
	case Unauthorized:
		return http.StatusUnauthorized
	case NotFound:
		return http.StatusNotFound
	case InvalidRequest, CapabilityUnsupported:
		return http.StatusBadRequest
	case Conflict:
		return http.StatusConflict
	case Disabled:
		return http.StatusForbidden
	case RateLimitExceeded:
		return http.StatusTooManyRequests
	case NoAvailableUpstream, ServiceUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// From deliberately hides database, URL and transport details from clients.
func From(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return New(Internal, "internal server error")
}
