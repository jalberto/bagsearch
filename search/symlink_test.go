package search

import (
	"os"
	"path/filepath"
	"testing"
)

// A note that links to a file outside the bag is not indexed.
func TestSyncSkipsLinkedFiles(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.md")
	os.WriteFile(outside, []byte("# Secret\n\nhunter2\n"), 0o644)
	root := t.TempDir()
	write(t, root, "ok.md", "# Ok\n\nhunter3\n")
	if err := os.Symlink(outside, filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	ix := open(t, root, filepath.Join(t.TempDir(), "x.sqlite"))
	if st, err := ix.Sync(); err != nil || st.Files != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	if hits, _ := ix.Keyword("hunter2", 10); len(hits) != 0 {
		t.Errorf("linked file found: %+v", hits)
	}
}
