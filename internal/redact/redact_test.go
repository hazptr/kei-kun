package redact_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/redact"
)

// Fake secrets. The token is joined at run time so its source isn't token-shaped (GitHub's push
// protection refuses those).
const (
	token        = "MTE0NTE0MTkxOTgxMDkzMTE0" + dot + "GaBcDe" + dot + "abcdefghijklmnopqrstuvwxyz012345"
	clientSecret = `s3cr3t/Client+"Value"&xyz`
	dot          = "."
)

func newLogger(w io.Writer, text bool, secrets ...string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelDebug}
	var h slog.Handler = slog.NewJSONHandler(w, opts)
	if text {
		h = slog.NewTextHandler(w, opts)
	}
	return slog.New(redact.NewHandler(h, secrets...))
}

type creds struct{ ID, Secret string }

type outer struct {
	Name  string
	Inner *creds
}

// hidden prints nothing of itself, but the JSON handler marshals its fields.
type hidden struct{ Value string }

func (hidden) String() string { return "hidden" }

// secretIn reports which of secrets, in any form the redactor replaces, out contains.
func secretIn(out string, secrets ...string) string {
	for _, s := range secrets {
		j, _ := json.Marshal(s)
		plain := strings.ReplaceAll(string(j[1:len(j)-1]), `\u0026`, "&")
		for _, f := range []string{s, url.QueryEscape(s), url.PathEscape(s), string(j[1 : len(j)-1]), plain} {
			if strings.Contains(out, f) {
				return f
			}
		}
	}
	return ""
}

func TestHandlerRedacts(t *testing.T) {
	t.Parallel()
	identify := `{"op":2,"d":{"token":"` + token + `","intents":1}}`
	cases := map[string]func(l *slog.Logger){
		"message":     func(l *slog.Logger) { l.Info("token is " + token) },
		"plain":       func(l *slog.Logger) { l.Info("m", slog.String("a", token), slog.String("b", clientSecret)) },
		"group":       func(l *slog.Logger) { l.Info("m", slog.Group("a", slog.Group("b", slog.String("s", clientSecret)))) },
		"with attrs":  func(l *slog.Logger) { l.With(slog.String("t", token)).Info("m") },
		"with group":  func(l *slog.Logger) { l.WithGroup("g").Info("m", slog.String("s", clientSecret)) },
		"json string": func(l *slog.Logger) { l.Debug("sending gateway message", slog.String("data", identify)) },
		"nested json": func(l *slog.Logger) {
			l.Debug("m", slog.String("data", fmt.Sprintf(`{"d":%q}`, identify)))
		},
		"json escaped":   func(l *slog.Logger) { l.Info("m", slog.String("body", `{"x":"s3cr3t/Client+\"Value\"&xyz"}`)) },
		"percent":        func(l *slog.Logger) { l.Info("m", slog.String("url", "https://x/?s="+url.QueryEscape(clientSecret))) },
		"error":          func(l *slog.Logger) { l.Error("m", slog.Any("err", errors.New("bad secret "+clientSecret))) },
		"struct":         func(l *slog.Logger) { l.Info("m", slog.Any("c", creds{ID: "1", Secret: clientSecret})) },
		"nested pointer": func(l *slog.Logger) { l.Info("m", slog.Any("o", outer{"n", &creds{"1", token}})) },
		"stringer":       func(l *slog.Logger) { l.Info("m", slog.Any("h", hidden{token})) },
		"map":            func(l *slog.Logger) { l.Info("m", slog.Any("m", map[string]any{"token": token})) },
		"bytes":          func(l *slog.Logger) { l.Info("m", slog.Any("b", []byte(identify))) },
	}
	for name, logf := range cases {
		for _, text := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/text=%v", name, text), func(t *testing.T) {
				t.Parallel()
				var buf bytes.Buffer
				logf(newLogger(&buf, text, token, clientSecret, "short"))
				out := buf.String()
				if f := secretIn(out, token, clientSecret); f != "" {
					t.Fatalf("secret %q in log: %s", f, out)
				}
				if !strings.Contains(out, redact.Mask) {
					t.Errorf("no mask in log: %s", out)
				}
			})
		}
	}
}

// TestHandlerPatterns covers secrets that were not passed in.
func TestHandlerPatterns(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ in, secret string }{
		"json token":     {`{"token":"interaction-tok-123"}`, "interaction-tok-123"},
		"escaped quote":  {`{"token":"ab\"cd-ef","x":1}`, "cd-ef"},
		"escaped json":   {`{\"access_token\":\"abc123\"}`, "abc123"},
		"nested escaped": {`{\"token\":\"ab\\\"cd-ef\",\"x\":1}`, "cd-ef"},
		"client_secret":  {`{"client_secret": "zz9"}`, "zz9"},
		"key colon":      {"{ID:1 Secret:hunter2xx}", "hunter2xx"},
		"key equals":     {"password=hunter2xx&x=1", "hunter2xx"},
		"map form":       {"map[token:abc123xyz]", "abc123xyz"},
		"bucket hash": {
			"POST+/interactions/{interaction.id}/{interaction.token}/callback+interaction.token=aW50ZXJhY3Rpb24",
			"aW50ZXJhY3Rpb24",
		},
		"bot header":   {"Authorization: Bot AAAAAAAAAAAAAAAAAAAAAAAA.BBBBBB", "AAAAAAAAAAAAAAAAAAAAAAAA"},
		"bearer":       {"Bearer abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz"},
		"basic":        {"Basic dXNlcjpwYXNzd29yZA==", "dXNlcjpwYXNzd29yZA"},
		"interaction":  {"https://discord.com/api/v10/interactions/123/aW50ZXJhY3Rpb24/callback", "aW50ZXJhY3Rpb24"},
		"webhook":      {"https://discord.com/api/v10/webhooks/123/aW50ZXJhY3Rpb24/messages/@original", "aW50ZXJhY3Rpb24"},
		"fine-grained": {"sent github" + "_pat_" + "11ABCDEFG0123456789_abcdefghij", "11ABCDEFG0123456789_abcdefghij"},
		"classic":      {`body "ghp` + "_" + `abcdefghijklmnopqrstuvwxyz0123456789"`, "abcdefghijklmnopqrstuvwxyz0123456789"},
		"app token":    {"ghs" + "_" + "16C7e42F292c6912E7710c838347Ae178B4a", "16C7e42F292c6912E7710c838347Ae178B4a"},
		"token shape": {
			"x OTk5OTk5OTk5OTk5OTk5OTk5OQ" + dot + "GxYzAb" + dot + "0123456789abcdefghijklmnopqrstu y",
			"OTk5OTk5OTk5OTk5OTk5OTk5OQ",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			slog.New(redact.NewHandler(slog.NewTextHandler(&buf, nil))).Info("m", slog.String("v", c.in))
			if strings.Contains(buf.String(), c.secret) {
				t.Errorf("secret in log: %s", buf.String())
			}
		})
	}
}

// TestHandlerKeeps checks values without secrets pass unchanged, in their own kind, and that a
// configured secret shorter than MinSecret is not replaced by value.
func TestHandlerKeeps(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	newLogger(&buf, false, "abc1234").Debug("sending gateway message",
		slog.String("data", `{"op":1,"d":42}`), slog.Int("op", 2), slog.Any("c", creds{ID: "1"}),
		slog.String("s", "abc1234"), slog.String("prose", "Bot added to the server"))
	want := `"msg":"sending gateway message","data":"{\"op\":1,\"d\":42}","op":2,"c":{"ID":"1","Secret":""},` +
		`"s":"abc1234","prose":"Bot added to the server"}`
	if !strings.HasSuffix(strings.TrimSpace(buf.String()), want) {
		t.Errorf("got %s, want suffix %s", buf.String(), want)
	}
}

// lockedBuffer is a log destination shared with disgo's goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRESTInteractionToken runs a real disgo REST client at debug: neither the request log nor
// the rate limiter's bucket cleanup ("cleaning up bucket", whose hash carries
// interaction.token=…) shows the interaction token, which no one configured.
func TestRESTInteractionToken(t *testing.T) {
	t.Parallel()
	const itoken = "aW50ZXJhY3Rpb246MTIzNDU2Nzg5OnNlY3JldA"
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case got <- r.URL.Path:
		default:
		}
		// disgo drops only a bucket whose reset it knows.
		w.Header().Set("X-RateLimit-Bucket", "b")
		w.Header().Set("X-RateLimit-Reset-After", "0")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	var buf lockedBuffer
	log := newLogger(&buf, false, token)
	client := rest.NewClient(token, rest.WithLogger(log), rest.WithURL(srv.URL),
		rest.WithRateLimiterConfigOpts(rest.WithRateLimiterLogger(log), rest.WithCleanupInterval(10*time.Millisecond)))
	err := rest.New(client).CreateInteractionResponse(123, itoken,
		discord.InteractionResponse{Type: discord.InteractionResponseTypeDeferredCreateMessage})
	if err != nil {
		t.Fatalf("create interaction response: %v", err)
	}
	if p := <-got; !strings.Contains(p, itoken) {
		t.Fatalf("request path %q without the interaction token", p)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(buf.String(), "cleaning up bucket"); {
		if time.Now().After(deadline) {
			t.Fatalf("no bucket cleanup in log:\n%s", buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	out := buf.String()
	if strings.Contains(out, itoken) || strings.Contains(out, token) {
		t.Fatalf("token in log:\n%s", out)
	}
	if !strings.Contains(out, "interaction.token="+redact.Mask) || !strings.Contains(out, "/123/"+redact.Mask+"/callback") {
		t.Errorf("no redacted bucket hash or endpoint in log:\n%s", out)
	}
}

// BenchmarkHandlerLargePayload logs a 1.5 MB gateway payload (a large GUILD_CREATE) at debug:
// plain, as members are, and dense, every member carrying what the rules look for (dots, Bot,
// a token key and an interaction path).
func BenchmarkHandlerLargePayload(b *testing.B) {
	member := `{"user":{"id":"349436576037732353","username":"some.one","global_name":"Some One",` +
		`"avatar":"https://cdn.example/a.png"},"roles":["1","2"],"joined_at":"2024-01-01T00:00:00.000Z"},`
	for name, extra := range map[string]string{
		"plain": "",
		"dense": `{"note":"Bot fan, see /interactions/1/x and tokens: 3","token":"zz"},`,
	} {
		var sb strings.Builder
		sb.WriteString(`{"op":0,"t":"GUILD_CREATE","d":{"members":[`)
		for sb.Len() < 1500*1024 {
			sb.WriteString(member + extra)
		}
		sb.WriteString(`{}]}}`)
		data := sb.String()
		b.Run(name, func(b *testing.B) {
			log := newLogger(io.Discard, false, token, clientSecret)
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				log.Debug("received gateway message", slog.String("data", data))
			}
		})
	}
}
