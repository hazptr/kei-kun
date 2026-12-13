// Package remote calls into store: a fact crosses two packages.
package remote

import (
	"github.com/disgoorg/disgo/rest"

	"example.com/kk/internal/store"
)

func Send(c rest.Client) error { // want Send:"reaches \\(rest.Client\\).CreateMessage"
	return c.CreateMessage(1)
}

func Wait() { // want Wait:"reaches store.Pause → time.Sleep"
	store.Pause()
}

func Fine() int { return store.Quick() }
