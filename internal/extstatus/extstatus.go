// Package extstatus shares the status updates that are up and which extension each is about (ADR 0044 §5): one
// immutable Snapshot in memory, swapped whole. The status updates module publishes it; support hints and auto
// responses read it. No table, no settings, no feature imported.
package extstatus

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Name is what an update is about.
type Name struct {
	Pkg  string // the extension; "" for a typed name
	Name string // as shown
}

// Update is a status update whose post is up and confirmed.
type Update struct {
	ID      string
	Names   []Name // at least one
	Short   string // the short answer, staff's own markdown
	URL     string // the post
	Channel snowflake.ID
	At      time.Time // the post's date: posted, or changed since
}

// Snapshot is the updates that are up, by package and by name. Built with NewSnapshot, then immutable:
// published, it is read without a lock. The zero value holds nothing.
type Snapshot struct {
	updates []Update       // the first of those about an extension is the one told of (NewSnapshot)
	byPkg   map[string]int // the first in updates about each package
	byKey   map[string]*named
	names   *extmatch.Matcher // over byKey's names, each found as its key
}

// named is a name as messages are searched for it.
type named struct {
	shown string
	typed int      // the first in updates it was typed in; -1 for none
	pkgs  []string // the extensions picked under it
}

// NewSnapshot returns the snapshot of updates. Of several about one extension, the one about the fewest
// extensions and names is told, then the newest.
func NewSnapshot(updates []Update) *Snapshot {
	s := &Snapshot{updates: slices.Clone(updates), byPkg: map[string]int{}, byKey: map[string]*named{}}
	slices.SortFunc(s.updates, func(a, b Update) int {
		return cmp.Or(len(a.Names)-len(b.Names), b.At.Compare(a.At), strings.Compare(a.ID, b.ID))
	})
	var exts []extmatch.Extension
	at := map[string]int{} // each key's in exts
	for i := range s.updates {
		for _, a := range s.updates[i].Names {
			if _, ok := s.byPkg[a.Pkg]; !ok && a.Pkg != "" {
				s.byPkg[a.Pkg] = i
			}
			key := extmatch.Key(a.Name)
			n := s.byKey[key]
			if n == nil {
				n = &named{shown: a.Name, typed: -1}
				s.byKey[key], at[key] = n, len(exts)
				exts = append(exts, extmatch.Extension{Pkg: key})
			}
			e := &exts[at[key]]
			e.Names = append(e.Names, a.Name) // "Example Scans" and "ExampleScans" have one key
			switch {
			case a.Pkg != "" && !slices.Contains(n.pkgs, a.Pkg):
				n.pkgs = append(n.pkgs, a.Pkg)
			case a.Pkg == "" && n.typed < 0:
				n.typed = i
			}
		}
	}
	s.names = extmatch.New(exts, nil)
	return s
}

// Len is how many updates s holds.
func (s *Snapshot) Len() int { return len(s.updates) }

// Get is the update id; false when it isn't up any more.
func (s *Snapshot) Get(id string) (*Update, bool) {
	i := slices.IndexFunc(s.updates, func(u Update) bool { return u.ID == id })
	if i < 0 {
		return nil, false
	}
	return &s.updates[i], true
}

// Named is an extension, or a name an update is about, that a text names.
type Named struct {
	Name   string   // as shown
	Pkgs   []string // the listed extension; else those no longer listed that were picked under the name
	Listed bool
	Update *Update // the one to tell of; nil for a listed extension without any
}

// Find are the listed extensions text names in listed; without any, the names of s's updates that no listed
// extension has: the typed ones, and those of picked extensions no longer listed. Without a catalog in listed
// nothing: a longer listed name, or an ignored one, couldn't be told from an update's.
func (s *Snapshot) Find(listed *extissues.Snapshot, text string) []Named {
	return s.found(listed, listed.Find(text), func() []string { return listed.FindOutside(s.names, text) })
}

// Screen is Find for a screen's lines (extmatch.Matcher.Screen).
func (s *Snapshot) Screen(listed *extissues.Snapshot, lines []string) []Named {
	return s.found(listed, listed.Screen(lines), func() []string { return listed.ScreenOutside(s.names, lines) })
}

// found are the listed extensions pkgs, or without any what other finds, the keys of names.
func (s *Snapshot) found(listed *extissues.Snapshot, pkgs []string, other func() []string) []Named {
	if !listed.HasCatalog() {
		return nil
	}
	if len(pkgs) > 0 {
		out := make([]Named, len(pkgs))
		for i, p := range pkgs {
			out[i] = Named{Pkgs: []string{p}, Listed: true}
			out[i].Name, _ = listed.Name(p)
			if u, ok := s.byPkg[p]; ok {
				out[i].Update = &s.updates[u]
			}
		}
		return out
	}
	var out []Named
	for _, key := range other() {
		n := s.byKey[key]
		gone := slices.DeleteFunc(slices.Clone(n.pkgs), func(p string) bool {
			_, ok := listed.Name(p)
			return ok
		})
		first := n.typed
		for _, p := range gone {
			if u := s.byPkg[p]; first < 0 || u < first {
				first = u
			}
		}
		if first >= 0 {
			out = append(out, Named{Name: n.shown, Pkgs: gone, Update: &s.updates[first]})
		}
	}
	return out
}

// channelLink is a link to a channel or to a message in it, or the channel's mention; it captures the channel.
var channelLink = regexp.MustCompile(`(?i:https?://(?:(?:canary|ptb)\.)?discord(?:app)?\.com)/channels/[0-9]+/([0-9]+)|<#([0-9]+)>`)

// PointedAt reports whether content links to a channel that has one of the updates: who wrote it knows them.
func (s *Snapshot) PointedAt(content string) bool {
	if len(s.updates) == 0 {
		return false
	}
	for _, l := range channelLink.FindAllStringSubmatch(content, -1) {
		if slices.ContainsFunc(s.updates, func(u Update) bool { return u.Channel.String() == l[1]+l[2] }) {
			return true
		}
	}
	return false
}

// Service holds the published snapshot. Safe for concurrent use; a nil one holds nothing.
type Service struct {
	current   atomic.Pointer[Snapshot]
	answering atomic.Pointer[func() bool]
	told      told
}

// New returns a service holding an empty snapshot, which it keeps while nothing is published.
func New() *Service {
	s := &Service{told: told{at: map[memberUpdate]toldTimes{}}}
	s.current.Store(&Snapshot{})
	return s
}

// Publish makes snap the current snapshot; it must not change from here on.
func (s *Service) Publish(snap *Snapshot) { s.current.Store(snap) }

// Current is the snapshot last published. A reader making several calls makes them on one snapshot.
func (s *Service) Current() *Snapshot {
	if s == nil {
		return &Snapshot{}
	}
	return s.current.Load()
}

// Report is the support hints' word on themselves: answering reports whether they are given now. It is called
// from any goroutine.
func (s *Service) Report(answering func() bool) {
	if s != nil {
		s.answering.Store(&answering)
	}
}

// Answering reports whether support hints are given now; false while none reported.
func (s *Service) Answering() bool {
	f := s.answering.Load()
	return f != nil && (*f)()
}
