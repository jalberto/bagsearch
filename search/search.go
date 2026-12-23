package search

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Hit is one note found by a search. DocID is the first 6 hex characters of
// the SHA-256 of the file, the id read_files opens besides the path.
// Heading and From..To name the section that matched, as lines of the file: a
// semantic hit's best chunk, a keyword hit's snippet. Both are empty when the
// hit has none.
type Hit struct {
	Path    string  `json:"path"`
	DocID   string  `json:"docid"`
	Title   string  `json:"title"`
	Score   float64 `json:"score"`
	Snippet string  `json:"snippet,omitempty"`
	Heading string  `json:"heading,omitempty"`
	From    int     `json:"from,omitempty"`
	To      int     `json:"to,omitempty"`
	Status  string  `json:"status,omitempty"` // only List fills it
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

var (
	docidQuery = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	slugQuery  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+){2,}$`)
)

// IDShaped reports whether q is one token shaped like a docid (# and 6 hex
// characters), a kebab-case file id with at least two dashes, or a path with a
// / that ends in .md.
func IDShaped(q string) bool {
	q = strings.TrimSpace(q)
	return docidQuery.MatchString(q) || slugQuery.MatchString(q) ||
		(strings.Contains(q, "/") && !strings.ContainsAny(q, " \t") && strings.HasSuffix(q, ".md"))
}

// idQuery makes the FTS5 query that finds the note an id-shaped q names: its
// words, stop words too, in a row in the note's path or docid.
func idQuery(q string) string {
	return `ids : "` + strings.Join(word.FindAllString(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q), ".md")), -1), " ") + `"`
}

// Keyword returns up to limit notes in which any word of q matches, best first,
// with a snippet each.
func (ix *Index) Keyword(q string, limit int) ([]Hit, error) {
	return ix.keyword(q, limit, "", nil)
}

// keyword is Keyword with the SQL condition of the filters, if there are any.
func (ix *Index) keyword(q string, limit int, where string, wargs []any) ([]Hit, error) {
	if where != "" {
		where = " AND " + where
	}
	if IDShaped(q) {
		// A note that the id names comes first; with none, the words of the id search as any query does.
		hits, err := ix.queryKeyword(idQuery(q), limit, where, wargs)
		if err != nil || len(hits) > 0 {
			return hits, err
		}
	}
	fq := ftsQuery(q)
	if fq == "" {
		return nil, nil
	}
	return ix.queryKeyword(fq, limit, where, wargs)
}

func (ix *Index) queryKeyword(fq string, limit int, where string, wargs []any) ([]Hit, error) {
	where, wargs = ix.inFolder(" AND ", where, wargs)
	// A note scores as its best section; its other rows are passed over.
	rows, err := ix.db.Query(`
		SELECT docs_fts.rowid, d.path, d.hash, d.title, bm25(docs_fts, 3.0, 1.0, 25.0) AS s
		FROM docs_fts JOIN docs d ON d.id = docs_fts.rowid>>24
		WHERE docs_fts MATCH ?`+where+` ORDER BY s, docs_fts.rowid`, append([]any{fq}, wargs...)...)
	if err != nil {
		return nil, fmt.Errorf("keyword: %w", err)
	}
	defer rows.Close()
	var hits []Hit
	var sections []int64
	seen := map[string]bool{}
	for len(hits) < limit && rows.Next() {
		var h Hit
		var hash string
		var id int64
		if err := rows.Scan(&id, &h.Path, &hash, &h.Title, &h.Score); err != nil {
			return nil, err
		}
		if seen[h.Path] {
			continue
		}
		seen[h.Path] = true
		h.DocID = hash[:6]
		h.Score = -h.Score // FTS5's bm25 is lower for better
		hits, sections = append(hits, h), append(sections, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // the index has one connection, and the snippets need it
	for i, id := range sections {
		if err := ix.db.QueryRow(`SELECT snippet(docs_fts, 1, '>>>', '<<<', '…', 16) FROM docs_fts
			WHERE docs_fts MATCH ? AND rowid = ?`, fq, id).Scan(&hits[i].Snippet); err != nil {
			return nil, fmt.Errorf("snippet: %w", err)
		}
	}
	return hits, nil
}

// Empty is true when the index holds no note: a new file, or one that a new
// layout version emptied. It says nothing of whether the bag has notes.
func (ix *Index) Empty() (bool, error) {
	var n int
	err := ix.db.QueryRow(`SELECT count(*) FROM docs`).Scan(&n)
	return n == 0, err
}

// List returns every note that passes the filters, by path, with the field
// status when it has one. It is a search with no words and no limit.
func (ix *Index) List(fs []Filter) ([]Hit, error) {
	where, wargs, err := ix.where(fs)
	if err != nil {
		return nil, err
	}
	if where != "" {
		where = " WHERE " + where
	}
	where, wargs = ix.inFolder(" WHERE ", where, wargs)
	rows, err := ix.db.Query(`SELECT d.path, d.hash, d.title,
		COALESCE((SELECT f.value FROM fields f WHERE f.doc_id=d.id AND f.key='status' LIMIT 1), '')
		FROM docs d`+where+` ORDER BY d.path`, wargs...)
	if err != nil {
		return nil, fmt.Errorf("list: %w", err)
	}
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var h Hit
		var hash string
		if err := rows.Scan(&h.Path, &hash, &h.Title, &h.Status); err != nil {
			return nil, err
		}
		h.DocID = hash[:6]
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

// KeywordWeight is what the best keyword score adds to a note's cosine in
// hybrid search; the others add in proportion. More of it helps queries in the
// note's own words and costs reworded and Spanish ones. LegSize is how many
// notes each list brings to the merge: at 20 a note just past the cut lost a
// keyword share its neighbours kept, and 5 of 50 test questions lost their note.
// Of the merged list, rankSize notes go on to Rank, which reads their files.
var (
	KeywordWeight = 0.1
	LegSize       = 100
)

const rankSize = 40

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
		hits, err := ix.keyword(q, limit, where, wargs)
		return ix.withLines(hits), err
	case ModeSemantic:
		hits, err := ix.semantic(q, where, wargs)
		return ix.withSnippets(cut(ix.adjust(cut(hits, max(limit, rankSize))), limit), q), err
	case ModeHybrid:
		kw, err := ix.keyword(q, LegSize, where, wargs)
		if err != nil {
			return nil, err
		}
		if ix.Cfg == nil {
			return ix.withLines(cut(kw, limit)), nil
		}
		vec, err := ix.semantic(q, where, wargs)
		if err != nil {
			return nil, err
		}
		return ix.withLines(ix.withSnippets(cut(ix.adjust(cut(fuse(vec, kw), max(limit, rankSize))), limit), q)), nil
	}
	return nil, fmt.Errorf("unknown mode %q", mode)
}

// semantic scores every note that passes the filter, best first.
func (ix *Index) semantic(q string, where string, wargs []any) ([]Hit, error) {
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
	return ix.scan(qv, where, wargs)
}

// scan scores every note that passes the filter by the cosine of its best chunk
// with the query vector, best first.
func (ix *Index) scan(qv []float32, where string, wargs []any) ([]Hit, error) {
	if where != "" {
		where = " WHERE " + where
	}
	where, wargs = ix.inFolder(" WHERE ", where, wargs)
	rows, err := ix.db.Query(`SELECT c.doc_id, d.path, d.hash, d.title, c.vec, c.heading, c.from_line, c.to_line FROM chunks c JOIN docs d ON d.id = c.doc_id`+where, wargs...)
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
		if err := rows.Scan(&id, &h.Path, &hash, &h.Title, &b, &h.Heading, &h.From, &h.To); err != nil {
			return nil, err
		}
		if len(b) != 4+len(qv) {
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
				JOIN docs d ON d.id = docs_fts.rowid>>24 WHERE d.path = ? AND docs_fts MATCH ?
				ORDER BY bm25(docs_fts, 3.0, 1.0, 25.0) LIMIT 1`,
				hits[i].Path, fq).Scan(&hits[i].Snippet)
		}
	}
	return hits
}

// fuse merges the first LegSize notes of vec, every note by cosine, with the
// keyword list: a note scores its cosine plus KeywordWeight times its share of
// the best keyword score. A note with no vector yet counts as the farthest one.
func fuse(vec, kw []Hit) []Hit {
	cos := make(map[string]float64, len(vec))
	far := 0.0
	for _, h := range vec {
		cos[h.Path], far = h.Score, h.Score
	}
	out := append([]Hit(nil), cut(vec, LegSize)...)
	at := make(map[string]int, len(out))
	for i, h := range out {
		at[h.Path] = i
	}
	for _, h := range kw {
		add := 0.0
		if kw[0].Score > 0 {
			add = KeywordWeight * h.Score / kw[0].Score
		}
		if i, ok := at[h.Path]; ok {
			out[i].Score += add
			continue
		}
		c, ok := cos[h.Path]
		if !ok {
			c = far
		}
		h.Score = c + add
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

// withLines gives each hit that has no section yet, a keyword hit, the lines
// of its snippet and the heading they sit under. The snippet is a piece of the
// note's text, so it is found in the file; one that is not, such as a match
// in the summary, is on a line of the frontmatter; one not found has none.
func (ix *Index) withLines(hits []Hit) []Hit {
	for i := range hits {
		h := &hits[i]
		if h.From != 0 || h.Snippet == "" {
			continue
		}
		data, err := ix.readNoteIn(h.Path)
		if err != nil {
			continue
		}
		h.Heading, h.From, h.To = snippetLines(string(data), h.Snippet)
	}
	return hits
}

// snippetLines finds the lines of a snippet that hold its matched words, from
// the first marker to the last, in the note's text, and returns them with the
// heading above them. Zero lines when the text is not found.
func snippetLines(text, snippet string) (string, int, int) {
	a, b := strings.Index(snippet, ">>>"), strings.LastIndex(snippet, "<<<")
	if a < 0 || b < a {
		return "", 0, 0
	}
	lo := strings.LastIndex(snippet[:a], "\n") + 1
	hi := len(snippet)
	if k := strings.Index(snippet[b:], "\n"); k >= 0 {
		hi = b + k
	}
	// The index holds the summary and the body joined by a blank line, so a
	// region that crosses that join is not in the file: try its marked lines
	// one by one, last first, as well.
	clean := strings.NewReplacer(">>>", "", "<<<", "")
	cands := []string{snippet[lo:hi]}
	marked := strings.Split(snippet[lo:hi], "\n")
	for i := len(marked) - 1; i >= 0 && len(marked) > 1; i-- {
		if strings.Contains(marked[i], ">>>") {
			cands = append(cands, marked[i])
		}
	}
	frag, at := "", -1
	for _, c := range cands {
		if frag = strings.Trim(clean.Replace(c), "…"); frag != "" {
			if at = strings.Index(text, frag); at >= 0 {
				break
			}
		}
	}
	if at < 0 {
		return "", 0, 0
	}
	n := ParseNote("", text)
	from := 1 + strings.Count(text[:at], "\n")
	to := from + strings.Count(frag, "\n")
	heading := ""
	if i := from - n.Line - 1; i >= 0 {
		heading = headingPaths(strings.Split(n.Body, "\n"))[i].String()
	}
	return heading, from, to
}
