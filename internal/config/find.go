package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/hashicorp/hcl/v2"
)

// MarkerFile is the file that marks a folder as an OpenCurdle configuration.
// Every .hcl file next to it belongs to the configuration.
const MarkerFile = "curdle.hcl"

// pointerFiles are the files, relative to a folder, that point to a
// configuration elsewhere: the plain dotfile and the .config folder of the
// dotconfig convention. Neither ends in .hcl at the top level, so a pointer is
// never loaded as part of a configuration.
var pointerFiles = []string{".curdle", filepath.Join(".config", "curdle.hcl")}

var pointerSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "dir", Required: true},
	},
}

// FindDir searches for the configuration folder, starting at start and going
// up like git does. A folder is the configuration when it has a MarkerFile,
// and it points to the configuration when it has a pointer file, whose dir is
// relative to the folder holding it. The search stops at the repository root,
// the first folder with a .git entry, or at the filesystem root.
//
// Outside a repository, the search would otherwise reach folders that other
// people control. So it never looks in the home folder or above it, where
// .config/curdle.hcl would be the user's own settings rather than a pointer,
// nor in a folder that other users can add files to, such as /tmp, where
// anyone could plant a configuration whose commands curdle would then run.
func (l *Loader) FindDir(start string) (string, hcl.Diagnostics) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", errorDiag("Failed to find the configuration", "Could not resolve %s: %s.", start, err)
	}
	from := dir
	home := homeDir()

	// last is the last folder searched, for the error when nothing is found.
	var last, stop string
	for {
		info, err := os.Stat(dir)
		switch {
		case err == nil && home != nil && os.SameFile(info, home):
			stop = " The search does not look in your home folder or above it."
		case err == nil && sharedFolder(info):
			stop = fmt.Sprintf(" The search does not look in %s, because other users can add files to it.", dir)
		}
		if stop != "" {
			break
		}
		last = dir

		if isFile(filepath.Join(dir, MarkerFile)) {
			return dir, nil
		}

		var pointers []string
		for _, name := range pointerFiles {
			if isFile(filepath.Join(dir, name)) {
				pointers = append(pointers, filepath.Join(dir, name))
			}
		}
		switch len(pointers) {
		case 0:
		case 1:
			return l.followPointer(dir, pointers[0])
		default:
			return "", errorDiag("Conflicting configuration pointers",
				"Both %s and %s point to a configuration. Keep one of them.", pointers[0], pointers[1])
		}

		parent := filepath.Dir(dir)
		if hasEntry(filepath.Join(dir, ".git")) || parent == dir {
			break
		}
		dir = parent
	}

	if last == "" {
		return "", errorDiag("No configuration found",
			"No folder was searched for %s, %s or %s.%s Run curdle inside the configuration folder, or name the folder with --dir.",
			MarkerFile, pointerFiles[0], pointerFiles[1], stop)
	}

	return "", errorDiag("No configuration found",
		"No folder from %s up to %s has %s, %s or %s.%s Run curdle inside the configuration folder, add a pointer file, or name the folder with --dir.",
		from, last, MarkerFile, pointerFiles[0], pointerFiles[1], stop)
}

// repositoryRoot returns the nearest folder from dir up that has a .git
// entry, the root of the repository that holds dir.
func repositoryRoot(dir string) (string, bool) {
	for {
		if hasEntry(filepath.Join(dir, ".git")) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// homeDir returns the user's home folder, or nil when there is none.
func homeDir() os.FileInfo {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	info, err := os.Stat(home)
	if err != nil {
		return nil
	}

	return info
}

// followPointer reads a pointer file and returns the configuration folder it
// names.
func (l *Loader) followPointer(base, filename string) (string, hcl.Diagnostics) {
	file, diags := l.parser.ParseHCLFile(filename)
	if diags.HasErrors() {
		return "", diags
	}

	content, moreDiags := file.Body.Content(pointerSchema)
	diags = append(diags, moreDiags...)
	if diags.HasErrors() {
		return "", diags
	}

	attr := content.Attributes["dir"]
	rel, moreDiags := evalString(attr, nil, noRefScope.with("a configuration pointer"))
	diags = append(diags, moreDiags...)
	if diags.HasErrors() {
		return "", diags
	}

	dir := filepath.Clean(filepath.Join(base, filepath.FromSlash(rel)))
	if filepath.IsAbs(filepath.FromSlash(rel)) {
		dir = filepath.Clean(filepath.FromSlash(rel))
	}
	if !isFile(filepath.Join(dir, MarkerFile)) {
		return "", append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid configuration pointer",
			Detail:   fmt.Sprintf("%s points to %s, which has no %s.", filename, dir, MarkerFile),
			Subject:  attr.Expr.Range().Ptr(),
		})
	}

	return dir, diags
}

// isFile reports whether path is a configuration or pointer file. A folder
// of that name is not one, and neither is a path through a regular file, such
// as .config/curdle.hcl next to a file named .config. Any other error, such as
// a folder that cannot be read, counts as a file, so that the search fails on
// reading it rather than skipping it for a configuration further up that
// someone else may have planted.
func isFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return !missing(err)
	}

	return info.Mode().IsRegular()
}

// hasEntry reports whether path exists as anything, such as a .git folder or
// the .git file of a worktree. An error other than a missing entry counts as
// one, for the same reason as in isFile.
func hasEntry(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !missing(err)
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func errorDiag(summary, format string, args ...any) hcl.Diagnostics {
	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  summary,
		Detail:   strings.TrimSpace(fmt.Sprintf(format, args...)),
	}}
}
