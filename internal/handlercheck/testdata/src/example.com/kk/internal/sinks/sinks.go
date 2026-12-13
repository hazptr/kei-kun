// Package sinks has one handler per kind of blocking operation.
package sinks

import (
	"context"
	"net"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"example.com/kk/internal/actionq"
	"example.com/kk/internal/core"
)

type ev struct{}

type Module struct {
	ch     chan int
	wake   chan struct{}
	wg     sync.WaitGroup
	cond   *sync.Cond
	timer  *time.Timer
	dialer *net.Dialer
	cmd    *exec.Cmd
	tr     *http.Transport
	rt     http.RoundTripper
	q      *actionq.Queue
}

func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: <-m.ch`
		<-m.ch
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: <-m.ch`
		v, ok := <-m.ch
		_, _ = v, ok
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: channel send`
		m.ch <- 1
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: select without default`
		select {
		case m.ch <- 1:
		case <-ctx.Done():
		}
		return nil
	})
	// A non-blocking send and receive, as on a 1-buffered wake channel.
	core.On(s, nil, func(ctx context.Context, e ev) error {
		select {
		case m.wake <- struct{}{}:
		default:
		}
		select {
		case v := <-m.ch:
			_ = v
		default:
		}
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: range over channel`
		for range m.ch {
		}
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: <-ctx.Done\(\)`
		<-ctx.Done()
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: <-time.After\(time.Second\)`
		<-time.After(time.Second)
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: <-m.timer.C`
		<-m.timer.C
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*sync.WaitGroup\).Wait`
		m.wg.Wait()
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*sync.Cond\).Wait`
		m.cond.Wait()
		return nil
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: net.Dial`
		_, err := net.Dial("tcp", "example.com:443")
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*net.Dialer\).DialContext`
		_, err := m.dialer.DialContext(ctx, "tcp", "example.com:443")
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*exec.Cmd\).Run`
		return m.cmd.Run()
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*exec.Cmd\).Output`
		_, err := m.cmd.Output()
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*exec.Cmd\).CombinedOutput`
		_, err := m.cmd.CombinedOutput()
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*exec.Cmd\).Wait`
		return m.cmd.Wait()
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*http.Transport\).RoundTrip`
		_, err := m.tr.RoundTrip(nil)
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(http.RoundTripper\).RoundTrip`
		_, err := m.rt.RoundTrip(nil)
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: http.Get`
		_, err := http.Get("https://example.com")
		return err
	})
	core.On(s, nil, func(ctx context.Context, e ev) error { // want `core.On handler blocks: \(\*actionq.Queue\).Drain`
		return m.q.Drain(ctx)
	})
	// Non-blocking calls of the same packages pass.
	core.On(s, nil, func(ctx context.Context, e ev) error {
		m.wg.Add(1)
		m.cond.Signal()
		_ = m.timer.Stop()
		_ = exec.Command("true")
		close(m.wake)
		return nil
	})
}
