//go:build unix

package config

import (
	"os"
	"syscall"
)

// sharedFolder reports whether other users can add files to a folder: every
// user can write to it, and it either has the sticky bit, like /tmp, or
// belongs to another user. A folder of the user's own without the sticky bit
// does not count, because some checkouts have every folder writable by all,
// such as those on Windows drives under WSL or in CI containers that use
// umask 0000, and they would otherwise never find their configuration.
func sharedFolder(info os.FileInfo) bool {
	mode := info.Mode()
	if mode.Perm()&0o002 == 0 {
		return false
	}
	if mode&os.ModeSticky != 0 {
		return true
	}
	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(stat.Uid) != os.Getuid()
}
