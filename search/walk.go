package search

import (
	"fmt"
	"io/fs"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"strings"
)

// tracked is the set of notes that git tracks, nil when Tracked is off.
func (ix *Index) tracked() (map[string]bool, error) {
	if !ix.Tracked {
		return nil, nil
	}
	// fsmonitor is a command that the repo's own config can name.
	c := exec.Command("git", "-c", "core.fsmonitor=false", "ls-files", "-z", "--", "*.md")
	c.Dir = ix.Root
	out, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("list the notes that git tracks: %w", err)
	}
	set := map[string]bool{}
	for p := range strings.SplitSeq(string(out), "\x00") {
		set[filepath.FromSlash(p)] = true
	}
	return set, nil
}

// notePaths lists the notes under the root that no .gitignore file and no
// Exclude pattern ignores, by path relative to the root.
func (ix *Index) notePaths() ([]string, error) {
	ig, err := newIgnorer(ix.Root)
	if err != nil {
		return nil, err
	}
	defer ig.top.Close()
	tracked, err := ix.tracked()
	if err != nil {
		return nil, err
	}
	exclude := []ignoreFile{{rules: parseIgnore(strings.Join(ix.Exclude, "\n"))}}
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
		out := ig.ignored(inTop, d.IsDir()) || ignoredBy(exclude, filepath.ToSlash(rel), d.IsDir())
		if d.IsDir() {
			if path != ix.Root && (strings.HasPrefix(d.Name(), ".") || out) {
				return filepath.SkipDir
			}
			return ig.enter(inTop)
		}
		// A link to a file outside the bag would put that file in the index and its hits.
		// ._name.md is a macOS resource fork: binary, never a note.
		if strings.HasSuffix(d.Name(), ".md") && !strings.HasPrefix(d.Name(), "._") && d.Type().IsRegular() && !out && (tracked == nil || tracked[rel]) {
			paths = append(paths, rel)
		}
		return nil
	})
	return paths, err
}
