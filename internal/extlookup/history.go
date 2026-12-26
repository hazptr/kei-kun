package extlookup

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/githubapi"
)

// An extension's recent changes, read from GitHub when a member asks (ADR 0010 §13): one query for its
// folder, one for its theme's, one more when it isn't where its package says.

const (
	// probeTimeout bounds the check of a rejected token. A query has githubapi.Answer's own 10 s.
	probeTimeout = 10 * time.Second
	// foldersKept bounds the folders kept in memory, each for folderKept.
	foldersKept = 200
	folderKept  = 10 * time.Minute
	// maxQueries is how many queries the bot sends in queryWindow, whoever asks.
	maxQueries  = 30
	queryWindow = time.Minute
	// warnEvery is how often the log says that changes can't be read.
	warnEvery = time.Minute
	// minNamed is the fewest letters and digits of an extension's name that a theme's change is taken to
	// mean: shorter ones are words too.
	minNamed = 5
)

// errBusy is a query over maxQueries.
var errBusy = errors.New("over the limit of queries")

// changeReader is what the module asks of GitHub's API (githubapi.Client).
type changeReader interface {
	History(ctx context.Context, repo, path string, files ...string) (githubapi.History, error)
	TokenOK(ctx context.Context) bool
	TokenRejected() bool
}

// catalog lists the extensions of the index (extindex.Service).
type catalog interface {
	Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error)
}

// history reads the folders of extensions and themes. Safe for concurrent use.
type history struct {
	gh     changeReader
	index  catalog
	now    func() time.Time
	log    *slog.Logger
	flight singleflight.Group

	mu sync.Mutex
	// kept are the folders read last, by query.key: at most foldersKept of *keptFolder in used, the most
	// recently used at the front.
	kept map[string]*list.Element
	used *list.List
	sent []time.Time // when the queries of the last queryWindow were sent, at most maxQueries
	// unread are the sources that were missing, private or refused when read last.
	unread map[string]lostSource
	warned time.Time // when the log last said that changes can't be read
}

// lostSource is a source GitHub doesn't let the bot read: refused to its token, else missing or private.
type lostSource struct {
	source  string
	refused bool
}

type keptFolder struct {
	key    string
	folder *folder
	until  time.Time
}

func newHistory(gh changeReader, index catalog, now func() time.Time, log *slog.Logger) *history {
	return &history{gh: gh, index: index, now: now, log: log, kept: map[string]*list.Element{}, used: list.New(), unread: map[string]lostSource{}}
}

// query is one folder to read.
type query struct {
	source string // the repository, owner/name
	path   string
	// name is the extension's shown name, which its titles may start with; "" for a theme's folder.
	name  string
	theme bool
}

func (q *query) key() string { return q.source + "\x00" + q.path + "\x00" + q.name }

// changes are p's in source, newest first, at most maxChanges, and the folder they are of: of a removed
// extension its own alone. No folder (path "") is an extension that isn't found in source. With an error,
// the folder is the one p should be in.
func (h *history) changes(ctx context.Context, source string, p *extindex.Package, removed bool) (found, error) {
	lang, name, ok := packageParts(p.Pkg)
	if !ok {
		return found{source: source}, nil
	}
	at := found{source: source, path: extensionPath(lang, name)}
	shown := extindex.ShownName(p)
	own, err := h.folder(ctx, query{source: source, path: at.path, name: shown})
	if err != nil {
		return at, err
	}
	if !removed && !own.built {
		// Its name changed with its site's, and its package kept the old one.
		moved := extensionPath(lang, joined(shown))
		if moved == "" || moved == at.path {
			return found{source: own.repo}, nil
		}
		if own, err = h.folder(ctx, query{source: source, path: moved, name: shown}); err != nil {
			return at, err
		}
		if !own.built || own.pkg != lang+"."+name {
			return found{source: own.repo}, nil
		}
		at.path = moved
	}
	at.source, at.list = own.repo, own.changes
	if removed || own.theme == "" {
		return at, nil
	}
	// Without its theme's the extension's own changes still stand; the next press asks again.
	if theme, terr := h.folder(ctx, query{source: source, path: themePath(own.theme), theme: true}); terr == nil {
		at.list = merge(own, theme.changes, p.Pkg)
	}
	return at, nil
}

// folder is the folder q asks for, as read in the last folderKept. Whoever asks for the same one meanwhile
// shares the query and its outcome, an error too; it runs on time limits of its own, so ctx bounds only
// the wait.
func (h *history) folder(ctx context.Context, q query) (*folder, error) {
	if f := h.get(q.key()); f != nil {
		return f, nil
	}
	ch := h.flight.DoChan(q.key(), func() (any, error) {
		return h.read(context.WithoutCancel(ctx), &q)
	})
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for changes: %w", ctx.Err())
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		f, _ := r.Val.(*folder) // read returns only *folder
		return f, nil
	}
}

// read asks GitHub for q's folder and keeps it.
func (h *history) read(ctx context.Context, q *query) (*folder, error) {
	// The query before this one may have ended after the caller looked.
	if f := h.get(q.key()); f != nil {
		return f, nil
	}
	if !h.tokenOK(ctx) {
		return nil, githubapi.ErrTokenRejected
	}
	at, ok := h.take()
	if !ok {
		h.warn(ctx, q, errBusy)
		return nil, errBusy
	}
	var files []string
	if !q.theme {
		files = buildFiles(q.path)
	}
	got, err := h.gh.History(ctx, q.source, q.path, files...)
	h.mark(q.source, err)
	if err != nil {
		if unsent(err) {
			h.giveBack(at)
		}
		h.warn(ctx, q, err)
		return nil, fmt.Errorf("read recent changes: %w", err)
	}
	var named *extmatch.Matcher
	if q.theme && len(got.Commits) > 0 {
		if named, err = h.names(ctx); err != nil {
			h.warn(ctx, q, err)
			return nil, err
		}
	}
	f := newFolder(&got, q, named)
	h.keep(q.key(), f)
	return f, nil
}

func (h *history) tokenOK(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	return h.gh.TokenOK(ctx)
}

// names finds the index's extensions by those of their names that have minNamed letters or more.
func (h *history) names(ctx context.Context) (*extmatch.Matcher, error) {
	ctx, done := db.Bound(ctx)
	defer done()
	exts, _, err := h.index.Extensions(ctx)
	if err != nil {
		return nil, fmt.Errorf("names of the extensions: %w", err)
	}
	for i := range exts {
		exts[i].Names = slices.DeleteFunc(exts[i].Names, func(n string) bool { return utf8.RuneCountInString(joined(n)) < minNamed })
	}
	return extmatch.New(exts, nil), nil
}

// unsent reports whether err is of a query the client never sent.
func unsent(err error) bool {
	var limit *githubapi.RateLimitError
	return errors.Is(err, githubapi.ErrQueued) || errors.As(err, &limit) && limit.Code == 0
}

// warn logs that q can't be read, once every warnEvery: a member can press again and again.
func (h *history) warn(ctx context.Context, q *query, err error) {
	now := h.now()
	h.mu.Lock()
	quiet := now.Sub(h.warned) < warnEvery
	if !quiet {
		h.warned = now
	}
	h.mu.Unlock()
	if !quiet {
		h.log.WarnContext(ctx, "read recent changes", slog.String("source", q.source), slog.Any("err", err))
	}
}

// get is the folder kept under key, nil when there is none.
func (h *history) get(key string) *folder {
	h.mu.Lock()
	defer h.mu.Unlock()
	el, ok := h.kept[key]
	if !ok {
		return nil
	}
	k, _ := el.Value.(*keptFolder) // only *keptFolder goes in
	if !h.now().Before(k.until) {
		h.used.Remove(el)
		delete(h.kept, key)
		return nil
	}
	h.used.MoveToFront(el)
	return k.folder
}

// keep keeps f under key, which holds none, and drops the least recently used one over foldersKept.
func (h *history) keep(key string, f *folder) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kept[key] = h.used.PushFront(&keptFolder{key: key, folder: f, until: h.now().Add(folderKept)})
	if h.used.Len() > foldersKept {
		last, _ := h.used.Remove(h.used.Back()).(*keptFolder) // only *keptFolder goes in
		delete(h.kept, last.key)
	}
}

// take counts a query as sent now; false when there were maxQueries in the last queryWindow.
func (h *history) take() (at time.Time, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.sent = slices.DeleteFunc(h.sent, func(t time.Time) bool { return now.Sub(t) >= queryWindow })
	if len(h.sent) == maxQueries {
		return time.Time{}, false
	}
	h.sent = append(h.sent, now)
	return now, true
}

// giveBack takes back the count of a query that take counted at at.
func (h *history) giveBack(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := slices.Index(h.sent, at); i >= 0 {
		h.sent = slices.Delete(h.sent, i, i+1)
	}
}

// mark keeps what reading source ended with: nothing lost, or a source GitHub doesn't show. Any other error says
// nothing about it.
func (h *history) mark(source string, err error) {
	refused := errors.Is(err, githubapi.ErrRepoRefused)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case err == nil:
		delete(h.unread, source)
	case refused, errors.Is(err, githubapi.ErrNoRepo):
		h.unread[source] = lostSource{source: source, refused: refused}
	}
}

// lost are those of sources that couldn't be read last. Any other is forgotten.
func (h *history) lost(sources []string) []lostSource {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.DeleteFunc(h.unread, func(s string, _ lostSource) bool { return !slices.Contains(sources, s) })
	var out []lostSource
	for _, s := range sources {
		if l, ok := h.unread[s]; ok {
			out = append(out, l)
		}
	}
	return out
}

// buildFiles are the names an extension's build file may have in the folder path.
func buildFiles(path string) []string {
	return []string{path + "/build.gradle.kts", path + "/build.gradle"}
}

// packageParts are the last two parts of an extension's package, its language and name; false when they
// can't be a folder's name.
func packageParts(pkg string) (lang, name string, ok bool) {
	parts := strings.Split(pkg, ".")
	if len(parts) < 2 {
		return "", "", false
	}
	lang, name = parts[len(parts)-2], parts[len(parts)-1]
	return lang, name, isPart(lang) && isPart(name)
}

// isPart reports whether s is ASCII letters, digits and "_" alone.
func isPart(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_'
	})
}

// extensionPath is the folder of the extension name in the language lang; "" when name can't be one's.
func extensionPath(lang, name string) string {
	if !isPart(name) {
		return ""
	}
	return "src/" + lang + "/" + name
}

// themePath is the folder of a theme.
func themePath(theme string) string { return "lib-multisrc/" + theme }
