package discorderr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"testing"

	"github.com/disgoorg/disgo/rest"
)

func restErr(status int, code rest.JSONErrorCode) *rest.Error {
	return &rest.Error{Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code}
}

// TestClassify covers every row of anti-spam's TestRefused and every classifySend case in
// extrepos, then wrapped errors and a *rest.Error without a response.
func TestClassify(t *testing.T) {
	t.Parallel()
	opErr := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	tests := []struct {
		name string
		err  error
		want Failure
	}{
		{"nil", nil, Failure{}},

		// anti-spam's TestRefused
		{"403", fmt.Errorf("ban: %w", restErr(http.StatusForbidden, 0)), Failure{Kind: Refused, Status: 403}},
		{"404 unknown member", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownMember), Failure{Kind: Refused, Status: 404, Code: rest.JSONErrorCodeUnknownMember}},
		{"429", restErr(http.StatusTooManyRequests, 0), Failure{Kind: RateLimited, Status: 429}},
		{"503", restErr(http.StatusServiceUnavailable, 0), Failure{Kind: ServerError, Status: 503}},
		{"deadline", fmt.Errorf("error locking bucket in rest client: %w", context.DeadlineExceeded), Failure{Kind: Timeout}},
		{"cancelled", context.Canceled, Failure{Kind: Cancelled}},
		{"eof", fmt.Errorf("error doing request in rest client: %w", io.ErrUnexpectedEOF), Failure{Kind: Network}},
		{"reset text", errors.New("read: connection reset by peer"), Failure{Kind: Other}},

		// extrepos' classifySend cases
		{"send timeout", fmt.Errorf("send: %w", context.DeadlineExceeded), Failure{Kind: Timeout}},
		{"connection text", errors.New("connection reset"), Failure{Kind: Other}},
		{"unknown channel", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel), Failure{Kind: Refused, Status: 404, Code: rest.JSONErrorCodeUnknownChannel}},
		{"missing access", restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess), Failure{Kind: Refused, Status: 403, Code: rest.JSONErrorCodeMissingAccess}},
		{"invalid form", restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody), Failure{Kind: Refused, Status: 400, Code: rest.JSONErrorCodeInvalidFormBody}},
		{"other 400", restErr(http.StatusBadRequest, 50006), Failure{Kind: Refused, Status: 400, Code: 50006}},
		{"400", restErr(http.StatusBadRequest, 0), Failure{Kind: Refused, Status: 400}},
		{"other code", restErr(http.StatusForbidden, 20001), Failure{Kind: Refused, Status: 403, Code: 20001}},
		{"5xx with a code", restErr(http.StatusInternalServerError, rest.JSONErrorCodeInvalidFormBody), Failure{Kind: ServerError, Status: 500, Code: rest.JSONErrorCodeInvalidFormBody}},

		// statuses outside 4xx and 5xx
		{"3xx", restErr(http.StatusNotModified, 0), Failure{Kind: Other, Status: 304}},
		{"above 599", restErr(600, 0), Failure{Kind: ServerError, Status: 600}},

		// a *rest.Error without a response
		{"no response", &rest.Error{}, Failure{Kind: Other}},
		{"no response with a code", &rest.Error{Code: rest.JSONErrorCodeUnknownGuild}, Failure{Kind: Other, Code: rest.JSONErrorCodeUnknownGuild}},

		// wrapped errors, read through errors.As and errors.Is
		{"rest error wrapped twice", fmt.Errorf("a: %w", fmt.Errorf("b: %w", restErr(http.StatusNotFound, 10003))), Failure{Kind: Refused, Status: 404, Code: 10003}},
		{"rest error joined with a deadline", errors.Join(context.DeadlineExceeded, restErr(http.StatusForbidden, 0)), Failure{Kind: Refused, Status: 403}},
		{"cancelled before deadline", errors.Join(context.DeadlineExceeded, context.Canceled), Failure{Kind: Cancelled}},
		{"url error with a deadline", &url.Error{Op: "Post", URL: "https://discord.com", Err: context.DeadlineExceeded}, Failure{Kind: Timeout}},
		{"url error cancelled", fmt.Errorf("x: %w", &url.Error{Op: "Post", URL: "https://discord.com", Err: context.Canceled}), Failure{Kind: Cancelled}},
		{"net op error", fmt.Errorf("error doing request in rest client: %w", &url.Error{Op: "Post", URL: "https://discord.com", Err: opErr}), Failure{Kind: Network}},
		{"read body eof", fmt.Errorf("error reading response body in rest client: %w", io.EOF), Failure{Kind: Network}},
		{"dns", &net.DNSError{Err: "no such host", Name: "discord.com"}, Failure{Kind: Network}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Classify(tt.err); got != tt.want {
				t.Errorf("Classify(%v) = %+v, want %+v", tt.err, got, tt.want)
			}
		})
	}
}

func TestDefiniteTransient(t *testing.T) {
	t.Parallel()
	tests := []struct {
		kind                Kind
		definite, transient bool
	}{
		{0, false, false},
		{Refused, true, false},
		{RateLimited, true, true},
		{ServerError, false, true},
		{Network, false, true},
		{Timeout, false, true},
		{Cancelled, false, false},
		{Other, false, false},
	}
	for _, tt := range tests {
		f := Failure{Kind: tt.kind}
		if got := f.Definite(); got != tt.definite {
			t.Errorf("Failure{Kind: %d}.Definite() = %v, want %v", tt.kind, got, tt.definite)
		}
		if got := f.Transient(); got != tt.transient {
			t.Errorf("Failure{Kind: %d}.Transient() = %v, want %v", tt.kind, got, tt.transient)
		}
	}
}
