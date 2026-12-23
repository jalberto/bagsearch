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

// A docid, a file id and a path find their note first, even when another note
// repeats the same words in its text.
func TestKeywordFindsANoteByDocidFileIdAndPath(t *testing.T) {
	root, db := t.TempDir(), filepath.Join(t.TempDir(), "x.sqlite")
	write(t, root, "tasks/runs-only-while-it-searches.md", "---\ntitle: The index\n---\nIt loads late.\n")
	write(t, root, "decisions/removal.md", "---\ntitle: Removal\n---\nWe decided that runs only while it searches, runs only while it searches.\n")
	ix := open(t, root, db)
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	first := func(q string) Hit {
		t.Helper()
		hits, err := ix.Keyword(q, 5)
		if err != nil || len(hits) == 0 {
			t.Fatalf("%q: %+v %v", q, hits, err)
		}
		return hits[0]
	}
	want := "tasks/runs-only-while-it-searches.md"
	docid := first("runs-only-while-it-searches").DocID
	for _, q := range []string{"runs-only-while-it-searches", "#" + docid, docid, want, "tasks/runs-only-while-it-searches"} {
		if got := first(q).Path; got != want {
			t.Errorf("%q: %s, want %s", q, got, want)
		}
	}
}

// An index of the version before ids still opens: Open rebuilds its keyword table.
func TestOpenUpgradesAnIndexWithTheOldKeywordTable(t *testing.T) {
	root, db := t.TempDir(), filepath.Join(t.TempDir(), "x.sqlite")
	write(t, root, "notes/a.md", "# A\n\nquagga\n")
	ix := open(t, root, db)
	if _, err := ix.db.Exec(`DROP TABLE docs_fts; CREATE VIRTUAL TABLE docs_fts USING fts5(title, body); UPDATE meta SET value='4' WHERE key='version'`); err != nil {
		t.Fatal(err)
	}
	ix.Close()
	ix = open(t, root, db)
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	if hits, err := ix.Keyword("quagga", 3); err != nil || len(hits) != 1 {
		t.Errorf("%+v %v", hits, err)
	}
}

// A long note whose section answers comes before one with the words far apart,
// is one hit, and all its sections leave with it.
func TestKeywordRanksANoteByItsBestSection(t *testing.T) {
	root, db := t.TempDir(), filepath.Join(t.TempDir(), "x.sqlite")
	filler := strings.Repeat("other matters filled this part. ", 60)
	write(t, root, "long.md", "# Long\n\n## One\n\n"+filler+"\n\n## Two\n\nquagga zebra\n\n## Three\n\nquagga "+filler)
	write(t, root, "apart.md", "# Apart\n\n## One\n\nquagga is here\n\n## Two\n\nzebra is here\n")
	ix := open(t, root, db)
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	hits, err := ix.Search("quagga zebra", ModeKeyword, 5)
	if err != nil || len(hits) != 2 || hits[0].Path != "long.md" || hits[0].Heading != "Long > Two" {
		t.Fatalf("%+v %v", hits, err)
	}
	os.Remove(filepath.Join(root, "long.md"))
	write(t, root, "apart.md", "# Apart\n\nnothing\n")
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	var n int
	ix.db.QueryRow(`SELECT count(*) FROM docs_fts`).Scan(&n)
	if n != 1 {
		t.Errorf("%d keyword rows left, want 1", n)
	}
}
