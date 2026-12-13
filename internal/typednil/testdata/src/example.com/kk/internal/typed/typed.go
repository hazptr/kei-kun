// Package typed holds each conversion and result the pass reports or passes.
package typed

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"

	"example.com/kk/internal/sentinel"
)

// MyErr is a concrete error pointer type.
type MyErr struct{ Code int }

func (e *MyErr) Error() string { return fmt.Sprint(e.Code) }

// Refusal is exempt from the results rule (AllowResults).
type Refusal struct{ Status int }

func (r *Refusal) Error() string { return fmt.Sprint(r.Status) }

// Value implements error on its value: never nil, never reported.
type Value struct{}

func (Value) Error() string { return "value" }

var pkgErr error = (*MyErr)(nil) // want `\*MyErr converted to error may be a typed nil`

func find() *MyErr { return nil } // want `result \*MyErr is a concrete error pointer`

func pair() (int, *MyErr) { return 0, nil } // want `result \*MyErr is a concrete error pointer`

func lit() error {
	f := func() *MyErr { return nil } // want `result \*MyErr is a concrete error pointer`
	_ = f
	return nil
}

func bare() error {
	var e *MyErr
	return e // want `\*MyErr converted to error may be a typed nil`
}

func fromCall() error {
	return find() // want `\*MyErr converted to error may be a typed nil`
}

func wrapped(e *MyErr) error {
	return fmt.Errorf("wrap: %w", e) // want `\*MyErr converted to any may be a typed nil`
}

func joined(e *MyErr) error {
	return errors.Join(errors.New("x"), e) // want `\*MyErr converted to error may be a typed nil`
}

type holder struct{ err error }

func stored(e *MyErr, h *holder) error {
	h.err = e // want `\*MyErr converted to error may be a typed nil`
	var err error = e
	return err // want `\*MyErr converted to error may be a typed nil`
}

func (e *MyErr) self() error {
	return e // want `\*MyErr converted to error may be a typed nil`
}

func literal() error {
	return &MyErr{Code: 1}
}

func allocated() error {
	e := new(MyErr)
	return e
}

func address() error {
	var e MyErr
	return &e
}

func eitherLiteral(b bool) error {
	e := &MyErr{Code: 1}
	if b {
		e = &MyErr{Code: 2}
	}
	return e
}

func eitherNil(b bool) error {
	var e *MyErr
	if b {
		e = &MyErr{Code: 2}
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

func checked(e *MyErr) error {
	if e != nil {
		return e
	}
	return nil
}

func checkedEarly(e *MyErr) error {
	if e == nil {
		return nil
	}
	return fmt.Errorf("wrap: %w", e)
}

func checkedAnd(e *MyErr, b bool) error {
	if b && e != nil {
		return e
	}
	return nil
}

func checkedWrongBranch(e *MyErr) error {
	if e == nil {
		return e // want `\*MyErr converted to error may be a typed nil`
	}
	return nil
}

func asChecked(err error) error {
	var me *MyErr
	if errors.As(err, &me) && me != nil {
		return me
	}
	return nil
}

func asUnchecked(err error) error {
	var me *MyErr
	if errors.As(err, &me) {
		return me // want `\*MyErr converted to error may be a typed nil`
	}
	return nil
}

func asserted(err error) error {
	if me, ok := err.(*MyErr); ok {
		return me // want `\*MyErr converted to error may be a typed nil`
	}
	return nil
}

func value() error {
	return Value{}
}

func refuse(ok bool) *Refusal {
	if ok {
		return nil
	}
	return &Refusal{Status: 403}
}

func refuseChecked(ok bool) error {
	if r := refuse(ok); r != nil {
		return r
	}
	return nil
}

func refuseUnchecked(ok bool) error {
	return refuse(ok) // want `\*Refusal converted to error may be a typed nil`
}

func urlNil() error {
	var ue *url.Error
	return ue // want `\*net/url.Error converted to error may be a typed nil`
}

func urlWrapped(ue *url.Error) error {
	return fmt.Errorf("fetch: %w", ue) // want `\*net/url.Error converted to any may be a typed nil`
}

func opNil(err error) error {
	var oe *net.OpError
	if errors.As(err, &oe) {
		return oe // want `\*net.OpError converted to error may be a typed nil`
	}
	return nil
}

func stdlibLiteral() error {
	return &net.OpError{Op: "dial", Err: errors.New("refused")}
}

func stdlibResult() *url.Error { // want `result \*net/url.Error is a concrete error pointer`
	return &url.Error{Op: "Get", URL: "x", Err: errors.New("x")}
}

// Ptr is an alias of a concrete error pointer type.
type Ptr = *MyErr

func aliased() Ptr { return nil } // want `result \*MyErr is a concrete error pointer`

func aliasedNil() error {
	var p Ptr
	return p // want `\*MyErr converted to error may be a typed nil`
}

func maybe(b bool) error {
	var e *MyErr
	if b {
		e = find()
	}
	if e != nil {
		return e
	}
	return nil
}

func defaulted(e *MyErr) error {
	if e == nil {
		e = &MyErr{Code: 1}
	}
	return e
}

func defaultedWrong(e *MyErr) error {
	if e != nil {
		e = &MyErr{Code: 1}
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

func checkedThenMerged(e *MyErr) error {
	if e != nil {
		log.Print("set")
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

func emptyCheck(e *MyErr) error {
	if e != nil {
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

func emptyCheckMerged(b bool) error {
	e := &MyErr{Code: 1}
	if b {
		e = find()
		if e != nil {
		}
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

func comparedToOther(e, other *MyErr) error {
	if e != other {
		return e // want `\*MyErr converted to error may be a typed nil`
	}
	return nil
}

func throughPointer(p **MyErr) error {
	if *p != nil {
		return *p // want `\*MyErr converted to error may be a typed nil`
	}
	return nil
}

type errHolder struct{ e *MyErr }

func throughField(h *errHolder) error {
	if h.e != nil {
		return h.e // want `\*MyErr converted to error may be a typed nil`
	}
	return nil
}

func oneCheckedEdge(b bool) error {
	var e *MyErr
	if b {
		e = find()
		if e == nil {
			return nil
		}
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

func bothCheckedEdges(b bool) error {
	e := find()
	if b {
		e = find()
	}
	if e == nil {
		return nil
	}
	return e
}

func eachEdgeChecked(b bool) error {
	var e *MyErr
	if b {
		e = find()
		if e == nil {
			return nil
		}
	} else {
		e = &MyErr{Code: 2}
	}
	return e
}

func loopLiterals(n int, b bool) error {
	e := &MyErr{Code: 1}
	for i := 0; i < n; i++ {
		if b {
			e = &MyErr{Code: i}
		}
	}
	return e
}

func loopNil(n int) error {
	var e *MyErr
	for i := 0; i < n; i++ {
		e = &MyErr{Code: i}
	}
	return e // want `\*MyErr converted to error may be a typed nil`
}

type embeds struct{ m MyErr }

func fieldAddress(h *embeds) error {
	return &h.m
}

func elemAddress(s []MyErr) error {
	return &s[0]
}

var errOwn = &MyErr{Code: 7} // want errOwn:"sentinel"

var errReset = &MyErr{Code: 8}

func resetOwn() { errReset = nil }

func ownSentinel() error {
	return errOwn
}

func ownReassigned() error {
	return errReset // want `\*MyErr converted to error may be a typed nil`
}

func foreignSentinel() error {
	return sentinel.ErrGone
}

func foreignReassigned() error {
	return sentinel.ErrMoved // want `\*example.com/kk/internal/sentinel.Err converted to error may be a typed nil`
}

func foreignTaken() error {
	return sentinel.ErrTaken // want `\*example.com/kk/internal/sentinel.Err converted to error may be a typed nil`
}

func foreignAssigned() {
	sentinel.ErrGone = nil // want `ErrGone is a sentinel error of sentinel: only read it outside its package`
}

func formatted(e *MyErr) {
	log.Print(e) // want `\*MyErr converted to any may be a typed nil`
}

func compared(e *MyErr, err error) bool {
	return err == e // want `\*MyErr converted to error may be a typed nil`
}

func panicked(e *MyErr) {
	panic(e) // want `\*MyErr converted to any may be a typed nil`
}

func matched(err error, e *MyErr) bool {
	return errors.Is(err, e) // want `\*MyErr converted to error may be a typed nil`
}

// generic converts a type parameter's value, which the pass doesn't follow (a gap).
func generic[P error](p P) error {
	return p
}

var _ = generic[*MyErr]
