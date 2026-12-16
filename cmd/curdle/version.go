package main

import (
	"runtime/debug"
	"strings"
)

// version is set by release builds with -ldflags "-X main.version=...".
var version string

// buildVersion returns the version of this binary. Release builds carry it
// in version. "go install module@v1.2.3" records the module version in the
// build info, and builds in a git checkout record a version derived from
// the commit, which is all a development build can say about itself.
func buildVersion() string {
	if version != "" {
		return strings.TrimPrefix(version, "v")
	}

	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "unknown"
	}

	return strings.TrimPrefix(info.Main.Version, "v")
}
