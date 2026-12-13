// Package values follows function values: defer, go, method expressions, generics, variables.
package values

import (
	"context"
	"time"

	"example.com/kk/internal/core"
)

type ev struct{ ID uint64 }

type Module struct{}

func (m *Module) nap() { // want nap:"reaches time.Sleep"
	time.Sleep(time.Second)
}

func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*values.Module\).nap → time.Sleep`
		defer m.nap()
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: Listen func literal → time.Sleep`
		go func() { time.Sleep(time.Second) }()
		return nil
	})
	// A method expression.
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*values.Module\).nap → time.Sleep`
		(*Module).nap(m)
		return nil
	})
	// A generic function, inferred and instantiated.
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: values.wait → time.Sleep`
		wait(e)
		return nil
	})
	core.On(s, nil, handle[ev]) // want `core.On handler blocks: values.handle → values.wait → time.Sleep`
	// A method of a generic type.
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*values.box\[T\]\).hold → time.Sleep`
		b := &box[int]{}
		b.hold()
		return nil
	})
	// A key function given by name.
	core.On(s, slowKey, nil) // want `core.On handler blocks: values.slowKey → time.Sleep`
	// A method value through a variable, an alias and a later assignment.
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*values.Module\).nap → time.Sleep`
		f := m.nap
		f()
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*values.Module\).nap → time.Sleep`
		f := m.nap
		g := f
		g()
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*values.Module\).nap → time.Sleep`
		var f func()
		f = m.nap
		f()
		return nil
	})
	// A package-level variable holding a literal.
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: nap func literal → time.Sleep`
		nap()
		return nil
	})
}

var nap = func() { time.Sleep(time.Second) }

// Register is core.On inside a package-level literal.
var Register = func(s *core.Subscriptions) {
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: time.Sleep`
		time.Sleep(time.Second)
		return nil
	})
}

func wait[T any](v T) { // want wait:"reaches time.Sleep"
	time.Sleep(time.Second)
}

func handle[T any](ctx context.Context, e T) error { // want handle:"reaches values.wait → time.Sleep"
	wait(e)
	return nil
}

type box[T any] struct{ v T }

func (b *box[T]) hold() { // want hold:"reaches time.Sleep"
	time.Sleep(time.Second)
}

func slowKey(e ev) uint64 { // want slowKey:"reaches time.Sleep"
	time.Sleep(time.Second)
	return e.ID
}
