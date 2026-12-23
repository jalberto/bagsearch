package search

import (
	"regexp"
	"strings"
	"unicode"
)

var heading = regexp.MustCompile(`^#{1,6} `)

// A Section is one text to embed and where it came from. Heading is the path of
// the headings above its start, such as "Results > What the numbers say"; From
// and To are the 1-based first and last line of the note's file that it covers
// (0 when it covers none).
type Section struct {
	Text     string
	Heading  string
	From, To int
}

// span is a piece of the body on its way to being a chunk.
type span struct {
	text     string
	heading  string
	from, to int
}

// mk makes a span of raw text that starts on line. The text keeps its blank
// edges, so token counts stay as they were; the lines skip them.
func mk(text string, line int, heading string) span {
	t := strings.TrimSpace(text)
	if t == "" {
		return span{text: text, heading: heading}
	}
	from := line + strings.Count(text[:len(text)-len(strings.TrimLeftFunc(text, unicode.IsSpace))], "\n")
	return span{text, heading, from, from + strings.Count(t, "\n")}
}

// join puts b after a with sep; a blank b adds no line.
func join(a span, sep string, b span) span {
	a.text += sep + b.text
	if b.to > 0 {
		if a.from == 0 {
			a.from = b.from
		}
		a.to = b.to
	}
	return a
}

// A headingPath is a heading and those above it. It is joined only on use: a
// note can hold a million headings, each under long ones.
type headingPath struct {
	level int
	title string
	above *headingPath
}

func (p *headingPath) String() string {
	if p == nil {
		return ""
	}
	if p.above == nil {
		return p.title
	}
	return p.above.String() + " > " + p.title
}

// headingPaths gives, for each line of a body, the path of headings in force
// there: the line's own heading included. A line in a code fence starts no
// heading.
func headingPaths(lines []string) []*headingPath {
	paths := make([]*headingPath, len(lines))
	var cur *headingPath
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fence = !fence
		} else if !fence && heading.MatchString(l) {
			level := strings.IndexByte(l, ' ')
			for cur != nil && cur.level >= level {
				cur = cur.above
			}
			cur = &headingPath{level, clipTitle(strings.TrimSpace(l[level+1:])), cur}
		}
		paths[i] = cur
	}
	return paths
}

// maxTitleBytes and maxSections bound what a hostile or broken note makes of
// the index: every section repeats the title and its headings. Past maxSections a note is cut by
// size alone, so no text is lost.
const (
	maxTitleBytes = 300
	maxSections   = 2000
)

func clipTitle(s string) string {
	if len(s) <= maxTitleBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxTitleBytes], "")
}

// Chunk splits a note into texts that each fit in limit tokens, at headings
// first, then at blank lines, then at lines, then by force. Short sections are
// not joined: a vector of several subjects is near none of them. Each chunk
// starts with the note's title; the first also holds its summary.
func Chunk(n Note, limit int, count func(string) int) []Section {
	head := clipTitle(n.Title) + "\n\n"
	first := head
	if n.Summary != "" {
		first += n.Summary + "\n\n"
	}
	budget := func(prefix string) int { return limit - count(prefix) - 8 } // room for special tokens

	lines := strings.Split(n.Body, "\n")
	paths := headingPaths(lines)
	var sections []span
	start := 0
	for i, l := range lines {
		if heading.MatchString(l) && i > start && len(sections) < maxSections {
			sections = append(sections, mk(strings.Join(lines[start:i], "\n"), n.Line+start+1, paths[start].String()))
			start = i
		}
	}
	if start < len(lines) {
		sections = append(sections, mk(strings.Join(lines[start:], "\n"), n.Line+start+1, paths[start].String()))
	}

	var out []Section
	prefix := first
	// Pieces are cut to fit beside the longer first prefix. A prefix that leaves
	// too little room does not cut the note to crumbs: the embedder cuts instead.
	room := max(budget(first), limit/4, 1)
	for _, s := range sections {
		for _, piece := range split(s, room, count) {
			if t := strings.TrimSpace(piece.text); t != "" {
				out = append(out, Section{prefix + t, piece.heading, piece.from, piece.to})
				prefix = head
			}
		}
	}
	if len(out) == 0 {
		out = append(out, Section{Text: strings.TrimSpace(first)})
	}
	return out
}

// split cuts a section that is too long at blank lines, then lines, then
// characters, so no piece is over max tokens.
func split(s span, max int, count func(string) int) []span {
	s.text = strings.TrimSpace(s.text)
	if s.text == "" {
		return nil
	}
	if count(s.text) <= max {
		return []span{s}
	}
	for _, sep := range []string{"\n\n", "\n"} {
		parts := strings.Split(s.text, sep)
		if len(parts) < 2 {
			continue
		}
		var out []span
		var cur span
		off := 0
		for _, p := range parts {
			ps := mk(p, s.from+strings.Count(s.text[:off], "\n"), s.heading)
			off += len(p) + len(sep)
			cand := ps
			if cur.text != "" {
				cand = join(cur, sep, ps)
			}
			if count(cand.text) <= max {
				cur = cand
				continue
			}
			if cur.text != "" {
				out = append(out, cur)
			}
			if count(p) <= max {
				cur = ps
			} else {
				out = append(out, split(ps, max, count)...)
				cur = span{}
			}
		}
		if cur.text != "" {
			out = append(out, cur)
		}
		return out
	}
	// One long line: halve it until it fits, or until one character is left.
	r := []rune(s.text)
	if len(r) <= 1 {
		return []span{s}
	}
	h := len(r) / 2
	a, b := s, s
	a.text, b.text = string(r[:h]), string(r[h:])
	return append(split(a, max, count), split(b, max, count)...)
}
