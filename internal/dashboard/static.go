package dashboard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// Cache-Control of static files (ADR 0006 §9): Vite names /assets/ by content hash, so they
// never change; index.html and everything else is revalidated.
const (
	cacheAssets = "public, max-age=31536000, immutable"
	cacheOther  = "no-cache"
	indexFile   = "index.html"
)

// static serves the built SPA from the web directory: files as they are, index.html for "/"
// and for every other GET path that isn't a file (the SPA's router takes the path), never for
// /api/…, /auth/… or a missing /assets/ file. The directory is opened per request, so a
// build created or replaced after start is served without a restart and no handle outlives
// the request; os.Root refuses .., absolute paths and symlinks that leave it.
func (d *Dashboard) static(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		d.writeText(w, r, http.StatusMethodNotAllowed, webapi.MsgMethodNotAllowed())
		return
	}
	// Classified on the normalised name, so /%2e/api/… or /%2Fauth/… is what /api/… or
	// /auth/… is (the mux matches escaped paths and doesn't clean these).
	name, status := staticName(r.URL.Path)
	switch clean := "/" + name; {
	case status == http.StatusBadRequest:
		d.writeText(w, r, status, msgPageInvalidPath())
	case status != 0:
		d.writeText(w, r, status, webapi.MsgNotFound())
	case isUnder(clean, "/api") || isUnder(clean, "/auth"):
		d.writeText(w, r, http.StatusNotFound, webapi.MsgNotFound())
	default:
		d.serveBuilt(w, r, name, isUnder(clean, "/assets"))
	}
}

// serveBuilt serves name ("" for the index) from the web directory, or the not-built page.
func (d *Dashboard) serveBuilt(w http.ResponseWriter, r *http.Request, name string, asset bool) {
	root, ok := d.openWeb()
	if !ok {
		// The page names no path; the health row does (ADR 0006 amendment).
		d.writeText(w, r, http.StatusServiceUnavailable, msgPageNotBuilt())
		return
	}
	defer func() { _ = root.Close() }() // read-only
	if name == "" {
		d.serveFile(w, r, root, indexFile, cacheOther)
		return
	}
	f, err := root.Open(name)
	if err == nil {
		info, statErr := f.Stat()
		_ = f.Close() // read-only; serveFile opens it again
		if statErr == nil && info.Mode().IsRegular() {
			cache := cacheOther
			if asset {
				cache = cacheAssets
			}
			d.serveFile(w, r, root, name, cache)
			return
		}
	}
	missing := err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) // a directory counts as missing
	if !missing || asset {
		// A missing asset is 404, never index.html, so a stale page never loads HTML as a
		// script; a path os.Root refuses (a symlink out of the directory) is 404 too.
		d.writeText(w, r, http.StatusNotFound, webapi.MsgNotFound())
		return
	}
	d.serveFile(w, r, root, indexFile, cacheOther)
}

// serveFile serves name from root as it is on disk, with cache as Cache-Control. A hashed asset
// keeps Last-Modified; any other file is validated by an ETag of its size and modification
// time instead, so a rolled-back index.html (an older mtime) is never answered 304 to a browser
// holding a newer one.
func (d *Dashboard) serveFile(w http.ResponseWriter, r *http.Request, root *os.Root, name, cache string) {
	f, err := root.Open(name)
	if err != nil {
		d.writeText(w, r, http.StatusNotFound, webapi.MsgNotFound())
		return
	}
	defer func() { _ = f.Close() }() // read-only
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		d.writeText(w, r, http.StatusNotFound, webapi.MsgNotFound())
		return
	}
	w.Header().Set("Cache-Control", cache)
	modTime := info.ModTime()
	if cache != cacheAssets {
		w.Header().Set("ETag", fmt.Sprintf(`"%x-%x"`, info.Size(), modTime.UnixNano()))
		modTime = time.Time{} // no Last-Modified, so If-Modified-Since never decides
	}
	http.ServeContent(w, r, name, modTime, f)
}

// openWeb opens the web directory if it has index.html.
func (d *Dashboard) openWeb() (*os.Root, bool) {
	root, err := os.OpenRoot(d.cfg.WebDir)
	if err != nil {
		return nil, false
	}
	if info, err := root.Stat(indexFile); err != nil || !info.Mode().IsRegular() {
		_ = root.Close() // read-only
		return nil, false
	}
	return root, true
}

// appVersion names the built app: a hash of index.html, which names every asset by its content
// hash. It is read per request, as the page is, so a build replaced after start counts; "" without
// one.
func (d *Dashboard) appVersion() string {
	root, ok := d.openWeb()
	if !ok {
		return ""
	}
	defer func() { _ = root.Close() }() // read-only
	b, err := root.ReadFile(indexFile)
	if err != nil {
		return "" // replaced this moment: the next request reads it
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// staticName turns a URL path into a normalised name in the web directory ("" for the index):
// empty and "." segments dropped. Or the status refusing it: 400 for a .. segment or a NUL, 404
// for a dotfile or one under a dot directory. Directory listings don't exist: a directory is not a file.
func staticName(p string) (string, int) {
	if !strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) {
		return "", http.StatusBadRequest
	}
	var segs []string
	for seg := range strings.SplitSeq(p[1:], "/") {
		switch {
		case seg == "..":
			return "", http.StatusBadRequest
		case seg == "" || seg == ".":
			continue
		case strings.HasPrefix(seg, "."):
			return "", http.StatusNotFound
		}
		segs = append(segs, seg)
	}
	return strings.Join(segs, "/"), 0
}
