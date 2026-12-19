package search

import (
	"path/filepath"
	"testing"
)

func TestListReturnsEveryNoteThatPassesTheFiltersByPathWithItsStatus(t *testing.T) {
	root, db := t.TempDir(), filepath.Join(t.TempDir(), "x.sqlite")
	write(t, root, "tasks/b.md", "---\ntype: task\nstatus: todo\n---\n# B\n")
	write(t, root, "tasks/a.md", "---\ntype: task\nstatus: done\n---\n# A\n")
	write(t, root, "notes/c.md", "---\ntype: note\n---\n# C\n")
	ix := open(t, root, db)
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	fs, _ := ParseFilters([]string{"type=task"})
	hits, err := ix.List(fs)
	if err != nil || len(hits) != 2 || hits[0].Path != "tasks/a.md" || hits[0].Status != "done" || hits[1].Status != "todo" {
		t.Errorf("%+v %v", hits, err)
	}
	if all, _ := ix.List(nil); len(all) != 3 {
		t.Errorf("no filter: %d notes", len(all))
	}
}
