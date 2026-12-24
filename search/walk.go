package search

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// notePaths lists the notes under the root, by path relative to it.
func (ix *Index) notePaths() ([]string, error) {
	var paths []string
	err := filepath.WalkDir(ix.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != ix.Root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		// A link to a file outside the bag would put that file in the index and its hits.
		// ._name.md is a macOS resource fork: binary, never a note.
		if strings.HasSuffix(d.Name(), ".md") && !strings.HasPrefix(d.Name(), "._") && d.Type().IsRegular() {
			rel, _ := filepath.Rel(ix.Root, path)
			paths = append(paths, rel)
		}
		return nil
	})
	return paths, err
}
