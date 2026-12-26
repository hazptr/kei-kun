// Package peopletest is a resolver of people for the tests of the packages that name them. Only
// _test.go files import it.
package peopletest

import (
	"context"
	"slices"
	"sync"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// Names is a resolver that names every ID "user <id>". Its zero value is ready.
type Names struct {
	mu   sync.Mutex
	last []snowflake.ID
}

// Resolve names every one of ids.
func (n *Names) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	n.mu.Lock()
	n.last = slices.Clone(ids)
	n.mu.Unlock()
	out := make(map[snowflake.ID]people.Person, len(ids))
	for _, id := range ids {
		out[id] = people.Person{ID: id, Name: "user " + id.String()}
	}
	return out
}

// Last is the IDs of the latest call, nil before the first.
func (n *Names) Last() []snowflake.ID {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.last
}
