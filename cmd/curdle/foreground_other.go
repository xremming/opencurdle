//go:build !unix

package main

// inForeground reports whether OpenCurdle runs in the foreground of its
// terminal. Interrupts cannot be passed on outside Unix, so the answer only
// decides whether OpenCurdle tries.
func inForeground() bool {
	return false
}
