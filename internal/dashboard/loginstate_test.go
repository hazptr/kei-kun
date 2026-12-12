package dashboard

import (
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestSafeNext: the cases of ADR 0006 §6.
func TestSafeNext(t *testing.T) {
	t.Parallel()
	kept := []string{"/", "/m/settings", "/m/settings?group=antispam", "/m/cases/42"}
	for _, in := range kept {
		if got := safeNext(in); got != in {
			t.Errorf("safeNext(%q) = %q, want it kept", in, got)
		}
	}
	replaced := []string{
		"", "settings", " /m", "//evil.example", `/\evil.example`, `/\/evil.example`, `\\evil.example`,
		"/%0d%0aSet-Cookie:x", "/m\tx", "https://evil.example", "http:/evil.example", "javascript:alert(1)",
		"/api/me", "/api", "/auth/login", "/auth", "/%2e%2e/api/me", "/m/../api/me",
		"/" + strings.Repeat("a", 2048),
		"/.//evil.example", "/..//evil.example", "/%2Fevil.example", "/m/./x", "/m//x", "/m/x/..",
		"/" + strings.Repeat("é", 700), // 1401 bytes in, 4201 once re-encoded
	}
	for _, in := range replaced {
		if got := safeNext(in); got != "/" {
			t.Errorf("safeNext(%q) = %q, want /", in, got)
		}
	}
	for in, want := range map[string]string{
		"/m#x":                          "/m",
		"/" + strings.Repeat("a", 2047): "/" + strings.Repeat("a", 2047),
		"/m x?q=a b":                    "/m%20x?q=a+b",
		"/m/settings?":                  "/m/settings",
		"/m?b=2&a=1":                    "/m?a=1&b=2",
		"/?signin=denied":               "/",
		"/m/settings?signin=x&group=a":  "/m/settings?group=a",
		"/m/settings/":                  "/m/settings/",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLoginSeal: the login state round-trips; a tampered, expired or another process's
// cookie doesn't open.
func TestLoginSeal(t *testing.T) {
	t.Parallel()
	s, err := newSealer()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	in := loginState{State: "st", Verifier: "ver", Next: "/m/settings", Expires: now.Add(loginLifetime).Unix()}
	v, err := s.seal(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(v, "ver") || strings.Contains(v, "settings") {
		t.Errorf("sealed value readable: %s", v)
	}
	if got, ok := s.open(v, now); !ok || got != in {
		t.Errorf("open = %+v %t, want %+v", got, ok, in)
	}
	if _, ok := s.open(v, now.Add(loginLifetime)); ok {
		t.Error("opened at its expiry")
	}
	if _, ok := s.open(v, now.Add(loginLifetime-time.Second)); !ok {
		t.Error("didn't open a second before its expiry")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(v)
	for i := range raw {
		b := append([]byte(nil), raw...)
		b[i] ^= 1
		if _, ok := s.open(base64.RawURLEncoding.EncodeToString(b), now); ok {
			t.Fatalf("opened with byte %d flipped", i)
		}
	}
	for _, bad := range []string{"", "!!", v[:len(v)/2], v + "A"} {
		if _, ok := s.open(bad, now); ok {
			t.Errorf("opened %q", bad)
		}
	}
	other, err := newSealer()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := other.open(v, now); ok {
		t.Error("another process's key opened it")
	}
}

// TestLoginCookieSize: at the longest next, the login cookie's Set-Cookie stays under the
// 4096 bytes browsers keep.
func TestLoginCookieSize(t *testing.T) {
	t.Parallel()
	s, err := newSealer()
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseConfig(Vars{BaseURL: "https://dash.example", ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{
		"/" + strings.Repeat("a", maxNext-1),
		"/m?q=" + strings.Repeat("%22%3C", (maxNext-6)/6), // escapes that encode back as they are
	} {
		n := safeNext(next)
		if len(n) < maxNext-8 {
			t.Fatalf("next not kept near the limit: %d bytes", len(n))
		}
		v, err := s.seal(loginState{State: strings.Repeat("s", 43), Verifier: strings.Repeat("v", 43), Next: n, Expires: 1 << 40})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(c.cookie(loginCookie, v, loginLifetime).String()); got >= 4096 {
			t.Errorf("Set-Cookie is %d bytes for a %d-byte next", got, len(n))
		}
	}
}

// TestExchangeCap: 30 token exchanges a minute across all users, in a fixed window on the
// dashboard's clock.
func TestExchangeCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := &Dashboard{now: func() time.Time { return now }}
	for i := range exchangeCap {
		if !d.takeExchange() {
			t.Fatalf("exchange %d refused", i+1)
		}
	}
	if d.takeExchange() {
		t.Fatal("exchange 31 allowed")
	}
	now = now.Add(limitWindow - time.Second)
	if d.takeExchange() {
		t.Fatal("allowed before the window ended")
	}
	now = now.Add(time.Second)
	if !d.takeExchange() {
		t.Fatal("refused in a new window")
	}
	now = now.Add(-time.Hour) // the clock stepped back: a new window
	if !d.takeExchange() {
		t.Fatal("refused after the clock stepped back")
	}
}

// TestExchangeCapConcurrent: concurrent callbacks never take more than the cap.
func TestExchangeCapConcurrent(t *testing.T) {
	t.Parallel()
	d := &Dashboard{now: time.Now}
	var wg sync.WaitGroup
	var taken atomic.Int32
	for range 4 * exchangeCap {
		wg.Go(func() {
			if d.takeExchange() {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if n := taken.Load(); n != exchangeCap {
		t.Errorf("%d exchanges taken, want %d", n, exchangeCap)
	}
}

// TestLoginLimits: 10 sign-in starts a minute per client address and 60 overall.
func TestLoginLimits(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := &Dashboard{now: func() time.Time { return now }, loginsByAddr: map[string]int{}}
	for i := range loginCapPerIP {
		if !d.takeLogin("192.0.2.1") {
			t.Fatalf("start %d refused", i+1)
		}
	}
	if d.takeLogin("192.0.2.1") {
		t.Fatal("11th start from one address allowed")
	}
	n := loginCapPerIP
	for i := 0; n < loginCap; i++ {
		if !d.takeLogin(fmt.Sprintf("198.51.100.%d", i/loginCapPerIP)) {
			t.Fatalf("start %d refused", n+1)
		}
		n++
	}
	if d.takeLogin("203.0.113.9") {
		t.Fatal("start past the global limit allowed")
	}
	now = now.Add(limitWindow)
	if !d.takeLogin("192.0.2.1") || len(d.loginsByAddr) != 1 {
		t.Fatalf("new window: refused, or %d addresses kept", len(d.loginsByAddr))
	}
}

// TestUsedStates: a state is used once; expired ones are pruned.
func TestUsedStates(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := &Dashboard{now: func() time.Time { return now }, usedStates: map[string]time.Time{}}
	ls := loginState{State: "a", Expires: now.Add(loginLifetime).Unix()}
	if !d.useState(ls) || d.useState(ls) {
		t.Fatal("want the first use allowed and the second refused")
	}
	for i := range pruneUsedAt {
		d.useState(loginState{State: fmt.Sprint("x", i), Expires: now.Add(time.Minute).Unix()})
	}
	now = now.Add(2 * time.Minute)
	d.useState(loginState{State: "b", Expires: now.Add(loginLifetime).Unix()})
	if len(d.usedStates) > 3 {
		t.Errorf("%d used states kept, want the expired ones pruned", len(d.usedStates))
	}
	if d.useState(ls) {
		t.Error("a pruned but live state reused")
	}
}
