//go:build !unix

package config

import "os"

// sharedFolder reports whether other users can add files to a folder.
// Outside Unix there is no permission bit for every user, and Go reports
// every folder as writable by all, so no folder counts.
func sharedFolder(os.FileInfo) bool {
	return false
}
