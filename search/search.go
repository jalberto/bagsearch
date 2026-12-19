package search

import (
	"fmt"
	"regexp"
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
	fq := ftsQuery(q)
	if fq == "" {
		return nil, nil
	}
	rows, err := ix.db.Query(`
		SELECT d.path, d.hash, d.title, bm25(docs_fts, 3.0, 1.0) AS s,
			snippet(docs_fts, 1, '>>>', '<<<', '…', 16)
		FROM docs_fts JOIN docs d ON d.id = docs_fts.rowid
		WHERE docs_fts MATCH ? ORDER BY s LIMIT ?`, fq, limit)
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
