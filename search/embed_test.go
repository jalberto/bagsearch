package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func words(s string) int { return len(strings.Fields(s)) }

func TestChunkKeepsEveryChunkUnderTheLimit(t *testing.T) {
	body := "# A\n\n" + strings.Repeat("alpha beta gamma. ", 200) + "\n\n## B\n\nshort part\n\n## C\n\n" +
		strings.Repeat("one long line without breaks ", 100)
	n := Note{Title: "T", Summary: "S " + strings.Repeat("summary ", 30), Body: body}
	chunks := Chunk(n, 64, words)
	if len(chunks) < 3 {
		t.Fatalf("want several chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if words(c.Text) > 64 {
			t.Errorf("chunk %d has %d words, over 64", i, words(c.Text))
		}
		if !strings.HasPrefix(c.Text, "T\n\n") {
			t.Errorf("chunk %d does not start with the title", i)
		}
	}
	if !strings.Contains(chunks[0].Text, "S") {
		t.Error("the first chunk lacks the summary")
	}
}

func TestFuseAddsAShareOfTheKeywordScoreToTheCosine(t *testing.T) {
	vec := []Hit{{Path: "x", Score: 0.80}, {Path: "y", Score: 0.75}, {Path: "far", Score: 0.2}}
	kw := []Hit{{Path: "y", Score: 12}, {Path: "new", Score: 6}} // "new" has no vector yet
	got := fuse(vec, kw)
	if len(got) != 4 || got[0].Path != "y" || got[1].Path != "x" || got[2].Path != "new" {
		t.Fatalf("got %v", got)
	}
}

func TestChunkDoesNotJoinShortSections(t *testing.T) {
	cs := Chunk(Note{Title: "T", Body: "## A\n\ntea\n\n## B\n\ndisk"}, 64, words)
	if len(cs) != 2 || cs[0].Heading != "A" || cs[1].Heading != "B" {
		t.Fatalf("got %+v", cs)
	}
}

func TestChoosePicksTheDevice(t *testing.T) {
	c := Config{Device: Auto} // no GPU library
	if c.Choose(10000) != CPU {
		t.Error("auto with no GPU library must use the CPU")
	}
	c.GPULib = t.TempDir()
	os.WriteFile(filepath.Join(c.GPULib, "libggml-vulkan.so"), nil, 0o644)
	if c.Choose(1) != CPU {
		t.Error("auto must keep one query on the CPU")
	}
	if g, _ := filepath.Glob("/dev/dri/renderD*"); len(g) > 0 && c.Choose(GPUWorkThreshold) != GPU {
		t.Error("auto must use the GPU for a large job")
	}
	c.Device = CPU
	if c.Choose(10000) != CPU {
		t.Error("the cpu setting wins")
	}
}

func TestWriterStoresOnlyWholeNotes(t *testing.T) {
	ix, err := Open(filepath.Join(t.TempDir(), "i.sqlite"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	ix.db.Exec(`INSERT INTO docs(id, path, title, hash) VALUES (1,'a','a','h'), (2,'b','b','h')`)
	done := make(chan piece, 8)
	v := []float32{1, 0}
	done <- piece{doc: 1, seq: 1, of: 2, vec: v}
	done <- piece{doc: 2, seq: 0, of: 2, vec: v} // note 2 never gets its second chunk
	done <- piece{doc: 1, seq: 0, of: 2, vec: v}
	close(done)
	n, err := ix.writeVectors(done)
	if err == nil || n != 2 {
		t.Fatalf("want 2 chunks and an error for the half note, got %d, %v", n, err)
	}
	var stored int
	ix.db.QueryRow(`SELECT count(*) FROM chunks`).Scan(&stored)
	var embedded int
	ix.db.QueryRow(`SELECT count(*) FROM docs WHERE embedded=1`).Scan(&embedded)
	if stored != 2 || embedded != 1 {
		t.Fatalf("want note 1 whole and note 2 absent, got %d chunks and %d notes", stored, embedded)
	}
}

// A title longer than the model's context leaves no room for the body: the
// chunker must still end, and the embedder cuts the chunk to the context.
func TestChunkEndsWhenTheTitleFillsTheContext(t *testing.T) {
	n := Note{Title: strings.Repeat("word ", 40), Body: "some body text that will not fit"}
	if cs := Chunk(n, 10, words); len(cs) == 0 {
		t.Fatal("no chunk")
	}
}

func TestChunkKeepsHeadingPathAndLines(t *testing.T) {
	text := "---\ntitle: T\nsummary: S\n---\n# Top\n\nintro\n\n## One\n\n```sh\n# not a heading\n```\n\nfirst\n\n## Two\n\n" +
		strings.Repeat("word ", 30) + "\n\n### Deep\n\ndeep text\n"
	lines := strings.Split(text, "\n")
	n := ParseNote("t.md", text)
	if n.Line != 4 {
		t.Fatalf("body starts after %d lines, want 4", n.Line)
	}
	cs := Chunk(n, 20, words)
	var deep *Section
	for i, c := range cs {
		if c.From < 1 || c.To < c.From || c.To > len(lines) {
			t.Fatalf("chunk %d: lines %d-%d", i, c.From, c.To)
		}
		if strings.Contains(c.Text, "deep text") {
			deep = &cs[i]
		}
	}
	if deep == nil || deep.Heading != "Top > Two > Deep" || lines[deep.From-1] != "### Deep" || !strings.Contains(lines[deep.To-1], "deep text") {
		t.Fatalf("deep chunk: %+v", deep)
	}
	if cs[0].Heading != "Top" || lines[cs[0].From-1] != "# Top" {
		t.Errorf("first chunk: %+v", cs[0])
	}
	for _, c := range cs {
		if strings.Contains(c.Text, "not a heading") && c.Heading != "Top > One" {
			t.Errorf("a # line in a code fence changed the heading: %+v", c)
		}
	}
}

func TestWriterKeepsTheSectionOfAChunk(t *testing.T) {
	ix, err := Open(filepath.Join(t.TempDir(), "i.sqlite"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	ix.db.Exec(`INSERT INTO docs(id, path, title, hash) VALUES (1,'a','a','h')`)
	done := make(chan piece, 1)
	done <- piece{doc: 1, of: 1, vec: []float32{1, 0}, head: "A > B", from: 7, to: 12}
	close(done)
	if _, err := ix.writeVectors(done); err != nil {
		t.Fatal(err)
	}
	var head string
	var from, to int
	ix.db.QueryRow(`SELECT heading, from_line, to_line FROM chunks`).Scan(&head, &from, &to)
	if head != "A > B" || from != 7 || to != 12 {
		t.Errorf("got %q %d-%d", head, from, to)
	}
}
