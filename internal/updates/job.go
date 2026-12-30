package updates

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
)

const (
	// checkEvery is how often the job compares each post with its row, for new versions of extensions;
	// changes by staff don't wait for it.
	checkEvery = time.Minute
	// readyEvery is how often it looks whether the server is there.
	readyEvery = 5 * time.Second
)

// Jobs implements core.Worker: the one that brings every post in line with its row.
func (m *Module) Jobs() []core.Job {
	return []core.Job{{Name: "posts", Run: func(ctx context.Context) error { return core.Loop(ctx, m.wake, m.check) }}}
}

// check does what is left for the posts and gives how long until there is more. Each post has a turn of its
// own, so staff's changes get in between.
func (m *Module) check(ctx context.Context) (time.Duration, error) {
	all, err := m.publishUp(ctx) // when the server isn't there too
	if !m.ready() {
		return readyEvery, nil
	}
	if err != nil {
		return 0, err
	}
	m.prune(all)
	var pkgs []string
	for i := range all {
		if all[i].state == StateUp {
			pkgs = append(pkgs, all[i].shown()...)
		}
	}
	slices.Sort(pkgs)
	listed, err := m.index.Listed(ctx, m.pool, slices.Compact(pkgs))
	if err != nil {
		return 0, fmt.Errorf("read versions: %w", err)
	}
	wait := checkEvery
	for i := range all {
		u := &all[i]
		if u.state == StateUp && len(u.newer(listed)) > 0 || m.next(u) != stepNone {
			if err := m.turn(ctx, u, listed); err != nil && ctx.Err() == nil {
				m.log.ErrorContext(ctx, "status post not settled", slog.Any("err", err))
				wait = min(wait, retryFirst)
				continue
			}
		}
		wait = min(wait, m.until(u))
	}
	return wait, nil
}

// turn brings u up to date once it is u's turn: with the row as it is then.
func (m *Module) turn(ctx context.Context, u *update, listed map[string][]extindex.Listing) error {
	select {
	case m.sending <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	defer func() { <-m.sending }()
	var err error
	if *u, err = load(ctx, m.pool, m.guild, u.id); err != nil {
		return err
	}
	if u.state == StateUp {
		if err := m.refresh(ctx, u, listed); err != nil {
			return err
		}
	}
	return m.settle(ctx, u)
}

// until is how long the next step of u's post has to wait; checkEvery when nothing is left to do.
func (m *Module) until(u *update) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	wait := checkEvery
	for _, s := range u.steps(m.updated(), m.seen[u.id] != m.session) {
		wait = min(wait, max(m.when(u, s).Sub(m.now()), time.Millisecond))
	}
	return wait
}

// prune forgets the posts that are no longer among all, and the limits that are over.
func (m *Module) prune(all []update) {
	m.mu.Lock()
	defer m.mu.Unlock()
	there := func(u update) bool { return u.post.channel != 0 }
	for id := range m.seen {
		if !slices.ContainsFunc(all, func(u update) bool { return u.id == id && there(u) }) {
			delete(m.seen, id)
		}
	}
	for w := range m.tries {
		if !slices.ContainsFunc(all, func(u update) bool { return u.id == w.update && there(u) }) {
			delete(m.tries, w)
		}
	}
	for h, until := range m.holds {
		if !until.After(m.now()) {
			delete(m.holds, h)
		}
	}
}

// shown are the packages of the extensions in u's last line.
func (u *update) shown() []string {
	out := make([]string, 0, MaxShown)
	for _, a := range u.extensions(MaxShown) {
		out = append(out, a.pkg)
	}
	return out
}

// newer are the extensions in u's last line, as they are listed now, that say something else: another name, or
// a version all of their repositories have. A name that would make the post too long waits for an edit.
func (u *update) newer(listed map[string][]extindex.Listing) []about {
	now := u.fields
	now.names = slices.Clone(u.names)
	for i := range now.names {
		if l := listed[now.names[i].pkg]; len(l) > 0 {
			now.names[i].name = l[0].Name
			now.names[i].version = cmp.Or(agreed(l), now.names[i].version)
		}
	}
	now.keepNames(u.names)
	return slices.DeleteFunc(now.extensions(MaxShown), func(a about) bool { return slices.Contains(u.names, a) })
}

// refresh stores the names and versions of u's extensions that listed has. That is no change of the update: it
// moves neither its date nor the version an editor started from.
func (m *Module) refresh(ctx context.Context, u *update, listed map[string][]extindex.Listing) error {
	for _, a := range u.newer(listed) {
		if err := setListed(ctx, m.pool, u.id, &a); err != nil {
			return err
		}
		i := slices.IndexFunc(u.names, func(n about) bool { return n.pkg == a.pkg })
		u.names[i] = a
	}
	return nil
}
