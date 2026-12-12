//go:build ignore

// A file no build compiles: neither its package clause nor its references count.
package elsewhere

var _ = msgRefused("x")
