//go:build unix

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// inForeground reports whether OpenCurdle runs in the foreground of its
// terminal. Pressing Ctrl-C there interrupts every process of the job,
// OpenTofu included. Standard input cannot tell: it is often /dev/null or a
// pipe even in a terminal, and /dev/null is a character device like one.
func inForeground() bool {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		// There is no controlling terminal.
		return false
	}
	defer func() { _ = tty.Close() }()

	pgrp, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)

	return err == nil && pgrp == unix.Getpgrp()
}
