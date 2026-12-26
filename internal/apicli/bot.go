package apicli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// ByHeader names the member a request over the socket acts as, by user ID (ADR 0043 §5).
const ByHeader = "Kei-Kun-By"

// Refused is an answer that is no success: the envelope's error.
type Refused struct {
	Status string
	webapi.ErrorBody
}

// Error is the message, and each field's.
func (r *Refused) Error() string {
	text := cmp.Or(r.Message, "the bot answered "+r.Status)
	for _, f := range r.Fields {
		if f.Field != "" {
			text += "\n" + kebab(f.Field) + ": " + f.Message
		}
	}
	if r.RequestID != "" {
		text += " Request " + r.RequestID + " in the log."
	}
	return strings.TrimPrefix(r.Code+": "+text, ": ")
}

// Limit is how long the client waits: longer than any route's own limit, which is the bot's to keep.
const Limit = 6 * time.Minute

// Bot is the running bot, reached by Client (clisock.Client).
type Bot struct {
	Client *http.Client
	By     string // the member to act as, by user ID; "": the bot
}

// Call sends a request to target with body, a form as it is, else as JSON (nil: none), and returns the answer. The
// error is a *Refused for an answer that refuses, and clisock.ErrNotRunning when no bot runs.
func (b Bot) Call(ctx context.Context, method, target string, body any) ([]byte, error) {
	var in io.Reader = http.NoBody
	kind := "application/json"
	if f, ok := body.(form); ok {
		in, kind = bytes.NewReader(f.data), f.kind
	} else if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("request: %w", err)
		}
		in = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://kei-kun"+target, in)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Content-Type", kind)
	if b.By != "" {
		req.Header.Set(ByHeader, b.By)
	}
	resp, err := b.Client.Do(req)
	if errors.Is(err, clisock.ErrNotRunning) {
		return nil, clisock.ErrNotRunning
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return nil, fmt.Errorf("no answer: %w", ue.Err) // without the made-up address
	}
	if err != nil {
		return nil, fmt.Errorf("no answer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("no whole answer: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var env webapi.Envelope
		_ = json.Unmarshal(out, &env) // without one, the status says enough
		return nil, &Refused{Status: resp.Status, ErrorBody: env.Error}
	}
	return out, nil
}
