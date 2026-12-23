package search

import (
	"strings"
	"testing"
)

// Each section stores the path of its headings, so one long heading must not
// be repeated in full by thousands of sections.
func TestChunkBoundsTheHeadingPath(t *testing.T) {
	body := "# " + strings.Repeat("h", 100000) + "\n" + strings.Repeat("## x\ntext\n", 5000)
	size := 0
	for _, c := range Chunk(Note{Title: "T", Body: body}, sectionTokens, roughTokens) {
		size += len(c.Heading)
	}
	if size > 10*len(body) {
		t.Errorf("%d bytes of note became %d bytes of heading paths", len(body), size)
	}
}
