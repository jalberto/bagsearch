package search

import (
	"path/filepath"
	"testing"
)

func TestRankPutsTheReplacementAboveTheNoteItReplaced(t *testing.T) {
	root := t.TempDir()
	write(t, root, "d/old.md", "---\ntitle: Old\nstatus: gone\nsuperseded_by: \"[[new]]\"\n---\nquagga quagga quagga rule\n")
	write(t, root, "d/new.md", "---\ntitle: New\nstatus: live\n---\nquagga rule\n")
	write(t, root, "d/other.md", "---\ntitle: Other\nstatus: live\n---\nquagga\nSee [[new]].\n")
	ix := open(t, root, filepath.Join(t.TempDir(), "x.sqlite"))
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	ix.Rank = &Rank{
		Weight: func(f map[string][]string) float64 {
			if len(f["status"]) > 0 && f["status"][0] == "gone" {
				return 0.5
			}
			return 1
		},
		Replacement: func(f map[string][]string) string {
			if v := f["superseded_by"]; len(v) > 0 {
				return v[0]
			}
			return ""
		},
		Lift: 0.1, Top: 1,
	}
	hits, err := ix.Keyword("quagga rule", 10)
	if err != nil || len(hits) != 3 || hits[0].Path != "d/old.md" {
		t.Fatalf("before: %v %v", hits, err)
	}
	var got []string
	for _, h := range ix.adjust(hits) {
		got = append(got, h.Path)
	}
	if got[0] != "d/new.md" {
		t.Errorf("after: %v", got)
	}
}
