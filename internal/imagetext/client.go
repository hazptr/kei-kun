package imagetext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
)

// maxAnswer caps the reader's answer: 200 lines are far less.
const maxAnswer = 256 << 10

// The reader's error codes the client tells apart (ocr/internal/server).
const (
	codeBusy   = "busy"
	codeNoAVX2 = "no_avx2"
)

// client is the reader's HTTP API over its Unix socket.
type client struct{ http *http.Client }

func newClient(socket string) *client {
	return &client{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		// A connection kept from before the reader restarted would fail the next image.
		DisableKeepAlives: true, DisableCompression: true,
	}}}
}

// answerError is an answer other than 200.
type answerError struct {
	status int
	code   string
}

func (e *answerError) Error() string { return fmt.Sprintf("HTTP %d %q", e.status, e.code) }

// Is matches the package's sentinels.
func (e *answerError) Is(target error) bool {
	switch target {
	case ErrBusy:
		return e.code == codeBusy
	case ErrNotRunning:
		return e.code == codeNoAVX2
	case ErrRefused:
		return e.status == http.StatusRequestEntityTooLarge || e.status == http.StatusUnsupportedMediaType ||
			e.status == http.StatusUnprocessableEntity
	}
	return false
}

// Read reads the text in img.
func (c *client) Read(ctx context.Context, img []byte) (Text, error) {
	var t Text
	if err := c.do(ctx, http.MethodPost, "/v1/read", bytes.NewReader(img), &t); err != nil {
		return Text{}, err
	}
	return t, nil
}

// Check asks for the reader's state and version; err is why it isn't running.
func (c *client) Check(ctx context.Context) (State, string, error) {
	var v struct {
		Version string `json:"version"`
	}
	err := c.do(ctx, http.MethodGet, "/healthz", http.NoBody, &v)
	if ae, ok := errors.AsType[*answerError](err); ok && ae.code == codeNoAVX2 {
		return StateNoAVX2, "", nil
	}
	if err != nil {
		return StateNotRunning, "", err
	}
	return StateRunning, v.Version, nil
}

func (c *client) do(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://ocr"+path, body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ask image reader: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	switch {
	case err != nil:
		return fmt.Errorf("image reader's answer: %w", err)
	case len(answer) > maxAnswer:
		return errors.New("image reader's answer too long")
	case resp.StatusCode != http.StatusOK:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(answer, &e) // no code: the status says enough
		return &answerError{status: resp.StatusCode, code: e.Error}
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("image reader's answer: %w", err)
	}
	return nil
}
