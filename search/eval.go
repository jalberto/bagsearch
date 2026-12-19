package search

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"
)

// Question is one line of a question file: the words to search and the notes
// that answer it. Query, when set, is searched instead of Question, which lets
// one file be asked as keywords or in another language.
type Question struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Query    string   `json:"query,omitempty"`
	Expected []string `json:"expected"`
}

// LoadQuestions reads question files (JSON arrays) and, when queries is not
// empty, a JSON object of id to query that replaces each question's words.
func LoadQuestions(queries string, files ...string) ([]Question, error) {
	var qs []Question
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var some []Question
		if err := json.Unmarshal(b, &some); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		qs = append(qs, some...)
	}
	if queries != "" {
		b, err := os.ReadFile(queries)
		if err != nil {
			return nil, err
		}
		var by map[string]string
		if err := json.Unmarshal(b, &by); err != nil {
			return nil, fmt.Errorf("%s: %w", queries, err)
		}
		for i := range qs {
			qs[i].Query = by[qs[i].ID]
		}
	}
	for _, q := range qs {
		if q.ID == "" || len(q.Expected) == 0 || q.words() == "" {
			return nil, fmt.Errorf("question %q needs an id, words to search and expected notes", q.ID)
		}
	}
	return qs, nil
}

func (q Question) words() string {
	if q.Query != "" {
		return q.Query
	}
	return q.Question
}

// Score is the result of one mode over a question file. Found counts the
// questions with an expected note in the top K; MRR is the mean of 1/rank of
// the first expected note (0 when it is not in the top K).
type Score struct {
	Mode     Mode           `json:"mode"`
	N        int            `json:"n"`
	Found    int            `json:"found"`
	MRR      float64        `json:"mrr"`
	MedianMS float64        `json:"median_ms"`
	Ranks    map[string]int `json:"ranks"` // question id to rank of the first expected note, 0 when missing
}

// Eval asks every question of the index in the mode and scores the top k.
func (ix *Index) Eval(qs []Question, mode Mode, k int) (Score, error) {
	s := Score{Mode: mode, N: len(qs), Ranks: map[string]int{}}
	var ms []float64
	for _, q := range qs {
		t := time.Now()
		hits, err := ix.Search(q.words(), mode, k)
		if err != nil {
			return s, fmt.Errorf("%s: %w", q.ID, err)
		}
		ms = append(ms, float64(time.Since(t).Microseconds())/1000)
		paths := make([]string, len(hits))
		for i, h := range hits {
			paths[i] = h.Path
		}
		r := FirstRank(paths, q.Expected, k)
		s.Ranks[q.ID] = r
		if r > 0 {
			s.Found++
			s.MRR += 1 / float64(r)
		}
	}
	if len(qs) > 0 {
		s.MRR /= float64(len(qs))
		sort.Float64s(ms)
		s.MedianMS = ms[len(ms)/2]
	}
	return s, nil
}

// FirstRank is the 1-based rank of the first expected path in the top k of
// paths, or 0.
func FirstRank(paths, expected []string, k int) int {
	want := map[string]bool{}
	for _, e := range expected {
		want[e] = true
	}
	for i, p := range paths {
		if i >= k {
			break
		}
		if want[p] {
			return i + 1
		}
	}
	return 0
}
