package search

import (
	"io/fs"
	slashpath "path"
	"path/filepath"
	"strings"
)

// notePaths lists the notes under the root that no .gitignore file ignores, by
// path relative to the root.
func (ix *Index) notePaths() ([]string, error) {
	ig, err := newIgnorer(ix.Root)
	if err != nil {
		return nil, err
	}
	defer ig.top.Close()
	var paths []string
	err = filepath.WalkDir(ix.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(ix.Root, path)
		if err != nil {
			return err
		}
		inTop := slashpath.Join(ig.root, filepath.ToSlash(rel))
		if d.IsDir() {
			if path != ix.Root && (strings.HasPrefix(d.Name(), ".") || ig.ignored(inTop, true)) {
				return filepath.SkipDir
			}
			return ig.enter(inTop)
		}
		// A link to a file outside the bag would put that file in the index and its hits.
		// ._name.md is a macOS resource fork: binary, never a note.
		if strings.HasSuffix(d.Name(), ".md") && !strings.HasPrefix(d.Name(), "._") && d.Type().IsRegular() && !ig.ignored(inTop, false) {
			paths = append(paths, rel)
		}
		return nil
	})
	return paths, err
}
