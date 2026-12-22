package main

// The import fails to build without GOEXPERIMENT=simd, which the engine needs to be fast enough.
import "simd/archsimd"

// hasAVX2 reports whether the CPU runs the engine at a usable speed (ADR 0028: over ten times
// slower without).
func hasAVX2() bool { return archsimd.X86.AVX2() }
