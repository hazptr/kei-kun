// Package feature registers handlers that block and handlers that don't.
package feature

import (
	"context"
	"net/http"
	"time"

	"github.com/disgoorg/disgo/rest"

	"example.com/kk/internal/actionq"
	"example.com/kk/internal/core"
	"example.com/kk/internal/logpost"
	"example.com/kk/internal/remote"
)

// sender is a consumer-side interface over a REST method.
type sender interface {
	CreateMessage(channelID uint64, opts ...rest.RequestOpt) error
}

// doer is a consumer-side interface over http.Client.
type doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// store is a consumer-side interface that isn't REST: not followed, not flagged.
type store interface {
	Save(ctx context.Context) error
}

type Module struct {
	bans    *rest.ClientImpl
	members rest.Members
	send    sender
	http    *http.Client
	fetch   doer
	db      store
	q       *actionq.Queue
	posts   *logpost.Poster
}

type (
	created struct{ ID uint64 }
	edited  struct{ ID uint64 }
)

func (m *Module) Listen(s *core.Subscriptions) {
	// A direct call of a concrete REST method.
	core.On(s, nil, func(ctx context.Context, e created) error { // want `core.On handler blocks: \(\*rest.ClientImpl\).AddBan`
		return m.bans.AddBan(1, e.ID)
	})
	// Through a helper in the same package.
	core.On(s, nil, func(ctx context.Context, e created) error { // want `core.On handler blocks: \(\*feature.Module\).notify → \(feature.sender\).CreateMessage`
		return m.notify(ctx)
	})
	// A method value.
	core.On(s, nil, m.onEdit) // want `core.On handler blocks: \(\*feature.Module\).onEdit → \(\*http.Client\).Do`
	// An interface over http.Client, from a key function.
	core.On(s, func(e edited) uint64 { _, _ = m.fetch.Do(nil); return e.ID }, nil) // want `core.On handler blocks: \(feature.doer\).Do`
	// time.Sleep through a local variable holding a literal.
	core.On(s, nil, func(ctx context.Context, e edited) error { // want `core.On handler blocks: Listen func literal → time.Sleep`
		wait := func() { time.Sleep(time.Second) }
		wait()
		return nil
	})
	// A literal passed to another call may be called by it.
	core.On(s, nil, func(ctx context.Context, e edited) error { // want `core.On handler blocks: Listen func literal → \(rest.Members\).GetMember`
		run(func() { _ = m.members.GetMember(1, e.ID) })
		return nil
	})
	// Across packages: remote calls store.
	core.On(s, nil, func(ctx context.Context, e edited) error { // want `core.On handler blocks: remote.Wait → store.Pause → time.Sleep`
		remote.Wait()
		return nil
	})
	core.On(s, nil, m.onCreateRemote) // want `core.On handler blocks: \(\*feature.Module\).onCreateRemote → remote.Send → \(rest.Client\).CreateMessage`
	// Recursion that reaches a sleep, and recursion that doesn't.
	core.On(s, nil, func(ctx context.Context, e edited) error { // want `core.On handler blocks: feature.ping → feature.pong → time.Sleep`
		ping(3)
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e edited) error {
		_ = fib(10)
		return nil
	})
	// Queued work is not a call.
	core.On(s, nil, m.onQueue)
	core.On(s, nil, m.onLater) // want `core.On handler blocks: \(\*feature.Module\).onLater → onLater func literal → time.Sleep`
	// The database and other interfaces aren't followed.
	core.On(s, nil, func(ctx context.Context, e created) error {
		_ = remote.Fine()
		return m.db.Save(ctx)
	})
}

func (m *Module) notify(ctx context.Context) error { // want notify:`reaches \(feature.sender\).CreateMessage`
	return m.send.CreateMessage(1)
}

func (m *Module) onEdit(ctx context.Context, e edited) error { // want onEdit:`reaches \(\*http.Client\).Do`
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
	if err != nil {
		return err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (m *Module) onCreateRemote(ctx context.Context, e created) error { // want onCreateRemote:`reaches remote.Send → \(rest.Client\).CreateMessage`
	return remote.Send(nil)
}

func (m *Module) onQueue(ctx context.Context, e created) error {
	m.q.Enqueue(ctx, actionq.Item{Run: func(ctx context.Context) error {
		return m.bans.AddBan(1, e.ID)
	}})
	m.posts.EnqueueEdit(ctx, func(ctx context.Context) error {
		time.Sleep(time.Second)
		return nil
	})
	m.posts.EnqueueEdit(ctx, m.fetchNow)
	return nil
}

// An Enqueue-like function outside Config.Enqueue doesn't queue: what it is given counts.
func (m *Module) onLater(ctx context.Context, e created) error { // want onLater:`reaches onLater func literal → time.Sleep`
	actionq.Later(func() { time.Sleep(time.Second) })
	return nil
}

func run(f func()) { f() }

func ping(n int) { // want ping:`reaches feature.pong → time.Sleep`
	if n > 0 {
		pong(n - 1)
	}
}

func pong(n int) { // want pong:`reaches time.Sleep`
	if n == 0 {
		time.Sleep(time.Millisecond)
		return
	}
	ping(n - 1)
}

func fib(n int) int {
	if n < 2 {
		return n
	}
	return fib(n-1) + fib(n-2)
}

// Chain is a Trigger.
type Chain struct{ send sender }

var _ core.Trigger = (*Chain)(nil)

func (c *Chain) OnMessage(ctx context.Context, m *core.Message) (core.Verdict, error) { // want OnMessage:`reaches \(\*feature.Chain\).reply → \(feature.sender\).CreateMessage` `Trigger.OnMessage blocks: \(\*feature.Chain\).reply → \(feature.sender\).CreateMessage`
	return 0, c.reply()
}

func (c *Chain) reply() error { // want reply:`reaches \(feature.sender\).CreateMessage`
	return c.send.CreateMessage(1)
}

// Other has an OnMessage that isn't core.Trigger's: not a root.
type Other struct{}

func (Other) OnMessage(m *core.Message) error { // want OnMessage:`reaches time.Sleep`
	time.Sleep(time.Second)
	return nil
}

func (m *Module) fetchNow(ctx context.Context) error { // want fetchNow:`reaches \(\*feature.Module\).onEdit → \(\*http.Client\).Do`
	return m.onEdit(ctx, edited{})
}
