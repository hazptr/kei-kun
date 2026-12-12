package dashboard

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Defaults of the process configuration (ADR 0006 §10).
const (
	DefaultListen = "127.0.0.1:8080"
	DefaultWebDir = "/web"
)

// Config is the dashboard's process configuration. The zero Config is off.
type Config struct {
	// BaseURL is the public origin, "https://host[:port]" or "http://" on loopback, normalised
	// (lower-case host, no default port, no trailing slash); "" when the dashboard is off. It
	// gives the redirect URI, cookie security, HSTS and the host check.
	BaseURL string
	// Listen is the address the server listens on, host:port.
	Listen string
	// WebDir is the directory with the built SPA, an absolute path.
	WebDir string

	secure       bool       // https
	host         string     // BaseURL's host[:port], as the Host header must name it
	clientSecret string     // the application's OAuth2 client secret; never logged or printed
	proxies      proxyTrust // who may name the client, and in which header
}

// String describes c without the client secret, so printing or logging a Config never shows it.
func (c Config) String() string {
	return fmt.Sprintf("{BaseURL:%s Listen:%s WebDir:%s TrustedProxies:%s}", c.BaseURL, c.Listen, c.WebDir, c.proxies)
}

// On reports whether the dashboard runs.
func (c Config) On() bool { return c.BaseURL != "" }

// backoffOn reports whether the sign-in failure backoff runs: not with an https base URL and no
// trusted proxies. The server speaks plain HTTP, so https means a proxy in front, and without
// trusting it every client would share its address and one client's failures block them all.
func (c Config) backoffOn() bool { return !c.secure || len(c.proxies.trusted) > 0 }

// scheme is the base URL's scheme.
func (c Config) scheme() string {
	if c.secure {
		return "https"
	}
	return "http"
}

// Vars are the dashboard's variables as the environment holds them.
type Vars struct {
	BaseURL        string // DASHBOARD_BASE_URL
	Listen         string // DASHBOARD_LISTEN
	WebDir         string // DASHBOARD_WEB_DIR
	ClientSecret   string // DASHBOARD_CLIENT_SECRET, untrimmed
	TrustedProxies string // DASHBOARD_TRUSTED_PROXIES
	RealIPHeader   string // DASHBOARD_REAL_IP_HEADER, untrimmed
}

// ParseConfig validates the dashboard's variables: an empty BaseURL is off and the others are
// then ignored; empty Listen, WebDir and RealIPHeader take the defaults, empty TrustedProxies
// trusts nobody; the client secret is required, untrimmed (surrounding whitespace is an error);
// a RealIPHeader of only whitespace is an error. Every problem is reported, each naming its
// variable; none quotes a value.
func ParseConfig(v Vars) (Config, error) {
	if v.BaseURL == "" {
		return Config{}, nil
	}
	c := Config{Listen: v.Listen, WebDir: v.WebDir, clientSecret: v.ClientSecret}
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.WebDir == "" {
		c.WebDir = DefaultWebDir
	}
	var errs []error
	u, err := parseBaseURL(v.BaseURL)
	if err != nil {
		errs = append(errs, fmt.Errorf("DASHBOARD_BASE_URL: %w", err))
	} else {
		c.secure = u.Scheme == "https"
		c.host = u.Host
		c.BaseURL = u.Scheme + "://" + u.Host
	}
	if err = checkListen(c.Listen); err != nil {
		errs = append(errs, fmt.Errorf("DASHBOARD_LISTEN: %w", err))
	}
	if !filepath.IsAbs(c.WebDir) {
		errs = append(errs, errors.New("DASHBOARD_WEB_DIR: want an absolute path"))
	}
	c.WebDir = filepath.Clean(c.WebDir)
	switch {
	case strings.TrimSpace(c.clientSecret) == "":
		errs = append(errs, errors.New("DASHBOARD_CLIENT_SECRET is required when the dashboard is on"))
	case strings.TrimSpace(c.clientSecret) != c.clientSecret:
		errs = append(errs, errors.New("DASHBOARD_CLIENT_SECRET: surrounding whitespace"))
	}
	if c.proxies.trusted, err = parseTrustedProxies(v.TrustedProxies); err != nil {
		errs = append(errs, fmt.Errorf("DASHBOARD_TRUSTED_PROXIES: %w", err))
	}
	if c.proxies.header, err = parseRealIPHeader(v.RealIPHeader); err != nil {
		errs = append(errs, fmt.Errorf("DASHBOARD_REAL_IP_HEADER: %w", err))
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return c, nil
}

// parseBaseURL accepts an origin: https with any host, http only on loopback, no user info,
// path (beyond "/"), query or fragment. The host is lower-cased and a default port dropped.
func parseBaseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, errors.New("not a URL") // url.Parse's error quotes the value
	}
	if err := checkOrigin(u, s); err != nil {
		return nil, err
	}
	if p := u.Port(); p != "" || strings.HasSuffix(u.Host, ":") {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("port %q out of range", p)
		}
	}
	u.Host = canonicalHost(u.Scheme, u.Host)
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return nil, errors.New("http only on localhost, 127.0.0.1 or [::1]; use https")
	}
	return u, nil
}

// checkOrigin refuses what a base URL may not have beyond scheme, host and port.
func checkOrigin(u *url.URL, raw string) error {
	switch {
	case u.Scheme != "https" && u.Scheme != "http":
		return errors.New("want https://host[:port], or http:// on localhost, 127.0.0.1 or [::1]")
	case u.Opaque != "" || u.Host == "" || u.Hostname() == "":
		return errors.New("no host")
	case u.User != nil:
		return errors.New("user info not allowed")
	case u.Path != "" && u.Path != "/", u.RawPath != "":
		return errors.New("path not allowed; give the origin only")
	case u.RawQuery != "" || u.ForceQuery:
		return errors.New("query not allowed")
	case u.Fragment != "" || strings.Contains(raw, "#"):
		return errors.New("fragment not allowed")
	}
	return nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// canonicalHost lower-cases hostport and drops the scheme's default port, so a Host header and
// the base URL compare equal however the port is written. A host without a port (including a
// bracketed IPv6 address) is kept as it is.
func canonicalHost(scheme, hostport string) string {
	hp := strings.ToLower(hostport)
	host, port, err := net.SplitHostPort(hp)
	if err != nil {
		return hp
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	return net.JoinHostPort(host, port)
}

func checkListen(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("want host:port") // SplitHostPort's error quotes the value
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("port %q out of range", port)
	}
	return nil
}
