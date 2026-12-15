package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// MarkerFile is the file that marks a folder as an opencurdle configuration.
// Every .hcl file next to it belongs to the configuration.
const MarkerFile = "opencurdle.hcl"

// pointerFiles are the files, relative to a folder, that point to a
// configuration elsewhere: the plain dotfile and the .config folder of the
// dotconfig convention. Neither ends in .hcl at the top level, so a pointer is
// never loaded as part of a configuration.
var pointerFiles = []string{".opencurdle", filepath.Join(".config", "opencurdle.hcl")}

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
func (l *Loader) FindDir(start string) (string, hcl.Diagnostics) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", errorDiag("Failed to find the configuration", "Could not resolve %s: %s.", start, err)
	}
	from := dir

	for {
		if exists(filepath.Join(dir, MarkerFile)) {
			return dir, nil
		}

		var pointers []string
		for _, name := range pointerFiles {
			if exists(filepath.Join(dir, name)) {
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
		if exists(filepath.Join(dir, ".git")) || parent == dir {
			return "", errorDiag("No configuration found",
				"No folder from %s up to %s has %s, %s or %s. Run opencurdle inside the configuration folder, add a pointer file, or name the folder with --dir.",
				from, dir, MarkerFile, pointerFiles[0], pointerFiles[1])
		}
		dir = parent
	}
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
	if !exists(filepath.Join(dir, MarkerFile)) {
		return "", append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid configuration pointer",
			Detail:   fmt.Sprintf("%s points to %s, which has no %s.", filename, dir, MarkerFile),
			Subject:  attr.Expr.Range().Ptr(),
		})
	}

	return dir, diags
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func errorDiag(summary, format string, args ...any) hcl.Diagnostics {
	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  summary,
		Detail:   strings.TrimSpace(fmt.Sprintf(format, args...)),
	}}
}
