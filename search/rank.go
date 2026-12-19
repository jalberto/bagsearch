package search

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Rank lowers the notes a bag has replaced or closed and lifts the notes that
// the best hits link to, by what the caller reads from the bag. This package
// names no field: the caller says what a note's frontmatter is worth.
type Rank struct {
	// Weight is the factor of a note, from its frontmatter keys; 1 changes nothing.
	Weight func(fields map[string][]string) float64
	// Replacement is the id of the note that replaced this one, "" when none.
	Replacement func(fields map[string][]string) string
	Lift        float64 // a note linked with a top hit gets a factor of 1+Lift
	Top         int     // how many of the best hits are top hits
}

// liftUntil is the first place a link no longer lifts a note: the lift reorders
// the top 10 and never pushes a note out of it or lets one in.
const liftUntil = 10

var wikilink = regexp.MustCompile(`\[\[([^\]|#]+)`)

func noteID(path string) string { return strings.TrimSuffix(filepath.Base(path), ".md") }

// factors gives each note of paths (best first) its factor, and the id of the
// note that replaced it when that note is in paths too.
func (ix *Index) factors(paths []string) (map[string]float64, map[string]string) {
	f := map[string]float64{}
	repl := map[string]string{}
	fields := ix.fieldsOf(paths)
	links := map[string]map[string]bool{}
	for i, p := range paths {
		w := 1.0
		if ix.Rank.Weight != nil {
			w = ix.Rank.Weight(fields[p])
		}
		f[p] = w
		if ix.Rank.Replacement != nil {
			if id := ix.Rank.Replacement(fields[p]); id != "" {
				repl[p] = id
			}
		}
		if i < ix.Rank.Top || ix.Rank.Lift > 0 {
			data, _ := os.ReadFile(filepath.Join(ix.Root, p))
			l := map[string]bool{}
			for _, m := range wikilink.FindAllStringSubmatch(string(data), -1) {
				l[strings.TrimSpace(m[1])] = true
			}
			links[p] = l
		}
	}
	if ix.Rank.Lift > 0 {
		for i, p := range paths {
			if i < ix.Rank.Top || i >= liftUntil {
				continue
			}
			for _, t := range paths[:max(0, min(ix.Rank.Top, len(paths)))] {
				if links[t][noteID(p)] || links[p][noteID(t)] {
					f[p] *= 1 + ix.Rank.Lift
					break
				}
			}
		}
	}
	return f, repl
}

// fieldsOf reads the frontmatter keys of the notes from the index.
func (ix *Index) fieldsOf(paths []string) map[string]map[string][]string {
	out := map[string]map[string][]string{}
	if len(paths) == 0 {
		return out
	}
	args := make([]any, len(paths))
	for i, p := range paths {
		args[i] = p
	}
	rows, err := ix.db.Query(`SELECT d.path, f.key, f.value FROM fields f JOIN docs d ON d.id = f.doc_id
		WHERE d.path IN (?`+strings.Repeat(",?", len(paths)-1)+`)`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p, k, v string
		if rows.Scan(&p, &k, &v) == nil {
			if out[p] == nil {
				out[p] = map[string][]string{}
			}
			out[p][k] = append(out[p][k], v)
		}
	}
	return out
}

// adjust scales the hits' scores by their factors and sorts them again. A
// replacement is lifted above the note it replaced when both are hits: the
// answer that is current is shown first, and the replaced note stays as the history.
func (ix *Index) adjust(hits []Hit) []Hit {
	if ix.Rank == nil || len(hits) == 0 {
		return hits
	}
	paths := make([]string, len(hits))
	for i, h := range hits {
		paths[i] = h.Path
	}
	f, repl := ix.factors(paths)
	score := map[string]float64{}
	byID := map[string]string{}
	for i := range hits {
		hits[i].Score *= f[hits[i].Path]
		score[hits[i].Path] = hits[i].Score
		byID[noteID(hits[i].Path)] = hits[i].Path
	}
	for range 2 { // a chain of replacements reaches its end in two passes
		for _, h := range hits {
			if to, ok := byID[repl[h.Path]]; ok && score[to] < score[h.Path] {
				score[to] = score[h.Path] * 1.001
			}
		}
	}
	for i := range hits {
		hits[i].Score = score[hits[i].Path]
	}
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		return hits[a].Path < hits[b].Path
	})
	return hits
}

// boost sets the factor of each candidate, best first.
func (ix *Index) boost(cs []Cand) {
	if ix.Rank == nil {
		return
	}
	paths := make([]string, len(cs))
	for i, c := range cs {
		paths[i] = c.Path
	}
	f, _ := ix.factors(paths)
	for i := range cs {
		cs[i].Boost = f[cs[i].Path]
	}
}
