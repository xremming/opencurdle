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
// The start folder is always searched, since the user chose to run curdle
// there. Above it, the search could reach folders that other people control,
// and a configuration's secret sources run commands. So it never looks in a
// folder that other users can add files to, such as /tmp, where anyone could
// plant a configuration. Outside a repository, it also never looks in the
// home folder, whose .config/curdle.hcl is the user's own settings rather
// than a pointer, nor in the folders above it, which belong to the system or
// to other users. Inside one it does, as in containers whose home folder is
// the checkout or a folder inside it.
func (l *Loader) FindDir(start string) (string, hcl.Diagnostics) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", errorDiag("Failed to find the configuration", "Could not resolve %s: %s.", start, err)
	}
	from := dir
	home := findHome()
	// The search ends at the root of a repository, so inside one it reaches
	// the home folder or a folder above it only when that folder is part of
	// the checkout, which the user chose to work in.
	if _, ok := repositoryRoot(dir); ok {
		home = homeFolders{}
	}

	// last is the last folder searched, and skipped the folder above it
	// that the search did not look in, for the error when nothing is found.
	var last, skipped, reason string
	for {
		if dir != from {
			if reason = home.skipReason(dir); reason != "" {
				skipped = dir
				break
			}
		}
		last = dir

		if isFile(filepath.Join(dir, MarkerFile)) {
			return dir, nil
		}

		pointers := findPointers(dir)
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

	searched := fmt.Sprintf("No folder from %s up to %s has %s, %s or %s.",
		from, last, MarkerFile, pointerFiles[0], pointerFiles[1])
	if last == from {
		searched = fmt.Sprintf("%s has no %s, %s or %s.", from, MarkerFile, pointerFiles[0], pointerFiles[1])
	}
	advice := "Run curdle inside the configuration folder, add a pointer file, or name the folder with --dir."

	details := []string{searched}
	if skipped != "" {
		// A configuration in the skipped folder is most likely the one the
		// user meant, so the error says why it was not used and how to use it.
		pointers := findPointers(skipped)
		switch {
		case isFile(filepath.Join(skipped, MarkerFile)):
			details = append(details, fmt.Sprintf("%s has %s, but the search does not look in it, because %s.", skipped, MarkerFile, reason))
			advice = "Run curdle inside it, or name it with --dir."
		case len(pointers) > 0:
			// In the home folder, .config/curdle.hcl is more likely the
			// user's own settings than a pointer, so the error does not call
			// it one.
			name, _ := filepath.Rel(skipped, pointers[0])
			details = append(details, fmt.Sprintf("%s has %s, but the search does not look in it, because %s.", skipped, name, reason))
			advice = "If it points to the configuration, run curdle inside that folder, or name it with --dir."
		default:
			details = append(details, fmt.Sprintf("The search does not look in %s, because %s.", skipped, reason))
		}
	}

	return "", errorDiag("No configuration found", "%s", strings.Join(append(details, advice), " "))
}

// findPointers returns the pointer files in dir.
func findPointers(dir string) []string {
	var pointers []string
	for _, name := range pointerFiles {
		if isFile(filepath.Join(dir, name)) {
			pointers = append(pointers, filepath.Join(dir, name))
		}
	}

	return pointers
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

// homeFolders are the user's home folder and the folders above it.
type homeFolders struct {
	dir   os.FileInfo
	above []os.FileInfo
}

// findHome returns the user's home folder, with no folders when there is
// none. The folders above it are taken both from $HOME as written and with
// symbolic links resolved, since the search goes up the start folder as
// written, which may reach the same folders by either path.
func findHome() homeFolders {
	path, err := os.UserHomeDir()
	if err != nil {
		return homeFolders{}
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return homeFolders{}
	}
	paths := []string{path}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != path {
		paths = append(paths, resolved)
	}

	var h homeFolders
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && h.dir == nil {
			h.dir = info
		}
		for dir := p; filepath.Dir(dir) != dir; {
			dir = filepath.Dir(dir)
			if info, err := os.Stat(dir); err == nil {
				h.above = append(h.above, info)
			}
		}
	}

	return h
}

// skipReason returns why the search does not look in dir, a folder above
// the start folder, or "" when it does. The home folders are empty when the
// start folder is inside a repository.
func (h homeFolders) skipReason(dir string) string {
	info, err := os.Stat(dir)
	if err != nil {
		return ""
	}
	if sharedFolder(info) {
		return "other users can add files to it"
	}
	if h.dir != nil && os.SameFile(info, h.dir) {
		return "it is your home folder and not in a repository"
	}
	for _, above := range h.above {
		if os.SameFile(info, above) {
			return "it is above your home folder and not in a repository"
		}
	}

	return ""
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
