package search

import (
	"path/filepath"
	"testing"
)

func TestFolderIsAppliedBeforeTheLimit(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/one.md", "ferry ferry ferry\n")
	write(t, root, "b/two.md", "ferry and a long line about many other things\n")
	write(t, root, "bb/three.md", "ferry ferry\n")
	ix := open(t, root, filepath.Join(t.TempDir(), "ix.sqlite"))
	ix.Sync()
	ix.Folder = "b/"
	if hits, _ := ix.Keyword("ferry", 1); len(hits) != 1 || hits[0].Path != "b/two.md" {
		t.Errorf("folder b holds %v", hits)
	}
}
