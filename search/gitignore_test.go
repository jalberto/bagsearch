package search

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Each case writes files (a name that ends in / is a folder), syncs root and
// expects the notes in want, and no other, in the index.
func TestSyncLeavesOutIgnoredNotes(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		root  string
		want  []string
	}{
		"nested files, the deeper one wins": {
			files: map[string]string{".git/": "", ".gitignore": "draft*.md\n/out/\n", "a.md": "", "draft1.md": "", "out/b.md": "", "sub/out/c.md": "",
				"sub/.gitignore": "!draft-keep.md\n/only-here.md\n", "sub/draft2.md": "", "sub/draft-keep.md": "", "sub/only-here.md": "", "only-here.md": ""},
			want: []string{"a.md", "only-here.md", "sub/draft-keep.md", "sub/out/c.md"},
		},
		"negation, but not below an ignored folder": {
			files: map[string]string{".gitignore": "*.md\n!keep.md\nbuild/\n!build/keep.md\n", "a.md": "", "keep.md": "", "build/keep.md": "", "x/keep.md": ""},
			want:  []string{"keep.md", "x/keep.md"},
		},
		"pattern syntax": {
			files: map[string]string{".gitignore": "\ufeff# a comment\r\n\r\n**/gen/*.md\ndeep/**/z.md\nall/**\n[!a-y]1.md\n?2.md\n\\#h.md\nname.md/\ntrail.md   \n[bad.md\n",
				"p/gen/a.md": "", "p/gen/q/a.md": "", "deep/z.md": "", "deep/1/2/z.md": "", "all/a.md": "", "a1.md": "", "z1.md": "", "b2.md": "", "bb2.md": "", "#h.md": "", "name.md": "", "trail.md": ""},
			want: []string{"a1.md", "bb2.md", "name.md", "p/gen/q/a.md"},
		},
		"a root inside a repo follows the files above it": {
			files: map[string]string{".gitignore": "outside.md\n", "repo/.git/": "", "repo/.gitignore": "/docs/tmp/\n*.gen.md\n", "repo/docs/tmp/a.md": "", "repo/docs/b.gen.md": "", "repo/docs/outside.md": "", "repo/docs/c.md": ""},
			root:  "repo/docs",
			want:  []string{"c.md", "outside.md"},
		},
		"a root the repo ignores is still indexed": {
			files: map[string]string{".git/": "", ".gitignore": "/*\n*.md\n", "home/notes/a.md": "", "home/notes/.gitignore": "b.md\n", "home/notes/b.md": ""},
			root:  "home/notes",
			want:  []string{"a.md"},
		},
		"git's private exclude file is not read": {
			files: map[string]string{".git/info/exclude": "a.md\n", "a.md": ""},
			want:  []string{"a.md"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			for f, text := range c.files {
				if f[len(f)-1] == '/' {
					os.MkdirAll(filepath.Join(top, f), 0o755)
					continue
				}
				write(t, top, f, text)
			}
			if got := syncedPaths(t, open(t, filepath.Join(top, c.root), filepath.Join(t.TempDir(), "x.sqlite"))); !slices.Equal(got, c.want) {
				t.Errorf("indexed %q, want %q", got, c.want)
			}
		})
	}
}

func syncedPaths(t *testing.T, ix *Index) []string {
	t.Helper()
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	hits, err := ix.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, h := range hits {
		paths = append(paths, h.Path)
	}
	slices.Sort(paths)
	return paths
}

// An indexed note that becomes ignored leaves with the next sync, and comes
// back when the pattern goes.
func TestNoteThatBecomesIgnoredLeavesTheIndex(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "ferry\n")
	write(t, root, "b.md", "ferry\n")
	ix := open(t, root, filepath.Join(t.TempDir(), "x.sqlite"))
	syncedPaths(t, ix)
	write(t, root, ".gitignore", "b.md\n")
	if st, err := ix.Sync(); err != nil || st.Removed != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	if hits, _ := ix.Keyword("ferry", 10); len(hits) != 1 || hits[0].Path != "a.md" {
		t.Errorf("hits: %+v", hits)
	}
	write(t, root, ".gitignore", "")
	if got := syncedPaths(t, ix); len(got) != 2 {
		t.Errorf("not back: %q", got)
	}
}
