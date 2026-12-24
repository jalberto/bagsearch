package search

import (
	"os"
	"testing"

	"github.com/jalberto/bagsearch/internal/lock"
)

// The model does not exist, so a sync that tries to embed fails.
func TestASyncLeavesTheNotesAnotherSyncEmbeds(t *testing.T) {
	root, db := t.TempDir(), t.TempDir()+"/i.sqlite"
	os.WriteFile(root+"/a.md", []byte("# A"), 0o644) // a failure ends the loop below with the sync's result
	ix, err := Open(db, root)
	other, err2 := Open(db, root)
	unlock, err3 := lock.File(db + ".lock") // the other sync is embedding
	if err != nil || err2 != nil || err3 != nil {
		t.Fatal(err, err2, err3)
	}
	ix.Cfg = &Config{Model: root + "/a.md", CPULib: root, Device: CPU}
	done := make(chan error, 1)
	go func() { _, err := ix.Sync(); done <- err }()
	for n := int64(0); n == 0 && len(done) == 0; {
		r, _ := other.db.Exec(`UPDATE docs SET embedded=1`) // the other sync finishes the note
		n, _ = r.RowsAffected()
	}
	unlock()
	if err := <-done; err != nil {
		t.Errorf("the second sync embedded the note again: %v", err)
	}
}
