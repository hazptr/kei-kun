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
	"strings"
	"unicode"
)

// Limits of what the reader's answers may hold. It decodes strangers' files, so the bot trusts them no
// more than the files: a version or code that isn't one never reaches the health, logs or /status.
const (
	maxAnswer  = 256 << 10 // 200 lines are far less
	maxLines   = 200
	maxVersion = 64
)

// The reader's error codes (ocr/internal/server).
const (
	codeBusy        = "busy"
	codeNoAVX2      = "no_avx2"
	codeTooLarge    = "too_large"
	codeUnsupported = "unsupported"
	codeTimeout     = "timeout"
	codeInternal    = "internal"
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
	return Text{Lines: cleaned(t.Lines)}, nil
}

// cleaned is lines without control characters, the empty ones and those past maxLines.
func cleaned(lines []Line) []Line {
	var out []Line
	for _, l := range lines {
		l.Text = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, l.Text))
		if l.Text == "" {
			continue
		}
		if out = append(out, l); len(out) == maxLines {
			break
		}
	}
	return out
}

// version is v when it reads as one, else "".
func version(v string) string {
	const others = ".+_-"
	for _, r := range v {
		if (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && !strings.ContainsRune(others, r) {
			return ""
		}
	}
	if len(v) > maxVersion {
		return ""
	}
	return v
}

// errorCode is code when the reader has it, else "".
func errorCode(code string) string {
	switch code {
	case codeBusy, codeNoAVX2, codeTooLarge, codeUnsupported, codeTimeout, codeInternal:
		return code
	}
	return ""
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
	return StateRunning, version(v.Version), nil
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
		return &answerError{status: resp.StatusCode, code: errorCode(e.Error)}
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("image reader's answer: %w", err)
	}
	return nil
}
