package search

import (
	"math"
	"regexp"
	"sort"
	"strings"
)

// Sentence is one sentence of a note's body; Line is its line in the file.
type Sentence struct {
	Text string
	Line int
}

var (
	wikiLink = regexp.MustCompile(`\[\[([^\]|]*\|)?([^\]]*)\]\]`)
	mdMark   = regexp.MustCompile("[*_`>#|]+|^\\s*(?:[-+]|\\d+\\.)\\s+")
	stopEnd  = regexp.MustCompile(`[.!?;]\s+`)
)

// Sentences splits a note's body into sentences of at least minWords words,
// line by line, without code fences and Markdown marks.
func Sentences(n Note, minWords int) []Sentence {
	var out []Sentence
	fence := false
	for i, l := range strings.Split(n.Body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		if fence {
			continue
		}
		l = strings.Join(strings.Fields(mdMark.ReplaceAllString(wikiLink.ReplaceAllString(l, "$2"), " ")), " ")
		for len(l) > 0 {
			end := len(l)
			if m := stopEnd.FindStringIndex(l); m != nil {
				end = m[1]
			}
			if s := strings.TrimSpace(l[:end]); len(strings.Fields(s)) >= minWords && strings.Trim(s, "- :") != "" {
				out = append(out, Sentence{Text: s, Line: n.Line + i + 1})
			}
			l = l[end:]
		}
	}
	return out
}

// Candidate is two sentences, as indexes into the caller's list, that are near
// in meaning; Score is the weaker one's cosine with the subject.
type Candidate struct {
	A, B  int
	Score float64
}

// Candidates lists the pairs of sentences of different groups (bags) whose
// vectors score floor or more, best first, at most k. Vectors are unit length, so
// the dot product is the cosine. A pair scores by the weaker of its sentences'
// cosines with the subject's vector qv: both must answer it.
func Candidates(vs [][]float32, qv []float32, group []int, floor float64, k int) []Candidate {
	var out []Candidate
	for i := range vs {
		for j := i + 1; j < len(vs); j++ {
			if group[i] != group[j] && cos(vs[i], vs[j]) >= floor {
				out = append(out, Candidate{i, j, math.Min(cos(vs[i], qv), cos(vs[j], qv))})
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })
	return out[:min(len(out), k)]
}

func cos(a, b []float32) float64 {
	var d float32
	for i := range a {
		d += a[i] * b[i]
	}
	return float64(d)
}
