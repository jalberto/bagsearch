package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// readNote stays inside the root, even when a path changes after the walk.
func TestReadNoteConfinedToRoot(t *testing.T) {
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.md"), []byte("hunter2"), 0o644)
	root := t.TempDir()
	write(t, root, "ok.md", "fine")
	os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(root, "file.md"))
	os.Symlink(outside, filepath.Join(root, "dir"))
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := readNote(r, "ok.md"); err != nil || string(b) != "fine" {
		t.Fatalf("ok.md: %q %v", b, err)
	}
	if b, err := readNote(r, "file.md"); err == nil {
		t.Errorf("linked file read: %q", b)
	}
	if b, err := readNote(r, "dir/secret.md"); err == nil {
		t.Errorf("file behind a linked folder read: %q", b)
	}
	if b, err := readNote(r, "../"+filepath.Base(outside)+"/secret.md"); err == nil {
		t.Errorf("path out of the root read: %q", b)
	}
}

// A file over the size limit is left out and counted; the others are indexed.
func TestSyncSkipsHugeNote(t *testing.T) {
	root := t.TempDir()
	write(t, root, "ok.md", "# Ok\n\nsmall note\n")
	write(t, root, "big.md", "# Big\n\n"+strings.Repeat("x ", maxNoteBytes/2))
	ix := open(t, root, filepath.Join(t.TempDir(), "x.sqlite"))
	st, err := ix.Sync()
	if err != nil || st.Changed != 1 || st.Skipped != 1 {
		t.Fatalf("%+v %v", st, err)
	}
}

// A header over the limit is body text with no fields.
func TestHugeFrontMatterIgnored(t *testing.T) {
	text := "---\ntitle: T\n" + strings.Repeat("k: v\n", maxFrontMatter/4) + "---\nbody\n"
	if f := Fields(text); f != nil {
		t.Errorf("fields from a %d byte header: %d", len(text), len(f))
	}
	if n := ParseNote("a.md", text); n.Title != "a" {
		t.Errorf("title %q read from a huge header", n.Title)
	}
	small := "---\ntitle: T\nstatus: todo\n---\nbody\n"
	if len(Fields(small)) != 2 || ParseNote("a.md", small).Title != "T" {
		t.Error("a small header stopped working")
	}
}

// count stands in for the tokenizer: one token per 3 bytes.
func count(s string) int { return (len(s) + 2) / 3 }

func FuzzParseAndChunk(f *testing.F) {
	for _, s := range []string{"", "---\n", "---\ntitle: x\n---\n# h\n\nbody", "```\n# no\n```\n## a\n### b\n", "a\x00b", "\xff\xfe", strings.Repeat("é", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		n := ParseNote("dir/a.md", text)
		Fields(text)
		for _, c := range Chunk(n, 64, count) {
			if utf8.ValidString(text) && !utf8.ValidString(c.Text) {
				t.Fatalf("chunk is not UTF-8: %q", c.Text)
			}
			if c.From < 0 || c.To < c.From {
				t.Fatalf("lines %d-%d", c.From, c.To)
			}
		}
	})
}

// A small note with a long title or thousands of headings must not grow into
// an index many times its size: each section repeats the title and the path.
func TestChunkBoundsWhatItRepeats(t *testing.T) {
	for name, n := range map[string]Note{
		"long title":    {Title: strings.Repeat("é", 10000), Body: strings.Repeat("word ", 4000)},
		"many headings": {Title: "T", Body: strings.Repeat("# \n", 50000)},
	} {
		size, cs := 0, Chunk(n, sectionTokens, roughTokens)
		for _, c := range cs {
			size += len(c.Text)
			if !utf8.ValidString(c.Text) {
				t.Fatalf("%s: chunk is not UTF-8", name)
			}
		}
		if in := len(n.Title) + len(n.Body); size > 3*in || len(cs) > 3000 {
			t.Errorf("%s: %d bytes became %d in %d sections", name, in, size, len(cs))
		}
	}
}
