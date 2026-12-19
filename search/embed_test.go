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
		if words(c) > 64 {
			t.Errorf("chunk %d has %d words, over 64", i, words(c))
		}
		if !strings.HasPrefix(c, "T\n\n") {
			t.Errorf("chunk %d does not start with the title", i)
		}
	}
	if !strings.Contains(chunks[0], "S") {
		t.Error("the first chunk lacks the summary")
	}
}

func TestFuseWeighsLists(t *testing.T) {
	a := []Hit{{Path: "x"}, {Path: "y"}}
	b := []Hit{{Path: "y"}, {Path: "z"}}
	got := fuse([][]Hit{a, b}, []float64{1, 0.5})
	if got[0].Path != "y" || len(got) != 3 {
		t.Fatalf("got %v", got)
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
