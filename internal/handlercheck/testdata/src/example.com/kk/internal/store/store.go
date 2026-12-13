// Package store is a second package of the module that a first one calls into.
package store

import "time"

func Pause() { // want Pause:"reaches time.Sleep"
	time.Sleep(time.Millisecond)
}

func Quick() int { return 1 }
