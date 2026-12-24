package search

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// maxIgnoreBytes is the largest .gitignore that is read. A bigger one is
// skipped: every pattern in it costs memory and is tried on every note.
const maxIgnoreBytes = 64 << 10

// An ignoreRule is one pattern of a .gitignore file.
type ignoreRule struct {
	re       *regexp.Regexp
	keep     bool // the pattern started with !
	onlyDirs bool
}

// ignoreFile is one .gitignore: its rules count for the paths that start with base.
type ignoreFile struct {
	base  string
	rules []ignoreRule
}

// An ignorer holds the .gitignore files that count for each folder, outermost
// first. Paths are relative to top and use slashes.
type ignorer struct {
	top   *os.Root
	root  string // the root of the index, below top
	files map[string][]ignoreFile
}

// newIgnorer reads the .gitignore files from the top of the repo that holds
// root down to root's parent. With no repo, only the files in root count.
func newIgnorer(root string) (*ignorer, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, err
	}
	top := abs
	for dir := abs; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			top = dir
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	rel, err := filepath.Rel(top, abs)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(top)
	if err != nil {
		return nil, err
	}
	ig := &ignorer{top: r, root: filepath.ToSlash(rel), files: map[string][]ignoreFile{}}
	if ig.root == "." {
		return ig, nil
	}
	dir := "."
	for _, name := range strings.Split(ig.root, "/") {
		if err := ig.enter(dir); err != nil {
			r.Close()
			return nil, err
		}
		dir = path.Join(dir, name)
		// The caller named this root, so a repo that ignores it, such as dotfiles
		// that ignore the whole home folder, must not empty its index.
		if ig.ignored(dir, true) {
			clear(ig.files)
			break
		}
	}
	return ig, nil
}

// enter reads the .gitignore of dir. A folder is entered after its parent.
func (ig *ignorer) enter(dir string) error {
	files := ig.files[path.Dir(dir)]
	data, err := readNote(ig.top, filepath.FromSlash(path.Join(dir, ".gitignore")))
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errSkipNote) {
		return err
	}
	if len(data) > 0 && len(data) <= maxIgnoreBytes {
		base := dir + "/"
		if dir == "." {
			base = ""
		}
		files = append(files[:len(files):len(files)], ignoreFile{base, parseIgnore(string(data))})
	}
	ig.files[dir] = files
	return nil
}

// ignored says if the last pattern that matches p ignores it. The walk does not
// go into an ignored folder, so, as in git, nothing below one comes back.
func (ig *ignorer) ignored(p string, isDir bool) bool {
	return ignoredBy(ig.files[path.Dir(p)], p, isDir)
}

func ignoredBy(files []ignoreFile, p string, isDir bool) bool {
	for i := len(files) - 1; i >= 0; i-- {
		rel := strings.TrimPrefix(p, files[i].base)
		for j := len(files[i].rules) - 1; j >= 0; j-- {
			if r := files[i].rules[j]; (isDir || !r.onlyDirs) && r.re.MatchString(rel) {
				return !r.keep
			}
		}
	}
	return false
}

func parseIgnore(text string) []ignoreRule {
	var rules []ignoreRule
	for line := range strings.SplitSeq(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = line[:len(line)-1]
		}
		if line == "" || line[0] == '#' {
			continue
		}
		var r ignoreRule
		line, r.keep = strings.CutPrefix(line, "!")
		line, r.onlyDirs = strings.CutSuffix(line, "/")
		// git ignores a pattern it cannot read, such as one with an open bracket.
		if re, err := regexp.Compile(globRegexp(line)); err == nil && line != "" {
			r.re = re
			rules = append(rules, r)
		}
	}
	return rules
}

// globRegexp turns a gitignore glob into a regular expression: Go's take linear
// time, so no pattern in a shared folder can hang the sync.
func globRegexp(glob string) string {
	var b strings.Builder
	b.WriteString(`(?s)^`)
	if !strings.Contains(glob, "/") {
		b.WriteString(`(?:.*/)?`)
	}
	glob = strings.TrimPrefix(glob, "/")
	for i := 0; i < len(glob); {
		rest, start := glob[i:], i == 0 || glob[i-1] == '/'
		switch {
		case start && strings.HasPrefix(rest, "**/"):
			b.WriteString(`(?:.*/)?`)
			i += 3
		case start && rest == "**":
			b.WriteString(`.+`)
			i += 2
		case rest[0] == '*':
			b.WriteString(`[^/]*`)
			i++
		case rest[0] == '?':
			b.WriteString(`[^/]`)
			i++
		case rest[0] == '[':
			class, n := globClass(rest)
			b.WriteString(class)
			i += n
		default:
			if rest[0] == '\\' && len(rest) > 1 {
				i++
			}
			n := i + 1
			for n < len(glob) && glob[n]&0xC0 == 0x80 { // the rest of a UTF-8 character
				n++
			}
			b.WriteString(regexp.QuoteMeta(glob[i:n]))
			i = n
		}
	}
	b.WriteString(`$`)
	return b.String()
}

// globClass reads the [...] that s starts with and returns it as a regular
// expression, with its length in s. An open one gives an expression that does
// not compile.
func globClass(s string) (string, int) {
	var b strings.Builder
	b.WriteByte('[')
	i := 1
	if i < len(s) && (s[i] == '!' || s[i] == '^') {
		b.WriteString(`^/`)
		i++
	}
	for first := i; i < len(s); i++ {
		switch {
		case s[i] == ']' && i > first:
			return b.String() + "]", i + 1
		case strings.HasPrefix(s[i:], "[:") && strings.Contains(s[i:], ":]"):
			end := i + strings.Index(s[i:], ":]") + 2
			b.WriteString(s[i:end])
			i = end - 1
		case s[i] == '\\' && i+1 < len(s):
			i++
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		case s[i] == '[' || s[i] == ']' || s[i] == '^':
			b.WriteString(`\` + s[i:i+1])
		default:
			b.WriteByte(s[i])
		}
	}
	return "[", len(s)
}
