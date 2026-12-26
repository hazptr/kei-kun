// Package webapi is the contract between the dashboard's server and the sections that
// contribute its pages (ADR 0006 §2): a Provider registers typed JSON endpoints on a Router, and
// the dashboard mounts them under /api/m/<name>/ behind sign-in, access, CSRF and audit. It holds
// no server, authentication or SQL, so any feature may implement a Provider without importing
// the dashboard.
//
// A provider registers in API and nowhere else:
//
//	func (m *Module) Cap() core.CapID { return CapViewCases }
//
//	func (m *Module) API(r *webapi.Router) {
//		webapi.Get(r.Need(CapViewCases), "/cases/{id}", m.getCase)
//		webapi.Patch(r.Need(CapEditRules), "/rules", m.setRules)
//	}
//
// Every route names a capability (ADR 0018 §1): one registered on the bare router, or under
// core.Public or a marker, fails Collect, so none ships ungated by omission.
package webapi

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// Provider contributes a dashboard section. main collects providers and hands them to the
// dashboard; it is not a host capability. Endpoints mount under /api/m/<Name()>/.
type Provider interface {
	// Name is [a-z0-9-] and unique among providers: a module's Name.
	Name() string
	// Title is the section's navigation heading, rendered per request.
	Title() core.Msg
	// Cap is the section's view capability: required on every route of the section, before the
	// route's own; CapUse when every staff member may view it.
	Cap() core.CapID
	// API registers the section's endpoints on r. Registrations after it returns are refused.
	API(r *Router)
}

// The dashboard route markers (ADR 0018 §1), for the dashboard's own routes only: no
// capability, on purpose. They can't collide with a capability ID, which has no "-".
const (
	// Public is a route with no session (sign-in, setup, brand).
	Public core.CapID = "-public"
	// SessionOnly is a route for any live session, with no capability of its own (me, logout).
	SessionOnly core.CapID = "-session"
)

// CapUse is the dashboard's sign-in capability (dashboard.use), here so that a section open to
// every staff member names it without importing the dashboard.
const CapUse core.CapID = "dashboard.use"

// Kind is what an endpoint does, which decides the rules the dashboard applies to it.
type Kind int

const (
	// KindRead changes nothing: a GET, or a Raw GET or HEAD.
	KindRead Kind = iota
	// KindQuery is a POST that changes nothing (a search, a validation preview): CSRF-checked,
	// not audited, no forced access recheck.
	KindQuery
	// KindChange changes state (Post, Patch, Delete, an unsafe Raw): CSRF-checked, access
	// rechecked when the last check is older than 30 s, audited.
	KindChange
)

// String names the kind for logs and test failures.
func (k Kind) String() string {
	switch k {
	case KindRead:
		return "read"
	case KindQuery:
		return "query"
	case KindChange:
		return "change"
	default:
		return "unknown"
	}
}

// RawOpts are the options of a Raw endpoint.
type RawOpts struct {
	// BodyLimit is the request body's limit in bytes; 0 is the dashboard's default (64 KB).
	BodyLimit int64
	// Timeout bounds the request: its context, and the deadlines for reading the body and
	// writing the response (through http.ResponseController), so a download or an import may
	// run longer than the default. 0 is the dashboard's default (15 s for the context, the
	// server's 15 s read and 30 s write timeouts for the connection).
	Timeout time.Duration
	// Query marks an unsafe method as a KindQuery (changes nothing) instead of a KindChange.
	Query bool
	// Files marks a GET that serves a file (an image a page shows by the dozen): it counts in
	// the viewer's file bucket (600 a minute) instead of the reads (240), so a page of images
	// doesn't starve the API calls. Only on a GET (and the HEAD it answers); an explicit Raw
	// HEAD can't set it and counts as a read.
	Files bool
	// Multipart lets an unsafe request's body be multipart/form-data (an upload) as well as
	// JSON; the cross-origin and token checks still apply (ADR 0006 §11). Not on a GET or HEAD.
	Multipart bool
	// Req and Resp are Endpoint's, for the CLI: a form's fields besides its "file", nil for none, and the
	// JSON it answers. A GET without Resp answers a file.
	Req, Resp reflect.Type
}

// Endpoint is one registered route, as the dashboard mounts it.
type Endpoint struct {
	// Method is the HTTP method, upper case.
	Method string
	// Path is relative to the section ("/cases/{id}"), in http.ServeMux pattern syntax.
	Path string
	Kind Kind
	// Cap is the capability the route needs besides its section's: a capability, or for the
	// dashboard's own routes Public or SessionOnly. Never empty once collected.
	Cap core.CapID
	// BodyLimit is the request body's limit in bytes; 0 is the dashboard's default.
	BodyLimit int64
	// Timeout bounds the request (RawOpts.Timeout); 0 is the dashboard's default.
	Timeout time.Duration
	// Files counts the request in the viewer's file bucket instead of the reads
	// (RawOpts.Files).
	Files bool
	// Multipart takes a multipart/form-data body besides JSON (RawOpts.Multipart).
	Multipart bool
	// Confirm has the CLI ask for --yes, as for a DELETE and a dangerous capability (Router.Confirm).
	Confirm bool
	// Req and Resp are the types of the request's body and the answer, from which the CLI's commands
	// come (internal/apicli); nil without a body; a Raw endpoint names them itself (RawOpts).
	Req, Resp reflect.Type
	// Serve answers the request. A typed endpoint writes nothing when it fails: it returns the
	// error, and the dashboard writes the envelope (an *Error as it is, anything else as 500).
	// A Raw endpoint writes its own response, and fails the same way. Serve itself checks nothing:
	// sign-in, capabilities, CSRF and audit are the dashboard's, around it, so only the
	// dashboard (or a test) calls it.
	Serve func(w http.ResponseWriter, r *http.Request) error
}

// Router collects a provider's endpoints. Only the dashboard creates one (through Collect); a
// registration on a zero Router is dropped.
type Router struct {
	reg     *registry
	cap     core.CapID
	timeout time.Duration
	confirm bool
}

// registry is what a provider's routers share: the endpoints, the problems found, and whether
// API is still running.
type registry struct {
	mu        sync.Mutex
	open      bool
	endpoints []Endpoint
	home      string
	errs      []error
}

// Home names the path the section is about ("/rules"): the CLI's commands leave its word out, so that
// adding a rule is `autoresp add`, not `autoresp rules add`.
func (r *Router) Home(path string) {
	if r.reg == nil {
		return
	}
	r.reg.mu.Lock()
	defer r.reg.mu.Unlock()
	r.reg.home = path
}

// Need returns a router whose routes require c, besides the section's capability; the
// dashboard answers a viewer without it 403 missing_capability. c is a declared capability:
// core.Public, a marker or "" fails Collect, an undeclared one dashboard.New.
func (r *Router) Need(c core.CapID) *Router {
	return &Router{reg: r.reg, cap: c, timeout: r.timeout, confirm: r.confirm}
}

// Within returns a router whose routes may take up to timeout, as RawOpts.Timeout says, instead of
// the dashboard's default; a Raw route's own Timeout goes before it.
func (r *Router) Within(timeout time.Duration) *Router {
	return &Router{reg: r.reg, cap: r.cap, timeout: timeout, confirm: r.confirm}
}

// Confirm returns a router whose changes can't be taken back, which their capability doesn't say: the CLI
// wants --yes for them.
func (r *Router) Confirm() *Router {
	return &Router{reg: r.reg, cap: r.cap, timeout: r.timeout, confirm: true}
}

func (r *Router) add(e Endpoint) {
	if r.reg == nil {
		return
	}
	e.Cap, e.Confirm = r.cap, r.confirm
	if e.Timeout == 0 {
		e.Timeout = r.timeout
	}
	err := checkEndpoint(&e)
	r.reg.mu.Lock()
	defer r.reg.mu.Unlock()
	switch {
	case !r.reg.open:
		r.reg.errs = append(r.reg.errs, fmt.Errorf("%s %s: registered outside API", e.Method, e.Path))
	case err != nil:
		r.reg.errs = append(r.reg.errs, fmt.Errorf("%s %s: %w", e.Method, e.Path, err))
	default:
		for _, have := range r.reg.endpoints {
			if have.Method == e.Method && have.Path == e.Path {
				r.reg.errs = append(r.reg.errs, fmt.Errorf("%s %s: registered twice", e.Method, e.Path))
				return
			}
		}
		r.reg.endpoints = append(r.reg.endpoints, e)
	}
}

// checkEndpoint checks one endpoint on its own: path, capability, method, limits.
func checkEndpoint(e *Endpoint) error {
	if err := checkPath(e.Path); err != nil {
		return err
	}
	switch {
	case e.Cap == "":
		return errors.New("registered outside Need")
	case e.Cap == core.Public || e.Cap == Public || e.Cap == SessionOnly:
		return fmt.Errorf("a section route needs a capability, not %s", e.Cap)
	case !slices.Contains(methods(), e.Method):
		return fmt.Errorf("method not one of %s", strings.Join(methods(), ", "))
	case e.BodyLimit < 0 || e.Timeout < 0:
		return errors.New("negative body limit or timeout")
	case e.Files && e.Method != http.MethodGet:
		return errors.New("file bucket only on a GET")
	case e.Multipart && (e.Method == http.MethodGet || e.Method == http.MethodHead):
		return errors.New("multipart only on an unsafe method")
	}
	return nil
}

// methods are the methods an endpoint may have.
func methods() []string {
	return []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
	}
}

// checkPath accepts a path relative to the section: rooted, no trailing slash, no empty, "."
// or ".." segment, no query or fragment. Wildcard syntax is left to http.ServeMux, whose
// complaints the dashboard turns into errors.
func checkPath(p string) error {
	if !strings.HasPrefix(p, "/") || p == "/" {
		return errors.New("path must start with / and name something under the section")
	}
	if strings.HasSuffix(p, "/") {
		return errors.New("path must not end with /")
	}
	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("path segment %q not allowed", seg)
		}
	}
	if strings.ContainsFunc(p, func(c rune) bool { return c <= ' ' || c == 0x7f || strings.ContainsRune("?#%\\", c) }) {
		return errors.New("path has a space, control character, ?, #, % or backslash")
	}
	return nil
}

// SectionPrefix is where a section's endpoints mount: SectionPrefix + name + path.
const SectionPrefix = "/api/m/"

// Section is a provider's registrations, collected.
type Section struct {
	Name  string
	Title core.Msg
	// Cap is the section's view capability (Provider.Cap).
	Cap       core.CapID
	Endpoints []Endpoint
	// Home is the path the section is about (Router.Home); "" for none.
	Home string
	reg  *registry
}

// Err reports what was wrong with the section's registrations, including ones made on its
// router after API returned (another provider's API using a router it kept). The dashboard
// checks every section once all are collected.
func (s *Section) Err() error {
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	if len(s.reg.errs) == 0 {
		return nil
	}
	return fmt.Errorf("section %q: %w", s.Name, errors.Join(s.reg.errs...))
}

// validName reports whether s is a section name: [a-z0-9-]+, as a module's.
func validName(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	})
}

// Collect runs p's API and returns its section. It fails for a bad name, title or Cap, a panic
// in API, and any bad registration (Section.Err), a route outside Need included. It only collects: the endpoints it returns bypass
// sign-in and access until the dashboard mounts them behind its gate.
func Collect(p Provider) (*Section, error) {
	s := &Section{Name: p.Name(), Title: p.Title(), Cap: p.Cap(), reg: &registry{open: true}}
	if !validName(s.Name) {
		return nil, fmt.Errorf("section name %q: want [a-z0-9-]+", s.Name)
	}
	if s.Cap == "" || s.Cap == core.Public || s.Cap == Public || s.Cap == SessionOnly {
		return nil, fmt.Errorf("section %q: Cap %q: want a capability", s.Name, s.Cap)
	}
	if strings.TrimSpace(s.Title.English()) == "" {
		return nil, fmt.Errorf("section %q: empty title", s.Name)
	}
	if err := runAPI(p, &Router{reg: s.reg}); err != nil {
		return nil, fmt.Errorf("section %q: %w", s.Name, err)
	}
	s.reg.mu.Lock()
	s.reg.open = false
	s.Endpoints, s.Home = s.reg.endpoints, s.reg.home
	s.reg.mu.Unlock()
	if err := s.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

func runAPI(p Provider, r *Router) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("API panicked: %v", v)
		}
	}()
	p.API(r)
	return nil
}
