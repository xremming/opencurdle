package render

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Write writes files into dir and returns the paths of the files whose content
// changed. Unchanged files are not rewritten, so that their modification times
// only move when their content does.
func Write(dir string, files []File) ([]string, error) {
	var changed []string
	for _, file := range files {
		target := filepath.Join(dir, filepath.FromSlash(file.Path))

		existing, err := os.ReadFile(target)
		switch {
		case err == nil && bytes.Equal(existing, file.Content):
			continue
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return changed, err
		}

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return changed, err
		}
		if err := os.WriteFile(target, file.Content, 0o644); err != nil {
			return changed, err
		}
		changed = append(changed, file.Path)
	}

	return changed, nil
}
