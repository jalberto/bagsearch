package search

import "testing"

func TestSentences(t *testing.T) {
	n := ParseNote("x.md", "---\ntitle: X\n---\n# X\n\n- We renew the **domains** at [[reg|Gandi]]. Short one.\n```\ncode that is long enough to count\n```\n| --- | --- | --- | --- | --- |\nThe plan answers in one hour; nothing else follows here\n")
	got := Sentences(n, 4)
	if len(got) != 3 || got[0].Text != "We renew the domains at Gandi." || got[1].Text != "The plan answers in one hour;" || got[0].Line != 6 {
		t.Fatalf("got %+v", got)
	}
}

func TestCandidates(t *testing.T) {
	vs := [][]float32{{1, 0}, {1, 0}, {0.6, 0.8}, {0, 1}}
	// 0-2 and 1-2 cross the groups and score 0.6; 0-3 and 1-3 are below the floor.
	got := Candidates(vs, []float32{1, 0}, []int{0, 0, 1, 1}, 0.5, 5)
	if len(got) != 2 || got[0].Score < 0.59 || got[0].Score > 0.61 {
		t.Fatalf("got %+v", got)
	}
}
