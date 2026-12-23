package search

import (
	"strings"
	"testing"
)

// Nested long headings over a great many short ones: a path is built only for
// a section that keeps it, not for each heading line.
func TestHeadingPathsAreBuiltOnUse(t *testing.T) {
	var b strings.Builder
	for k := 1; k < 6; k++ {
		b.WriteString(strings.Repeat("#", k) + " " + strings.Repeat("h", 290) + "\n")
	}
	b.WriteString(strings.Repeat("###### x\n", 50000))
	lines := strings.Split(b.String(), "\n")
	r := testing.Benchmark(func(b *testing.B) {
		for range b.N {
			headingPaths(lines)
		}
	})
	if got := r.AllocedBytesPerOp(); got > 20<<20 {
		t.Errorf("%d bytes allocated for a note of %d", got, b.Len())
	}
}
