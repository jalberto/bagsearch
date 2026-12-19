package search

// Cand is a note one bag puts forward for a merge across bags, with the scores
// the merge uses. Hit.Score is the bag's own fused score.
type Cand struct {
	Hit
	Cos   float64 // cosine of the note's best chunk with the query
	KW    float64 // BM25 in the bag's keyword list, 0 when the note is not in it
	Boost float64 // factor of the merge score from the bag's rank, 0 for none
}

// Candidates returns the bag's top k notes as hybrid Search ranks them, each with
// its cosine and keyword score, for a caller that merges several bags. qv is the
// query's vector, embedded once by the caller, so the bag loads no model.
func (ix *Index) Candidates(q string, qv []float32, k int) ([]Cand, error) {
	all, err := ix.scan(qv, "", nil)
	if err != nil {
		return nil, err
	}
	cos := make(map[string]float64, len(all))
	for _, h := range all {
		cos[h.Path] = h.Score
	}
	kw, err := ix.Keyword(q, LegSize)
	if err != nil {
		return nil, err
	}
	bm := make(map[string]float64, len(kw))
	for _, h := range kw {
		bm[h.Path] = h.Score
	}
	fused := cut(fuse([][]Hit{cut(all, LegSize), kw}, []float64{1, KeywordWeight}), k)
	out := make([]Cand, len(fused))
	for i, h := range fused {
		out[i] = Cand{Hit: h, Cos: cos[h.Path], KW: bm[h.Path]}
	}
	ix.boost(out)
	return out, nil
}

// Snippets adds a snippet, and a section when the hit has none, to the hits.
func (ix *Index) Snippets(hits []Hit, q string) []Hit { return ix.withLines(ix.withSnippets(hits, q)) }
