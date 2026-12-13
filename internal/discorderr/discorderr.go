// Package discorderr classifies a failed Discord REST call by what it tells about the call's
// effect (ADR 0014 §3): refused, rate limited, a server error, a transport failure, a timeout,
// cancelled, or anything else. A leaf: the standard library and disgo's rest package only.
//
// Network includes every *url.Error that isn't a cancel or a deadline, ones never sent
// included (a bad URL, a refused dial), so Transient doesn't promise a call will ever succeed:
// a consumer that retries bounds its retries rather than relying on Transient turning false.
package discorderr

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"

	"github.com/disgoorg/disgo/rest"
)

// Kind is what a failed Discord call tells about its effect.
type Kind int

const (
	// Refused is a 4xx other than 429: Discord said no; the same call fails again.
	Refused Kind = iota + 1
	// RateLimited is a 429 after disgo's own retries.
	RateLimited
	// ServerError is a status of 500 or above: the call may have taken effect.
	ServerError
	// Network is a transport failure: the call may have taken effect.
	Network
	// Timeout is the context's deadline: whether the call was sent is unknown (a rate limit
	// wait past the deadline included).
	Timeout
	// Cancelled is the context cancelled (shutdown).
	Cancelled
	// Other is anything else, a *rest.Error without a response or an unreadable 2xx body
	// included: the call may have taken effect.
	Other
)

// Failure is a failed call, classified.
type Failure struct {
	Kind   Kind
	Status int                // HTTP status, 0 without a response
	Code   rest.JSONErrorCode // Discord's JSON code, 0 without one
}

// Classify reads a call's error: a *rest.Error first (its status, and its code passed
// through), then context.Canceled, context.DeadlineExceeded, then transport errors. The zero
// Failure for nil. A consumer that branches on codes checks Code before Kind.
//
// Classify classifies one call's error; never pass a join of several attempts' errors (a join
// of a 429 and a deadline reads as RateLimited, definite, though the timed-out attempt may
// have landed).
func Classify(err error) Failure {
	if err == nil {
		return Failure{}
	}
	var re *rest.Error
	if errors.As(err, &re) {
		f := Failure{Kind: Other, Code: re.Code}
		if re.Response != nil {
			f.Status = re.Response.StatusCode
			f.Kind = statusKind(f.Status)
		}
		return f
	}
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return Failure{Kind: Cancelled}
	case errors.Is(err, context.DeadlineExceeded):
		return Failure{Kind: Timeout}
	case errors.As(err, &ne), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return Failure{Kind: Network}
	}
	return Failure{Kind: Other}
}

func statusKind(status int) Kind {
	switch {
	case status == http.StatusTooManyRequests:
		return RateLimited
	case status >= http.StatusBadRequest && status < http.StatusInternalServerError:
		return Refused
	case status >= http.StatusInternalServerError:
		return ServerError
	}
	return Other
}

// Definite reports whether the call took no effect for certain: Refused, RateLimited.
func (f Failure) Definite() bool {
	return f.Kind == Refused || f.Kind == RateLimited
}

// Transient reports whether the same call may succeed later: RateLimited, ServerError,
// Network, Timeout.
func (f Failure) Transient() bool {
	switch f.Kind {
	case RateLimited, ServerError, Network, Timeout:
		return true
	case Refused, Cancelled, Other:
	}
	return false
}
