package search

import (
	"sort"
)

type noteVecs struct {
	path, title, hash string
	vs                [][]float32
}

// Pair is two notes; Score is the best cosine over their chunk pairs.
type Pair struct {
	A, B  Hit
	Score float64
}

// vectors reads the stored vectors of the notes at path, or of every note when
// path is empty. No model loads.
func (ix *Index) vectors(path string) ([]noteVecs, error) {
	q, args := ``, []any(nil)
	if path != "" {
		q, args = ` WHERE d.path = ?`, []any{path}
	}
	rows, err := ix.db.Query(`SELECT d.path, d.title, d.hash, c.vec FROM chunks c JOIN docs d ON d.id = c.doc_id`+q+` ORDER BY d.path, c.seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []noteVecs
	for rows.Next() {
		var p, t, h string
		var b []byte
		if err := rows.Scan(&p, &t, &h, &b); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].path != p {
			out = append(out, noteVecs{path: p, title: t, hash: h})
		}
		n := &out[len(out)-1]
		n.vs = append(n.vs, decode(b))
	}
	return out, rows.Err()
}

func best(a, b [][]float32) (m float64) {
	for _, x := range a {
		for _, y := range b {
			if len(x) != len(y) {
				continue
			}
			var s float32
			for i := range x {
				s += x[i] * y[i]
			}
			m = max(m, float64(s))
		}
	}
	return m
}

// Vectors are the stored chunk vectors of one note; none when it has not been
// embedded.
func (ix *Index) Vectors(path string) ([][]float32, error) {
	n, err := ix.vectors(path)
	if len(n) == 0 {
		return nil, err
	}
	return n[0].vs, err
}

// Near lists the k notes with a chunk nearest to a chunk of vs, best first, but
// not the note at skip. The vectors may come from another bag's index.
func (ix *Index) Near(vs [][]float32, skip string, k int) ([]Hit, error) {
	all, err := ix.vectors("")
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, n := range all {
		if n.path != skip {
			hits = append(hits, Hit{Path: n.path, DocID: n.hash[:6], Title: n.title, Score: best(vs, n.vs)})
		}
	}
	sortHits(hits)
	return cut(hits, k), nil
}

// Pairs lists the note pairs of the index scoring min or more, best first. A
// pair of two files with the same content is no pair.
func (ix *Index) Pairs(min float64) ([]Pair, error) {
	all, err := ix.vectors("")
	if err != nil {
		return nil, err
	}
	var out []Pair
	for i, a := range all {
		for _, b := range all[i+1:] {
			if s := best(a.vs, b.vs); s >= min && a.hash != b.hash {
				out = append(out, Pair{A: Hit{Path: a.path, DocID: a.hash[:6], Title: a.title}, B: Hit{Path: b.path, DocID: b.hash[:6], Title: b.title}, Score: s})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out, nil
}
