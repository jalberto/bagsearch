package search

import (
	"path/filepath"
	"testing"
)

// put stores a note with one chunk per vector.
func put(t *testing.T, ix *Index, id int, path, hash string, vs ...[]float32) {
	t.Helper()
	if _, err := ix.db.Exec(`INSERT INTO docs (id, path, title, hash, embedded) VALUES (?, ?, ?, ?, 1)`, id, path, path, hash); err != nil {
		t.Fatal(err)
	}
	for seq, v := range vs {
		if _, err := ix.db.Exec(`INSERT INTO chunks (doc_id, seq, vec) VALUES (?, ?, ?)`, id, seq, encode(v)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNearAndPairsUseTheBestChunkPair(t *testing.T) {
	ix, err := Open(filepath.Join(t.TempDir(), "x.sqlite"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	x, y := []float32{1, 0}, []float32{0, 1}
	put(t, ix, 1, "a.md", "aaaaaaaa", x, y) // two chunks: it is near notes of either
	put(t, ix, 2, "b.md", "bbbbbbbb", x)
	put(t, ix, 3, "c.md", "cccccccc", y)
	put(t, ix, 4, "same.md", "bbbbbbbb", x) // the content of b.md
	vs, err := ix.Vectors("a.md")
	if err != nil || len(vs) != 2 {
		t.Fatalf("vectors %v %v", vs, err)
	}
	if none, _ := ix.Vectors("no.md"); none != nil {
		t.Errorf("a note that is not there has vectors %v", none)
	}
	near, _ := ix.Near(vs, "a.md", 2)
	if len(near) != 2 || near[0].Score != 1 || near[1].Score != 1 {
		t.Errorf("near: %+v", near)
	}
	pairs, _ := ix.Pairs(0.5)
	got := map[string]bool{}
	for _, p := range pairs {
		got[p.A.Path+" "+p.B.Path] = true
	}
	if want := map[string]bool{"a.md b.md": true, "a.md c.md": true, "a.md same.md": true}; len(got) != 3 || !got["a.md b.md"] || !got["a.md c.md"] || !got["a.md same.md"] {
		t.Errorf("pairs %v, want %v (b.md and same.md hold one content, so they are no pair)", got, want)
	}
}

func TestEncodedVectorKeepsItsCosine(t *testing.T) {
	v := make([]float32, 384)
	for i := range v {
		v[i] = float32(i%7) - 3
	}
	normalize(v)
	b := encode(v)
	if len(b) != 388 {
		t.Errorf("%d bytes, want 388", len(b))
	}
	if d := dot(b, v); d < 0.999 || d > 1.001 {
		t.Errorf("cosine with itself %f", d)
	}
	if got := best([][]float32{decode(b)}, [][]float32{v}); got < 0.999 {
		t.Errorf("decoded cosine %f", got)
	}
}
