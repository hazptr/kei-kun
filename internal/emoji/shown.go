package emoji

import (
	"container/list"
	"sync"
	"time"
)

// shownSize and shownTTL bound the emotes the preview route serves: the last ones the dashboard
// was handed (search results, hot lists, resolved links), each for 10 minutes from the last time
// the dashboard was handed the emote. Pinned to a typed search's lifetime, which the web's
// staleTime matches, so a page the browser keeps never outlives its previews.
const (
	shownSize = 2048
	shownTTL  = searchCacheTTL
)

// shownSet is the 7TV and BTTV emotes the bot itself listed or resolved lately. The preview
// route fetches only these, so it can't be used to pull an emote the bot never vetted (NSFW,
// private, deleted) through the bot. Least recently shown out past shownSize.
type shownSet struct {
	now   func() time.Time
	mu    sync.Mutex
	order *list.List // front: most recently shown; values *shownEntry
	byKey map[string]*list.Element
}

type shownEntry struct {
	key string
	at  time.Time
}

func newShownSet(now func() time.Time) *shownSet {
	return &shownSet{now: now, order: list.New(), byKey: map[string]*list.Element{}}
}

// add marks source's emote id shown now.
func (s *shownSet) add(source, id string) {
	key := source + "/" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if el, ok := s.byKey[key]; ok {
		e, _ := el.Value.(*shownEntry) // only *shownEntry goes in
		e.at = now
		s.order.MoveToFront(el)
		return
	}
	s.byKey[key] = s.order.PushFront(&shownEntry{key: key, at: now})
	for s.order.Len() > shownSize {
		last := s.order.Back()
		e, _ := last.Value.(*shownEntry) // only *shownEntry goes in
		s.order.Remove(last)
		delete(s.byKey, e.key)
	}
}

// has reports whether source's emote id was shown under shownTTL ago.
func (s *shownSet) has(source, id string) bool {
	key := source + "/" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.byKey[key]
	if !ok {
		return false
	}
	e, _ := el.Value.(*shownEntry) // only *shownEntry goes in
	if s.now().Sub(e.at) >= shownTTL {
		s.order.Remove(el)
		delete(s.byKey, key)
		return false
	}
	return true
}
