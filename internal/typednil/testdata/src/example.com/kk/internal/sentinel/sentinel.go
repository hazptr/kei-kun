// Package sentinel exports pointer sentinels for typed's cross-package cases.
package sentinel

// Err is a concrete error pointer type.
type Err struct{ Code int }

func (e *Err) Error() string { return "sentinel" }

// ErrGone is a sentinel: only its initialiser assigns it.
var ErrGone = &Err{Code: 410} // want ErrGone:"sentinel"

// ErrMoved is reassigned below, so it is not a sentinel.
var ErrMoved = &Err{Code: 301}

// ErrTaken has its address taken below, so it is not a sentinel.
var ErrTaken = &Err{Code: 409}

// Reset reassigns ErrMoved.
func Reset() { ErrMoved = nil }

// Ptr takes ErrTaken's address.
func Ptr() **Err { return &ErrTaken }
