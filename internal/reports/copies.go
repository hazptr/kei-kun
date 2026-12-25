package reports

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The messages copied when Report to staff was picked, waiting for the modal.
const (
	maxCopies = 50 // the oldest makes room
	copyAge   = 10 * time.Minute
)

// waitingCopy is a reported message whose reporter has the modal open.
type waitingCopy struct {
	token    string
	reporter snowflake.ID
	about    subject
	until    time.Time
}

// copies holds them, one a member, in memory: after a restart a copy is expired.
type copies struct {
	mu   sync.Mutex
	list []waitingCopy // oldest first
}

// put keeps about for reporter, in place of an earlier one, and returns the token that takes it.
func (c *copies) put(reporter snowflake.ID, about subject, now time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	token := hex.EncodeToString(b[:])
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = slices.DeleteFunc(c.list, func(w waitingCopy) bool { return w.reporter == reporter || !now.Before(w.until) })
	if len(c.list) == maxCopies {
		c.list = slices.Delete(c.list, 0, 1)
	}
	c.list = append(c.list, waitingCopy{token: token, reporter: reporter, about: about, until: now.Add(copyAge)})
	return token
}

// forget drops the copies whose time is over.
func (c *copies) forget(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = slices.DeleteFunc(c.list, func(w waitingCopy) bool { return !now.Before(w.until) })
}

// take gives token's copy once, to its reporter.
func (c *copies) take(token string, reporter snowflake.ID, now time.Time) (subject, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.list, func(w waitingCopy) bool {
		return w.token == token && w.reporter == reporter && now.Before(w.until)
	})
	if i < 0 {
		return subject{}, false
	}
	about := c.list[i].about
	c.list = slices.Delete(c.list, i, i+1)
	return about, true
}
