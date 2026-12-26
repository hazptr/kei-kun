// Package logtest keeps what a test's code logs. Test-only.
package logtest

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
)

// Record is a logged record.
type Record struct {
	Time    time.Time
	Level   slog.Level
	Message string
	// Attrs are the record's attributes and its logger's, as text; one in a group is "group.key".
	Attrs map[string]string
	Err   error // the attribute "err", nil when it is no error
	line  string
}

// String is "LEVEL message key=value …", the logger's own attributes last.
func (r Record) String() string { return r.line }

// Log is a slog.Handler that keeps every record of its loggers. The zero value is ready.
type Log struct {
	mu      sync.Mutex
	all     []Record
	waiters map[string]chan struct{}
}

// Enabled keeps every level.
func (l *Log) Enabled(context.Context, slog.Level) bool { return true }

// Handle keeps r.
func (l *Log) Handle(ctx context.Context, r slog.Record) error {
	return derived{log: l}.Handle(ctx, r)
}

// WithAttrs is l for a logger with attributes.
func (l *Log) WithAttrs(as []slog.Attr) slog.Handler { return derived{log: l, attrs: as} }

// WithGroup is l: groups aren't kept.
func (l *Log) WithGroup(string) slog.Handler { return l }

// All are the records, in order.
func (l *Log) All() []Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.all)
}

// Find are the records with message msg, at any level.
func (l *Log) Find(msg string) []Record {
	return l.where(func(r *Record) bool { return r.Message == msg })
}

// At are the records at level with message msg ("" any).
func (l *Log) At(level slog.Level, msg string) []Record {
	return l.where(func(r *Record) bool { return r.Level == level && (msg == "" || r.Message == msg) })
}

// Errors are the records at error level or above.
func (l *Log) Errors() []Record {
	return l.where(func(r *Record) bool { return r.Level >= slog.LevelError })
}

func (l *Log) where(keep func(*Record) bool) []Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Record
	for i := range l.all {
		if keep(&l.all[i]) {
			out = append(out, l.all[i])
		}
	}
	return out
}

// Logged is closed once a record with message msg has been logged.
func (l *Log) Logged(msg string) <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch, ok := l.waiters[msg]
	if ok {
		return ch
	}
	ch = make(chan struct{})
	if slices.ContainsFunc(l.all, func(r Record) bool { return r.Message == msg }) {
		close(ch)
		return ch
	}
	if l.waiters == nil {
		l.waiters = map[string]chan struct{}{}
	}
	l.waiters[msg] = ch
	return ch
}

// derived is a Log for a logger with attributes.
type derived struct {
	log   *Log
	attrs []slog.Attr
}

func (derived) Enabled(context.Context, slog.Level) bool { return true }

func (d derived) Handle(_ context.Context, r slog.Record) error {
	rec := Record{Time: r.Time, Level: r.Level, Message: r.Message, Attrs: map[string]string{}}
	var line strings.Builder
	line.WriteString(r.Level.String() + " " + r.Message)
	add := func(key string, v slog.Value) {
		if _, ok := rec.Attrs[key]; !ok {
			rec.Attrs[key] = v.String()
		}
		line.WriteString(" " + key + "=" + v.String())
	}
	attr := func(a slog.Attr) bool {
		a.Value = a.Value.Resolve()
		if err, ok := a.Value.Any().(error); ok && a.Key == "err" {
			rec.Err = err
		}
		if a.Value.Kind() != slog.KindGroup {
			add(a.Key, a.Value)
			return true
		}
		for _, in := range a.Value.Group() {
			add(a.Key+"."+in.Key, in.Value)
		}
		return true
	}
	r.Attrs(attr)
	for _, a := range d.attrs {
		attr(a)
	}
	rec.line = line.String()
	d.log.mu.Lock()
	defer d.log.mu.Unlock()
	d.log.all = append(d.log.all, rec)
	if ch, ok := d.log.waiters[rec.Message]; ok {
		close(ch)
		delete(d.log.waiters, rec.Message)
	}
	return nil
}

func (d derived) WithAttrs(as []slog.Attr) slog.Handler {
	return derived{log: d.log, attrs: slices.Concat(d.attrs, as)}
}

func (d derived) WithGroup(string) slog.Handler { return d }

// Buffer is a bytes.Buffer safe for concurrent use: the destination of a real handler whose text a
// test reads. The zero value is ready.
type Buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p) //nolint:wrapcheck // it never fails
}

func (b *Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}
