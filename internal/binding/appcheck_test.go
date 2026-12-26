package binding_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/logtest"
)

const testToken = "MTIz.secret-token-part.xyz"

// discordDate is a Date header value; the checks' local clock reads discordTime.
const discordDate = "Tue, 04 Mar 2031 05:06:07 GMT"

func discordTime() time.Time { return time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC) }

// serve answers every request with status, body and the Date header (none when date is "").
func serve(tb testing.TB, status int, body, date string, seen func(*http.Request)) string {
	tb.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			seen(r)
		}
		if date == "" {
			w.Header()["Date"] = nil // suppresses the server's own
		} else {
			w.Header().Set("Date", date)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body)) // the client's reading is under test
	}))
	tb.Cleanup(srv.Close)
	return srv.URL
}

// refusedURL is an http URL on a loopback port held bound but not listening for tb's lifetime:
// connections to it are refused, and no other listener can take the port over (as one can a
// closed server's).
func refusedURL(tb testing.TB) string {
	tb.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = syscall.Close(fd) })
	if err = syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		tb.Fatal(err)
	}
	sa, err := syscall.Getsockname(fd)
	in4, ok := sa.(*syscall.SockaddrInet4)
	if err != nil || !ok {
		tb.Fatalf("bound address %v: %v", sa, err)
	}
	return "http://127.0.0.1:" + strconv.Itoa(in4.Port)
}

func newCheck(url string) *binding.AppCheck {
	a := binding.NewAppCheck(testToken, "v1.2.3")
	binding.SetURL(a, url)
	binding.SetClock(a, discordTime)
	return a
}

// TestAppCheck: the request carries the bot token and the DiscordBot User-Agent; the answer is
// bot_public and Discord's Date.
func TestAppCheck(t *testing.T) {
	t.Parallel()
	var got *http.Request
	url := serve(t, http.StatusOK, `{"id":"1","bot_public":false}`, discordDate, func(r *http.Request) { got = r })
	a, err := newCheck(url).Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if a.Public || !a.Date.Equal(time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)) {
		t.Errorf("answer = %+v", a)
	}
	if ua := got.Header.Get("User-Agent"); ua != "DiscordBot (https://github.com/hazptr/kei-kun, v1.2.3)" {
		t.Errorf("User-Agent = %q", ua)
	}
	if auth := got.Header.Get("Authorization"); auth != "Bot "+testToken || got.Method != http.MethodGet {
		t.Errorf("%s with Authorization %q", got.Method, auth)
	}
	if cc := got.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q", cc)
	}
	url = serve(t, http.StatusOK, `{"bot_public":true}`, discordDate, nil)
	if a, err := newCheck(url).Check(t.Context()); err != nil || !a.Public {
		t.Errorf("public answer = %+v, %v", a, err)
	}
}

// TestAppCheckFails: each failure is an error naming the status or the cause, never the token.
func TestAppCheckFails(t *testing.T) {
	t.Parallel()
	echo := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(r.Header.Get("Authorization"))) // the client's reading is under test
	}
	echoSrv := httptest.NewServer(http.HandlerFunc(echo))
	t.Cleanup(echoSrv.Close)
	aged := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", discordDate)
		w.Header().Set("Age", "30")
		_, _ = w.Write([]byte(`{"bot_public":false}`)) // the client's reading is under test
	}))
	t.Cleanup(aged.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/moved", http.StatusFound)
	}))
	t.Cleanup(redirect.Close)
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "429", url: serve(t, http.StatusTooManyRequests, `{"retry_after":1}`, discordDate, nil), want: "status 429"},
		{name: "401 echoing the token", url: echoSrv.URL, want: "status 401"},
		{name: "no Date", url: serve(t, http.StatusOK, `{"bot_public":false}`, "", nil), want: "date"},
		{name: "bad Date", url: serve(t, http.StatusOK, `{"bot_public":false}`, "yesterday", nil), want: "date"},
		{name: "no bot_public", url: serve(t, http.StatusOK, `{"id":"1"}`, discordDate, nil), want: "no bot_public"},
		{name: "body over 64 KiB", url: serve(t, http.StatusOK, `{"bot_public":false,"x":"`+strings.Repeat("a", 64<<10)+`"}`, discordDate, nil), want: "over 64 KiB"},
		{name: "transport", url: refusedURL(t), want: "connect"},
		{name: "Date not in the HTTP format", url: serve(t, http.StatusOK, `{"bot_public":false}`, "Tuesday, 04-Mar-31 05:06:07 GMT", nil), want: "date"},
		{name: "Date 6 min ahead", url: serve(t, http.StatusOK, `{"bot_public":false}`, "Tue, 04 Mar 2031 05:12:07 GMT", nil), want: "off the local clock"},
		{name: "Date 6 min behind", url: serve(t, http.StatusOK, `{"bot_public":false}`, "Tue, 04 Mar 2031 05:00:07 GMT", nil), want: "off the local clock"},
		{name: "cached answer", url: aged.URL, want: "cached answer"},
		{name: "redirect", url: redirect.URL, want: "status 302"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := newCheck(tt.url).Check(t.Context())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Check = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "secret-token-part") || strings.Contains(err.Error(), "Authorization") {
				t.Errorf("error holds the token or headers: %v", err)
			}
		})
	}
}

// TestGuardLogsNoToken: the guard's records of a failed check hold no token.
func TestGuardLogsNoToken(t *testing.T) {
	t.Parallel()
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(r.Header.Get("Authorization"))) // the client's reading is under test
	}))
	t.Cleanup(echo.Close)
	e := newEnv(t, 0)
	l := &logtest.Log{}
	g, err := binding.NewGuard(binding.GuardDeps{
		Log: slog.New(l), Store: e.store, Check: newCheck(echo.URL),
		Rest: e.rest, Caches: e.caches, Members: e.chunk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if binding.Refresh(t.Context(), g) {
		t.Error("Refresh answered")
	}
	if logged(l, "binding: application check failed") != 1 || logged(l, "secret-token-part") != 0 {
		t.Errorf("logs = %q", l.All())
	}
}

// TestAppCheckDateOrder: a Date within 5 min is accepted; one before the last accepted answer's
// is refused.
func TestAppCheckDateOrder(t *testing.T) {
	t.Parallel()
	dates := []string{"Tue, 04 Mar 2031 05:10:00 GMT", "Tue, 04 Mar 2031 05:09:59 GMT", "Tue, 04 Mar 2031 05:10:00 GMT"}
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", dates[n])
		n++
		_, _ = w.Write([]byte(`{"bot_public":false}`)) // the client's reading is under test
	}))
	t.Cleanup(srv.Close)
	a := newCheck(srv.URL)
	if _, err := a.Check(t.Context()); err != nil {
		t.Fatalf("Date 4 min ahead: %v", err)
	}
	if _, err := a.Check(t.Context()); err == nil || !strings.Contains(err.Error(), "before the last") {
		t.Errorf("earlier Date = %v", err)
	}
	if _, err := a.Check(t.Context()); err != nil {
		t.Errorf("same Date again: %v", err)
	}
}
