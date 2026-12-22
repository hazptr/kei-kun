//go:build !amd64

package main

// hasAVX2 is amd64's question only.
func hasAVX2() bool { return true }
