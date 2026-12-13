// Package core uses its accessors unqualified.
package core

import "time"

type (
	MsgID  string
	Ref    struct{ Key string }
	Quoted string
	Size   int64
	Arg    struct {
		Name  string
		Value any
	}
	Msg struct {
		ID      MsgID
		Args    []Arg
		Pattern string
	}
)

// MsgAboveZero is a hand-written name an accessor would take.
const MsgAboveZero MsgID = "above_zero"

func notChoice(key string) Msg { return MsgNotChoice(Ref{key}, Ref{key}) }

func between(key string) Msg { return MsgBetween(Ref{key}, time.Second, time.Hour) }

func wrapped(m Msg) Msg { return MsgWrapped(m) }
