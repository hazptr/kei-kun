// Package discorderr classifies a failed Discord REST call by what it tells about the call's
// effect (ADR 0014 §3): refused, rate limited, a server error, a transport failure, a timeout,
// cancelled, or anything else. A leaf: the standard library and disgo's rest package only.
//
// Network includes every *url.Error that isn't a cancel or a deadline, ones never sent
// included (a bad URL, a refused dial), so Transient doesn't promise a call will ever succeed:
// a consumer that retries bounds its retries rather than relying on Transient turning false.
//
// A nil *rest.Error in the chain (a typed nil, a programmer error) reads as an empty one: Other,
// status 0, code 0, and not an unknown reference. A typed nil of a type with Unwrap (a nil
// *url.Error) still panics in the standard library's chain walk, before Classify reads anything.
package discorderr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	// Cancelled is the context cancelled, or the REST client closed (shutdown).
	Cancelled
	// Other is anything else, a *rest.Error without a response (a nil *rest.Error included) or
	// an unreadable 2xx body included: the call may have taken effect.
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
		if re == nil { // a typed nil: our bug, read as an empty *rest.Error
			return Failure{Kind: Other}
		}
		f := Failure{Kind: Other, Code: re.Code}
		if re.Response != nil {
			f.Status = re.Response.StatusCode
			f.Kind = statusKind(f.Status)
		}
		return f
	}
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, rest.ErrRateLimiterClosed):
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

// RetryAfter is how long a 429 asks to wait: Retry-After in seconds, else the body's retry_after. Zero
// for any other error, and for a 429 that doesn't say.
func RetryAfter(err error) time.Duration {
	var re *rest.Error
	if !errors.As(err, &re) || re == nil || re.Response == nil || re.Response.StatusCode != http.StatusTooManyRequests {
		return 0
	}
	secs, err := strconv.ParseFloat(strings.TrimSpace(re.Response.Header.Get("Retry-After")), 64)
	if err != nil {
		var v struct {
			RetryAfter float64 `json:"retry_after"`
		}
		if json.Unmarshal(re.RsBody, &v) != nil {
			return 0
		}
		secs = v.RetryAfter
	}
	if !(secs > 0) { // NaN too
		return 0
	}
	return time.Duration(min(secs, maxRetryAfter.Seconds()) * float64(time.Second))
}

// maxRetryAfter is the longest wait RetryAfter gives, whatever Discord says.
const maxRetryAfter = 24 * time.Hour

// The form errors Discord gives a reply whose referenced message doesn't exist (deleted
// meanwhile), under message_reference in a 50035's errors: the current code and an older one for
// the same condition.
const (
	unknownReference    = "MESSAGE_REFERENCE_UNKNOWN_MESSAGE"
	unknownReferenceOld = "REPLIES_UNKNOWN_MESSAGE"
)

// UnknownReference reports whether Discord refused a message because the message it replies to
// is unknown: a 50035 (Invalid Form Body) whose errors name message_reference with
// MESSAGE_REFERENCE_UNKNOWN_MESSAGE (or the older REPLIES_UNKNOWN_MESSAGE), or a 10008 (Unknown Message), the only message a create
// names being the one it replies to. disgo sends a reply with fail_if_not_exists left to
// Discord's default, true, so a reply to a message deleted meanwhile fails this way.
func UnknownReference(err error) bool {
	var re *rest.Error
	if !errors.As(err, &re) || re == nil {
		return false
	}
	switch re.Code {
	case rest.JSONErrorCodeUnknownMessage:
		return true
	case rest.JSONErrorCodeInvalidFormBody:
	default:
		return false
	}
	var form struct {
		MessageReference struct {
			Errors []struct {
				Code string `json:"code"`
			} `json:"_errors"`
		} `json:"message_reference"`
	}
	if json.Unmarshal(re.Errors, &form) != nil {
		return false
	}
	for _, e := range form.MessageReference.Errors {
		if e.Code == unknownReference || e.Code == unknownReferenceOld {
			return true
		}
	}
	return false
}

// MissingPermissions reports whether Discord refused a call for the bot's access or
// permissions in the channel: 50001 (Missing Access) or 50013 (Missing Permissions).
func MissingPermissions(err error) bool {
	f := Classify(err)
	return f.Code == rest.JSONErrorCodeMissingAccess || f.Code == rest.JSONErrorCodeLackPermissionsToPerformAction
}

// UnknownMember reports whether Discord answered a member fetch with a 404 whose code is 10007
// (Unknown Member): the user exists but isn't in the server. A user ID that doesn't exist is a
// 10013 (Unknown User) instead, and an unknown server a 10004 (Unknown Guild); neither matches.
func UnknownMember(err error) bool {
	f := Classify(err)
	return f.Status == http.StatusNotFound && f.Code == rest.JSONErrorCodeUnknownMember
}

// EmojiNameTaken reports whether Discord refused an application emoji because the application has one of that name:
// a 50035 whose errors name name with APPLICATION_EMOJI_NAME_ALREADY_TAKEN.
func EmojiNameTaken(err error) bool {
	var re *rest.Error
	if !errors.As(err, &re) || re == nil || re.Code != rest.JSONErrorCodeInvalidFormBody {
		return false
	}
	var form struct {
		Name struct {
			Errors []struct {
				Code string `json:"code"`
			} `json:"_errors"`
		} `json:"name"`
	}
	if json.Unmarshal(re.Errors, &form) != nil {
		return false
	}
	for _, e := range form.Name.Errors {
		if e.Code == "APPLICATION_EMOJI_NAME_ALREADY_TAKEN" {
			return true
		}
	}
	return false
}
