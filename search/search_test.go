package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, root, db string) *Index {
	t.Helper()
	ix, err := Open(db, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	return ix
}

func TestSyncAndKeywordSearch(t *testing.T) {
	root, db := t.TempDir(), filepath.Join(t.TempDir(), "x.sqlite")
	write(t, root, "notes/a.md", "---\ntitle: Forgejo upgrades\nsummary: Follow each stable release.\n---\nUpgrade Forgejo with the LTS release.\n")
	write(t, root, "notes/b.md", "# Tea\n\nHow to brew tea.\n")
	write(t, root, ".hidden/c.md", "forgejo hidden\n")
	ix := open(t, root, db)

	st, err := ix.Sync()
	if err != nil || st.Files != 2 || st.Changed != 2 {
		t.Fatalf("first sync: %+v %v", st, err)
	}
	hits, err := ix.Keyword("how do we upgrade forgejo?", 10)
	if err != nil || len(hits) != 1 || hits[0].Path != "notes/a.md" || hits[0].Title != "Forgejo upgrades" {
		t.Fatalf("hits: %+v %v", hits, err)
	}
	if len(hits[0].DocID) != 6 || !strings.Contains(hits[0].Snippet, ">>>") {
		t.Errorf("docid or snippet: %+v", hits[0])
	}

	// A sync with nothing changed changes nothing; a changed note and a removed one follow.
	if st, _ = ix.Sync(); st.Changed != 0 || st.Removed != 0 {
		t.Errorf("second sync: %+v", st)
	}
	write(t, root, "notes/b.md", "# Coffee\n\nHow to grind coffee.\n")
	os.Remove(filepath.Join(root, "notes/a.md"))
	if st, _ = ix.Sync(); st.Changed != 1 || st.Removed != 1 {
		t.Errorf("third sync: %+v", st)
	}
	if hits, _ = ix.Keyword("forgejo", 10); len(hits) != 0 {
		t.Errorf("removed note found: %+v", hits)
	}
	if hits, _ = ix.Keyword("coffee", 10); len(hits) != 1 || hits[0].Title != "Coffee" {
		t.Errorf("changed note: %+v", hits)
	}
}

func TestRebuildFromTheFilesGivesTheSameHits(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "# Alpha\n\nquagga zebra\n")
	write(t, root, "b.md", "# Beta\n\nquagga\n")
	dbPath := filepath.Join(t.TempDir(), "x.sqlite")
	ix := open(t, root, dbPath)
	ix.Sync()
	before, _ := ix.Keyword("quagga zebra", 10)
	ix.Close()
	for _, f := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		os.Remove(f)
	}
	ix2 := open(t, root, dbPath)
	ix2.Sync()
	after, _ := ix2.Keyword("quagga zebra", 10)
	if len(before) != 2 || len(after) != 2 || before[0] != after[0] || before[1] != after[1] {
		t.Errorf("before %+v after %+v", before, after)
	}
}

func TestKeywordHitGivesTheLinesOfItsSnippet(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "---\ntitle: Alpha\nsummary: About a zebra.\n---\n# Alpha\n\nIntro.\n\n## Results\n\nThe quagga crossed the river.\n\nMore.\n")
	ix := open(t, root, filepath.Join(t.TempDir(), "x.sqlite"))
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []Mode{ModeKeyword, ModeHybrid} {
		hits, err := ix.Search("quagga", mode, 5)
		if err != nil || len(hits) != 1 {
			t.Fatalf("%s: %+v %v", mode, hits, err)
		}
		h := hits[0]
		if h.From != 11 || h.To != 11 || h.Heading != "Alpha > Results" {
			t.Errorf("%s: lines %d-%d under %q, want 11-11 under %q", mode, h.From, h.To, h.Heading, "Alpha > Results")
		}
	}
	// A match in the summary is on a line of the frontmatter, under no heading.
	hits, _ := ix.Search("zebra", ModeKeyword, 5)
	if len(hits) != 1 || hits[0].From != 3 || hits[0].Heading != "" {
		t.Errorf("summary hit: %+v", hits)
	}
}

// A macOS resource-fork file ._note.md is binary, not a note. Embedding its text
// aborted the whole sync, so it is never indexed.
func TestSyncSkipsFilesThatAreNotText(t *testing.T) {
	root, db := t.TempDir(), filepath.Join(t.TempDir(), "x.sqlite")
	write(t, root, "notes/a.md", "# Tea\n\nHow to brew tea.\n")
	write(t, root, "notes/._a.md", "\x00\x05\x16\x07\x00\x02\x00\x00Mac OS X        \x00\x02\x00\x00\x00\x09")
	write(t, root, "notes/bad.md", "ok \xff\xfe broken utf-8\n")
	ix := open(t, root, db)

	st, err := ix.Sync()
	if err != nil || st.Changed != 1 {
		t.Fatalf("sync: %+v %v", st, err)
	}
	if n, _ := ix.Stats(); n.Documents != 1 {
		t.Errorf("documents: %+v", n)
	}
}
