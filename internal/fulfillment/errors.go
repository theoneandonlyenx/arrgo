package fulfillment

import (
	"errors"
	"fmt"
	"time"
)

// ExternalRequestErrorKind classifies Seerr boundary failures without
// coupling removal policy to an HTTP adapter.
type ExternalRequestErrorKind string

const (
	ExternalRequestUnavailable  ExternalRequestErrorKind = "unavailable"
	ExternalRequestUnauthorized ExternalRequestErrorKind = "unauthorized"
	ExternalRequestRejected     ExternalRequestErrorKind = "rejected"
	ExternalRequestNotFound     ExternalRequestErrorKind = "not_found"
	ExternalRequestMalformed    ExternalRequestErrorKind = "malformed"
	ExternalRequestRateLimited  ExternalRequestErrorKind = "rate_limited"
)

type ExternalRequestError struct {
	Kind       ExternalRequestErrorKind
	Op         string
	RetryAfter time.Duration
	Err        error
}

func (e *ExternalRequestError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("external request %s: %s", e.Op, e.Kind)
	}
	return fmt.Sprintf("external request %s: %s: %v", e.Op, e.Kind, e.Err)
}

func (e *ExternalRequestError) Unwrap() error { return e.Err }

func ExternalRequestKindOf(err error) ExternalRequestErrorKind {
	var typed *ExternalRequestError
	if errors.As(err, &typed) {
		return typed.Kind
	}
	return ""
}

func ExternalRequestRetryAfter(err error) time.Duration {
	var typed *ExternalRequestError
	if errors.As(err, &typed) {
		return typed.RetryAfter
	}
	return 0
}

// Sentinel errors; callers must use errors.Is.
var (
	ErrNotFound        = errors.New("fulfillment: not found")
	ErrDuplicate       = errors.New("fulfillment: duplicate")
	ErrAttemptTerminal = errors.New("fulfillment: attempt is terminal")
	// ErrSearchConfiguration identifies a search that cannot run until durable
	// operator configuration is corrected.
	ErrSearchConfiguration = errors.New("fulfillment: search configuration")
	// ErrCandidateProvenance identifies a selected candidate lacking a durable,
	// matching magnet. It is not safe to synthesize a replacement command.
	ErrCandidateProvenance = errors.New("fulfillment: candidate provenance")
	// ErrCandidateRefused means a candidate selector declined one reservoir
	// entry; another eligible entry may still be selectable.
	ErrCandidateRefused = errors.New("fulfillment: candidate refused")
	// ErrRetryIneligible means the intent changed while a retry command was
	// being prepared. The controller must stop without spending work retries.
	ErrRetryIneligible = errors.New("fulfillment: retry no longer eligible")
	ErrConflict        = errors.New("fulfillment: conflict")
	// ErrRateLimited means durable integration spacing has not elapsed.
	ErrRateLimited = errors.New("fulfillment: rate limited")
	// ErrAttemptInFlightElsewhere means another intent already owns a
	// non-terminal attempt for this torrent (e.g. a season pack). Never start a
	// duplicate download; the intent stays wanted until the owner's import fans out.
	ErrAttemptInFlightElsewhere = errors.New("fulfillment: torrent already has an in-flight attempt on another intent")
)
