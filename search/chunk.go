package search

import (
	"regexp"
	"strings"
)

var heading = regexp.MustCompile(`^#{1,6} `)

// Chunk splits a note into texts that each fit in max tokens, at headings
// first, then at blank lines, then at lines, then by force. Each chunk starts
// with the note's title; the first also holds its summary.
func Chunk(n Note, max int, count func(string) int) []string {
	head := n.Title + "\n\n"
	first := head
	if n.Summary != "" {
		first += n.Summary + "\n\n"
	}
	budget := func(prefix string) int { return max - count(prefix) - 8 } // room for special tokens

	var sections []string
	var cur []string
	for _, l := range strings.Split(n.Body, "\n") {
		if heading.MatchString(l) && len(cur) > 0 {
			sections = append(sections, strings.Join(cur, "\n"))
			cur = nil
		}
		cur = append(cur, l)
	}
	if len(cur) > 0 {
		sections = append(sections, strings.Join(cur, "\n"))
	}

	var out []string
	var buf strings.Builder
	prefix := first
	flush := func() {
		if strings.TrimSpace(buf.String()) != "" {
			out = append(out, prefix+strings.TrimSpace(buf.String()))
			prefix = head
		}
		buf.Reset()
	}
	add := func(piece string) {
		if buf.Len() == 0 {
			buf.WriteString(piece)
			return
		}
		if count(buf.String()+"\n\n"+piece) <= budget(prefix) {
			buf.WriteString("\n\n")
			buf.WriteString(piece)
			return
		}
		flush()
		buf.WriteString(piece)
	}
	// Pieces are cut to fit beside the longer first prefix, so no chunk,
	// first or not, runs over the model's context.
	room := budget(first)
	if room < 1 {
		room = 1
	}
	for _, s := range sections {
		for _, piece := range split(s, room, count) {
			add(piece)
		}
	}
	flush()
	if len(out) == 0 {
		out = append(out, strings.TrimSpace(first))
	}
	return out
}

// split cuts a section that is too long at blank lines, then lines, then
// characters, so no piece is over max tokens.
func split(s string, max int, count func(string) int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if count(s) <= max {
		return []string{s}
	}
	for _, sep := range []string{"\n\n", "\n"} {
		parts := strings.Split(s, sep)
		if len(parts) < 2 {
			continue
		}
		var out []string
		var cur string
		for _, p := range parts {
			cand := p
			if cur != "" {
				cand = cur + sep + p
			}
			if count(cand) <= max {
				cur = cand
				continue
			}
			if cur != "" {
				out = append(out, cur)
			}
			if count(p) <= max {
				cur = p
			} else {
				out = append(out, split(p, max, count)...)
				cur = ""
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
		return out
	}
	// One long line: halve it until it fits, or until one character is left.
	r := []rune(s)
	if len(r) <= 1 {
		return []string{s}
	}
	h := len(r) / 2
	return append(split(string(r[:h]), max, count), split(string(r[h:]), max, count)...)
}
