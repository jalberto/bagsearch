package search

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Hit is one note found by a search. DocID is the first 6 hex characters of
// the SHA-256 of the file, the id PicoQMD gives, so read_files opens either.
type Hit struct {
	Path    string  `json:"path"`
	DocID   string  `json:"docid"`
	Title   string  `json:"title"`
	Score   float64 `json:"score"`
	Snippet string  `json:"snippet,omitempty"`
}

var word = regexp.MustCompile(`[\p{L}\p{N}_]+`)

// Words that carry no meaning in a question, in English and Spanish.
var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an and are as at be but by can could did do does for from had has have how
	i if in into is it its me my no not of on or our so than that the their them then there these they this to
	us was we were what when where which who whom why will with would you your yet any some all also about
	el la los las un una unos unas y o de del al en con por para que qué es son se lo le les su sus como cómo
	cuál cuáles dónde cuándo quién hay mi mis nuestro nuestra nos ya no sí más`) {
		stop[w] = true
	}
}

// ftsQuery makes an FTS5 query in which any meaningful word may match, so a
// whole question still finds notes.
func ftsQuery(q string) string {
	var terms []string
	seen := map[string]bool{}
	for _, w := range word.FindAllString(strings.ToLower(q), -1) {
		if stop[w] || seen[w] {
			continue
		}
		seen[w] = true
		terms = append(terms, `"`+w+`"`)
	}
	return strings.Join(terms, " OR ")
}

// Keyword returns up to limit notes in which any word of q matches, best first,
// with a snippet each.
func (ix *Index) Keyword(q string, limit int) ([]Hit, error) {
	return ix.keyword(q, limit, "", nil)
}

// keyword is Keyword with the SQL condition of the filters, if there are any.
func (ix *Index) keyword(q string, limit int, where string, wargs []any) ([]Hit, error) {
	fq := ftsQuery(q)
	if fq == "" {
		return nil, nil
	}
	if where != "" {
		where = " AND " + where
	}
	rows, err := ix.db.Query(`
		SELECT d.path, d.hash, d.title, bm25(docs_fts, 3.0, 1.0) AS s,
			snippet(docs_fts, 1, '>>>', '<<<', '…', 16)
		FROM docs_fts JOIN docs d ON d.id = docs_fts.rowid
		WHERE docs_fts MATCH ?`+where+` ORDER BY s LIMIT ?`, append(append([]any{fq}, wargs...), limit)...)
	if err != nil {
		return nil, fmt.Errorf("keyword: %w", err)
	}
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var h Hit
		var hash string
		if err := rows.Scan(&h.Path, &hash, &h.Title, &h.Score, &h.Snippet); err != nil {
			return nil, err
		}
		h.DocID = hash[:6]
		h.Score = -h.Score // FTS5's bm25 is lower for better
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// Mode chooses the search.
type Mode string

const (
	ModeKeyword  Mode = "keyword"
	ModeSemantic Mode = "semantic"
	ModeHybrid   Mode = "hybrid"
)

const rrfK = 60

// KeywordWeight is the keyword list's share in the fusion, against 1 for
// the vector list. LegSize is how many notes each list brings to it. On the
// 118 tuning questions no other weight or size found more than 2 more notes,
// so they stay as PicoQMD's research has them.
var (
	KeywordWeight = 1.0
	LegSize       = 20
)

// Search returns up to limit notes for the query. Semantic and hybrid need a
// model: with none, hybrid answers from keywords alone and semantic fails.
func (ix *Index) Search(q string, mode Mode, limit int) ([]Hit, error) {
	return ix.SearchFiltered(q, mode, limit, nil)
}

// SearchFiltered is Search over the notes that pass every filter. The filters
// run in SQL before the vector scan, so they make it smaller.
func (ix *Index) SearchFiltered(q string, mode Mode, limit int, fs []Filter) ([]Hit, error) {
	where, wargs, err := ix.where(fs)
	if err != nil {
		return nil, err
	}
	switch mode {
	case ModeKeyword:
		return ix.keyword(q, limit, where, wargs)
	case ModeSemantic:
		hits, err := ix.semantic(q, limit, where, wargs)
		return ix.withSnippets(hits, q), err
	case ModeHybrid:
		kw, err := ix.keyword(q, LegSize, where, wargs)
		if err != nil {
			return nil, err
		}
		if ix.Cfg == nil {
			return cut(kw, limit), nil
		}
		vec, err := ix.semantic(q, LegSize, where, wargs)
		if err != nil {
			return nil, err
		}
		return ix.withSnippets(cut(fuse([][]Hit{vec, kw}, []float64{1, KeywordWeight}), limit), q), nil
	}
	return nil, fmt.Errorf("unknown mode %q", mode)
}

func (ix *Index) semantic(q string, limit int, where string, wargs []any) ([]Hit, error) {
	if ix.Cfg == nil {
		return nil, fmt.Errorf("semantic search needs a model")
	}
	emb, err := ix.embedder(1)
	if err != nil {
		return nil, err
	}
	qv, err := emb.EmbedQuery(q)
	if err != nil {
		return nil, err
	}
	hits, err := ix.scan(qv, where, wargs)
	return cut(hits, limit), err
}

// scan scores every note that passes the filter by the cosine of its best chunk
// with the query vector, best first.
func (ix *Index) scan(qv []float32, where string, wargs []any) ([]Hit, error) {
	if where != "" {
		where = " WHERE " + where
	}
	rows, err := ix.db.Query(`SELECT c.doc_id, d.path, d.hash, d.title, c.vec FROM chunks c JOIN docs d ON d.id = c.doc_id`+where, wargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	best := map[int64]*Hit{}
	for rows.Next() {
		var id int64
		var h Hit
		var hash string
		var b []byte
		if err := rows.Scan(&id, &h.Path, &hash, &h.Title, &b); err != nil {
			return nil, err
		}
		if len(b) != 4*len(qv) {
			continue
		}
		s := float64(dot(b, qv))
		if cur, ok := best[id]; !ok || s > cur.Score {
			h.Score, h.DocID = s, hash[:6]
			best[id] = &h
		}
	}
	hits := make([]Hit, 0, len(best))
	for _, h := range best {
		hits = append(hits, *h)
	}
	sortHits(hits)
	return hits, rows.Err()
}

// withSnippets adds a snippet to the hits that have none, and only to those
// that will be shown.
func (ix *Index) withSnippets(hits []Hit, q string) []Hit {
	fq := ftsQuery(q)
	if fq == "" {
		return hits
	}
	for i := range hits {
		if hits[i].Snippet == "" {
			ix.db.QueryRow(`SELECT snippet(docs_fts, 1, '>>>', '<<<', '…', 16) FROM docs_fts
				JOIN docs d ON d.id = docs_fts.rowid WHERE d.path = ? AND docs_fts MATCH ?`,
				hits[i].Path, fq).Scan(&hits[i].Snippet)
		}
	}
	return hits
}

// fuse merges ranked lists by weighted reciprocal rank fusion, per note.
func fuse(lists [][]Hit, weights []float64) []Hit {
	score := map[string]float64{}
	keep := map[string]Hit{}
	for li, l := range lists {
		for r, h := range l {
			score[h.Path] += weights[li] / float64(rrfK+r+1)
			if _, ok := keep[h.Path]; !ok {
				keep[h.Path] = h
			}
		}
	}
	out := make([]Hit, 0, len(keep))
	for p, h := range keep {
		h.Score = score[p]
		out = append(out, h)
	}
	sortHits(out)
	return out
}

func sortHits(h []Hit) {
	sort.Slice(h, func(i, j int) bool {
		if h[i].Score != h[j].Score {
			return h[i].Score > h[j].Score
		}
		return h[i].Path < h[j].Path
	})
}

func cut(h []Hit, n int) []Hit {
	if len(h) > n {
		return h[:n]
	}
	return h
}
