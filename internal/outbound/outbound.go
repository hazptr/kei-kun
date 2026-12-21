// Package outbound builds the HTTP clients the bot fetches from the web with (ADR 0022 §8): https
// only, no user info, no proxy, the transport's own decompression off, and every dialled address
// checked by an addrfilter.Filter. Each caller chooses its hosts, its port rule, its filter, how it
// dials and how it treats redirects; Read caps a body by its decompressed size. A leaf over
// addrfilter and httpbody.
package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/httpbody"
)

const (
	// httpsPort is the only port dialled with Port443.
	httpsPort = 443
	// addrDialTimeout bounds one address's connect with ResolveFirst, so one unreachable
	// address doesn't use up the request.
	addrDialTimeout = 5 * time.Second
)

// The errors a client and Read return besides the filter's addrfilter.ErrRefused, the dial's
// and the caller's context's. Their texts are fixed: a raw net error names local addresses.
var (
	// ErrURL is a request that isn't https, carries user info, names a host outside Hosts, or
	// a port other than 443 with Port443.
	ErrURL = errors.New("url not allowed")
	// ErrRedirect is a redirect refused: every one when Options.CheckRedirect is nil.
	ErrRedirect = errors.New("redirect refused")
	// ErrTooLarge is a body over Read's cap, by its Content-Length or its decompressed bytes.
	ErrTooLarge = errors.New("body too large")
	// ErrEncoding is a Content-Encoding Read doesn't take: any for a plain body, anything but
	// one gzip for a gzip-allowed one.
	ErrEncoding = errors.New("bad content encoding")
)

// Options choose a client's rules (ADR 0022 §8's table).
type Options struct {
	// Hosts are the hosts a request may name, checked on every request, redirects included;
	// nil allows any host.
	Hosts []string
	// Port443 refuses any port but 443, in the URL and again at the socket.
	Port443 bool
	// Filter judges every address dialled; build it with addrfilter.New.
	Filter addrfilter.Filter
	// ResolveFirst resolves the host itself, filters every address, dials the IPv4 ones first,
	// each with its own 5 s connect limit, and checks again at the socket (modlog's dialer).
	// Off, the dialer resolves and the filter checks at the socket only (extindex's).
	ResolveFirst bool
	// CheckRedirect is the http.Client's; nil refuses every redirect with ErrRedirect.
	CheckRedirect func(req *http.Request, via []*http.Request) error
	// Hooks replace parts of the network for tests; the zero value in production.
	Hooks Hooks
}

// Hooks replace parts of a client's network, for tests only.
type Hooks struct {
	// TLS is the TLS configuration; nil is the system roots, TLS 1.2 at least.
	TLS *tls.Config
	// Resolve replaces the system resolver (ResolveFirst only).
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Dial replaces the socket dial of an address the filter passed (ResolveFirst only).
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Control replaces the socket check (the port rule and the filter).
	Control func(network, address string, c syscall.RawConn) error
}

// NewClient returns the client for o: no proxy, no cookies, the transport's decompression off
// (callers read bodies with Read or httpbody), HTTP/2 when the server offers it.
func NewClient(o Options) *http.Client {
	tlsConf := o.Hooks.TLS
	if tlsConf == nil {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	control := o.SocketCheck()
	dial := (&net.Dialer{Control: control}).DialContext
	if o.ResolveFirst {
		dial = resolvingDialer(o, control).DialContext
	}
	check := o.CheckRedirect
	if check == nil {
		check = func(*http.Request, []*http.Request) error { return ErrRedirect }
	}
	return &http.Client{
		Transport: &guard{
			hosts: o.Hosts, port443: o.Port443,
			next: &http.Transport{
				Proxy:               nil,
				DialContext:         dial,
				TLSClientConfig:     tlsConf,
				ForceAttemptHTTP2:   true,
				DisableCompression:  true,
				TLSHandshakeTimeout: 10 * time.Second,
				MaxIdleConns:        10,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		CheckRedirect: check,
	}
}

// guard checks each request's URL, redirects included (each goes through RoundTrip), before the
// transport sees it.
type guard struct {
	hosts   []string
	port443 bool
	next    *http.Transport
}

// RoundTrip refuses a URL the options don't allow with ErrURL, else sends req.
func (g *guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := g.check(req); err != nil {
		if req.Body != nil {
			_ = req.Body.Close() // RoundTrip must close the body, even on an error
		}
		return nil, err
	}
	return g.next.RoundTrip(req) //nolint:wrapcheck // http.Client wraps it in a *url.Error
}

// CloseIdleConnections closes the transport's idle connections (http.Client calls it).
func (g *guard) CloseIdleConnections() { g.next.CloseIdleConnections() }

func (g *guard) check(req *http.Request) error {
	u := req.URL
	if u == nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return ErrURL
	}
	if g.port443 && u.Port() != "" && u.Port() != strconv.Itoa(httpsPort) {
		return ErrURL
	}
	if g.hosts != nil && !slices.Contains(g.hosts, strings.ToLower(u.Hostname())) {
		return ErrURL
	}
	return nil
}

// SocketCheck is the Control hook the client's dialer carries: Hooks.Control when set, else the
// port rule and the filter on the address the kernel is about to dial. Exported so a caller can
// test its own options at the socket.
func (o Options) SocketCheck() func(network, address string, c syscall.RawConn) error {
	if o.Hooks.Control != nil {
		return o.Hooks.Control
	}
	return socketControl(o.Filter, o.Port443)
}

// socketControl is the dialer's Control hook: the port rule, then f on the address the kernel
// is about to dial, whatever resolved it.
func socketControl(f addrfilter.Filter, port443 bool) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		if port443 {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || ap.Port() != httpsPort {
				return fmt.Errorf("%w: %s", addrfilter.ErrRefused, address)
			}
		}
		if err := f.Control(network, address, c); err != nil {
			return fmt.Errorf("dial: %w", err)
		}
		return nil
	}
}

// resolvingDialer is ResolveFirst's dialer over o's hooks, the system's where unset.
func resolvingDialer(o Options, control func(network, address string, c syscall.RawConn) error) dialer {
	d := dialer{lookup: o.Hooks.Resolve, filter: o.Filter, dial: o.Hooks.Dial, port443: o.Port443}
	if d.lookup == nil {
		r := &net.Resolver{}
		d.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			ips, err := r.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("look up %s: %w", host, err)
			}
			return ips, nil
		}
	}
	if d.dial == nil {
		d.dial = (&net.Dialer{Timeout: addrDialTimeout, Control: control}).DialContext
	}
	return d
}

// dialer resolves the host itself and dials only addresses the filter passes, each through a
// dial that checks again at the socket (Control), so neither a resolver answer nor a changed one
// gets a refused address dialled.
type dialer struct {
	lookup  func(ctx context.Context, host string) ([]netip.Addr, error)
	filter  addrfilter.Filter
	dial    func(ctx context.Context, network, address string) (net.Conn, error)
	port443 bool
}

// DialContext dials address ("host:port") on the first resolved address the filter passes.
func (d dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	port, perr := strconv.ParseUint(portText, 10, 16)
	if err != nil || perr != nil || (d.port443 && port != httpsPort) {
		return nil, fmt.Errorf("%w: %s", addrfilter.ErrRefused, address)
	}
	ips, err := d.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	refused := []error{fmt.Errorf("%w: %s has no address", addrfilter.ErrRefused, host)}
	var dialErrs []error
	for _, ip := range ipv4First(ips) {
		if err := d.filter.Check(ip); err != nil {
			refused = append(refused, err)
			continue
		}
		c, err := d.dial(ctx, network, netip.AddrPortFrom(ip.WithZone(""), uint16(port)).String())
		if err == nil {
			return c, nil
		}
		dialErrs = append(dialErrs, err)
	}
	// A refusal is the answer only when no address passed: a real connect failure (a reset,
	// retried by a caller) mustn't read as one.
	if len(dialErrs) > 0 {
		return nil, errors.Join(dialErrs...)
	}
	if len(refused) > 1 {
		refused = refused[1:]
	}
	return nil, errors.Join(refused...)
}

// ipv4First is ips unmapped, IPv4 before IPv6, so a host whose IPv6 route is unreachable still
// connects within the request. The resolver answers a hosts-file entry IPv4-mapped; dialled, it
// is the IPv4 address, which is what the filter judges here and Control again at the socket.
func ipv4First(ips []netip.Addr) []netip.Addr {
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if ip.Unmap().Is4() {
			out = append(out, ip.Unmap())
		}
	}
	for _, ip := range ips {
		if !ip.Unmap().Is4() {
			out = append(out, ip)
		}
	}
	return out
}

// Read reads resp's body whole, at most limit bytes after decompression. With gzipOK one gzip
// encoding is taken and decompressed (a JSON answer); without it any Content-Encoding is refused,
// so the bytes are the file as served (an image). ErrTooLarge is a body over limit, by its
// Content-Length or its bytes; ErrEncoding an encoding refused; other errors are the body's or
// gzip's. It doesn't close the body.
func Read(resp *http.Response, limit int64, gzipOK bool) ([]byte, error) {
	gz, err := httpbody.Gzipped(resp.Header)
	switch {
	case err != nil, gz && !gzipOK:
		return nil, ErrEncoding
	case !gz && resp.ContentLength > limit:
		return nil, ErrTooLarge
	}
	r, err := httpbody.Open(resp.Header, resp.Body, limit)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	b, err := io.ReadAll(r)
	if cerr := r.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if r.TooLarge() {
		return nil, ErrTooLarge
	}
	return b, nil
}
