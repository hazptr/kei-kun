package binding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	appEndpoint  = "https://discord.com/api/v10/applications/@me"
	repoURL      = "https://github.com/hazptr/kei-kun"
	checkTimeout = 5 * time.Second
	// maxAppBody caps the body read: the application object is a few KiB.
	maxAppBody = 64 << 10
	// maxSkew is how far Date may be from the local clock.
	maxSkew = 5 * time.Minute
)

// Answer is one application check's result.
type Answer struct {
	// Public is the application's bot_public.
	Public bool
	// Date is Discord's Date header: the answer's time on Discord's clock, whole seconds.
	Date time.Time
}

// AppCheck reads GET /applications/@me with the bot token on its own HTTP client: disgo's REST
// client returns no response headers, and the guard needs Date. Create it with NewAppCheck.
type AppCheck struct {
	client *http.Client
	url    string
	auth   string
	agent  string
	now    func() time.Time

	mu sync.Mutex
	// last is the last accepted answer's Date: Discord's clock doesn't go back.
	last time.Time
}

// NewAppCheck returns the check for the bot token, identifying as the bot's version.
func NewAppCheck(token, version string) *AppCheck {
	return &AppCheck{
		client: &http.Client{
			Timeout: checkTimeout,
			// Straight to Discord: no proxy from the environment, no redirects.
			Transport:     &http.Transport{ForceAttemptHTTP2: true, TLSHandshakeTimeout: checkTimeout, IdleConnTimeout: 90 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now:   time.Now,
		url:   appEndpoint,
		auth:  "Bot " + token,
		agent: "DiscordBot (" + repoURL + ", " + version + ")",
	}
}

// Check reads bot_public and the Date header. A transport failure, a non-2xx status (429 and
// redirects included), a body over 64 KiB, a missing bot_public, or a Date that may not be
// Discord's clock now is an error. Errors name the status or the transport failure, never the
// token or the request headers.
func (a *AppCheck) Check(ctx context.Context) (Answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, http.NoBody)
	if err != nil {
		return Answer{}, fmt.Errorf("application check: %w", err)
	}
	req.Header.Set("Authorization", a.auth)
	req.Header.Set("User-Agent", a.agent)
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := a.client.Do(req)
	if err != nil {
		return Answer{}, fmt.Errorf("application check: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Answer{}, fmt.Errorf("application check: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAppBody+1))
	if err != nil {
		return Answer{}, fmt.Errorf("application check: read body: %w", err)
	}
	if len(body) > maxAppBody {
		return Answer{}, errors.New("application check: body over 64 KiB")
	}
	var app struct {
		BotPublic *bool `json:"bot_public"`
	}
	if err = json.Unmarshal(body, &app); err != nil {
		return Answer{}, fmt.Errorf("application check: decode: %w", err)
	}
	if app.BotPublic == nil {
		return Answer{}, errors.New("application check: no bot_public")
	}
	date, err := a.date(resp.Header)
	if err != nil {
		return Answer{}, fmt.Errorf("application check: %w", err)
	}
	return Answer{Public: *app.BotPublic, Date: date}, nil
}

// date is the answer's Date if it is Discord's clock now: in the HTTP format, not from a cache
// (no Age), within maxSkew of the local clock, and not before the last accepted one.
func (a *AppCheck) date(h http.Header) (time.Time, error) {
	if _, ok := h["Age"]; ok {
		return time.Time{}, errors.New("cached answer")
	}
	date, err := time.Parse(http.TimeFormat, h.Get("Date"))
	if err != nil {
		return time.Time{}, fmt.Errorf("date: %w", err)
	}
	if skew := date.Sub(a.now()).Abs(); skew > maxSkew {
		return time.Time{}, fmt.Errorf("date %s off the local clock", skew.Round(time.Second))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if date.Before(a.last) {
		return time.Time{}, errors.New("date before the last answer's")
	}
	a.last = date
	return date, nil
}
