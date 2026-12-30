package extstatus

import (
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// Who was told of which update last (ADR 0044 §4), so that a hint doesn't repeat what an auto response said, nor
// the other way round. In memory, bounded; a restart forgets it.

const (
	// maxTold bounds the entries: a new one in a full map drops the toldDropShare-th told longest ago.
	maxTold       = 10000
	toldDropShare = 10
)

// memberUpdate is a member and an update they were told of.
type memberUpdate struct {
	member snowflake.ID
	update string
}

type told struct {
	mu sync.Mutex
	at map[memberUpdate]toldTimes
}

// toldTimes are when a member was told last, and the time before (zero: none known), which counts again should
// the last have gone out to no one.
type toldTimes struct{ last, before time.Time }

// Tell records that member is told of the update id at at.
func (s *Service) Tell(member snowflake.ID, id string, at time.Time) {
	if s == nil {
		return
	}
	s.told.mu.Lock()
	defer s.told.mu.Unlock()
	k := memberUpdate{member, id}
	t, ok := s.told.at[k]
	if !ok && len(s.told.at) >= maxTold {
		s.told.dropOldest()
	}
	s.told.at[k] = toldTimes{last: at, before: t.last}
}

// Untell takes back what Tell recorded at at, which went out to no one: the telling before it counts again.
func (s *Service) Untell(member snowflake.ID, id string, at time.Time) {
	if s == nil {
		return
	}
	s.told.mu.Lock()
	defer s.told.mu.Unlock()
	k := memberUpdate{member, id}
	switch t, ok := s.told.at[k]; {
	case !ok:
	case t.last.Equal(at) && t.before.IsZero():
		delete(s.told.at, k)
	case t.last.Equal(at):
		s.told.at[k] = toldTimes{last: t.before}
	case t.before.Equal(at):
		s.told.at[k] = toldTimes{last: t.last}
	}
}

// Told reports whether member was told of the update id less than wait before now; with no wait, never.
func (s *Service) Told(member snowflake.ID, id string, wait time.Duration, now time.Time) bool {
	if s == nil {
		return false
	}
	s.told.mu.Lock()
	defer s.told.mu.Unlock()
	t, ok := s.told.at[memberUpdate{member, id}]
	return ok && now.Sub(t.last) < wait
}

// dropOldest makes room, a batch at a time so that a map that stays full isn't sorted for each entry. t.mu must
// be held.
func (t *told) dropOldest() {
	keys := make([]memberUpdate, 0, len(t.at))
	for k := range t.at {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b memberUpdate) int { return t.at[a].last.Compare(t.at[b].last) })
	for _, k := range keys[:maxTold/toldDropShare] {
		delete(t.at, k)
	}
}
