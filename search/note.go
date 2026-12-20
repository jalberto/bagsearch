package search

import (
	"regexp"
	"strings"
)

// Note is a Markdown file split into its frontmatter title and summary and
// its body. Line is how many lines of the file come before the body.
type Note struct {
	Title, Summary, Body string
	Line                 int
}

var fmField = regexp.MustCompile(`(?m)^(title|summary):\s*(.*)$`)

// ParseNote reads the YAML frontmatter's title and summary, without a YAML
// parser: the two fields are one line each in a bag.
func ParseNote(path, text string) Note {
	n := Note{Body: text}
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 && end <= maxFrontMatter {
			fm := text[4 : 4+end]
			n.Body = strings.TrimLeft(text[4+end+4:], "\n")
			for _, m := range fmField.FindAllStringSubmatch(fm, -1) {
				v := strings.Trim(strings.TrimSpace(m[2]), `"'`)
				if m[1] == "title" {
					n.Title = v
				} else {
					n.Summary = v
				}
			}
		}
	}
	n.Line = strings.Count(text[:len(text)-len(n.Body)], "\n")
	if n.Title == "" {
		for _, l := range strings.Split(n.Body, "\n") {
			if strings.HasPrefix(l, "# ") {
				n.Title = strings.TrimSpace(l[2:])
				break
			}
		}
	}
	if n.Title == "" {
		base := path[strings.LastIndex(path, "/")+1:]
		n.Title = strings.TrimSuffix(base, ".md")
	}
	return n
}
